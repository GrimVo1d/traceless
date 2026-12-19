package office

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestWordLayout(t *testing.T) {
	for _, fixture := range []string{"word-layout", "word-lists", "word-advanced"} {
		t.Run(fixture, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + fixture + ".docx")
			if err != nil {
				t.Fatal(err)
			}
			h := Handler{}
			b := testBudget()
			var clean, again bytes.Buffer
			if err := h.Strip(b, bytes.NewReader(data), &clean); err != nil {
				t.Fatal(err)
			}
			if err := h.Verify(b, bytes.NewReader(clean.Bytes())); err != nil {
				t.Fatal(err)
			}
			if err := h.Strip(b, bytes.NewReader(clean.Bytes()), &again); err != nil || !bytes.Equal(clean.Bytes(), again.Bytes()) {
				t.Fatalf("unstable cleanup: %v", err)
			}
			if b.Held() != 0 {
				t.Fatalf("retained %d bytes", b.Held())
			}
			p, _, err := capturePackage(b, bytes.NewReader(clean.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			defer p.Release()
			check := func(part string, expected ...string) {
				t.Helper()
				if p.parts[part] == nil {
					t.Fatal("missing", part)
				}
				for _, v := range expected {
					if !bytes.Contains(p.parts[part].Bytes(), []byte(v)) {
						t.Errorf("%s lacks %s", part, v)
					}
				}
			}
			if fixture == "word-lists" {
				check(canonicalStyles, "ListNumber3", "ListBullet3", "Footer")
				check(canonicalNumbering, "Symbol", "ListBullet", "ListNumber")
			} else {
				check(canonicalDocument, `<w:gridSpan w:val="2"/>`, `<w:vMerge w:val="continue"/>`, `<wp:anchor `, `relativeHeight="0"`)
				check(canonicalFooter, `w:instr="PAGE"`, `w:instr="NUMPAGES"`)
				check(canonicalNumbering, "%1.%2.", "lowerRoman")
			}
			if fixture == "word-advanced" {
				check(canonicalDocument, "Nested", "<w:tblBorders>", "<w:tcBorders>", `w:fill="DDEBF7"`, `wrapText="bothSides"`, `distR="114300"`, ">left<")
			}
			for name, part := range p.parts {
				for _, secret := range []string{"private.png", "1234567", ">987<", "%4.", "<w:nsid", "<w:tmpl", "<w:rsid", "Example Author", "BADCBABE", "CEDC1122", "ABCDEF45", "FADE1234", "B1266FA3", "proofErr", "lastRenderedPageBreak"} {
					if bytes.Contains(part.Bytes(), []byte(secret)) {
						t.Errorf("%s retained %q", name, secret)
					}
				}
			}
		})
	}
}

func TestWordLayoutRefusals(t *testing.T) {
	data, err := os.ReadFile("testdata/word-advanced.docx")
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := capturePackage(testBudget(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Release()
	for _, tc := range []struct{ part, from, to string }{
		{canonicalSettings, "B1266FA3", "NOTHEX00"},
		{canonicalDocument, "BADCBABE", "123"},
		{canonicalDocument, `wp14:editId`, `wp14:unknown`},
		{canonicalDocument, `w:fill="DDEBF7"`, `w:fill="000000"`},
		{canonicalDocument, `<w:r><w:t>One`, `<w:r><w:rPr><w:color w:val="747474"/></w:rPr><w:t>One`},
		{canonicalDocument, `<w:tblBorders>`, `<w:tblBorders><w:top w:val="single" w:color="auto" w:sz="8"/>`},
		{canonicalDocument, `w:sz="8"`, `w:sz="255"`},
		{canonicalDocument, `w:color="365284"`, `w:color="SECRET"`},
		{canonicalDocument, `</w:tbl><w:p><w:r><w:t>B</w:t></w:r></w:p>`, `</w:tbl>`},
		{canonicalDocument, `wrapText="bothSides"`, `wrapText="unknown"`},
		{canonicalDocument, `distR="114300"`, `distR="914401"`},
		{canonicalDocument, `l="0" t="0"`, `l="1" t="0"`},
		{canonicalDocument, `<w:lastRenderedPageBreak/>`, `<w:lastRenderedPageBreak><w:t>Private</w:t></w:lastRenderedPageBreak>`},
		{canonicalDocument, `<wp:anchor `, `<wp:effectExtent xmlns:wp="` + wpNS + `" l="0" t="0" r="0" b="0"/><wp:anchor `},
		{canonicalDocument, `w:w="4800"`, `w:w="2400"`},
		{canonicalDocument, `w:gridSpan w:val="2"`, `w:gridSpan w:val="4"`},
		{canonicalDocument, `<w:vMerge w:val="restart"/>`, ""},
		{canonicalDocument, `<w:p/>`, `<w:p><w:r><w:t>Invisible</w:t></w:r></w:p>`},
		{canonicalDocument, `<w:ilvl w:val="2"`, `<w:ilvl w:val="4"`},
		{canonicalNumbering, `%1.%2.`, `Private`},
		{canonicalNumbering, `w:ilvl="2"`, `w:ilvl="1"`},
		{canonicalFooter, " PAGE ", " AUTHOR "},
		{canonicalFooter, "NUMPAGES", "FILENAME"},
		{canonicalFooter, ">987<", ">Private<"},
		{canonicalFooter, `w:fldCharType="end"`, `w:fldCharType="begin"`},
		{canonicalFooter, `<w:fldSimple`, `<w:fldSimple w:dirty="true"`},
		{canonicalDocument, `behindDoc="0"`, `behindDoc="1"`},
		{canonicalDocument, `>left<`, `>inside<`},
		{canonicalDocument, `>0</wp:posOffset>`, `>900000</wp:posOffset>`},
		{canonicalDocument, `w:w="12240"`, `w:w="3000"`},
	} {
		t.Run(tc.from, func(t *testing.T) {
			var parts []struct{ name, data string }
			for name, part := range p.parts {
				value := string(part.Bytes())
				if name == tc.part {
					if !strings.Contains(value, tc.from) {
						t.Fatal("fixture changed")
					}
					value = strings.Replace(value, tc.from, tc.to, 1)
				}
				parts = append(parts, struct{ name, data string }{name[1:], value})
			}
			input := packageZIPParts(t, parts)
			var out bytes.Buffer
			b := testBudget()
			h := Handler{}
			if err := h.Strip(b, bytes.NewReader(input), &out); err == nil || out.Len() != 0 {
				t.Errorf("strip wrote %d bytes: %v", out.Len(), err)
			}
			if err := h.Verify(b, bytes.NewReader(input)); err == nil {
				t.Error("verified invalid layout")
			}
			if b.Held() != 0 {
				t.Fatalf("retained %d bytes", b.Held())
			}
		})
	}
}

func TestPageFieldCache(t *testing.T) {
	for _, field := range []string{`<w:fldSimple w:instr="PAGE"/>`, `<w:fldSimple w:instr=" PAGE \* MERGEFORMAT "><w:r><w:t>37</w:t></w:r></w:fldSimple>`} {
		var out bytes.Buffer
		input := `<w:hdr xmlns:w="` + wordprocessingNS + `"><w:p>` + field + `</w:p></w:hdr>`
		if err := rewriteStyledStory(testBudget(), strings.NewReader(input), &out, "hdr", nil, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `<w:fldSimple w:instr="PAGE"><w:r><w:t>1</w:t></w:r></w:fldSimple>`) {
			t.Fatal("unexpected field output", out.String())
		}
	}
}

func nestedWordTable(depth int) string {
	const start = `<w:tbl><w:tblPr><w:tblBorders><w:top w:val="single" w:sz="8" w:color="auto"/></w:tblBorders></w:tblPr><w:tblGrid><w:gridCol w:w="2400"/></w:tblGrid><w:tr><w:tc><w:tcPr><w:shd w:val="clear" w:fill="DDEBF7"/></w:tcPr>`
	const end = `<w:p/></w:tc></w:tr></w:tbl>`
	return strings.Repeat(start, depth) + strings.Repeat(end, depth)
}

func TestWordTableDepth(t *testing.T) {
	for _, depth := range []int{8, 9} {
		doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body>` + nestedWordTable(depth) + `</w:body></w:document>`
		var out bytes.Buffer
		err := rewriteStyledStory(testBudget(), strings.NewReader(doc), &out, "document", nil, nil, nil, nil)
		if (err == nil) != (depth == 8) {
			t.Errorf("depth %d: %v", depth, err)
		}
	}
}

// Fuzz the story grammar directly so ZIP checksums do not mask XML mutations.
func FuzzWordLayout(f *testing.F) {
	f.Add(true, `<w:p><w:fldSimple w:instr="PAGE"/></w:p>`)
	f.Add(true, `<w:p><w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText>NUMPAGES</w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>2</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>`)
	f.Add(false, `<w:tbl><w:tblGrid><w:gridCol w:w="300"/><w:gridCol w:w="300"/></w:tblGrid><w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p/></w:tc></w:tr></w:tbl>`)
	f.Add(false, nestedWordTable(2))
	f.Fuzz(func(t *testing.T, footer bool, fragment string) {
		if len(fragment) > 16384 {
			return
		}
		root, prefix, suffix := "document", "<w:body>", "</w:body>"
		if footer {
			root, prefix, suffix = "ftr", "", ""
		}
		input := "<w:" + root + ` xmlns:w="` + wordprocessingNS + `">` + prefix + fragment + suffix + "</w:" + root + ">"
		rewrite := func(data string) (string, error) {
			b := testBudget()
			var out bytes.Buffer
			err := rewriteStyledStory(b, strings.NewReader(data), &out, root, nil, nil, nil, &storyChoices{hidden: Remove, revisions: Remove})
			if b.Held() != 0 {
				t.Fatalf("retained %d bytes", b.Held())
			}
			return out.String(), err
		}
		first, err := rewrite(input)
		if err != nil {
			return
		}
		second, err := rewrite(first)
		if err != nil || first != second {
			t.Fatalf("unstable story: %v", err)
		}
	})
}
