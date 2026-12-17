package office

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestWriterSettings(t *testing.T) {
	const raw = `<w:settings xmlns:w="` + wordprocessingNS + `"><w:zoom w:percent="175"/><w:defaultTabStop w:val="0709"/><w:autoHyphenation w:val="true"/><w:compat><w:compatSetting w:name="compatibilityMode" w:uri="` + compatibilityURI + `" w:val="12"/></w:compat><w:themeFontLang w:val="" w:eastAsia="" w:bidi=""/></w:settings>`
	build := func(document, settings string) []byte {
		return packageZIPParts(t, []struct{ name, data string }{
			{"[Content_Types].xml", strings.Replace(typesXML, "</Types>", `<Override PartName="/word/layout.xml" ContentType="`+docxRelationshipTypes[officeRelationshipPrefix+"settings"]+`"/></Types>`, 1)},
			{"_rels/.rels", rootRelsXML}, {"word/document.xml", document}, {"word/layout.xml", settings},
			{"word/_rels/document.xml.rels", `<Relationships xmlns="` + relationshipsNS + `"><Relationship Id="layout" Type="` + officeRelationshipPrefix + `settings" Target="layout.xml"/></Relationships>`},
		})
	}
	strip := func(doc, settings string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(doc, settings)), &out); err != nil {
			t.Fatal(err)
		}
		if err := (Handler{}).Verify(testBudget(), bytes.NewReader(out.Bytes())); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	empty := strings.Replace(documentXML, "<w:r><w:t>Hello</w:t></w:r>", "", 1)
	if !bytes.Equal(strip(empty, raw), strip(empty, strings.Replace(raw, `<w:autoHyphenation w:val="true"/>`, "", 1))) {
		t.Fatal("inactive hyphenation survived an empty story")
	}
	changed := strings.NewReplacer("175", "100", "0709", "720").Replace(raw)
	if !bytes.Equal(strip(documentXML, raw), strip(documentXML, changed)) {
		t.Fatal("view settings or unused tab stop survived")
	}
	tab := strings.Replace(documentXML, "</w:t>", "</w:t><w:tab/>", 1)
	if bytes.Equal(strip(tab, raw), strip(tab, changed)) {
		t.Fatal("active tab stop lost")
	}
	bad := strings.Replace(raw, "<w:zoom", "<w:trackRevisions/><w:zoom", 1)
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(build(documentXML, bad)), io.Discard); err == nil {
		t.Fatal("unknown settings passed")
	}
}

func TestWriterExportPackage(t *testing.T) {
	f, err := os.Open("testdata/writer-text.docx")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := testBudget()
	main, _, err := InspectDOCXPackage(b, f)
	if err != nil || main != canonicalDocument {
		t.Fatalf("Writer package: main %q, error %v", main, err)
	}
	if b.Held() != 0 {
		t.Fatalf("package inspection retains %d bytes", b.Held())
	}
}

func TestWriterCorePropertiesRemoved(t *testing.T) {
	types := strings.Replace(typesXML, "</Types>", `<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`, 1)
	rels := strings.Replace(rootRelsXML, "</Relationships>", `<Relationship Id="props" Type="`+writerCoreProperties+`" Target="docProps/core.xml"/></Relationships>`, 1)
	input := packageZIPParts(t, []struct{ name, data string }{{"word/document.xml", documentXML}, {"[Content_Types].xml", types}, {"_rels/.rels", rels}, {"docProps/core.xml", `<cp:coreProperties xmlns:cp="` + coreNS + `"><cp:lastModifiedBy>private</cp:lastModifiedBy></cp:coreProperties>`}, {"word/_rels/document.xml.rels", documentRelsXML}})
	var clean, expected bytes.Buffer
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(input), &clean); err != nil {
		t.Fatal(err)
	}
	if err := (Handler{}).Strip(testBudget(), bytes.NewReader(packageZIPWithDocument(t, typesXML, rootRelsXML, documentXML)), &expected); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(clean.Bytes(), expected.Bytes()) {
		t.Fatal("Writer core properties changed canonical output")
	}
}
