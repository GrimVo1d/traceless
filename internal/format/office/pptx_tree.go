package office

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"io"
	"maps"
	"slices"
	"strings"

	"traceless/internal/format"
)

// deckNode stores only recognized namespace prefixes. Layout consumers must
// validate every attribute and child before writing the tree.
type deckNode struct {
	tag      string
	attrs    map[string]string
	children []*deckNode
	text     string
}

const deckNamespaces = ` xmlns:p="` + pptNS + `" xmlns:a="` + drawingMainNS + `" xmlns:r="` + officeRelationshipsNS + `"`

func deckName(name xml.Name) (string, error) {
	switch name.Space {
	case "":
		return name.Local, nil
	case pptNS:
		return "p:" + name.Local, nil
	case drawingMainNS:
		return "a:" + name.Local, nil
	case officeRelationshipsNS:
		return "r:" + name.Local, nil
	}
	return "", unsupported("unexpected presentation namespace")
}

// parseDeckXML bounds the tree and its serializer scratch. Its caller holds
// the reservation until the last derived node or serialized string is used.
func parseDeckXML(b *format.Budget, data []byte) (*deckNode, func(), error) {
	const maxDeckXML = 512 << 10
	if len(data) > maxDeckXML {
		return nil, nil, unsupported("presentation XML part too large")
	}
	held := int64(96*len(data) + 8192)
	if err := b.Hold(held); err != nil {
		return nil, nil, err
	}
	release := func() { b.Release(held) }
	var root *deckNode
	var stack []*deckNode
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			tag, err := deckName(t.Name)
			if err != nil {
				return err
			}
			n := &deckNode{tag: tag, attrs: map[string]string{}}
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || a.Name == (xml.Name{Local: "xmlns"}) {
					continue
				}
				k, err := deckName(a.Name)
				if err != nil {
					return err
				}
				if strings.Contains(k, ":") && a.Name.Space == "" {
					return unsupported("unbound attribute prefix")
				}
				n.attrs[k] = a.Value
			}
			if len(stack) == 0 {
				root = n
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) == 0 {
				return nil
			}
			n := stack[len(stack)-1]
			if n.tag == "a:t" || n.tag == "a:tableStyleId" || n.tag == "p:text" {
				if n.text != "" {
					return unsupported("fragmented slide text")
				}
				n.text = string(t)
			} else if len(bytes.Trim(t, " \r\n\t")) != 0 {
				return unsupported("unexpected text in presentation markup")
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
		return nil
	})
	if err != nil {
		release()
		return nil, nil, err
	}
	return root, release, nil
}

func (n *deckNode) tags(want ...string) bool {
	if len(n.children) != len(want) {
		return false
	}
	for i, k := range want {
		if n.children[i].tag != k {
			return false
		}
	}
	return true
}
func (n *deckNode) same(o *deckNode) bool {
	if n.tag != o.tag || n.text != o.text || !maps.Equal(n.attrs, o.attrs) || len(n.children) != len(o.children) {
		return false
	}
	for i, c := range n.children {
		if !c.same(o.children[i]) {
			return false
		}
	}
	return true
}
func (n *deckNode) appendXML(w *strings.Builder, root bool) {
	w.WriteByte('<')
	w.WriteString(n.tag)
	if root {
		w.WriteString(deckNamespaces)
	}
	for _, k := range slices.Sorted(maps.Keys(n.attrs)) {
		w.WriteByte(' ')
		w.WriteString(k)
		w.WriteString(`="`)
		writeDeckEscaped(w, n.attrs[k])
		w.WriteByte('"')
	}
	if n.text == "" && len(n.children) == 0 {
		w.WriteString("/>")
		return
	}
	w.WriteByte('>')
	writeDeckEscaped(w, n.text)
	for _, c := range n.children {
		c.appendXML(w, false)
	}
	w.WriteString("</")
	w.WriteString(n.tag)
	w.WriteByte('>')
}
func writeDeckEscaped(w *strings.Builder, s string) {
	// strings.Builder never returns a write error.
	_ = xml.EscapeText(w, []byte(s))
}
func storeDeckNode(b *format.Budget, out map[string]*format.Buffer, name string, n *deckNode) error {
	var w strings.Builder
	n.appendXML(&w, true)
	return addOutputPart(b, out, name, func(dst io.Writer) error { _, err := io.WriteString(dst, w.String()); return err })
}

//go:embed pptx_patterns.xml
var deckPatterns []byte
