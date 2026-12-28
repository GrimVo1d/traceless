package pdf

import (
	"bytes"
	"encoding/hex"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"traceless/internal/format"
)

// Handler reads the active document dictionary, never page text.
type Handler struct{ SubstituteFonts bool }

// Name identifies the container.
func (Handler) Name() string { return "PDF" }

// Match checks the PDF signature.
func (Handler) Match(header []byte) bool { return bytes.HasPrefix(header, []byte("%PDF-")) }

const (
	// maxFile caps random access storage for PDF files.
	maxFile = 32 << 20
	// maxObjects bounds the cross-reference table.
	maxObjects = 65536
	// parserMemory reserves metadata trees, decoded fields and offsets.
	parserMemory = 112 << 20
)

type document struct {
	substituteFonts                     bool
	budget                              *format.Budget
	objects                             map[int]object
	trailer, info                       map[string]value
	protected                           bool
	revisions, inflated, nodes, entries int
	indicators                          map[string]int
}

type object struct {
	value
	raw, stream []byte
	offset      int
}

func (p *parser) integer() int { return number(p.word()) }

func readDocument(b *format.Budget, data []byte) (*document, error) {
	if len(data) < 10 || !(Handler{}).Match(data) || !slices.Contains([]string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "2.0"}, string(data[5:8])) || data[8] != '\n' && data[8] != '\r' {
		return nil, malformed("invalid header")
	}
	d := &document{budget: b, objects: map[int]object{}, trailer: map[string]value{}, indicators: map[string]int{}}
	p := parser{data: data}
	p.skip()
	previous := 0
	for p.pos < len(data) {
		next, err := d.revision(&p, previous)
		if err != nil {
			return nil, err
		}
		previous = next
	}
	root := d.objects[d.trailer["Root"].ref]
	if root.dict["Type"].kind != "name" || root.dict["Type"].text != "Catalog" || root.stream != nil {
		return nil, malformed("missing document catalog")
	}
	if ref, ok := d.trailer["Info"]; ok && ref.text != "null" {
		obj := d.objects[ref.ref]
		if obj.kind != "dict" || obj.stream != nil || ref.ref == d.trailer["Root"].ref {
			return nil, malformed("invalid Info dictionary")
		}
		d.info = obj.dict
	}
	for _, obj := range d.objects {
		if obj.dict["Type"].text == "XRef" {
			continue
		}
		if obj.stream != nil && d.resolve(obj.dict["Length"]).unsigned() != len(obj.stream) {
			return nil, malformed("active stream length mismatch")
		}
		if err := d.checkValue(obj.value); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func decodeText(s string) (string, error) {
	if strings.HasPrefix(s, "\xfe\xff") {
		if len(s)%2 != 0 {
			return "", malformed("odd UTF-16 string")
		}
		var units []uint16
		for i := 2; i < len(s); i += 2 {
			units = append(units, uint16(s[i])<<8|uint16(s[i+1]))
		}
		return string(utf16.Decode(units)), nil
	}
	if strings.HasPrefix(s, "\xef\xbb\xbf") && utf8.ValidString(s) {
		return s[3:], nil
	}
	var out strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 0x18 && c <= 0x1f:
			out.WriteRune([]rune("˘ˇˆ˙˝˛˚˜")[c-0x18])
		case c >= 0x80 && c <= 0x9f:
			out.WriteRune([]rune("•†‡…—–ƒ⁄‹›−‰„“”‘’‚™ﬁﬂŁŒŠŸŽıłœšž�")[c-0x80])
		case c == 0xa0:
			out.WriteRune('€')
		default:
			out.WriteRune(rune(c))
		}
	}
	return out.String(), nil
}

func (d *document) fields() ([]format.Field, error) {
	result := []format.Field{{Name: "Inspection scope", Value: "Active Info, catalog XMP and structural indicators"}}
	keys := make([]string, 0, len(d.info))
	for k := range d.info {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) > format.MaxFields-3 {
		return nil, format.ErrLimit
	}
	for _, k := range keys {
		v := d.info[k]
		var text string
		switch v.kind {
		case "string":
			var err error
			text, err = decodeText(v.text)
			if err != nil {
				return nil, err
			}
		case "name", "keyword", "number":
			text = v.text
		default:
			return nil, unsupported("indirect or structured Info value")
		}
		result = append(result, format.Field{Name: k, Value: text})
	}
	if d.revisions > 1 {
		result = append(result, format.Field{Name: "Revisions", Value: strconv.Itoa(d.revisions)})
	}
	for _, name := range []string{"Annotations", "Attachments", "Layers", "Forms", "Actions", "Metadata streams", "Signatures"} {
		if n := d.indicators[name]; n > 0 {
			result = append(result, format.Field{Name: name + " (indicators)", Value: strconv.Itoa(n)})
		}
	}
	fields, err := d.xmp(nil)
	if err != nil {
		return nil, err
	}
	result = append(result, fields...)
	if len(result) >= format.MaxFields {
		return nil, format.ErrLimit
	}
	if id, ok := d.trailer["ID"]; ok {
		if len(id.items) != 2 || id.items[0].kind != "string" || id.items[1].kind != "string" {
			return nil, malformed("invalid file identifiers")
		}
		result = append(result, format.Field{Name: "Document ID", Value: hex.EncodeToString([]byte(id.items[0].text))})
	}
	return result, nil
}

// Inspect reads document information from a PDF.
func (Handler) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	if err := b.Hold(parserMemory); err != nil {
		return nil, err
	}
	defer b.Release(parserMemory)
	buf := format.NewBuffer(b)
	defer buf.Release()
	if _, err := io.Copy(buf, io.LimitReader(r, maxFile+1)); err != nil {
		return nil, err
	}
	if buf.Len() > maxFile {
		return nil, format.ErrLimit
	}
	if err := b.Work(int64(buf.Len())); err != nil {
		return nil, err
	}
	d, err := readDocument(b, buf.Bytes())
	if err != nil {
		return nil, err
	}
	return d.fields()
}
