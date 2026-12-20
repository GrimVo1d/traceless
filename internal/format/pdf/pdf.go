package pdf

import (
	"bytes"
	"encoding/hex"
	"io"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"traceless/internal/format"
)

// Handler reads the active document dictionary, never page text.
type Handler struct{}

// Name identifies the container.
func (Handler) Name() string { return "PDF" }

// Match checks the PDF signature.
func (Handler) Match(header []byte) bool { return bytes.HasPrefix(header, []byte("%PDF-")) }

// Strip refuses cleanup until page reconstruction is available.
func (Handler) Strip(*format.Budget, io.Reader, io.Writer) error {
	return unsupported("PDF cleanup is unavailable")
}

// Verify never certifies an unprocessed PDF as clean.
func (Handler) Verify(*format.Budget, io.Reader) error {
	return unsupported("PDF cleanup verification is unavailable")
}

const (
	// maxFile caps random access storage for classic PDF files.
	maxFile = 32 << 20
	// maxObjects bounds the cross-reference table.
	maxObjects = 65536
	// parserMemory reserves metadata trees, decoded fields and offsets.
	parserMemory = 16 << 20
)

type document struct {
	data               []byte
	offsets            []int
	xref               int
	protected          bool
	trailer, info      map[string]value
	infoStart, infoEnd int
	xmp                bool
}

func (p *parser) integer() int { return number(p.word()) }

func open(data []byte) (*document, error) {
	if len(data) < 10 || !(Handler{}).Match(data) || !slices.Contains([]string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "2.0"}, string(data[5:8])) || data[8] != '\n' && data[8] != '\r' {
		return nil, malformed("invalid header")
	}
	end := bytes.TrimRight(data, " \r\n\t")
	if !bytes.HasSuffix(end, []byte("%%EOF")) {
		return nil, malformed("missing EOF marker")
	}
	at := bytes.LastIndex(end, []byte("startxref"))
	if at < 9 || len(end)-at > 128 {
		return nil, malformed("missing startxref")
	}
	x := number(strings.TrimSpace(string(end[at+9 : len(end)-5])))
	if x < 9 || x >= at {
		return nil, malformed("invalid cross-reference offset")
	}
	p := parser{data: data[:at], pos: x}
	if !p.take("xref") {
		return nil, unsupported("cross-reference streams are unavailable")
	}
	if p.integer() != 0 {
		return nil, unsupported("nonzero first cross-reference entry")
	}
	size := p.integer()
	if size < 2 || size > maxObjects {
		return nil, unsupported("unsupported cross-reference size")
	}
	d := &document{data: data, xref: x, offsets: make([]int, size)}
	for i := range size {
		offset, gen, kind := p.integer(), p.integer(), p.word()
		if i == 0 && kind == "f" && offset == 0 && gen == 65535 {
			continue
		}
		if i == 0 || kind != "n" || gen != 0 {
			return nil, unsupported("free or versioned PDF objects")
		}
		if offset < 9 || offset >= x {
			return nil, malformed("invalid object offset")
		}
		d.offsets[i] = offset
	}
	if p.word() != "trailer" {
		return nil, unsupported("multiple cross-reference sections")
	}
	p.skip()

	trailer, err := p.parse(0)
	if err != nil {
		return nil, err
	}
	d.trailer = trailer.dict

	p.skip()
	if p.pos != at || trailer.kind != "dict" || trailer.dict["Size"].kind != "number" || number(trailer.dict["Size"].text) != size {
		return nil, malformed("invalid trailer")
	}
	for _, key := range []string{"Encrypt", "Prev", "XRefStm"} {
		if _, ok := d.trailer[key]; ok {
			return nil, unsupported("encrypted, incremental or hybrid PDF")
		}
	}
	root, _, _, err := d.object(d.trailer["Root"])
	if err != nil {
		return nil, err
	}
	if root["Type"].kind != "name" || root["Type"].text != "Catalog" {
		return nil, malformed("missing document catalog")
	}
	_, d.xmp = root["Metadata"]
	if ref, ok := d.trailer["Info"]; ok {
		d.info, d.infoStart, d.infoEnd, err = d.object(ref)
		if err != nil {
			return nil, err
		}
		if ref.ref == d.trailer["Root"].ref {
			return nil, malformed("shared document dictionaries")
		}
	}
	if err := d.checkObjects(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *document) object(v value) (map[string]value, int, int, error) {
	if v.kind != "ref" || v.ref <= 0 || v.ref >= len(d.offsets) {
		return nil, 0, 0, malformed("invalid dictionary reference")
	}
	p := parser{data: d.data[:d.xref], pos: d.offsets[v.ref]}
	if p.integer() != v.ref || p.integer() != 0 || p.word() != "obj" {
		return nil, 0, 0, malformed("incorrect object header")
	}
	p.skip()
	start := p.pos
	entry, err := p.parse(0)
	if err != nil {
		return nil, 0, 0, err
	}
	end := p.pos
	if entry.kind != "dict" || p.word() != "endobj" {
		return nil, 0, 0, malformed("invalid dictionary object")
	}
	return entry.dict, start, end, nil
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
	result := []format.Field{{Name: "Inspection scope", Value: "PDF document information and metadata indicators only"}}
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
	if d.xmp {
		result = append(result, format.Field{Name: "XMP", Value: "present, contents not inspected"})
	}
	if id, ok := d.trailer["ID"]; ok {
		if len(id.items) != 2 || id.items[0].kind != "string" || id.items[1].kind != "string" {
			return nil, malformed("invalid file identifiers")
		}
		result = append(result, format.Field{Name: "Document ID", Value: hex.EncodeToString([]byte(id.items[0].text))})
	}
	return result, nil
}

// Inspect reads document information from a classic PDF.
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
	d, err := open(buf.Bytes())
	if err != nil {
		return nil, err
	}
	return d.fields()
}
