package office

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestWordReport(t *testing.T) {
	data, err := os.ReadFile("testdata/word-report.docx")
	if err != nil {
		t.Fatal(err)
	}
	b := testBudget()
	h := Handler{}
	fields, err := h.Inspect(b, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []format.Field{
		{Name: "Core property: creator", Value: "Example Author"},
		{Name: "Core property: lastModifiedBy", Value: "Example Editor"},
		{Name: "Core property: created", Value: "2020-01-02T03:04:00Z"},
		{Name: "Extended property: Application", Value: "Microsoft Macintosh Word"},
	} {
		if !slices.Contains(fields, want) {
			t.Errorf("missing %v", want)
		}
	}
	var clean, again bytes.Buffer
	if err = h.Strip(b, bytes.NewReader(data), &clean); err != nil {
		t.Fatal(err)
	}
	if err = h.Verify(b, bytes.NewReader(clean.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err = h.Strip(b, bytes.NewReader(clean.Bytes()), &again); err != nil || !bytes.Equal(clean.Bytes(), again.Bytes()) {
		t.Fatalf("unstable output: %v", err)
	}
	if fields, err = h.Inspect(b, bytes.NewReader(clean.Bytes())); err != nil || len(fields) != 0 {
		t.Fatalf("clean: %v, %v", fields, err)
	}
	p, _, err := capturePackage(b, bytes.NewReader(clean.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for name, part := range p.parts {
		if strings.HasPrefix(name, "/docProps/") || strings.HasPrefix(name, "/customXml/") {
			t.Error("retained", name)
		}
		for _, v := range []string{"Example Author", "Example Editor", "w:rsid", "00FC693F"} {
			if bytes.Contains(part.Bytes(), []byte(v)) {
				t.Errorf("retained %q in %s", v, name)
			}
		}
	}
	for _, v := range []string{"Heading1", "Quarterly report", "Ёж и ёлка", "Books", "<w:tbl>"} {
		if !bytes.Contains(p.parts[p.main].Bytes(), []byte(v)) {
			t.Errorf("lost %s", v)
		}
	}
	p.Release()
	if b.Held() != 0 {
		t.Fatal("retained bytes", b.Held())
	}
}

func TestWordPartialInspection(t *testing.T) {
	const customType = "application/vnd.openxmlformats-officedocument.custom-properties+xml"
	types := strings.Replace(typesXML, "</Types>", `<Override PartName="/props.xml" ContentType="`+customType+`"/></Types>`, 1)
	rels := strings.Replace(rootRelsXML, "</Relationships>", `<Relationship Id="custom" Type="`+officeRelationshipPrefix+`custom-properties" Target="props.xml"/></Relationships>`, 1)
	props := `<Properties xmlns="` + propsBase + `custom-properties" xmlns:vt="` + propsBase + `docPropsVTypes"><property name="Team" pid="2"><vt:lpwstr>Example Team</vt:lpwstr></property></Properties>`
	doc := strings.Replace(documentXML, "<w:p>", `<w:p><w:bookmarkStart w:id="1" w:name="Example" w:colFirst="0" w:colLast="1"/><w:bookmarkEnd w:id="1"/><w:ins w:author="Editor" w:id="1"><w:r><w:t>New</w:t></w:r></w:ins>`, 1)
	build := func(doc, props string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{{"word/document.xml", doc}, {"props.xml", props}, {"_rels/.rels", rels}, {"word/_rels/document.xml.rels", documentRelsXML}, {"[Content_Types].xml", types}})
	}
	data := build(doc, props)
	h := Handler{}
	b := testBudget()
	fields, err := h.Inspect(b, bytes.NewReader(data))
	if err != nil || len(fields) == 0 || fields[0].Name != "Inspection scope" {
		t.Fatalf("partial report: %v %v", fields, err)
	}
	for _, want := range []format.Field{{Name: "Custom property: Team", Value: "Example Team"}, {Name: "Review author", Value: "Editor"}, {Name: "External hyperlink", Value: "https://example.org/"}} {
		if !slices.Contains(fields, want) {
			t.Error("missing", want)
		}
	}
	if err := h.Strip(b, bytes.NewReader(data), io.Discard); !errors.Is(err, format.ErrUnsupported) {
		t.Fatalf("strip: %v", err)
	}
	if err := h.Verify(b, bytes.NewReader(data)); !errors.Is(err, format.ErrUnsupported) {
		t.Fatalf("verify: %v", err)
	}
	for _, bad := range [][]byte{build(doc+"<", props), build(doc, props+"<"), build("<bad/>", props)} {
		if _, err := h.Inspect(b, bytes.NewReader(bad)); err == nil {
			t.Error("accepted invalid XML")
		}
	}
	if b.Held() != 0 {
		t.Fatal("retained bytes", b.Held())
	}
}

func TestModifiedWordReport(t *testing.T) {
	data, e := os.ReadFile("testdata/word-report.docx")
	if e != nil {
		t.Fatal(e)
	}
	b := testBudget()
	original, _, e := capturePackage(b, bytes.NewReader(data))
	if e != nil {
		t.Fatal(e)
	}
	defer original.Release()
	for _, tc := range []struct{ part, from, to string }{
		{stockTheme, "</a:theme>", "<!--changed--></a:theme>"},
		{canonicalDocument, `<w:tcW w:type="dxa" w:w="4320"`, `<w:tcW w:type="dxa" w:w="4200"`},
		{canonicalDocument, `w:val="Heading1"`, `w:val="CustomHeading"`},
	} {
		var parts []struct{ name, data string }
		for name, buf := range original.parts {
			xml := string(buf.Bytes())
			if name == tc.part {
				if !strings.Contains(xml, tc.from) {
					t.Fatal("fixture changed", name)
				}
				xml = strings.Replace(xml, tc.from, tc.to, 1)
			}
			parts = append(parts, struct{ name, data string }{name[1:], xml})
		}
		input := packageZIPParts(t, parts)
		h := Handler{}
		fields, err := h.Inspect(b, bytes.NewReader(input))
		if err != nil || len(fields) == 0 || fields[0].Name != "Inspection scope" || !slices.Contains(fields, format.Field{Name: "Core property: creator", Value: "Example Author"}) {
			t.Fatalf("expected partial inspection of %s: %v, %v", tc.part, fields, err)
		}
		if err := h.Strip(b, bytes.NewReader(input), io.Discard); !errors.Is(err, format.ErrUnsupported) {
			t.Errorf("strip: %v", err)
		}
		if err := h.Verify(b, bytes.NewReader(input)); !errors.Is(err, format.ErrUnsupported) {
			t.Errorf("verify: %v", err)
		}
	}
}

func TestWordMixedStyleCleanup(t *testing.T) {
	for _, tc := range []struct {
		name          string
		want, removed []string
	}{
		{"word-mixed", []string{"Heading9", "Quote", "Emphasis", "Strong", "Section 9"}, []string{"paraId", "textId", "1234ABCD", "Example Author", "Example Editor", "w:rsid"}},
		{"word-inherited", []string{`<w:spacing w:before="100" w:after="240">`, `<w:spacing w:before="100" w:after="120">`, `<w:jc w:val="center">`, `<w:jc w:val="right">`, `<w:color w:val="221100">`, `<w:sz w:val="24">`, "<w:b>", "<w:i>"}, []string{"Private", "CAFE1234", "ABCD1234", "112233", "proofState", "w:rStyle", "w:pStyle"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := os.ReadFile("testdata/" + tc.name + ".docx")
			if err != nil {
				t.Fatal(err)
			}
			h := Handler{}
			b := testBudget()
			var clean, again bytes.Buffer
			if err = h.Strip(b, bytes.NewReader(src), &clean); err != nil {
				t.Fatal(err)
			}
			if err = h.Verify(b, bytes.NewReader(clean.Bytes())); err != nil {
				t.Fatal(err)
			}
			if err = h.Strip(b, bytes.NewReader(clean.Bytes()), &again); err != nil || !bytes.Equal(clean.Bytes(), again.Bytes()) {
				t.Fatalf("unstable output: %v", err)
			}
			if fields, e := h.Inspect(b, bytes.NewReader(clean.Bytes())); e != nil || len(fields) != 0 {
				t.Fatalf("clean report: %v %v", fields, e)
			}
			p, _, err := capturePackage(b, bytes.NewReader(clean.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range tc.want {
				if !bytes.Contains(p.parts[p.main].Bytes(), []byte(v)) {
					t.Errorf("missing %q", v)
				}
			}
			for name, part := range p.parts {
				for _, v := range tc.removed {
					if bytes.Contains(part.Bytes(), []byte(v)) {
						t.Errorf("retained %q in %s", v, name)
					}
				}
			}
			p.Release()
			if b.Held() != 0 {
				t.Fatal("budget not released")
			}
		})
	}
}

func TestDOCXRejectsInvalidPropertiesBeforeOutput(t *testing.T) {
	types := strings.Replace(typesXML, "</Types>", `<Override PartName="/props.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`, 1)
	rels := strings.Replace(rootRelsXML, "</Relationships>", `<Relationship Id="props" Type="`+writerCoreProperties+`" Target="props.xml"/></Relationships>`, 1)
	for _, props := range []string{"<properties>private</properties>", `<cp:coreProperties xmlns:cp="` + coreNS + `">`, `<cp:coreProperties xmlns:cp="` + coreNS + `"><cp:lastModifiedBy><cp:unknown/></cp:lastModifiedBy></cp:coreProperties>`} {
		input := packageZIPParts(t, []struct{ name, data string }{{"word/document.xml", documentXML}, {"[Content_Types].xml", types}, {"_rels/.rels", rels}, {"props.xml", props}, {"word/_rels/document.xml.rels", documentRelsXML}})
		b := testBudget()
		h := Handler{}
		var out bytes.Buffer
		if _, err := h.Inspect(b, bytes.NewReader(input)); err == nil {
			t.Error("inspection accepted invalid properties")
		}
		if err := h.Strip(b, bytes.NewReader(input), &out); err == nil || out.Len() != 0 {
			t.Errorf("strip returned %v and wrote %d bytes", err, out.Len())
		}
		if err := h.Verify(b, bytes.NewReader(input)); err == nil || b.Held() != 0 {
			t.Errorf("verify returned %v, held %d", err, b.Held())
		}
	}
}
