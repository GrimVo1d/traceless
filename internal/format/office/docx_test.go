package office

import (
	stdzip "archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"io"
	"math/rand"
	"os"
	"strings"
	"testing"

	"traceless/internal/format"
	"traceless/internal/format/png"
)

var updateDOCX = flag.Bool("update", false, "rewrite DOCX testdata fixtures")

func TestDOCXHandlerTextSubset(t *testing.T) {
	in := packageZIP(t, typesXML, rootRelsXML)
	h := Handler{}
	if !h.Match(in[:min(len(in), format.SniffLen)]) || h.Match([]byte("PK\x03\x04")) {
		t.Error("DOCX magic detection failed")
	}
	b := testBudget()
	var out bytes.Buffer
	if err := h.Strip(b, bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if b.Held() != 0 {
		t.Errorf("Strip holds %d bytes", b.Held())
	}
	if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Errorf("Verify stripped DOCX: %v", err)
	}
	var again bytes.Buffer
	if err := h.Strip(testBudget(), bytes.NewReader(out.Bytes()), &again); err != nil || !bytes.Equal(out.Bytes(), again.Bytes()) {
		t.Errorf("second Strip = %v, identical = %t", err, bytes.Equal(out.Bytes(), again.Bytes()))
	}
	fields, err := h.Inspect(testBudget(), bytes.NewReader(out.Bytes()))
	if err != nil || len(fields) != 0 {
		t.Errorf("Inspect stripped DOCX = %v, %v", fields, err)
	}
	if err := h.Verify(testBudget(), bytes.NewReader(in)); !errors.Is(err, format.ErrMetadataRemains) {
		t.Errorf("Verify original = %v, want ErrMetadataRemains", err)
	}
	zr, err := stdzip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 3 {
		t.Fatalf("output has %d parts, want 3", len(zr.File))
	}
	for _, f := range zr.File {
		if f.Name == "word/_rels/document.xml.rels" {
			t.Error("unused hyperlink table survived")
		}
	}
}

func TestDOCXHandlerKeepsUsedExternalHyperlink(t *testing.T) {
	doc := `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:r="` + officeRelationshipsNS + `"><w:body><w:p><w:hyperlink r:id="rId2"><w:r><w:t>Open link</w:t></w:r></w:hyperlink></w:p></w:body></w:document>`
	in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	zr, err := stdzip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "word/document.xml" || f.Name == "word/_rels/document.xml.rels" {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("rId2")) || !bytes.Contains(data, []byte("rId1")) {
				t.Errorf("%s was not renumbered: %s", f.Name, data)
			}
		}
	}
	fields, err := (Handler{}).Inspect(testBudget(), bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range fields {
		found = found || f.Name == "External hyperlink" && f.Value == "https://example.org/"
	}
	if !found {
		t.Errorf("Inspect omits retained external link: %v", fields)
	}
}

func TestDOCXHandlerRefusesSplitEquivalentHyperlinks(t *testing.T) {
	doc := `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:r="` + officeRelationshipsNS + `"><w:body><w:p>` +
		`<w:hyperlink r:id="rId2"><w:r><w:t>A</w:t></w:r></w:hyperlink>` +
		`<w:hyperlink r:id="rId2"><w:r><w:t>B</w:t></w:r></w:hyperlink>` +
		`</w:p></w:body></w:document>`
	in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), io.Discard); err == nil {
		t.Error("accepted split hyperlinks to the same target")
	}
}

func TestDOCXHandlerKeepsDirectFormatting(t *testing.T) {
	doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:pPr><w:spacing w:after="120"/><w:jc w:val="center"/></w:pPr><w:r><w:rPr><w:b/><w:color w:val="2e74b5"/><w:sz w:val="28"/></w:rPr><w:t>Styled text</w:t></w:r></w:p></w:body></w:document>`
	in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	zr, err := stdzip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(body, []byte(`<w:b>`)) || !bytes.Contains(body, []byte(`<w:color w:val="2E74B5">`)) {
				t.Errorf("formatting was lost: %s", body)
			}
		}
	}
}

func TestDOCXHandlerCanonicalizesWordEquivalents(t *testing.T) {
	doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p>` +
		`<w:pPr><w:spacing w:before="+00"/><w:jc w:val="start"/></w:pPr>` +
		`<w:r><w:t>Join</w:t></w:r><w:r><w:t>ed</w:t></w:r>` +
		`</w:p></w:body></w:document>`
	in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
	var out, second bytes.Buffer
	h := Handler{}
	if err := h.Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatalf("Verify canonicalized DOCX: %v", err)
	}
	if err := h.Strip(testBudget(), bytes.NewReader(out.Bytes()), &second); err != nil || !bytes.Equal(out.Bytes(), second.Bytes()) {
		t.Errorf("second Strip = %v, identical = %t", err, bytes.Equal(out.Bytes(), second.Bytes()))
	}
}

func TestDOCXHandlerRefusesUnsupportedWordFeatures(t *testing.T) {
	for name, doc := range map[string]string{
		"styles":          `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr></w:p></w:body></w:document>`,
		"comments":        strings.Replace(documentXML, "<w:body>", "<w:body><!--secret-->", 1),
		"tracked changes": strings.Replace(documentXML, "<w:p>", "<w:ins><w:p>", 1),
	} {
		t.Run(name, func(t *testing.T) {
			in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
			b := testBudget()
			if err := (Handler{}).Strip(b, bytes.NewReader(in), io.Discard); err == nil {
				t.Error("Strip accepted unsupported DOCX feature")
			}
			if b.Held() != 0 {
				t.Errorf("failed Strip holds %d bytes", b.Held())
			}
		})
	}
}

func TestDOCXHandlerVerifiesLargeCanonicalFile(t *testing.T) {
	random := make([]byte, 8<<20)
	if _, err := rand.New(rand.NewSource(1)).Read(random); err != nil {
		t.Fatal(err)
	}
	content := base64.StdEncoding.EncodeToString(random)
	var doc strings.Builder
	doc.WriteString(`<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:r>`)
	for len(content) > 0 {
		n := min(len(content), 512<<10)
		doc.WriteString("<w:t>")
		doc.WriteString(content[:n])
		doc.WriteString("</w:t>")
		content = content[n:]
	}
	doc.WriteString(`</w:r></w:p></w:body></w:document>`)
	in := packageZIPWithDocument(t, typesXML, rootRelsXML, doc.String())
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() <= 4<<20 {
		t.Fatalf("test output is only %d bytes", out.Len())
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatalf("Verify %d-byte canonical DOCX: %v", out.Len(), err)
	}
}

func TestDOCXHandlerRemovesCoreProperties(t *testing.T) {
	types := strings.Replace(typesXML, "</Types>", `<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`, 1)
	rels := strings.Replace(rootRelsXML, "</Relationships>", `<Relationship Id="privateId" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`, 1)
	in := packageZIPParts(t, []struct{ name, data string }{
		{"[Content_Types].xml", types},
		{"_rels/.rels", rels},
		{"word/document.xml", documentXML},
		{"docProps/core.xml", `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"><dc:creator xmlns:dc="http://purl.org/dc/elements/1.1/">private-author</dc:creator></cp:coreProperties>`},
	})
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	zr, err := stdzip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "docProps/core.xml" {
			t.Error("core properties part survived")
		}
	}
	fields, err := (Handler{}).Inspect(testBudget(), bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, field := range fields {
		found = found || field.Name == "Removed DOCX part" && field.Value == "/docProps/core.xml"
	}
	if !found {
		t.Errorf("Inspect omitted removed core properties: %v", fields)
	}
}

func TestDOCXHandlerRebuildsTextHeaderAndFooter(t *testing.T) {
	types := strings.Replace(typesXML, "</Types>",
		`<Override PartName="/word/customHead.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"header"]+`"/>`+
			`<Override PartName="/word/unusedHeader.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"header"]+`"/>`+
			`<Override PartName="/word/customFoot.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"footer"]+`"/></Types>`, 1)
	docRels := `<Relationships xmlns="` + relationshipsNS + `">` +
		`<Relationship Id="unusedH" Type="` + officeRelationshipPrefix + `header" Target="unusedHeader.xml"/>` +
		`<Relationship Id="secretH" Type="` + officeRelationshipPrefix + `header" Target="customHead.xml"/>` +
		`<Relationship Id="secretF" Type="` + officeRelationshipPrefix + `footer" Target="customFoot.xml"/>` +
		`</Relationships>`
	doc := `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:r="` + officeRelationshipsNS + `"><w:body>` +
		`<w:p><w:r><w:t>Body</w:t></w:r></w:p><w:sectPr>` +
		`<w:headerReference r:id="secretH" w:type="default"/><w:footerReference r:id="secretF" w:type="default"/>` +
		`</w:sectPr></w:body></w:document>`
	header := `<w:hdr xmlns:w="` + wordprocessingNS + `"><w:p w:rsidR="header-secret"><w:r><w:t>Header</w:t></w:r></w:p></w:hdr>`
	footer := `<w:ftr xmlns:w="` + wordprocessingNS + `"><w:p><w:r><w:t>Footer</w:t></w:r></w:p></w:ftr>`
	in := packageZIPParts(t, []struct{ name, data string }{
		{"[Content_Types].xml", types}, {"_rels/.rels", rootRelsXML},
		{"word/document.xml", doc}, {"word/_rels/document.xml.rels", docRels},
		{"word/unusedHeader.xml", `<w:hdr xmlns:w="` + wordprocessingNS + `"><w:p><w:r><w:t>private-unused-header</w:t></w:r></w:p></w:hdr>`},
		{"word/customHead.xml", header}, {"word/customFoot.xml", footer},
	})
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	zr, err := stdzip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	gotNames := make(map[string]bool)
	for _, f := range zr.File {
		gotNames[f.Name] = true
	}
	if !gotNames["word/header1.xml"] || !gotNames["word/footer1.xml"] || gotNames["word/customHead.xml"] || gotNames["word/customFoot.xml"] {
		t.Errorf("rebuilt part names = %v", gotNames)
	}
	fields, err := (Handler{}).Inspect(testBudget(), bytes.NewReader(out.Bytes()))
	if err != nil || len(fields) != 0 {
		t.Errorf("Inspect rebuilt header/footer DOCX = %v, %v", fields, err)
	}
	fields, err = (Handler{}).Inspect(testBudget(), bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	removedUnused, removedUsed := false, false
	for _, field := range fields {
		if field.Name == "Removed DOCX part" && field.Value == "/word/unusedHeader.xml" {
			removedUnused = true
		}
		if field.Name == "Removed DOCX part" && field.Value == "/word/customHead.xml" {
			removedUsed = true
		}
	}
	if !removedUnused || removedUsed {
		t.Errorf("Inspect misreported selected header: %v", fields)
	}
}

func FuzzDOCXHandler(f *testing.F) {
	for _, name := range []string{"metadata", "writer-text", "writer-preformatted", "word-report", "word-mixed", "writer-mixed", "word-default", "word-inherited", "word-layout", "word-lists", "word-advanced", "word-sections", "word-pictures", "word-threads"} {
		fixture, err := os.ReadFile("testdata/" + name + ".docx")
		if err != nil {
			f.Fatal(err)
		}
		f.Add(fixture)
	}
	f.Add([]byte("PK\x03\x04"))
	f.Fuzz(func(t *testing.T, data []byte) {
		l := format.DefaultLimits
		l.Memory = 96 << 20
		l.Decompressed = 64 << 20
		l.Work = 64 << 20
		b := format.NewBudget(context.Background(), l)
		_, _ = (Handler{}).Inspect(b, bytes.NewReader(data))
		var out bytes.Buffer
		err := (Handler{}).Strip(b, bytes.NewReader(data), &out)
		if err == nil {
			if err := (Handler{}).Verify(format.NewBudget(context.Background(), l), bytes.NewReader(out.Bytes())); err != nil {
				t.Fatalf("stripped DOCX does not verify: %v", err)
			}
		}
		if b.Held() != 0 {
			t.Fatalf("Strip holds %d bytes", b.Held())
		}
	})
}

func TestFixture(t *testing.T) {
	types := strings.Replace(typesXML, "</Types>", `<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`, 1)
	rels := strings.Replace(rootRelsXML, "</Relationships>", `<Relationship Id="privateId" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`, 1)
	doc := strings.Replace(documentXML, "<w:p>", `<w:p w:rsidR="private-session">`, 1)
	input := packageZIPParts(t, []struct{ name, data string }{
		{"[Content_Types].xml", types},
		{"_rels/.rels", rels},
		{"word/document.xml", doc},
		{"docProps/core.xml", `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"><dc:creator xmlns:dc="http://purl.org/dc/elements/1.1/">private-author</dc:creator></cp:coreProperties>`},
	})
	var clean bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(input), &clean); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path string
		data []byte
	}{
		{"testdata/metadata.docx", input},
		{"testdata/clean.docx", clean.Bytes()},
	} {
		if *updateDOCX {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tt.path, tt.data, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(tt.path)
		if err != nil {
			t.Fatalf("%s: %v (run go test -run TestFixture -update)", tt.path, err)
		}
		if !bytes.Equal(want, tt.data) {
			t.Errorf("%s is out of date (run go test -run TestFixture -update)", tt.path)
		}
	}
}

func TestDOCXFlattensCharacterStyle(t *testing.T) {
	doc := `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:r><w:rPr><w:rStyle w:val="privateId"/></w:rPr><w:t>Hello</w:t></w:r></w:p></w:body></w:document>`
	styles := `<w:styles xmlns:w="` + wordprocessingNS + `"><w:style w:type="character" w:styleId="privateId"><w:name w:val="Private client"/><w:rPr><w:b/></w:rPr></w:style></w:styles>`
	makeInput := func(styleXML string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{
			{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Override PartName="/word/styles.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"styles"]+`"/></Types>`, 1)},
			{"_rels/.rels", rootRelsXML}, {"word/document.xml", doc}, {"word/styles.xml", styleXML},
			{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="styles" Type="` + officeRelationshipPrefix + `styles" Target="styles.xml"/></Relationships>`},
		})
	}
	var out, plain bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(makeInput(styles)), &out); err != nil {
		t.Fatal(err)
	}
	direct := strings.Replace(doc, `<w:rStyle w:val="privateId"/>`, `<w:b/>`, 1)
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(packageZIPWithDocument(t, typesXML, rootRelsXML, direct)), &plain); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), plain.Bytes()) {
		t.Fatal("named style differs from direct formatting")
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(makeInput(strings.Replace(styles, "<w:rPr>", `<w:basedOn w:val="Other"/><w:rPr>`, 1))), io.Discard); err == nil {
		t.Fatal("accepted unresolved inheritance")
	}
}

func TestDOCXInlinePicture(t *testing.T) {
	image, err := os.ReadFile("../png/testdata/metadata.png")
	if err != nil {
		t.Fatal(err)
	}
	drawing := strings.NewReplacer("WIDTH", "900000", "HEIGHT", "450000", "SHAPE", "27", "REL", "sourcePhoto", `name="Picture"`, `name="private-filename.png"`).Replace(pictureMarkup)
	doc := `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:r="` + officeRelationshipsNS + `"><w:body><w:p><w:r><w:drawing>` + drawing + "</w:drawing></w:r></w:p></w:body></w:document>"
	build := func(doc string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{
			{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Default Extension="png" ContentType="image/png"/></Types>`, 1)},
			{"_rels/.rels", rootRelsXML}, {"word/document.xml", doc},
			{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="sourcePhoto" Type="` + officeRelationshipPrefix + `image" Target="private-filename.png"/></Relationships>`},
			{"word/private-filename.png", string(image)},
		})
	}
	var clean bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(doc)), &clean); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(clean.Bytes())); err != nil {
		t.Fatal(err)
	}
	locked := strings.Replace(doc, "<a:graphic>", `<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr><a:graphic>`, 1)
	var normalized bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(locked)), &normalized); err != nil || !bytes.Equal(normalized.Bytes(), clean.Bytes()) {
		t.Fatalf("image lock: %v", err)
	}
	if bytes.Contains(clean.Bytes(), []byte("private-filename")) {
		t.Fatal("source filename in package")
	}
	zr, err := stdzip.NewReader(bytes.NewReader(clean.Bytes()), int64(clean.Len()))
	if err != nil {
		t.Fatal(err)
	}
	parts := make(map[string]string)
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[f.Name] = string(data)
	}
	if strings.Contains(parts["word/document.xml"], "private-filename") || !strings.Contains(parts["word/document.xml"], `cx="900000"`) {
		t.Fatal("picture properties not rebuilt")
	}
	var expected bytes.Buffer
	if err := (png.Handler{}).Strip(testBudget(), bytes.NewReader(image), &expected); err != nil {
		t.Fatal(err)
	}
	found := false
	for name, data := range parts {
		if strings.HasPrefix(name, "word/media/") {
			found = data == expected.String()
		}
	}
	if !found {
		t.Fatal("missing cleaned embedded PNG")
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(strings.ReplaceAll(doc, "900000", "1"))), io.Discard); err == nil {
		t.Fatal("accepted effectively invisible image")
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(strings.Replace(doc, `prst="rect"`, `prst="ellipse"`, 1))), io.Discard); err == nil {
		t.Fatal("accepted unsupported picture geometry")
	}
}

func TestHiddenTextChoices(t *testing.T) {
	const secret = "Confidential note"
	doc := strings.Replace(documentXML, "</w:p>", `<w:r><w:rPr><w:vanish/></w:rPr><w:t>`+secret+`</w:t></w:r></w:p>`, 1)
	input := packageZIPWithDocument(t, typesXML, rootRelsXML, doc)
	fields, err := (Handler{}).Inspect(testBudget(), bytes.NewReader(input))
	if err != nil || len(fields) == 0 || fields[0].Name != HiddenField {
		t.Fatalf("inspect: %v, %v", fields, err)
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(input), io.Discard); !errors.Is(err, ErrHiddenDecision) {
		t.Fatalf("missing choice: %v", err)
	}
	var kept, removed, plain bytes.Buffer
	for _, test := range []struct {
		decision Decision
		out      *bytes.Buffer
	}{{Keep, &kept}, {Remove, &removed}} {
		h := Handler{Hidden: test.decision}
		if err := h.Strip(testBudget(), bytes.NewReader(input), test.out); err != nil {
			t.Fatal(err)
		}
		if err := h.Verify(testBudget(), bytes.NewReader(test.out.Bytes())); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(packageZIPWithDocument(t, typesXML, rootRelsXML, documentXML)), &plain); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain.Bytes(), removed.Bytes()) || bytes.Equal(kept.Bytes(), removed.Bytes()) {
		t.Fatal("unexpected hidden-text output")
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(kept.Bytes())); !errors.Is(err, ErrHiddenDecision) {
		t.Fatalf("partial file verified without a decision: %v", err)
	}
}

func TestRevisionChoices(t *testing.T) {
	const changes = `<w:del w:id="9" w:author="private"><w:r><w:delText>Old</w:delText></w:r></w:del><w:ins w:id="17" w:author="private"><w:r><w:t>New</w:t></w:r></w:ins>`
	build := func(body string) []byte {
		return packageZIPWithDocument(t, typesXML, rootRelsXML, strings.Replace(documentXML, "</w:p>", body+"</w:p>", 1))
	}
	if err := (Handler{Revisions: Decision(255)}).Strip(testBudget(), bytes.NewReader(build(changes)), io.Discard); !errors.Is(err, ErrRevisionDecision) {
		t.Fatalf("invalid revision choice: %v", err)
	}
	var plain bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build("<w:r><w:t>New</w:t></w:r>")), &plain); err != nil {
		t.Fatal(err)
	}
	for _, decision := range []Decision{Remove, Keep} {
		h := Handler{Revisions: decision}
		var out bytes.Buffer
		if err := h.Strip(testBudget(), bytes.NewReader(build(changes)), &out); err != nil {
			t.Fatal(err)
		}
		if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(out.Bytes(), plain.Bytes()) != (decision == Remove) {
			t.Fatal("wrong accepted or retained document")
		}
	}
}

func TestCommentChoices(t *testing.T) {
	const body = `<w:commentRangeStart w:id="30"/><w:r><w:t>Hello</w:t></w:r><w:commentRangeEnd w:id="30"/><w:r><w:commentReference w:id="30"/></w:r>`
	doc := strings.Replace(documentXML, "<w:r><w:t>Hello</w:t></w:r>", body, 1)
	notes := `<w:comments xmlns:w="` + wordprocessingNS + `"><w:comment w:id="30" w:author="private author"><w:p><w:r><w:t>Private note</w:t></w:r></w:p></w:comment></w:comments>`
	build := func(doc string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{
			{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Override PartName="/word/notes.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"comments"]+`"/></Types>`, 1)},
			{"_rels/.rels", rootRelsXML}, {"word/document.xml", doc}, {"word/notes.xml", notes},
			{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="c" Type="` + officeRelationshipPrefix + `comments" Target="notes.xml"/></Relationships>`},
		})
	}
	in := build(doc)
	fields, err := (Handler{}).Inspect(testBudget(), bytes.NewReader(in))
	if err != nil || len(fields) == 0 || fields[0].Name != CommentField {
		t.Fatalf("inspect: %v %v", fields, err)
	}
	var plain bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(packageZIPWithDocument(t, typesXML, rootRelsXML, documentXML)), &plain); err != nil {
		t.Fatal(err)
	}
	for _, decision := range []Decision{Remove, Keep} {
		h := Handler{Comments: decision}
		var out bytes.Buffer
		if err := h.Strip(testBudget(), bytes.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		if err := h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(out.Bytes(), plain.Bytes()) != (decision == Remove) {
			t.Fatal("wrong comment output")
		}
		if err := h.Strip(testBudget(), bytes.NewReader(build(strings.Replace(doc, `w:id="30"`, `w:id="31"`, 1))), io.Discard); err == nil {
			t.Fatal("accepted dangling comment range")
		}
	}
	original := notes
	for _, property := range []string{"<w:b/><w:i/>", "<w:vanish/>", "<w:sz w:val=\"1\"/>", "<w:b/><w:b/>"} {
		notes = strings.Replace(original, "<w:t>", "<w:rPr>"+property+"</w:rPr><w:t>", 1)
		var out bytes.Buffer
		h := Handler{Comments: Keep}
		err := h.Strip(testBudget(), bytes.NewReader(build(doc)), &out)
		if property != "<w:b/><w:i/>" {
			if err == nil {
				t.Errorf("accepted comment properties %s", property)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err = h.Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
		p, _, err := capturePackage(testBudget(), bytes.NewReader(out.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		comment := string(p.parts[canonicalComments].Bytes())
		p.Release()
		if !strings.Contains(comment, "<w:b") || !strings.Contains(comment, "<w:i") || strings.Contains(comment, "private author") {
			t.Fatal("incorrect formatted comment")
		}
	}
}

func TestFootnotes(t *testing.T) {
	doc := strings.Replace(documentXML, "</w:p>", `<w:r><w:footnoteReference w:id="7"/></w:r></w:p>`, 1)
	notes := `<w:footnotes xmlns:w="` + wordprocessingNS + `"><w:footnote w:id="7"><w:p><w:r><w:footnoteRef/></w:r><w:r><w:t>Source note</w:t></w:r></w:p></w:footnote></w:footnotes>`
	input := packageZIPParts(t, []struct{ name, data string }{
		{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Override PartName="/word/notes.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"footnotes"]+`"/></Types>`, 1)},
		{"_rels/.rels", rootRelsXML}, {"word/document.xml", doc}, {"word/notes.xml", notes},
		{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="notes" Type="` + officeRelationshipPrefix + `footnotes" Target="notes.xml"/></Relationships>`},
	})
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
}

func TestDOCXSingleLevelList(t *testing.T) {
	doc := strings.Replace(documentXML, "<w:p>", `<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="41"/></w:numPr></w:pPr>`, 1)
	list := `<w:numbering xmlns:w="` + wordprocessingNS + `"><w:abstractNum w:abstractNumId="27"><w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl></w:abstractNum><w:num w:numId="41"><w:abstractNumId w:val="27"/></w:num></w:numbering>`
	build := func(list string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{
			{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Override PartName="/word/private.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"numbering"]+`"/></Types>`, 1)},
			{"_rels/.rels", rootRelsXML}, {"word/document.xml", doc}, {"word/private.xml", list},
			{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="list" Type="` + officeRelationshipPrefix + `numbering" Target="private.xml"/></Relationships>`},
		})
	}
	var out bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(list)), &out); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(strings.Replace(list, `w:val="27"`, `w:val="6"`, 1))), io.Discard); err == nil {
		t.Fatal("accepted unresolved list")
	}
}
