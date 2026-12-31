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
	for _, name := range []string{"metadata.xlsx", "shared.xlsx", "advanced.xlsx", "pivot.xlsx", "image.xlsx"} {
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

func TestWorkbookFeatures(t *testing.T) {
	for _, tc := range []struct {
		file   string
		choice Decision
		want   []string
	}{
		{"advanced", Remove, []string{"<mergeCell ", "<conditionalFormatting", "<tableColumn ", "<autoFilter", "<definedName ", "Second!A1+1", "<c:barChart>", "yyyy-mm-dd", "<bottom style="}},
		{"advanced", Keep, []string{"Keep note", "Anonymous", "https://example.org/test", "Private column", "Private row", "Private sheet"}},
		{"writer", Remove, []string{"<c:lineChart>", "<colorScale>", "<a:t>Sales</a:t>"}},
		{"image", Remove, []string{"<xdr:pic>", "image/png"}},
		{"pivot", Remove, []string{`saveData="0"`, `refreshOnLoad="1"`, `subtotal="sum"`}},
	} {
		t.Run(tc.file+tc.want[0], func(t *testing.T) {
			raw, e := os.ReadFile("testdata/" + tc.file + ".xlsx")
			if e != nil {
				t.Fatal(e)
			}
			b := testBudget()
			fields, e := (Spreadsheet{}).Inspect(b, bytes.NewReader(raw))
			if e != nil {
				t.Fatal(e)
			}
			for _, f := range fields {
				if f.Name == "Inspection scope" {
					t.Fatal(f)
				}
			}
			h := Spreadsheet{Hidden: tc.choice, Comments: tc.choice, Links: tc.choice}
			var out bytes.Buffer
			if e = h.Strip(b, bytes.NewReader(raw), &out); e != nil {
				t.Fatal(e)
			}
			if e = h.Verify(b, bytes.NewReader(out.Bytes())); e != nil {
				t.Fatal(e)
			}
			var all strings.Builder
			for _, p := range workbookParts(t, out.Bytes()) {
				all.WriteString(p.name)
				all.WriteString(p.data)
			}
			for _, want := range tc.want {
				if !strings.Contains(all.String(), want) {
					t.Errorf("missing %s", want)
				}
			}
			deny := []string{"Private Author", "Private Person", "Private Analyst", "Private Photographer", "Private stale record", "pivotCacheRecords", "docProps/", "<c:strCache", "<c:numCache"}
			if tc.choice == Remove {
				deny = append(deny, "Private", "Keep note", "example.org", "commentsDrawing")
			}
			for _, secret := range deny {
				if strings.Contains(all.String(), secret) {
					t.Errorf("retained %q", secret)
				}
			}
			if b.Held() != 0 {
				t.Fatal("budget leak")
			}
		})
	}
}

func TestXLSXContentSafety(t *testing.T) {
	for _, tc := range []struct{ file, find, repl string }{
		{"advanced", `name="Product"`, `name="Stale"`},
		{"advanced", `<cNvPr `, `<cNvPr hidden="1" `},
		{"advanced", `<row r="4"`, `<row r="4" hidden="maybe"`},
		{"advanced", `<mergeCell ref="D1:E1"/>`, `<mergeCell ref="A1:B1"/>`},
		{"advanced", `https://example.org/test`, `file:///private`},
		{"advanced", `<formula>13`, `<formula>WEBSERVICE(A2)`},
		{"advanced", `<col>1</col>`, `<col>7</col>`},
		{"pivot", `type="worksheet"`, `type="external"`},
	} {
		raw, err := os.ReadFile("testdata/" + tc.file + ".xlsx")
		if err != nil {
			t.Fatal(err)
		}
		parts := workbookParts(t, raw)
		for i, p := range parts {
			parts[i].data = strings.Replace(p.data, tc.find, tc.repl, 1)
		}
		b := testBudget()
		var out bytes.Buffer
		err = (Spreadsheet{Hidden: Remove, Comments: Remove, Links: Keep}).Strip(b, bytes.NewReader(packageZIPParts(t, parts)), &out)
		if err == nil || out.Len() != 0 || b.Held() != 0 {
			t.Fatal(tc, err)
		}
	}
}

func TestWorkbookFormula(t *testing.T) {
	x := book{sheets: map[string]bool{"OTHER TAB": true}, names: map[string]bool{"SALES": true, "WEBSERVICE": true}}
	//nolint:misspell // Excel function spelling.
	for _, s := range []string{`SUM(Sales)+1`, `IF('Other Tab'!$A$1>=3,"ok","no")`, `AVERAGEIFS(A1:A5,B1:B5,">5")`, `-(A1+B1)*2`} {
		if !x.formula(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{`WEBSERVICE ("x")`, `A1(B2)`, `1+2)`, `DDE("x")`, `[Book.xlsx]Sheet!A1`, `SUM(A1,,B1)`, strings.Repeat("A", 300) + "(1)", `A1+Missing!B1`} {
		if x.formula(s) {
			t.Error(s)
		}
	}
}

func TestSharedFormulaGroup(t *testing.T) {
	raw, e := os.ReadFile("testdata/metadata.xlsx")
	if e != nil {
		t.Fatal(e)
	}
	for _, whole := range []bool{true, false} {
		parts := workbookParts(t, raw)
		for i, p := range parts {
			if p.name != "xl/worksheets/sheet1.xml" {
				continue
			}
			parts[i].data = strings.Replace(p.data, "<f>SUM(B2:B2)</f>", `<f t="shared" si="7" ref="B3:B4">SUM(B2:B2)</f>`, 1)
			if whole {
				parts[i].data = strings.Replace(parts[i].data, "</sheetData>", `<row r="4"><c r="B4"><f t="shared" si="7"/><v>999</v></c></row></sheetData>`, 1)
			}
		}
		b := testBudget()
		h := Spreadsheet{}
		var out bytes.Buffer
		err := h.Strip(b, bytes.NewReader(packageZIPParts(t, parts)), &out)
		if !whole {
			if !errors.Is(err, format.ErrUnsupported) || out.Len() != 0 {
				t.Fatal(err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if err = h.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
			for _, p := range workbookParts(t, out.Bytes()) {
				if p.name == "xl/worksheets/sheet1.xml" && (strings.Contains(p.data, "999") || strings.Count(p.data, `si="0"`) != 2) {
					t.Fatal(p.data)
				}
			}
		}
		if b.Held() != 0 {
			t.Fatal("budget leak")
		}
	}
}
