package pdf

import (
	"bytes"
	"encoding/hex"
	"fmt"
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
	if v.kind == "ref" && (v.ref >= len(d.offsets) || v.ref == d.trailer["Info"].ref) {
		return unsupported("dangling or shared Info reference")
	}
	if v.kind == "name" && (v.text == "Sig" || v.text == "DocMDP" || v.text == "DocTimeStamp") {
		d.protected = true
	}
	for k, child := range v.dict {
		switch k {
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

func (d *document) checkObjects() error {
	ids := make([]int, 0, len(d.offsets))
	for i := 1; i < len(d.offsets); i++ {
		ids = append(ids, i)
	}
	slices.SortFunc(ids, func(i, j int) int { return d.offsets[i] - d.offsets[j] })
	p := parser{data: d.data[:d.xref]}
	p.skip()
	for _, i := range ids {
		if p.pos != d.offsets[i] || p.integer() != i || p.integer() != 0 || p.word() != "obj" {
			return malformed("object boundary mismatch")
		}
		v, err := p.parse(0)
		if err != nil {
			return err
		}
		if err := d.checkValue(v); err != nil {
			return err
		}
		word := p.word()
		if word == "stream" {
			size := v.dict["Length"]
			n := number(size.text)
			if size.kind != "number" || n < 0 || !(p.take("\r\n") || p.take("\n")) || n > len(p.data)-p.pos {
				return unsupported("unsupported stream length")
			}
			p.pos += n
			if p.word() != "endstream" {
				return malformed("stream boundary mismatch")
			}
			word = p.word()
		}
		if word != "endobj" {
			return malformed("missing endobj")
		}
		p.skip()
	}
	if p.pos != d.xref {
		return malformed("unindexed objects")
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
func Edit(data []byte, changes map[string]string) ([]byte, error) {
	if len(data) > maxFile {
		return nil, format.ErrLimit
	}
	d, err := open(data)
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
	var out bytes.Buffer
	ref := d.trailer["Info"].ref
	if ref == 0 {
		out.Write(data[:d.xref])
		ref = len(d.offsets)
		d.offsets = append(d.offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", ref, dict.String())
	} else {
		out.Write(data[:d.infoStart])
		out.WriteString(dict.String())
		out.Write(data[d.infoEnd:d.xref])
		delta := out.Len() - d.xref
		for i, off := range d.offsets {
			if off >= d.infoEnd {
				d.offsets[i] += delta
			}
		}
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(d.offsets))
	for _, pos := range d.offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", pos)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R", len(d.offsets), d.trailer["Root"].ref, ref)
	for k := range d.trailer {
		switch k {
		case "Size", "Root", "Info", "ID":
		default:
			return nil, unsupported("unknown trailer entry")
		}
	}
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
