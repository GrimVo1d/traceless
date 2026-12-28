package pdf

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"traceless/internal/format"
)

// Keys are CLI field names. All other dictionary entries keep their values.
var keys = map[string]string{"author": "Author", "title": "Title", "subject": "Subject", "keywords": "Keywords"}

// Check physical boundaries before changing offsets. Do not patch bytes
// identified by an untrusted xref inside another object or stream.
func (d *document) checkValue(v value) error {
	if v.kind == "ref" && (d.objects[v.ref].kind == "" || v.ref == d.trailer["Info"].ref) {
		return unsupported("dangling or shared Info reference")
	}
	if v.kind == "name" && (v.text == "Sig" || v.text == "DocMDP" || v.text == "DocTimeStamp") {
		d.protected = true
		d.indicators["Signatures"]++
	}
	for k, child := range v.dict {
		switch k {
		case "Annots":
			d.indicators["Annotations"]++
		case "EmbeddedFiles", "EF", "AF":
			d.indicators["Attachments"]++
		case "OCProperties", "OC":
			d.indicators["Layers"]++
		case "AcroForm":
			d.indicators["Forms"]++
		case "OpenAction", "AA", "JS":
			d.indicators["Actions"]++
		case "Metadata":
			d.indicators["Metadata streams"]++
		case "ByteRange", "Linearized", "DocMDP", "SigFlags":
			d.protected = true
		}
		if err := d.checkValue(child); err != nil {
			return err
		}
	}
	for _, child := range v.items {
		if err := d.checkValue(child); err != nil {
			return err
		}
	}
	return nil
}

func encoded(s string) string {
	raw := []byte{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(s)) {
		raw = append(raw, byte(u>>8), byte(u&255))
	}
	return "<" + hex.EncodeToString(raw) + ">"
}

// Edit replaces the Info dictionary in a single revision. The previous
// value is never left behind as an incremental update.
func Edit(b *format.Budget, data []byte, changes map[string]string) ([]byte, error) {
	if len(data) > maxFile {
		return nil, format.ErrLimit
	}
	d, err := readDocument(b, data)
	if err != nil {
		return nil, err
	}
	if _, err = d.fields(); err != nil {
		return nil, err
	}
	if d.protected {
		return nil, unsupported("signed or linearized PDF")
	}
	if d.info == nil {
		d.info = map[string]value{}
	}
	for k, s := range changes {
		name := keys[k]
		if name == "" {
			return nil, unsupported("unknown PDF field")
		}
		if s == "" {
			delete(d.info, name)
		} else {
			d.info[name] = value{kind: "replacement", text: s}
		}
	}
	names := make([]string, 0, len(d.info))
	for name := range d.info {
		names = append(names, name)
	}
	slices.Sort(names)
	var dict strings.Builder
	dict.WriteString("<<")
	for _, name := range names {
		v := d.info[name]
		dict.WriteString(" /" + escapeName(name) + " ")
		switch v.kind {
		case "name":
			dict.WriteString("/" + escapeName(v.text))
		case "replacement":
			dict.WriteString(encoded(v.text))
		case "string":
			dict.WriteString("<" + hex.EncodeToString([]byte(v.text)) + ">")
		default:
			dict.WriteString(v.text)
		}
	}
	dict.WriteString(" >>")
	if _, err := d.xmp(changes); err != nil {
		return nil, err
	}
	ref := d.trailer["Info"].ref
	size := d.trailer["Size"].unsigned()
	if ref == 0 {
		ref = size
		size++
	}
	if size > maxObjects {
		return nil, format.ErrLimit
	}
	d.objects[ref] = object{raw: []byte(dict.String())}
	var out bytes.Buffer
	out.Write(data[:8])
	out.WriteString("\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, size)
	for _, id := range slices.Sorted(maps.Keys(d.objects)) {
		o := d.objects[id]
		if o.dict["Type"].text == "ObjStm" || o.dict["Type"].text == "XRef" {
			continue
		}
		if id >= size {
			return nil, malformed("object ID outside table")
		}
		offsets[id] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", id)
		out.Write(o.raw)
		out.WriteString("\nendobj\n")
		if out.Len() > maxFile {
			return nil, format.ErrLimit
		}
	}
	xref := writeIndex(&out, offsets, d.trailer["Root"].ref)
	fmt.Fprintf(&out, " /Info %d 0 R", ref)
	if id, ok := d.trailer["ID"]; ok {
		fmt.Fprintf(&out, " /ID [<%x><%x>]", id.items[0].text, id.items[1].text)
	}
	fmt.Fprintf(&out, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	if out.Len() > maxFile {
		return nil, format.ErrLimit
	}
	return out.Bytes(), nil
}

func escapeName(name string) string {
	var out strings.Builder
	for i := range len(name) {
		c := name[i]
		if c < 33 || c > 126 || strings.ContainsRune("#%/()<>[]{}", rune(c)) {
			out.WriteByte('#')
			if c < 16 {
				out.WriteByte('0')
			}
			out.WriteString(strconv.FormatUint(uint64(c), 16))
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

func writeIndex(out *bytes.Buffer, offsets []int, root int) int {
	xref := out.Len()
	fmt.Fprintf(out, "xref\n0 %d\n", len(offsets))
	next := make([]int, len(offsets))
	free := 0
	for i := len(offsets) - 1; i >= 0; i-- {
		if offsets[i] == 0 {
			next[i] = free
			free = i
		}
	}
	for i, pos := range offsets {
		if pos == 0 {
			fmt.Fprintf(out, "%010d 65535 f \n", next[i])
		} else {
			fmt.Fprintf(out, "%010d 00000 n \n", pos)
		}
	}
	fmt.Fprintf(out, "trailer\n<< /Size %d /Root %d 0 R", len(offsets), root)
	return xref
}
