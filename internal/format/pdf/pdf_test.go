package pdf

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"traceless/internal/format"
)

func fixture(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/metadata.pdf")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPDF(t *testing.T) {
	h := Handler{}
	b := format.NewBudget(t.Context(), format.DefaultLimits)
	data := fixture(t)
	if !h.Match(data) {
		t.Fatal("match")
	}
	if err := h.Verify(b, bytes.NewReader(data)); !errors.Is(err, format.ErrMetadataRemains) {
		t.Fatal(err)
	}
	var clean bytes.Buffer
	if err := h.Strip(b, bytes.NewReader(data), &clean); err != nil {
		t.Fatal(err)
	}
	if err := h.Verify(b, bytes.NewReader(clean.Bytes())); err != nil {
		t.Fatal(err)
	}
	for _, src := range [][]byte{data, bytes.Replace(data, []byte(" /Info 6 0 R"), nil, 1)} {
		out, err := Edit(b, src, map[string]string{"author": "Ёж (Test)", "title": ""})
		if err != nil {
			t.Fatal(err)
		}
		fields, err := h.Inspect(b, bytes.NewReader(out))
		if err != nil || !slices.Contains(fields, format.Field{Name: "Author", Value: "Ёж (Test)"}) {
			t.Fatal(fields, err)
		}
		for _, f := range fields {
			if f.Name == "Title" {
				t.Fatal("title retained")
			}
		}
	}
	if b.Held() != 0 {
		t.Fatal("retained memory")
	}
}

func TestRefuse(t *testing.T) {
	data := fixture(t)
	for _, pair := range [][2]string{{"/Size 7", "/Size 9"}, {"/Root 1", "/Root 9"}, {"/Info 6", "/Info 1"}, {"%%EOF", "broken"}, {"/Size 7", "/Size 7 /Prev 1"}, {"/Size 7", "/Size 7 /Encrypt 3 0 R"}, {"xref\n0", "xxxx\n0"}, {"6 0 obj", "7 0 obj"}, {"(Example Author)", "(Example Author>"}} {
		input := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if _, err := open(input); err == nil {
			t.Errorf("accepted %q", pair[1])
		}
	}
	var d document
	d.indicators = map[string]int{}
	p := parser{data: []byte("<< /Fields [<< /FT /S#69g >>] >>")}
	v, err := p.parse(0)
	if err != nil || d.checkValue(v) != nil || !d.protected {
		t.Fatal("missed nested signature")
	}
}

func TestStrings(t *testing.T) {
	cases := map[string]string{`(a\(b\)\040c)`: "a(b) c", `<FEFF0401>`: "Ё", `(a(b)c)`: "a(b)c", `<4142>`: "AB"}
	for raw, want := range cases {
		p := parser{data: []byte(raw)}
		v, err := p.parse(0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeText(v.text)
		if got != want || err != nil {
			t.Fatalf("%q -> %q: %v", raw, got, err)
		}
	}
	p := parser{data: []byte(strings.Repeat("[", maxDepth+2))}
	if _, err := p.parse(0); !errors.Is(err, format.ErrLimit) {
		t.Fatal(err)
	}
}

func FuzzPDF(f *testing.F) {
	f.Add(fixture(f))
	f.Add(modern())
	f.Add([]byte("%PDF-1.4\nstartxref\n9\n%%EOF"))
	f.Fuzz(func(t *testing.T, data []byte) {
		b := format.NewBudget(t.Context(), format.DefaultLimits)
		_, _ = (Handler{}).Inspect(b, bytes.NewReader(data))
		if b.Held() != 0 {
			t.Fatal("leaked memory")
		}
		if len(data) > 1<<20 {
			return
		}
		var out bytes.Buffer
		if err := (Handler{}).Strip(b, bytes.NewReader(data), &out); err == nil {
			if err = (Handler{}).Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
		}
		if b.Held() != 0 {
			t.Fatal("budget leak")
		}
		p := parser{data: data}
		_, _ = p.parse(0)
	})
}

func open(data []byte) (*document, error) {
	return readDocument(format.NewBudget(context.Background(), format.DefaultLimits), data)
}
