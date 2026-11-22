package office

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestOfficeDeckRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, file      string
		handler         Presentation
		slides          int
		notes, comments bool
	}{
		{"ordinary", "office-deck", Presentation{}, 3, false, false},
		{"remove review", "office-review", Presentation{Notes: Remove, Comments: Remove, Hidden: Remove}, 2, false, false},
		{"keep review", "office-review", Presentation{Notes: Keep, Comments: Keep, Hidden: Keep}, 3, true, true},
		{"independent choices", "office-review", Presentation{Notes: Keep, Comments: Remove, Hidden: Remove}, 2, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, e := os.ReadFile("testdata/" + tc.file + ".pptx")
			if e != nil {
				t.Fatal(e)
			}
			b := testBudget()
			var out, again bytes.Buffer
			if e := tc.handler.Strip(b, bytes.NewReader(data), &out); e != nil {
				t.Fatal(e)
			}
			if e := tc.handler.Verify(b, bytes.NewReader(out.Bytes())); e != nil {
				t.Fatal(e)
			}
			if e := tc.handler.Strip(b, bytes.NewReader(out.Bytes()), &again); e != nil || !bytes.Equal(out.Bytes(), again.Bytes()) {
				t.Fatalf("unstable rebuild: %v", e)
			}
			p, _, e := capturePackage(b, bytes.NewReader(out.Bytes()))
			if e != nil {
				t.Fatal(e)
			}
			slides := 0
			link := false
			image := false
			for name, part := range p.parts {
				if strings.HasPrefix(name, "/docProps/") || strings.Contains(name, "printerSettings") || strings.Contains(name, "viewProps") {
					t.Fatalf("private part present: %s", name)
				}
				for _, s := range []string{"Test author", "Private reviewer", "image.png", "privateId"} {
					if bytes.Contains(part.Bytes(), []byte(s)) {
						t.Errorf("private %q in %s", s, name)
					}
				}
				switch p.ct.TypeOf(name) {
				case pptType + "slide+xml":
					slides++
				case "image/png":
					image = true
				}
			}
			for _, r := range p.rels {
				for _, edge := range r.Items {
					if edge.External && edge.Target == "https://example.org/" {
						link = true
					}
				}
			}
			if slides != tc.slides || !image || !link {
				t.Fatalf("slides %d; image %t; link %t", slides, image, link)
			}
			if (p.parts[canonicalAuthors] != nil) != tc.comments || (p.parts["/ppt/notesSlides/notesSlide1.xml"] != nil) != tc.notes {
				t.Error("review choices not respected")
			}
			main := p.parts["/ppt/slides/slide1.xml"]
			if !bytes.Contains(main.Bytes(), []byte("Итоги квартала")) {
				t.Error("lost title slide")
			}
			if tc.notes && !bytes.Contains(p.parts["/ppt/notesSlides/notesSlide1.xml"].Bytes(), []byte("Speaker note")) {
				t.Error("lost notes")
			}
			p.Release()
			if b.Held() != 0 {
				t.Fatal("retained budget", b.Held())
			}
		})
	}
}

func TestDeckRefusesUnsupportedShapes(t *testing.T) {
	data, e := os.ReadFile("testdata/office-deck.pptx")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ name, part, from, to string }{
		{"hidden object", "/ppt/slides/slide1.xml", `name="Title 1"`, `name="Title 1" hidden="1"`},
		{"new master", "/ppt/slideMasters/slideMaster1.xml", "</p:sldMaster>", "<!--local--></p:sldMaster>"},
		{"bad link", "/ppt/slides/slide3.xml", `r:id="rId2"`, `r:id="rId3"`},
		{"off screen", "/ppt/slides/slide3.xml", `x="5486400"`, `x="9000000"`},
		{"overlap", "/ppt/slides/slide3.xml", `x="5486400"`, `x="457200"`},
		{"hidden character", "/ppt/slides/slide1.xml", "Quarterly review", "Quarterly\u200breview"},
		{"invalid structural extension", "/ppt/slides/slide1.xml", "</p:sld>", "<p:extLst/></p:sld>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testBudget()
			p, _, e := capturePackage(b, bytes.NewReader(data))
			if e != nil {
				t.Fatal(e)
			}
			input := p.parts[tc.part]
			if !bytes.Contains(input.Bytes(), []byte(tc.from)) {
				t.Fatal("fixture changed")
			}
			edited := bytes.Replace(input.Bytes(), []byte(tc.from), []byte(tc.to), 1)
			input.Release()
			if _, e = input.Write(edited); e != nil {
				t.Fatal(e)
			}
			out, e := prepareOfficeDeck(b, p, Presentation{})
			if out != nil {
				releaseParts(out)
			}
			if !(errors.Is(e, format.ErrMalformed) || errors.Is(e, format.ErrUnsupported)) {
				t.Errorf("unexpected result %v", e)
			}
			p.Release()
			if b.Held() != 0 {
				t.Fatal("retained budget", b.Held())
			}
		})
	}
}

func TestDeckDropsExplicitDefaultTextProperties(t *testing.T) {
	src, e := os.ReadFile("testdata/office-deck.pptx")
	if e != nil {
		t.Fatal(e)
	}
	var want bytes.Buffer
	if e := (Presentation{}).Strip(testBudget(), bytes.NewReader(src), &want); e != nil {
		t.Fatal(e)
	}
	p, _, e := capturePackage(testBudget(), bytes.NewReader(src))
	if e != nil {
		t.Fatal(e)
	}
	defer p.Release()
	for _, tc := range []struct{ part, from, to string }{
		{"/ppt/slides/slide2.xml", "<a:p><a:r>", "<a:p><a:pPr lvl=\"0\"/><a:r>"},
		{"/ppt/slides/slide3.xml", `<a:rPr i="1"/>`, `<a:rPr i="1" sz="1800"/>`},
	} {
		buf := p.parts[tc.part]
		if !bytes.Contains(buf.Bytes(), []byte(tc.from)) {
			t.Fatal("fixture changed")
		}
		data := bytes.Replace(buf.Bytes(), []byte(tc.from), []byte(tc.to), 1)
		buf.Release()
		if _, e := buf.Write(data); e != nil {
			t.Fatal(e)
		}
	}
	var got bytes.Buffer
	if e := (Presentation{}).strip(testBudget(), p, &got); e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(want.Bytes(), got.Bytes()) {
		t.Fatal("redundant text properties changed output")
	}
}
