package office

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"traceless/internal/format"
)

func rewriteSimpleDocument(b *format.Budget, r io.Reader, w io.Writer, plan *relationshipPlan) error {
	return rewriteStyledStory(b, r, w, "document", plan, nil, nil, nil)
}

func TestRewriteSimpleDocument(t *testing.T) {
	b := testBudget()
	plan, err := planRelationships(b, "/word/document.xml", []Relationship{
		{ID: "oldLink", Type: officeRelationshipPrefix + "hyperlink", Target: "https://example.org/", External: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Release()
	in := `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:r="` + officeRelationshipsNS + `"><w:body><w:p w:rsidR="secret"><w:r><w:t xml:space="preserve"> Hello &amp; goodbye </w:t><w:tab/><w:br/></w:r><w:hyperlink r:id="oldLink"><w:r><w:t>Link</w:t></w:r></w:hyperlink></w:p></w:body></w:document>`
	var out bytes.Buffer
	if err := rewriteSimpleDocument(b, strings.NewReader(in), &out, plan); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte("secret")) || bytes.Contains(out.Bytes(), []byte("oldLink")) ||
		!bytes.Contains(out.Bytes(), []byte(`r:id="rId1"`)) || !bytes.Contains(out.Bytes(), []byte(" Hello &amp; goodbye ")) {
		t.Errorf("rewritten Word XML = %s", out.String())
	}
	var parsed struct{}
	if err := xml.NewDecoder(bytes.NewReader(out.Bytes())).Decode(&parsed); err != nil {
		t.Errorf("output XML is invalid: %v", err)
	}
	plan.Release()
	if b.Held() != 0 {
		t.Errorf("rewrite holds %d bytes", b.Held())
	}
}

func TestRewriteSimpleDocumentRefusesUnsupportedMarkup(t *testing.T) {
	wrap := func(inner string) string {
		return `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p>` + inner + `</w:p></w:body></w:document>`
	}
	for name, input := range map[string]string{
		"table":                  `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:tbl/></w:body></w:document>`,
		"style":                  wrap(`<w:pPr><w:pStyle w:val="Heading1"/></w:pPr>`),
		"hidden run":             wrap(`<w:r><w:rPr><w:vanish/></w:rPr><w:t>secret</w:t></w:r>`),
		"tracked change":         wrap(`<w:ins><w:r><w:t>new</w:t></w:r></w:ins>`),
		"comment":                wrap(`<!--author secret--><w:r><w:t>Hello</w:t></w:r>`),
		"unknown attr":           wrap(`<w:r w:foo="secret"><w:t>Hello</w:t></w:r>`),
		"orphan link":            wrap(`<w:hyperlink xmlns:r="` + officeRelationshipsNS + `" r:id="missing"><w:r><w:t>Link</w:t></w:r></w:hyperlink>`),
		"default leading space":  wrap(`<w:r><w:t> hidden</w:t></w:r>`),
		"default trailing space": wrap(`<w:r><w:t>hidden </w:t></w:r>`),
		"default double space":   wrap(`<w:r><w:t>hidden  text</w:t></w:r>`),
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			if err := rewriteSimpleDocument(b, strings.NewReader(input), io.Discard, nil); err == nil {
				t.Error("accepted unsupported Word markup")
			}
			if b.Held() != 0 {
				t.Errorf("rejected document holds %d bytes", b.Held())
			}
		})
	}
}

func TestRewriteSimpleDocumentPropagatesWriteError(t *testing.T) {
	b := testBudget()
	in := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body/></w:document>`
	want := errors.New("output failed")
	if err := rewriteSimpleDocument(b, strings.NewReader(in), failingWriter{want}, nil); !errors.Is(err, want) {
		t.Errorf("write error = %v, want original error", err)
	}
}

func TestRewriteSimpleDocumentSectionLayout(t *testing.T) {
	input := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p/><w:sectPr>` +
		`<w:pgSz w:h="15840" w:w="12240"/>` +
		`<w:pgMar w:left="1440" w:right="1440" w:top="1440" w:bottom="1440" w:header="720" w:footer="720" w:gutter="0"/>` +
		`<w:cols w:space="720"/><w:docGrid w:linePitch="360"/>` +
		`</w:sectPr></w:body></w:document>`
	var out bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(input), &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `<w:pgSz w:w="12240" w:h="15840">`) ||
		!strings.Contains(out.String(), `<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0">`) {
		t.Errorf("section layout was not rebuilt canonically: %s", out.String())
	}
	if strings.Contains(out.String(), "<w:cols") || strings.Contains(out.String(), "<w:docGrid") {
		t.Errorf("inactive section records survived: %s", out.String())
	}
	for name, bad := range map[string]string{
		"unknown attr":         strings.Replace(input, `w:w="12240"`, `w:w="12240" w:secret="1"`, 1),
		"columns":              strings.Replace(input, `w:space="720"`, `w:space="999"`, 1),
		"order":                strings.Replace(input, `<w:cols w:space="720"/><w:docGrid w:linePitch="360"/>`, `<w:docGrid w:linePitch="360"/><w:cols w:space="720"/>`, 1),
		"no printable width":   strings.Replace(input, `w:w="12240"`, `w:w="1"`, 1),
		"no printable height":  strings.Replace(input, `w:h="15840"`, `w:h="1"`, 1),
		"duplicate page width": strings.Replace(input, `w:w="12240"`, `w:w="12240" w:w="1"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := rewriteSimpleDocument(testBudget(), strings.NewReader(bad), io.Discard, nil); err == nil {
				t.Error("accepted unsupported section layout")
			}
		})
	}
}

func TestRewriteSimpleDocumentDirectFormatting(t *testing.T) {
	input := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p>` +
		`<w:pPr><w:spacing w:after="240" w:before="0"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:rPr><w:b w:val="true"/><w:i/><w:u w:val="single"/><w:color w:val="2e74b5"/><w:sz w:val="32"/></w:rPr>` +
		`<w:t>Styled text</w:t></w:r></w:p></w:body></w:document>`
	var out bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(input), &out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `<w:spacing w:after="240">`) ||
		!strings.Contains(out.String(), `<w:color w:val="2E74B5">`) ||
		strings.Contains(out.String(), `w:val="true"`) {
		t.Errorf("direct formatting was not canonicalized: %s", out.String())
	}
	var again bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), bytes.NewReader(out.Bytes()), &again, nil); err != nil || !bytes.Equal(out.Bytes(), again.Bytes()) {
		t.Errorf("direct formatting is not stable: %v", err)
	}
	for name, bad := range map[string]string{
		"unknown bold attr": strings.Replace(input, `<w:b w:val="true"/>`, `<w:b w:secret="hidden"/>`, 1),
		"hidden run":        strings.Replace(input, `<w:b w:val="true"/>`, `<w:vanish/>`, 1),
		"oversize":          strings.Replace(input, `<w:sz w:val="32"/>`, `<w:sz w:val="99999"/>`, 1),
		"tiny text":         strings.Replace(input, `<w:sz w:val="32"/>`, `<w:sz w:val="1"/>`, 1),
		"style reference":   strings.Replace(input, `<w:jc w:val="center"/>`, `<w:pStyle w:val="Heading1"/>`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := rewriteSimpleDocument(testBudget(), strings.NewReader(bad), io.Discard, nil); err == nil {
				t.Error("accepted unsupported direct formatting")
			}
		})
	}
}

func TestRewriteSimpleDocumentDropsInertFormatting(t *testing.T) {
	wrap := func(inner string) string {
		return `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p>` + inner + `</w:p></w:body></w:document>`
	}
	canonical := wrap(`<w:r><w:t>Visible</w:t></w:r>`)
	withInert := wrap(`<w:pPr><w:spacing w:before="+00"/><w:jc w:val="start"/></w:pPr><w:r><w:rPr><w:color w:val="001122"/></w:rPr></w:r><w:r><w:rPr/><w:t>Visible</w:t></w:r>`)
	var plain, inert bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(canonical), &plain, nil); err != nil {
		t.Fatal(err)
	}
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(withInert), &inert, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain.Bytes(), inert.Bytes()) {
		t.Errorf("inert formatting survived:\nplain: %s\ninert: %s", plain.String(), inert.String())
	}
	for name, input := range map[string]string{
		"empty text":          wrap(`<w:r><w:t/></w:r>`),
		"white text":          wrap(`<w:r><w:rPr><w:color w:val="FFFFFF"/></w:rPr><w:t>secret</w:t></w:r>`),
		"auto color":          wrap(`<w:r><w:rPr><w:color w:val="auto"/></w:rPr><w:t>text</w:t></w:r>`),
		"empty link":          strings.Replace(wrap(`<w:hyperlink r:id="rId1"/>`), `<w:document `, `<w:document xmlns:r="`+officeRelationshipsNS+`" `, 1),
		"inert break styling": wrap(`<w:r><w:rPr><w:color w:val="001122"/></w:rPr><w:br/></w:r>`),
		"invisible mark only": wrap(`<w:r><w:rPr><w:color w:val="001122"/></w:rPr><w:t>` + "\uFE0F" + `</w:t></w:r>`),
		"zero width space":    wrap(`<w:r><w:t>` + "\u200B" + `</w:t></w:r>`),
		"braille blank":       wrap(`<w:r><w:t>` + "\u2800" + `</w:t></w:r>`),
	} {
		t.Run(name, func(t *testing.T) {
			if err := rewriteSimpleDocument(testBudget(), strings.NewReader(input), io.Discard, nil); err == nil {
				t.Error("accepted inert or concealing Word markup")
			}
		})
	}
}

func TestRewriteSimpleDocumentCanonicalRightAlignment(t *testing.T) {
	wrap := func(value string) string {
		return `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:pPr><w:jc w:val="` + value + `"/></w:pPr><w:r><w:t>Text</w:t></w:r></w:p></w:body></w:document>`
	}
	var right, end bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(wrap("right")), &right, nil); err != nil {
		t.Fatal(err)
	}
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(wrap("end")), &end, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(right.Bytes(), end.Bytes()) {
		t.Errorf("right alignment alias survived: %s versus %s", right.String(), end.String())
	}
}

func TestRewriteSimpleDocumentNormalizesTextBoundaries(t *testing.T) {
	wrap := func(content string) string {
		return `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:r>` + content + `</w:r></w:p></w:body></w:document>`
	}
	var joined, split bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(wrap(`<w:t>Joined</w:t>`)), &joined, nil); err != nil {
		t.Fatal(err)
	}
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(wrap(`<w:t>Join</w:t><w:t>ed</w:t>`)), &split, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(joined.Bytes(), split.Bytes()) {
		t.Errorf("text boundaries survived: %s versus %s", joined.String(), split.String())
	}
	adjacentRuns := strings.Replace(wrap(`<w:t>Joined</w:t>`), `<w:r><w:t>Joined</w:t></w:r>`, `<w:r><w:t>Join</w:t></w:r><w:r><w:t>ed</w:t></w:r>`, 1)
	var merged bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(adjacentRuns), &merged, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(joined.Bytes(), merged.Bytes()) {
		t.Errorf("run boundaries survived: %s versus %s", joined.String(), merged.String())
	}
}

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

func FuzzSimpleDocument(f *testing.F) {
	f.Add([]byte(`<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:r><w:t>Hello</w:t></w:r></w:p></w:body></w:document>`))
	f.Add([]byte(`<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:ins/></w:body></w:document>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		b := testBudget()
		var out bytes.Buffer
		err := rewriteSimpleDocument(b, bytes.NewReader(data), &out, nil)
		if err == nil {
			b2 := testBudget()
			var again bytes.Buffer
			if err := rewriteSimpleDocument(b2, bytes.NewReader(out.Bytes()), &again, nil); err != nil || !bytes.Equal(out.Bytes(), again.Bytes()) {
				t.Errorf("successful rewrite is not stable: %v", err)
			}
			if b2.Held() != 0 {
				t.Errorf("second rewrite holds %d bytes", b2.Held())
			}
		}
		if b.Held() != 0 {
			t.Errorf("rewrite holds %d bytes", b.Held())
		}
	})
}

func TestNamedParagraphAlignment(t *testing.T) {
	b := testBudget()
	styles, err := parseStyles(b, strings.NewReader(`<w:styles xmlns:w="`+wordprocessingNS+`"><w:style w:type="paragraph" w:styleId="private"><w:name w:val="private"/><w:pPr><w:jc w:val="center"/></w:pPr></w:style></w:styles>`))
	if err != nil {
		t.Fatal(err)
	}
	const ref = `<w:pStyle w:val="private"/>`
	doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:pPr>` + ref + `</w:pPr><w:r><w:t>Title</w:t></w:r></w:p></w:body></w:document>`
	var got, want bytes.Buffer
	if err := rewriteStyledStory(b, strings.NewReader(doc), &got, "document", nil, nil, styles, nil); err != nil {
		t.Fatal(err)
	}
	if err := rewriteSimpleDocument(b, strings.NewReader(strings.Replace(doc, ref, `<w:jc w:val="center"/>`, 1)), &want, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Fatalf("paragraph formatting differs: %s", got.Bytes())
	}
}

func TestRectangularTable(t *testing.T) {
	const cell = "<w:tc><w:p><w:r><w:t>Visible</w:t></w:r></w:p></w:tc>"
	doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:tbl><w:tblGrid><w:gridCol w:w="02400"/></w:tblGrid><w:tr w:rsidR="private">` + cell + "</w:tr></w:tbl></w:body></w:document>"
	var clean, again bytes.Buffer
	if err := rewriteSimpleDocument(testBudget(), strings.NewReader(doc), &clean, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(clean.String(), "private") || !strings.Contains(clean.String(), `w:w="2400"`) || !strings.Contains(clean.String(), "Visible") {
		t.Fatal(clean.String())
	}
	if err := rewriteSimpleDocument(testBudget(), bytes.NewReader(clean.Bytes()), &again, nil); err != nil || !bytes.Equal(again.Bytes(), clean.Bytes()) {
		t.Fatalf("second rewrite: %s, %v", again.Bytes(), err)
	}
	for _, bad := range []string{
		strings.Replace(doc, cell, cell+cell, 1),
		strings.Replace(doc, cell, "<w:tc/>", 1),
		strings.Replace(doc, cell, "<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>", 1),
	} {
		if err := rewriteSimpleDocument(testBudget(), strings.NewReader(bad), io.Discard, nil); err == nil {
			t.Fatal("accepted unsupported cell layout")
		}
	}
}

func TestInheritedStyle(t *testing.T) {
	const base = `<w:style w:styleId="base" w:type="character"><w:name w:val="Base"/><w:rPr><w:b/></w:rPr></w:style>`
	const child = `<w:style w:styleId="child" w:type="character"><w:name w:val="Derived"/><w:basedOn w:val="base"/><w:rPr><w:i/></w:rPr></w:style>`
	wrap := func(s string) string { return `<w:styles xmlns:w="` + wordprocessingNS + `">` + s + "</w:styles>" }
	styles, err := parseStyles(testBudget(), strings.NewReader(wrap(child+base)))
	if err != nil {
		t.Fatal(err)
	}
	props := styles["child"].props
	if len(props) != 2 || props[0].Name.Local != "b" || props[1].Name.Local != "i" {
		t.Fatalf("wrong effective properties: %v", props)
	}
	for _, bad := range []string{strings.Replace(child, `<w:name w:val="Derived"/>`, "", 1), strings.Replace(child, "Derived", "Base", 1), strings.Replace(child, `w:val="base"`, `w:val="child"`, 1), strings.Replace(child, "<w:i/>", "<w:b/>", 1)} {
		if _, err := parseStyles(testBudget(), strings.NewReader(wrap(bad+base))); err == nil {
			t.Fatal("ambiguous inheritance accepted")
		}
	}
}
