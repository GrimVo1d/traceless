package office

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestWriterLayoutRoundTrip(t *testing.T) {
	for _, name := range []string{"writer-text", "writer-preformatted", "writer-mixed", "word-default"} {
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile("testdata/" + name + ".docx")
			if err != nil {
				t.Fatal(err)
			}
			h := Handler{}
			b := testBudget()
			var clean, again bytes.Buffer
			if err := h.Strip(b, bytes.NewReader(src), &clean); err != nil {
				t.Fatal(err)
			}
			if b.Held() != 0 {
				t.Fatalf("held after strip: %d", b.Held())
			}
			if err := h.Verify(testBudget(), bytes.NewReader(clean.Bytes())); err != nil {
				t.Fatal(err)
			}
			if err := h.Strip(testBudget(), bytes.NewReader(clean.Bytes()), &again); err != nil || !bytes.Equal(clean.Bytes(), again.Bytes()) {
				t.Fatalf("second strip differs: %v", err)
			}
			fields, err := h.Inspect(testBudget(), bytes.NewReader(clean.Bytes()))
			if err != nil || len(fields) != 0 {
				t.Fatalf("inspection: %v, %v", fields, err)
			}
			z, err := zip.NewReader(bytes.NewReader(clean.Bytes()), int64(clean.Len()))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range z.File {
				if strings.HasPrefix(f.Name, "docProps/") {
					t.Fatal("retained properties")
				}
				r, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(r)
				r.Close()
				if err != nil {
					t.Fatal(err)
				}
				for _, removed := range []string{"PreformattedText", "TextBody", "Heading", "zh-CN", "hi-IN", "Times New Roman", "PrivateMemo", "Client Only", "ABCDEF12", "PrivateClient", "Private Client", "private-author", "LibreOffice/"} {
					if bytes.Contains(data, []byte(removed)) {
						t.Fatalf("%s retained %q", f.Name, removed)
					}
				}
			}
		})
	}
}

func TestWriterRejectsUnsupportedStory(t *testing.T) {
	src, err := zip.OpenReader("testdata/writer-text.docx")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	for _, tc := range []struct{ from, to string }{
		{"Hello", "東京"},
		{"Hello", "Hello</w:t><w:drawing/><w:t>"},
		{`w:val="Normal"`, `w:val="absent"`},
		{"</w:p>", "</w:p><w:p><w:pPr><w:pStyle w:val=\"MissingHeading\"/></w:pPr></w:p>"},
		{`mc:Ignorable="w14 wp14 w15"`, `mc:Ignorable="w"`},
	} {
		var parts []struct{ name, data string }
		for _, f := range src.File {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			s := string(data)
			if f.Name == "word/document.xml" {
				if !strings.Contains(s, tc.from) {
					t.Fatal("fixture changed")
				}
				s = strings.Replace(s, tc.from, tc.to, 1)
			}
			parts = append(parts, struct{ name, data string }{f.Name, s})
		}
		b := testBudget()
		if err := (Handler{}).Strip(b, bytes.NewReader(packageZIPParts(t, parts)), io.Discard); err == nil || b.Held() != 0 {
			t.Fatalf("unsupported story: %v, held %d", err, b.Held())
		}
	}
}

func TestWriterDropsInactiveLanguageAndRefusesFontVariants(t *testing.T) {
	const name = "Calibri"
	const font = ` w:ascii="Calibri" w:hAnsi="Calibri"`
	props := map[string]string{"rPr/rFonts": font, "rPr/sz": ` w:val="22"`, "rPr/lang": ` w:val="en-US"`, "pPr/suppressAutoHyphens": ` w:val="1"`}
	layout := writerLayout{defaults: props, autoHyphenation: true}
	if err := layout.selectStyle(testBudget(), ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := layout.active["rPr/lang"]; ok || layout.usesHyphenation {
		t.Fatal("inactive language or hyphenation survived")
	}
	props["rPr/lang"] = ` w:val="fr-FR"`
	if err := layout.selectStyle(testBudget(), ""); err != nil {
		t.Fatal(err)
	}
	table := fontTable{name: `<w:charset w:val="00" w:characterSet="iso-8859-1"/><w:family w:val="roman"/><w:pitch w:val="variable"/>`}
	if _, err := table.selected(&layout); err != nil {
		t.Fatal(err)
	}
	table[name] = strings.Replace(table[name], "roman", "swiss", 1)
	if _, err := table.selected(&layout); err == nil {
		t.Fatal("accepted noncanonical substitution hints")
	}
}

func TestResolvedSpacingZero(t *testing.T) {
	defaults := map[string]string{"rPr/rFonts": ` w:ascii="Calibri" w:hAnsi="Calibri"`, "rPr/sz": ` w:val="22"`, "spacing/w:before": ` w:before="120"`}
	l := writerLayout{defaults: defaults, styles: map[string]*writerStyle{
		"reset":   {props: map[string]string{"spacing/w:before": ` w:before="0"`}},
		"inherit": {props: map[string]string{}},
	}}
	if err := l.selectStyle(testBudget(), "reset"); err != nil || l.active["pPr/spacing"] != "" {
		t.Fatalf("zero failed to reset spacing: %v %v", err, l.active)
	}
	if err := l.selectStyle(testBudget(), "inherit"); err != nil || l.active["pPr/spacing"] != ` w:before="120"` {
		t.Fatalf("lost spacing: %v %v", err, l.active)
	}
}
