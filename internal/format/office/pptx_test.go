package office

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestPresentationPropertyValues(t *testing.T) {
	root := xml.Name{Space: coreNS, Local: "coreProperties"}
	for _, tc := range []struct{ content, want string }{
		{`<d:created xmlns:d="http://purl.org/dc/terms/">2026-01-02</d:created>`, "2026-01-02"},
		{`<title>` + strings.Repeat("Ё", maxPropertyText) + `</title>`, strings.Repeat("Ё", maxPropertyText/2) + "…"},
	} {
		r := format.Report{}
		err := inspectOfficeXML(testBudget(), strings.NewReader(`<coreProperties xmlns="`+coreNS+`">`+tc.content+`</coreProperties>`), root, &r)
		if err != nil || len(r.Result()) != 1 || r.Result()[0].Value != tc.want {
			t.Fatalf("unexpected report %v, error %v", r.Result(), err)
		}
	}
	for _, data := range []string{"<bad/>", `<coreProperties xmlns="` + coreNS + `">private</coreProperties>`, `<coreProperties xmlns="` + coreNS + `"><!--private--></coreProperties>`, `<coreProperties xmlns="` + coreNS + `"><creator><x/></creator></coreProperties>`, `<coreProperties xmlns="` + coreNS + `"/><second/>`} {
		if err := inspectOfficeXML(testBudget(), strings.NewReader(data), root, &format.Report{}); err == nil {
			t.Error("accepted malformed properties")
		}
	}
}

func TestPresentationReportsPropertyAttributes(t *testing.T) {
	root := xml.Name{Space: coreNS, Local: "coreProperties"}
	data := `<coreProperties xmlns="` + coreNS + `"><title secret="sample">Visible</title></coreProperties>`
	r := format.Report{}
	if err := inspectOfficeXML(testBudget(), strings.NewReader(data), root, &r); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Result(), format.Field{Name: "Property attribute: secret", Value: "sample"}) {
		t.Fatal(r.Result())
	}
}

func FuzzPresentationInspect(f *testing.F) {
	data, err := os.ReadFile("testdata/metadata.pptx")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	for _, name := range []string{"office-deck", "office-review"} {
		data, e := os.ReadFile("testdata/" + name + ".pptx")
		if e != nil {
			f.Fatal(e)
		}
		f.Add(data)
	}
	f.Add(impressBlank)
	f.Add([]byte("PK"))
	f.Fuzz(func(t *testing.T, data []byte) {
		b := testBudget()
		h := Presentation{}
		_, _ = h.Inspect(b, bytes.NewReader(data))
		var out bytes.Buffer
		if err := h.Strip(b, bytes.NewReader(data), &out); err == nil {
			if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
		}

		if b.Held() != 0 {
			t.Fatalf("retained %d bytes", b.Held())
		}
	})
}

func TestPresentationPackageGraph(t *testing.T) {
	types := strings.Replace(typesXML, wordDocumentContentType, pptMain, 1)
	types = strings.Replace(types, "</Types>", `<Override PartName="/comments.xml" ContentType="`+pptType+`comments+xml"/></Types>`, 1)
	main := `<p:presentation xmlns:p="` + pptNS + `"/>`
	comments := `<p:cmLst xmlns:p="` + pptNS + `"/>`
	for _, tc := range []struct {
		name, doc, annotation, rels, typ string
		valid                            bool
	}{
		{"comments and external link", main, comments, rootRelsXML, types, true},
		{"foreign main root", documentXML, comments, rootRelsXML, types, false},
		{"invalid comments", main, "<bad/>", rootRelsXML, types, false},
		{"absent main target", main, comments, strings.Replace(rootRelsXML, "word/document.xml", "missing.xml", 1), types, false},
		{"unsupported comment type", main, comments, rootRelsXML, strings.Replace(types, pptType+"comments+xml", "application/octet-stream", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rels := strings.Replace(documentRelsXML, "</Relationships>", `<Relationship Id="c" Type="`+officeRelationshipPrefix+`comments" Target="/comments.xml"/></Relationships>`, 1)
			data := packageZIPParts(t, []struct{ name, data string }{{"word/document.xml", tc.doc}, {"word/_rels/document.xml.rels", rels}, {"comments.xml", tc.annotation}, {"_rels/.rels", tc.rels}, {"[Content_Types].xml", tc.typ}})
			b := testBudget()
			_, fields, err := InspectOffice(b, bytes.NewReader(data))
			if b.Held() != 0 {
				t.Fatalf("held: %d", b.Held())
			}
			if !tc.valid {
				if err == nil {
					t.Fatal("inspection succeeded")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []format.Field{{Name: "Slide comments part", Value: "/comments.xml"}, {Name: "External hyperlink", Value: "https://example.org/"}} {
				if !slices.Contains(fields, want) {
					t.Errorf("missing %v", want)
				}
			}
		})
	}
}

func TestStripImpressText(t *testing.T) {
	src, err := os.ReadFile("testdata/impress-text.pptx")
	if err != nil {
		t.Fatal(err)
	}
	b := testBudget()
	h := Presentation{}
	if err := h.Verify(b, bytes.NewReader(src)); !errors.Is(err, format.ErrMetadataRemains) {
		t.Fatalf("original verifies: %v", err)
	}
	var out, again bytes.Buffer
	if err := h.Strip(b, bytes.NewReader(src), &out); err != nil {
		t.Fatal(err)
	}
	if err := h.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := h.Strip(b, bytes.NewReader(out.Bytes()), &again); err != nil || !bytes.Equal(out.Bytes(), again.Bytes()) {
		t.Fatalf("second strip differs: %v", err)
	}
	fields, err := h.Inspect(b, bytes.NewReader(out.Bytes()))
	if err != nil || len(fields) != 0 {
		t.Fatalf("clean inspection: %v, %v", fields, err)
	}
	parts, _, err := capturePackage(b, bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for name, part := range parts.parts {
		if strings.HasPrefix(name, "/docProps/") || bytes.Contains(part.Bytes(), []byte("Fixture Author")) || bytes.Contains(part.Bytes(), []byte("Test Group")) {
			t.Errorf("private metadata in %s", name)
		}
	}
	if !bytes.Contains(parts.parts[textSlide].Bytes(), []byte(">Sample slide<")) {
		t.Error("lost slide text")
	}
	parts.Release()
	if b.Held() != 0 {
		t.Fatalf("retained %d bytes", b.Held())
	}
}

func TestRebuildSlide(t *testing.T) {
	ref, _, err := capturePackage(testBudget(), bytes.NewReader(impressBlank))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Release()
	tmpl := ref.parts[textSlide].Bytes()
	for _, tc := range []struct{ name, from, to, contains string }{
		{"shape identity", `id="2" name=""`, `id="361" name="secret" descr="private"`, `id="2" name=""`},
		{"text and escaping", ">Text<", ">A &amp; B<", ">A &amp; B<"},
		{"coordinates", `x="720000" y="720000"`, `x="0721111" y="300000"`, `x="721111" y="300000"`},
		{"off page", `x="720000"`, `x="9000000"`, ""},
		{"narrow box", `cx="7200000"`, `cx="1"`, ""},
		{"hidden shape", `id="2" name=""`, `id="2" name="" hidden="1"`, ""},
		{"duplicate ID", `id="2" name=""`, `id="1" name=""`, ""},
		{"invisible text", ">Text<", ">T\u200bext<", ""},
		{"fragmented whitespace", ">Text<", ">Text<![CDATA[ ]]><", ""},
		{"new drawing", "</p:spTree>", "<p:pic/></p:spTree>", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Contains(tmpl, []byte(tc.from)) {
				t.Fatal("template changed")
			}
			got, err := rebuildTextSlide(bytes.Replace(tmpl, []byte(tc.from), []byte(tc.to), 1), tmpl)
			if tc.contains == "" {
				if err == nil {
					t.Fatal("unsupported slide accepted")
				}
				return
			}
			if err != nil || !strings.Contains(got, tc.contains) || strings.Contains(got, "private") || strings.Contains(got, "secret") {
				t.Fatalf("slide rebuild failed: %v", err)
			}
		})
	}
}

// FuzzTextSlide exercises the XML path directly, without requiring a
// mutation to preserve the outer ZIP CRC and compression stream.
func FuzzTextSlide(f *testing.F) {
	ref, _, err := capturePackage(testBudget(), bytes.NewReader(impressBlank))
	if err != nil {
		f.Fatal(err)
	}
	template := bytes.Clone(ref.parts[textSlide].Bytes())
	ref.Release()
	f.Add([]byte("Test"), []byte("720000"))
	f.Add([]byte("A &amp; B"), []byte("001"))
	f.Add([]byte(" x "), []byte("-1"))
	f.Fuzz(func(t *testing.T, content, x []byte) {
		if len(content)+len(x) > maxTextSlideBytes/2 {
			return
		}
		src := bytes.Replace(template, []byte(`x="720000"`), append(append([]byte(`x="`), x...), '"'), 1)
		src = bytes.Replace(src, []byte(">Text<"), append(append([]byte(">"), content...), '<'), 1)
		b := testBudget()
		if err := wordTokens(b, bytes.NewReader(src), func(xml.Token) error { return nil }); err != nil {
			return
		}
		clean, err := rebuildTextSlide(src, template)
		if err != nil {
			return
		}
		again, err := rebuildTextSlide([]byte(clean), template)
		if err != nil || again != clean {
			t.Fatal("rebuilt slide is not canonical", err)
		}
	})
}
