package office

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"traceless/internal/format"
)

const (
	threadRel  = "http://schemas.microsoft.com/office/2011/relationships/commentsExtended"
	threadPart = "/word/commentsExtended.xml"
)

// Thread links use the last paragraph ID of each comment. Only the
// parent relation survives. Resolved status is an editing hint.
func (c *commentSet) readThreads(b *format.Budget, data []byte) error {
	ids := map[string]string{}
	for id := range c.notes {
		key := c.paragraphs[id]
		if key == "" || ids[key] != "" {
			return malformed("missing or duplicate comment paragraph ID")
		}
		ids[key] = id
	}
	c.parents = map[string]string{}
	depth := 0
	err := wordTokens(b, bytes.NewReader(data), func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Space != w15NS {
				return unsupported("foreign thread markup")
			}
			depth++
			if depth == 1 && t.Name.Local == "commentsEx" {
				root, err := withoutEditorHints(t)
				if err != nil {
					return err
				}
				for _, a := range root.Attr {
					if a.Name.Space != "xmlns" {
						return unsupported("thread root attributes")
					}
				}
				return nil
			}
			if depth != 2 || t.Name.Local != "commentEx" {
				return unsupported("invalid thread record")
			}
			var id, parent string
			for _, a := range t.Attr {
				if a.Name.Space != w15NS {
					return unsupported("invalid thread attribute")
				}
				switch a.Name.Local {
				case "paraId", "paraIdParent":
					v := ids[strings.ToUpper(a.Value)]
					if v == "" {
						return malformed("unresolved comment paragraph")
					}
					if a.Name.Local == "paraId" {
						id = v
					} else {
						parent = v
					}
				case "done":
					if a.Value != "0" && a.Value != "1" {
						return unsupported("invalid resolved state")
					}
				default:
					return unsupported("unknown thread attribute")
				}
			}
			if _, ok := c.parents[id]; ok || id == "" || id == parent {
				return malformed("invalid reply")
			}
			c.parents[id] = parent
			c.threadOrder = append(c.threadOrder, id)
		case xml.EndElement:
			depth--
		case xml.CharData:
			return onlyWhitespace(t)
		default:
			return unsupported("unsupported thread markup")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(c.parents) != len(ids) {
		return malformed("incomplete comments extension")
	}
	return nil
}

// Resolve replies from anchored roots. An orphan or cycle cannot advance.
func (c *commentSet) resolveReplies() error {
	if c.parents == nil {
		return nil
	}
	for len(c.order) < len(c.notes) {
		before := len(c.order)
		for _, id := range c.threadOrder {
			if c.seen[id] || !c.seen[c.parents[id]] {
				continue
			}
			c.ids[id] = len(c.order)
			c.order = append(c.order, id)
			c.seen[id] = true
		}
		if before == len(c.order) {
			return malformed("orphan or cyclic comment thread")
		}
	}
	return nil
}

func (c *commentSet) writeThreads(w io.Writer) error {
	if err := writeString(w, `<w15:commentsEx xmlns:w15="`+w15NS+`">`); err != nil {
		return err
	}
	for _, id := range c.order {
		attrs := fmt.Sprintf(` w15:paraId="%08X"`, c.ids[id]+1)
		if parent := c.parents[id]; parent != "" {
			attrs += fmt.Sprintf(` w15:paraIdParent="%08X"`, c.ids[parent]+1)
		}
		if err := writeString(w, "<w15:commentEx"+attrs+"/>"); err != nil {
			return err
		}
	}
	return writeString(w, "</w15:commentsEx>")
}
