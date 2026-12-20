package edit

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"traceless/internal/format"
)

const (
	coreNS  = "http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
	dcNS    = "http://purl.org/dc/elements/1.1/"
	relNS   = "http://schemas.openxmlformats.org/package/2006/relationships"
	typesNS = "http://schemas.openxmlformats.org/package/2006/content-types"
	// maxXML bounds the small OPC index and property parts being edited.
	maxXML = 1 << 20
)

func readPart(b *format.Budget, f *zip.File) ([]byte, error) {
	if f == nil || f.UncompressedSize64 > maxXML {
		return nil, unsupported("missing or oversized Office property part")
	}
	if err := b.Inflate(int64(f.UncompressedSize64)); err != nil {
		return nil, err
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxXML+1))
}

func office(b *format.Budget, data []byte, c Changes) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	files := map[string]*zip.File{}
	for _, f := range z.File {
		if files[f.Name] != nil || strings.HasPrefix(strings.ToLower(f.Name), "_xmlsignatures/") {
			return nil, unsupported("duplicate or signed Office package")
		}
		files[f.Name] = f
	}
	rels, err := readPart(b, files["_rels/.rels"])
	if err != nil {
		return nil, err
	}
	r := xml.NewDecoder(bytes.NewReader(rels))
	name := ""
	for {
		tok, e := r.Token()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return nil, e
		}
		t, ok := tok.(xml.StartElement)
		if !ok || t.Name != (xml.Name{Space: relNS, Local: "Relationship"}) {
			continue
		}
		var kind, target string
		for _, a := range t.Attr {
			if a.Name.Space != "" {
				continue
			}
			switch a.Name.Local {
			case "Type":
				kind = a.Value
			case "Target":
				target = a.Value
			}
		}
		if strings.HasSuffix(kind, "/metadata/core-properties") {
			if name != "" {
				return nil, unsupported("multiple core property parts")
			}
			name = strings.TrimPrefix(target, "/")
		}
	}
	replacements := map[string][]byte{}
	var raw []byte
	if name == "" {
		create := false
		for _, v := range c {
			if v != "" {
				create = true
			}
		}
		if !create {
			return data, nil
		}
		name = "docProps/core.xml"
		if files[name] != nil || bytes.Contains(rels, []byte("tracelessCore")) {
			return nil, unsupported("conflicting core property location")
		}
		types, err := readPart(b, files["[Content_Types].xml"])
		if err != nil {
			return nil, err
		}
		replacements["_rels/.rels"], err = insert(rels, `<Relationship xmlns="`+relNS+`" Id="tracelessCore" Type="`+relNS+`/metadata/core-properties" Target="docProps/core.xml"/>`)
		if err != nil {
			return nil, err
		}
		replacements["[Content_Types].xml"], err = insert(types, `<Override xmlns="`+typesNS+`" PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
		if err != nil {
			return nil, err
		}
		raw = []byte(`<coreProperties xmlns="` + coreNS + `"></coreProperties>`)
	} else {
		raw, err = readPart(b, files[name])
		if err != nil {
			return nil, err
		}
	}
	replacements[name], err = properties(raw, c)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	if err = zw.SetComment(z.Comment); err != nil {
		return nil, err
	}
	write := func(key string) error {
		w, err := zw.Create(key)
		if err != nil {
			return err
		}
		_, err = w.Write(replacements[key])
		return err
	}
	for _, f := range z.File {
		if _, ok := replacements[f.Name]; ok {
			err = write(f.Name)
		} else {
			err = zw.Copy(f)
		}
		if err != nil {
			return nil, err
		}
	}
	if files[name] == nil {
		if err = write(name); err != nil {
			return nil, err
		}
	}
	if err = zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func insert(data []byte, element string) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	// Find the actual root closing tag, ignoring trailing comments.
	depth := 0
	for {
		pos := d.InputOffset()
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth != 0 {
				continue
			}
			if pos == d.InputOffset() {
				return nil, invalid("missing XML closing tag")
			}
			out := append([]byte(nil), data[:pos]...)
			out = append(out, element...)
			return append(out, data[pos:]...), nil
		}
	}
}

func propertyName(key string) xml.Name {
	switch key {
	case "author":
		return xml.Name{Space: dcNS, Local: "creator"}
	case "keywords":
		return xml.Name{Space: coreNS, Local: key}
	default:
		return xml.Name{Space: dcNS, Local: key}
	}
}

// Remove only direct children with a selected expanded name. Preserve all
// other elements and their original namespace bindings byte for byte.
func properties(data []byte, c Changes) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	var out bytes.Buffer
	var start int64
	depth := 0
	remove := false
	for {
		pos := d.InputOffset()
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 && t.Name != (xml.Name{Space: coreNS, Local: "coreProperties"}) {
				return nil, invalid("unexpected core properties root")
			}
			if depth == 2 {
				for k := range c {
					if t.Name == propertyName(k) {
						remove = true
						out.Write(data[start:pos])
						break
					}
				}
			}
		case xml.EndElement:
			if depth == 2 && remove {
				start = d.InputOffset()
				remove = false
			}
			depth--
			if depth != 0 {
				continue
			}
			if pos == d.InputOffset() {
				// Expand the empty root, retaining the original namespace prefix.
				if pos < 2 || string(data[pos-2:pos]) != "/>" {
					return nil, invalid("missing property root")
				}
				rootStart := bytes.LastIndexByte(data[:pos], '<')
				if rootStart < 0 {
					return nil, invalid("missing property root")
				}
				name := data[rootStart+1 : pos-2]
				if end := bytes.IndexAny(name, " \t\n\r"); end >= 0 {
					name = name[:end]
				}
				expanded := append([]byte(nil), data[:pos-2]...)
				expanded = append(expanded, "></"...)
				expanded = append(expanded, name...)
				expanded = append(expanded, '>')
				return properties(append(expanded, data[pos:]...), c)
			}
			out.Write(data[start:pos])
			for _, key := range Fields("DOCX") {
				if c[key] == "" {
					continue
				}
				n := propertyName(key)
				out.WriteString("<" + n.Local + ` xmlns="` + n.Space + `">`)
				if err := xml.EscapeText(&out, []byte(c[key])); err != nil {
					return nil, err
				}
				out.WriteString("</" + n.Local + ">")
			}
			out.Write(data[pos:])
			return out.Bytes(), nil
		}
	}
}
