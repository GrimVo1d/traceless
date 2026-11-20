// Package office parses the Open Packaging Conventions records shared by
// DOCX, XLSX and PPTX. Package parts are read through the ZIP handler, not
// through a second archive parser.
package office

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"traceless/internal/format"
)

const (
	contentTypesNS  = "http://schemas.openxmlformats.org/package/2006/content-types"
	relationshipsNS = "http://schemas.openxmlformats.org/package/2006/relationships"

	// maxXMLPartBytes bounds a single package control part. Large document
	// bodies use a separate streaming parser; these tables stay small.
	maxXMLPartBytes = 4 << 20
	// maxXMLRecords bounds entries in one content-type or relationship table.
	maxXMLRecords = 4096
	// maxXMLAttributes bounds the attributes on one control-record element.
	maxXMLAttributes = 8
	// maxXMLValueBytes bounds a control-record attribute before allocation.
	maxXMLValueBytes = 4096
	// xmlDecoderMemory reserves space for the decoder's largest token and
	// copies. The input cap makes this a conservative peak bound.
	xmlDecoderMemory = 2 * maxXMLPartBytes
)

func malformed(msg string, args ...any) error {
	return fmt.Errorf("office: %w: %s", format.ErrMalformed, fmt.Sprintf(msg, args...))
}

func unsupported(msg string, args ...any) error {
	return fmt.Errorf("office: %w: %s", format.ErrUnsupported, fmt.Sprintf(msg, args...))
}

// guardedReader charges XML parsing work and stops before a control part can
// make encoding/xml buffer an unbounded token.
type guardedReader struct {
	r     io.Reader
	b     *format.Budget
	n     int64
	limit int64
	err   error
}

func (g *guardedReader) Read(p []byte) (int, error) {
	if g.n > g.limit {
		g.err = unsupported("XML part over %d bytes", g.limit)
		return 0, g.err
	}
	p = p[:min(int64(len(p)), g.limit+1-g.n)]
	n, err := g.r.Read(p)
	g.n += int64(n)
	if werr := g.b.Work(int64(n)); werr != nil {
		g.err = werr
		return n, werr
	}
	if g.n > g.limit {
		g.err = unsupported("XML part over %d bytes", g.limit)
		return n, g.err
	}
	if err != nil && !errors.Is(err, io.EOF) {
		g.err = err
	}
	return n, err
}

// xmlTokens calls visit for every token. It disallows DTDs and processing
// instructions because they can change how different XML consumers read a
// package control record.
func xmlTokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	if err := b.Hold(xmlDecoderMemory); err != nil {
		return err
	}
	defer b.Release(xmlDecoderMemory)
	g := &guardedReader{r: r, b: b, limit: maxXMLPartBytes}
	d := xml.NewDecoder(g)
	declarationAllowed := true
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if g.err != nil {
				return g.err
			}
			return malformed("invalid XML: %v", err)
		}
		switch x := t.(type) {
		case xml.Directive, xml.Comment:
			return unsupported("XML control part contains a directive or comment")
		case xml.ProcInst:
			if x.Target != "xml" || !declarationAllowed {
				return unsupported("XML control part contains a processing instruction")
			}
			declarationAllowed = false
			continue
		case xml.StartElement:
			if len(x.Attr) > maxXMLAttributes {
				return unsupported("too many XML attributes")
			}
			if duplicateXMLAttributes(x.Attr) {
				return malformed("duplicate XML attribute")
			}
		}
		declarationAllowed = false
		if err := visit(t); err != nil {
			return err
		}
	}
}

// duplicateXMLAttributes compares expanded names, so different prefixes
// bound to the same namespace cannot create two consumer views of an attr.
func duplicateXMLAttributes(attrs []xml.Attr) bool {
	for i := range attrs {
		for j := range i {
			if attrs[i].Name == attrs[j].Name {
				return true
			}
		}
	}
	return false
}

// attributes extracts only unqualified attributes and rejects duplicates.
// Namespace declarations are structural and are not returned.
func attributes(start xml.StartElement) (map[string]string, error) {
	if len(start.Attr) > maxXMLAttributes {
		return nil, unsupported("too many XML attributes")
	}
	a := make(map[string]string, len(start.Attr))
	for _, at := range start.Attr {
		if len(at.Value) > maxXMLValueBytes {
			return nil, unsupported("XML attribute over %d bytes", maxXMLValueBytes)
		}
		if at.Name.Space == "xmlns" || at.Name.Space == "" && at.Name.Local == "xmlns" {
			continue
		}
		if at.Name.Space != "" {
			return nil, unsupported("namespaced XML attribute")
		}
		if _, ok := a[at.Name.Local]; ok {
			return nil, malformed("duplicate XML attribute %s", at.Name.Local)
		}
		a[at.Name.Local] = at.Value
	}
	return a, nil
}

func onlyWhitespace(t xml.Token) error {
	if data, ok := t.(xml.CharData); ok && strings.TrimSpace(string(data)) != "" {
		return malformed("text outside an XML control record")
	}
	return nil
}
