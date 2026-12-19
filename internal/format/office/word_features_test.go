package office

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func wordFixture(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/word-" + name + ".docx")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWordFeatures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		decision   Decision
		want, omit []string
	}{
		{"sections", Remove, []string{"TableGrid", `w:anchor="Mark1"`, `w:name="Mark1"`, "<m:sSup>", "<m:f>", "First section", "footer2.xml"}, []string{"PrivateTopic", "footer8.xml"}},
		{"pictures", Remove, []string{">left<", ">right<"}, []string{"private.png", "BADCBABE"}},
		{"threads", Keep, []string{"Reply 7", `w15:paraIdParent="00000002"`, "<w:rPrChange", "Hidden", "Old"}, []string{"PrivateReviewer", "PrivateEditor", "AABB0005"}},
		{"threads", Remove, []string{"Hello", "New"}, []string{"PrivateReviewer", "PrivateEditor", "comment", "Reply", "Hidden", "Old", "rPrChange"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := wordFixture(t, tc.name)
			b := testBudget()
			h := Handler{Hidden: tc.decision, Comments: tc.decision, Revisions: tc.decision}
			fields, err := h.Inspect(b, bytes.NewReader(data))
			if err != nil || len(fields) == 0 || fields[0].Name == "Inspection scope" {
				t.Fatal("partial inspection", err)
			}
			var clean bytes.Buffer
			if err := h.Strip(b, bytes.NewReader(data), &clean); err != nil {
				t.Fatal(err)
			}
			if err := h.Verify(b, bytes.NewReader(clean.Bytes())); err != nil {
				t.Fatal(err)
			}
			p, _, err := capturePackage(b, bytes.NewReader(clean.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			var content strings.Builder
			for name, part := range p.parts {
				content.WriteString(name)
				content.Write(part.Bytes())
			}
			p.Release()
			if b.Held() != 0 {
				t.Fatal("held bytes", b.Held())
			}
			for _, v := range tc.want {
				if !strings.Contains(content.String(), v) {
					t.Errorf("missing %q", v)
				}
			}
			for _, v := range tc.omit {
				if strings.Contains(content.String(), v) {
					t.Errorf("retained %q", v)
				}
			}
		})
	}
}

func TestWordFeatureRefusals(t *testing.T) {
	for _, tc := range []struct{ name, part, from, to string }{
		{"sections", canonicalDocument, "PrivateTopic", "DanglingLink"},
		{"sections", canonicalDocument, "<m:den>", "<m:den hidden=\"1\">"},
		{"sections", canonicalDocument, "<m:t>4", "<m:t>&#x200B;4"},
		{"sections", canonicalDocument, "TableGrid", "UnknownTable"},
		{"threads", threadPart, `paraIdParent="AABB0005"`, `paraIdParent="AABB0007"`},
		{"threads", threadPart, `paraIdParent="AABB0006"`, `paraIdParent="00000000"`},
		{"threads", canonicalDocument, "<w:i/>", "<w:vanish/>"},
		{"threads", canonicalDocument, "<w:r><w:t>New", "<w:r><w:rPr><w:vanish/></w:rPr><w:t>New"},
	} {
		t.Run(tc.from, func(t *testing.T) {
			p, _, err := capturePackage(testBudget(), bytes.NewReader(wordFixture(t, tc.name)))
			if err != nil {
				t.Fatal(err)
			}
			defer p.Release()
			var parts []struct{ name, data string }
			if !bytes.Contains(p.parts[tc.part].Bytes(), []byte(tc.from)) {
				t.Fatal("fixture changed")
			}
			for name, buf := range p.parts {
				value := string(buf.Bytes())
				if name == tc.part {
					value = strings.Replace(value, tc.from, tc.to, 1)
				}
				parts = append(parts, struct{ name, data string }{name[1:], value})
			}
			input := packageZIPParts(t, parts)
			h := Handler{Comments: Keep, Revisions: Keep, Hidden: Remove}
			b := testBudget()
			var out bytes.Buffer
			if err := h.Strip(b, bytes.NewReader(input), &out); err == nil || out.Len() != 0 || b.Held() != 0 {
				t.Fatalf("unexpected result %v, wrote %d, held %d", err, out.Len(), b.Held())
			}
		})
	}
}

func TestWordMathCanonical(t *testing.T) {
	build := func(expr string) (string, error) {
		input := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><m:oMath xmlns:m="` + mathNS + `"><m:r><m:t>` + expr + `</m:t></m:r></m:oMath></w:p></w:body></w:document>`
		var out bytes.Buffer
		err := rewriteStyledStory(testBudget(), strings.NewReader(input), &out, "document", nil, nil, nil, nil)
		return out.String(), err
	}
	first, err := build("x+y")
	if err != nil {
		t.Fatal(err)
	}
	if second, err := build("x</m:t></m:r><m:r><m:t>+y"); err != nil || second != first {
		t.Fatal("math run boundary retained", err)
	}
	if _, err := build(strings.Repeat("x", maxCanonicalTextBytes) + "<![CDATA[y]]>"); err == nil {
		t.Fatal("accepted oversized math text")
	}
}

func BenchmarkWordStrip(b *testing.B) {
	for _, name := range []string{"sections", "pictures", "threads"} {
		b.Run(name, func(b *testing.B) {
			data := wordFixture(b, name)
			h := Handler{Hidden: Remove, Revisions: Remove, Comments: Remove}
			b.ReportAllocs()
			for b.Loop() {
				budget := testBudget()
				if err := h.Strip(budget, bytes.NewReader(data), io.Discard); err != nil {
					b.Fatal(err)
				}
				if budget.Held() != 0 {
					b.Fatal("memory retained")
				}
			}
		})
	}
}

func TestRemovedFormattingDoesNotShiftRevisionIDs(t *testing.T) {
	const change = `<w:rPrChange w:id="37" w:author="Private"><w:rPr><w:b/></w:rPr></w:rPrChange>`
	const visible = `<w:ins w:id="38" w:author="Private"><w:r><w:t>Visible</w:t></w:r></w:ins>`
	h := Handler{Hidden: Remove, Revisions: Keep}
	clean := func(extra string) []byte {
		t.Helper()
		doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p>` + extra + visible + `</w:p></w:body></w:document>`
		var out bytes.Buffer
		data := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
		if err := h.Strip(testBudget(), bytes.NewReader(data), &out); err != nil {
			t.Fatal(err)
		}
		if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	if !bytes.Equal(clean(""), clean("<w:r><w:rPr><w:vanish/>"+change+"</w:rPr><w:t>Private</w:t></w:r>")) {
		t.Fatal("removed revision affected surviving IDs")
	}
}

func TestPictureOnSectionBreak(t *testing.T) {
	p, _, err := capturePackage(testBudget(), bytes.NewReader(wordFixture(t, "advanced")))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	for _, width := range []string{"3200", "12240"} {
		var parts []struct{ name, data string }
		for name, buf := range p.parts {
			value := string(buf.Bytes())
			if name == canonicalDocument {
				section := `<w:pPr><w:sectPr><w:pgSz w:w="` + width + `" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/></w:sectPr></w:pPr>`
				value = strings.Replace(value, "<w:p><w:r><w:drawing>", "<w:p>"+section+"<w:r><w:drawing>", 1)
			}
			parts = append(parts, struct{ name, data string }{name[1:], value})
		}
		input := packageZIPParts(t, parts)
		err := (Handler{}).Strip(testBudget(), bytes.NewReader(input), io.Discard)
		if (width == "12240") != (err == nil) {
			t.Errorf("width %s: %v", width, err)
		}
	}
}
