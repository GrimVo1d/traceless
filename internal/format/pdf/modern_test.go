package pdf

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"testing"

	"traceless/internal/format"
)

func deflate(data []byte) []byte {
	var out bytes.Buffer
	z := zlib.NewWriter(&out)
	z.Write(data)
	z.Close()
	return out.Bytes()
}

// A compressed Info dictionary, predicted xref, compressed page program,
// document XMP, annotation, JavaScript and an attached file.
func modern() []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n")
	offsets := make([]int, 12)
	add := func(id int, body []byte) {
		offsets[id] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", id)
		out.Write(body)
		out.WriteString("\nendobj\n")
	}
	add(1, []byte("<< /Type /Catalog /Pages 2 0 R /Metadata 7 0 R /OpenAction << /S /JavaScript /JS (private-code) >> /Names << /EmbeddedFiles << /Names [(private-file) 9 0 R] >> >> >>"))
	add(2, []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 612 792] >>"))
	add(3, []byte("<< /Type /Page /Parent 2 0 R /Resources << /Font << /private 5 0 R >> >> /Contents 4 0 R /Annots [<< /Type /Annot /Subtype /Text /Rect [1 1 10 10] /Contents (private-note) >>] >>"))
	add(4, streamBody("/Filter /FlateDecode", deflate([]byte("% private-comment\nBT /private 12 Tf 40 740 Td (Sample document) Tj ET\n"))))
	add(5, []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"))
	add(6, streamBody("/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode", deflate([]byte("8 0 << /Author (private-author) >>"))))
	add(7, streamBody("/Type /Metadata /Subtype /XML", []byte(`<r:RDF xmlns:r="`+rdf+`"><r:Description xmlns:d="`+dc+`"><d:creator><r:Seq><r:li>private-xmp</r:li></r:Seq></d:creator><d:rights>private-rights</d:rights></r:Description></r:RDF>`)))
	add(9, []byte("<< /Type /Filespec /F (private-file) /EF << /F 10 0 R >> >>"))
	add(10, streamBody("/Type /EmbeddedFile", []byte("private-attachment")))
	offsets[11] = out.Len()
	var rows, prev []byte
	for id, pos := range offsets {
		kind, gen := byte(1), 0
		switch id {
		case 0:
			kind, gen = 0, 65535
		case 8:
			kind, pos = 2, 6
		}
		row := binary.BigEndian.AppendUint32([]byte{kind}, uint32(pos))
		row = binary.BigEndian.AppendUint16(row, uint16(gen))
		rows = append(rows, 2)
		for i, c := range row {
			if prev != nil {
				c -= prev[i]
			}
			rows = append(rows, c)
		}
		prev = row
	}
	add(11, streamBody("/Type /XRef /Size 12 /Root 1 0 R /Info 8 0 R /W [1 4 2] /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 7 >>", deflate(rows)))
	fmt.Fprintf(&out, "startxref\n%d\n%%%%EOF\n", offsets[11])
	return out.Bytes()
}

func TestModern(t *testing.T) {
	b := format.NewBudget(t.Context(), format.DefaultLimits)
	h := Handler{}
	data := modern()
	fields, err := h.Inspect(b, bytes.NewReader(data))
	if err != nil || !slices.Contains(fields, format.Field{Name: "XMP creator", Value: "private-xmp"}) || !slices.Contains(fields, format.Field{Name: "Author", Value: "private-author"}) {
		t.Fatal(fields, err)
	}
	changes := map[string]string{"author": "A&B", "title": "New"}
	edited, err := Edit(b, data, changes)
	if err != nil || bytes.Contains(edited, []byte("private-xmp")) || !bytes.Contains(edited, []byte("private-rights")) {
		t.Fatal("edit", err)
	}
	again, err := Edit(b, edited, changes)
	if err != nil || !bytes.Equal(edited, again) {
		t.Fatal("unstable", err)
	}
	fields, err = h.Inspect(b, bytes.NewReader(edited))
	if err != nil || !slices.Contains(fields, format.Field{Name: "XMP creator", Value: "A&B"}) {
		t.Fatal(fields, err)
	}
	for _, source := range [][]byte{data, edited} {
		var out bytes.Buffer
		if err = h.Strip(b, bytes.NewReader(source), &out); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out.Bytes(), []byte("private")) {
			t.Fatal("leaked field")
		}
		if err = h.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRevision(t *testing.T) {
	src := fixture(t)
	off := len(src)
	src = fmt.Appendf(src, "6 0 obj\n<< /Author (active) >>\nendobj\n")
	src = fmt.Appendf(src, "xref\n6 1\n%010d 00000 n \ntrailer\n<< /Size 7 /Prev 486 /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", off, len(src))
	d, err := open(src)
	if err != nil || d.info["Author"].text != "active" || d.revisions != 2 {
		t.Fatal(err)
	}
	out, err := Edit(d.budget, src, map[string]string{"title": "Changed"})
	if err != nil || bytes.Contains(out, []byte("Example Author")) || bytes.Contains(out, []byte("/Prev")) {
		t.Fatal(err)
	}
	if _, err = open(out); err != nil {
		t.Fatal(err)
	}
}

func TestRaster(t *testing.T) {
	b := format.NewBudget(t.Context(), format.DefaultLimits)
	data := fixture(t)
	ppm := []byte("P6\n2 1\n255\nabcdef")
	for i, src := range [][]byte{ppm, ppm[:len(ppm)-1], append(ppm, ppm...)} {
		var out bytes.Buffer
		err := Rasterize(b, bytes.NewReader(data), &out, func(_ []byte, _ bool, consume func(io.Reader) error) error { return consume(bytes.NewReader(src)) })
		if i == 0 {
			if err != nil {
				t.Fatal(err)
			}
			if err = (Handler{}).Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
		} else if err == nil || out.Len() != 0 {
			t.Fatal("accepted bad render")
		}
	}
}

func TestUnsafePages(t *testing.T) {
	for _, kind := range []string{"Square", "Redact", "Stamp"} {
		d, err := open(modern())
		if err != nil {
			t.Fatal(err)
		}
		d.objects[3].dict["Annots"].items[0].dict["Subtype"] = value{kind: "name", text: kind}
		for _, raster := range []bool{false, true} {
			if _, err = d.pages(raster); err == nil {
				t.Fatalf("accepted %s", kind)
			}
		}
	}
	d, err := open(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	pages, err := d.pages(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, pos := range []string{"-100 10 Td", "10 900 Td", "0 0 0 0 10 10 Tm", "600 10 Td"} {
		program := []byte("BT /F1 12 Tf " + pos + " (private) Tj ET")
		if err = d.textPage(&builder{}, pages[0], "0 0 612 792", program); err == nil {
			t.Fatal(pos)
		}
	}
}

func TestXMPShorthand(t *testing.T) {
	data := []byte(`<r:RDF xmlns:r="` + rdf + `" xmlns:p="` + adobe + `"><r:Description p:Keywords='old' p:Producer="retain"/></r:RDF>`)
	changes := map[string]string{"keywords": "A&B"}
	_, out, err := packet(data, changes)
	if err != nil || bytes.Contains(out, []byte("old")) {
		t.Fatal(err)
	}
	fields, again, err := packet(out, changes)
	if err != nil || !bytes.Equal(out, again) || !slices.Contains(fields, format.Field{Name: "XMP Keywords", Value: "A&B"}) || !slices.Contains(fields, format.Field{Name: "XMP Producer", Value: "retain"}) {
		t.Fatal(fields, err)
	}
}
