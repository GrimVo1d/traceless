package office

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"traceless/internal/format"
)

func workbookParts(t *testing.T, data []byte) []struct{ name, data string } {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var parts []struct{ name, data string }
	for _, f := range z.File {
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(r)
		r.Close()
		if e != nil {
			t.Fatal(e)
		}
		parts = append(parts, struct{ name, data string }{f.Name, string(body)})
	}
	return parts
}

func TestSpreadsheet(t *testing.T) {
	for _, file := range []string{"metadata.xlsx", "shared.xlsx"} {
		t.Run(file, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + file)
			if err != nil {
				t.Fatal(err)
			}
			b := testBudget()
			h, fields, err := InspectOffice(b, bytes.NewReader(data))
			if err != nil || h.Name() != "XLSX" || !slices.Contains(fields, format.Field{Name: "Core property: creator", Value: "Private Author"}) {
				t.Fatal(fields, err)
			}
			if err = h.Verify(b, bytes.NewReader(data)); !errors.Is(err, format.ErrMetadataRemains) {
				t.Fatal(err)
			}
			var out bytes.Buffer
			family, err := (Handler{}).StripOffice(b, bytes.NewReader(data), &out)
			if err != nil || family.Name() != "XLSX" {
				t.Fatal(err)
			}
			if err = h.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
			var body string
			for _, p := range workbookParts(t, out.Bytes()) {
				if strings.HasPrefix(p.name, "docProps/") || strings.Contains(p.data, "Private") || strings.Contains(p.data, "123456") {
					t.Fatal("leaked data", p.name)
				}
				if p.name == "xl/worksheets/sheet1.xml" {
					body = p.data
				}
			}
			if !strings.Contains(body, "<f>SUM(B2:B2)</f>") || !strings.Contains(body, "A&amp;B") {
				t.Fatal(body)
			}
			if b.Held() != 0 {
				t.Fatal("budget leak")
			}
		})
	}
}

func TestSpreadsheetRefusals(t *testing.T) {
	raw, err := os.ReadFile("testdata/metadata.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`state="visible"`, `state="veryHidden"`}, {`<row r="1"`, `<row hidden="1" r="1"`},
		{`<sheetView `, `<sheetView showZeros="0" `}, {`<sheetFormatPr `, `<sheetFormatPr defaultColWidth="0" `},
		{"SUM(B2:B2)", "WEBSERVICE(A2)"}, {"SUM(B2:B2)", "[other.xlsx]Sheet1!A1"},
		{`<c r="B2"`, `<c r="A2"`}, {`<sheetData>`, `<sheetProtection/><sheetData>`},
	} {
		parts := workbookParts(t, raw)
		found := false
		for i, p := range parts {
			if strings.Contains(p.data, pair[0]) {
				parts[i].data = strings.Replace(p.data, pair[0], pair[1], 1)
				found = true
				break
			}
		}
		var out bytes.Buffer
		b := testBudget()
		err = (Spreadsheet{}).Strip(b, bytes.NewReader(packageZIPParts(t, parts)), &out)
		if !found || err == nil || out.Len() != 0 || b.Held() != 0 {
			t.Fatal(pair, err)
		}
	}
}

func FuzzWorkbook(f *testing.F) {
	for _, name := range []string{"metadata.xlsx", "shared.xlsx"} {
		raw, err := os.ReadFile("testdata/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		b := testBudget()
		var out bytes.Buffer
		h := Spreadsheet{}
		if err := h.Strip(b, bytes.NewReader(data), &out); err == nil {
			if err = h.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
		}
		if b.Held() != 0 {
			t.Fatal("budget leak")
		}
	})
}
