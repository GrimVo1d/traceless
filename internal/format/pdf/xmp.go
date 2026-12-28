package pdf

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"traceless/internal/format"
)

const (
	rdf   = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	dc    = "http://purl.org/dc/elements/1.1/"
	adobe = "http://ns.adobe.com/pdf/1.3/"
	// A catalog packet must fit in memory even when compressed.
	maxPacket = 1 << 20
)

var properties = map[xml.Name]string{
	{Space: dc, Local: "creator"}:     "author",
	{Space: dc, Local: "title"}:       "title",
	{Space: dc, Local: "description"}: "subject",
	{Space: adobe, Local: "Keywords"}: "keywords",
}

func (d *document) xmp(changes map[string]string) ([]format.Field, error) {
	ref, ok := d.objects[d.trailer["Root"].ref].dict["Metadata"]
	if !ok {
		return nil, nil
	}
	obj := d.objects[ref.ref]
	if obj.dict["Type"].text != "Metadata" || obj.dict["Subtype"].text != "XML" {
		return nil, unsupported("catalog metadata type")
	}
	data, err := d.decode(obj, maxPacket)
	if err != nil {
		return nil, err
	}
	fields, out, err := packet(data, changes)
	if err != nil || changes == nil {
		return fields, err
	}
	for k := range obj.dict {
		switch k {
		case "Length", "Type", "Subtype", "Filter":
		default:
			return nil, unsupported("extended XMP stream dictionary")
		}
	}
	if len(out) > maxPacket {
		return nil, format.ErrLimit
	}
	obj.raw = streamBody("/Type /Metadata /Subtype /XML", out)
	d.objects[ref.ref] = obj
	return fields, nil
}

func streamBody(attrs string, data []byte) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "<< %s /Length %d >>\nstream\n", attrs, len(data))
	out.Write(data)
	out.WriteString("\nendstream")
	return out.Bytes()
}

// Splice only direct RDF properties. Namespace declarations and unrelated
// content stay byte-identical, including attributes on other properties.
func packet(data []byte, changes map[string]string) ([]format.Field, []byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []xml.Name
	var fields []format.Field
	var out bytes.Buffer
	var text strings.Builder
	var key, emptyName string
	depth, start, last, roots := 0, 0, 0, 0
	inserted := false
	for {
		pos := int(dec.InputOffset())
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, malformed("invalid XMP XML")
		}
		switch t := tok.(type) {
		case xml.Directive:
			return nil, nil, unsupported("XMP directive")
		case xml.StartElement:
			if len(stack) >= maxDepth || len(t.Attr) > 256 {
				return nil, nil, format.ErrLimit
			}
			if len(stack) == 0 {
				roots++
			}
			if depth == 0 && t.Name == (xml.Name{Space: rdf, Local: "Description"}) && len(stack) > 0 && stack[len(stack)-1] == (xml.Name{Space: rdf, Local: "RDF"}) {
				depth = len(stack) + 1
				if changes != nil {
					end := int(dec.InputOffset())
					tag, name, err := descriptionTag(data[pos:end], t.Attr, changes, !inserted)
					if err != nil {
						return nil, nil, err
					}
					emptyName = name
					out.Write(data[last:pos])
					out.Write(tag)
					last = end
				}
				for _, a := range t.Attr {
					if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" || a.Name.Space == rdf {
						continue
					}
					fields = append(fields, format.Field{Name: "XMP " + a.Name.Local, Value: a.Value})
				}
			} else if depth > 0 && len(stack) == depth {
				start = pos
				key = properties[t.Name]
				text.Reset()
			}
			stack = append(stack, t.Name)
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(t)) != 0 {
				return nil, nil, malformed("text outside XMP")
			}
			if depth > 0 && len(stack) > depth && len(bytes.TrimSpace(t)) > 0 {
				if text.Len() > 0 {
					text.WriteByte(' ')
				}
				text.Write(t)
			}
		case xml.EndElement:
			if depth > 0 && len(stack) == depth+1 {
				fields = append(fields, format.Field{Name: "XMP " + t.Name.Local, Value: strings.TrimSpace(text.String())})
				if _, edit := changes[key]; edit {
					out.Write(data[last:start])
					last = int(dec.InputOffset())
				}
			} else if depth > 0 && len(stack) == depth {
				if !inserted && changes != nil {
					out.Write(data[last:pos])
					last = pos
					writeProperties(&out, changes)
					if emptyName != "" {
						out.WriteString("</" + emptyName + ">")
					}
				}
				inserted = true
				depth = 0
			}
			stack = stack[:len(stack)-1]
		}
		if len(fields) > format.MaxFields {
			return nil, nil, format.ErrLimit
		}
	}
	if !inserted || roots != 1 {
		return nil, nil, unsupported("missing XMP description")
	}
	if changes == nil {
		return fields, nil, nil
	}
	out.Write(data[last:])
	return fields, out.Bytes(), nil
}

func writeProperties(out *bytes.Buffer, changes map[string]string) {
	for _, key := range []string{"author", "title", "subject", "keywords"} {
		s := changes[key]
		if s == "" {
			continue
		}
		var n xml.Name
		for name, k := range properties {
			if k == key {
				n = name
			}
		}
		fmt.Fprintf(out, `<p:%s xmlns:p="%s" xmlns:r="%s">`, n.Local, n.Space, rdf)
		if key == "author" {
			out.WriteString("<r:Seq><r:li>")
		}
		if slices.Contains([]string{"title", "subject"}, key) {
			out.WriteString(`<r:Alt><r:li xml:lang="x-default">`)
		}
		_ = xml.EscapeText(out, []byte(s)) // A bytes.Buffer never returns a write error.
		if key == "author" {
			out.WriteString("</r:li></r:Seq>")
		}
		if slices.Contains([]string{"title", "subject"}, key) {
			out.WriteString("</r:li></r:Alt>")
		}
		fmt.Fprintf(out, "</p:%s>", n.Local)
	}
}

// The XML decoder resolves prefixes but does not expose byte ranges for
// attributes. Walk the validated start tag in the same order as its tokens.
func descriptionTag(tag []byte, attrs []xml.Attr, changes map[string]string, expand bool) ([]byte, string, error) {
	end := bytes.IndexAny(tag, " \t\r\n/>")
	if end < 2 {
		return nil, "", malformed("invalid description tag")
	}
	pos, last := end, 0
	var out bytes.Buffer
	for _, a := range attrs {
		start := pos
		q := bytes.IndexAny(tag[pos:], "\"'")
		if q < 0 {
			return nil, "", malformed("missing attribute quote")
		}
		pos += q
		n := bytes.IndexByte(tag[pos+1:], tag[pos])
		if n < 0 {
			return nil, "", malformed("unterminated attribute")
		}
		pos += n + 2
		if _, ok := changes[properties[a.Name]]; ok {
			out.Write(tag[last:start])
			last = pos
		}
	}
	if expand && bytes.HasSuffix(tag, []byte("/>")) {
		out.Write(tag[last : len(tag)-2])
		out.WriteByte('>')
		return out.Bytes(), string(tag[1:end]), nil
	}
	out.Write(tag[last:])
	return out.Bytes(), "", nil
}
