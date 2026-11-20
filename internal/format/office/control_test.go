package office

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestContentTypesCanonicalization(t *testing.T) {
	input := `<Types xmlns="` + contentTypesNS + `"><Default Extension="rels" ContentType="` + relationshipsContentType + `"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="` + wordDocumentContentType + `"/><Override PartName="/word/styles.xml" ContentType="application/xml"/></Types>`
	parts := map[string]bool{
		"/[Content_Types].xml": true, "/_rels/.rels": true,
		"/word/document.xml": true, "/word/styles.xml": true,
	}
	b := testBudget()
	ct, err := ParseContentTypes(b, strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeContentTypes(&out, ct, parts); err != nil {
		t.Fatal(err)
	}
	ct.Release()
	if strings.Contains(out.String(), `Extension="xml"`) || strings.Contains(out.String(), "<Default Extension=\"rels\" ContentType=\"application/xml") {
		t.Errorf("output retains input defaults: %s", out.String())
	}
	clean, err := ParseContentTypes(b, bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if clean.TypeOf("/word/styles.xml") != "application/xml" || clean.TypeOf("/word/document.xml") != wordDocumentContentType {
		t.Errorf("rebuilt content types changed effective types: %+v", clean)
	}
	var again bytes.Buffer
	if err := writeContentTypes(&again, clean, parts); err != nil {
		t.Fatal(err)
	}
	clean.Release()
	if !bytes.Equal(out.Bytes(), again.Bytes()) || b.Held() != 0 {
		t.Errorf("content type rebuild differs or leaks memory: held=%d", b.Held())
	}
}

func TestRelationshipSerializationRequiresCanonicalGraph(t *testing.T) {
	b := testBudget()
	rels, err := ParseRelationships(b, strings.NewReader(relsXML))
	if err != nil {
		t.Fatal(err)
	}
	defer rels.Release()
	if err := writeRelationships(io.Discard, "/word/document.xml", rels); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("noncanonical relationships = %v, want ErrUnsupported", err)
	}
	rels.Items = []Relationship{
		{ID: "rId1", Type: officeRelationshipPrefix + "hyperlink", Target: "https://example.org/?a=1&b=2", External: true},
		{ID: "rId2", Type: officeDocumentRelationship, Target: "/word/document.xml"},
	}
	var out bytes.Buffer
	if err := writeRelationships(&out, "/", rels); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "a=1&amp;b=2") {
		t.Errorf("external target was not XML escaped: %s", out.String())
	}
	clean, err := ParseRelationships(b, bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var again bytes.Buffer
	if err := writeRelationships(&again, "/", clean); err != nil {
		t.Fatal(err)
	}
	clean.Release()
	if !bytes.Equal(out.Bytes(), again.Bytes()) {
		t.Error("relationship serialization is not idempotent")
	}
	rels.Items[1].Target = "word/document.xml"
	if err := writeRelationships(io.Discard, "/", rels); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("target alias = %v, want ErrUnsupported", err)
	}
	rels.Items[1].Target = "/word/document.xml"
	rels.Items[1].ID = "secret"
	if err := writeRelationships(io.Discard, "/", rels); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("arbitrary ID = %v, want ErrUnsupported", err)
	}
}

func TestControlPartStillRefusesStripAndVerify(t *testing.T) {
	h := controlPart{name: "/[Content_Types].xml"}
	if err := h.Strip(testBudget(), strings.NewReader(typesXML), io.Discard); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("Strip = %v, want ErrUnsupported", err)
	}
	if err := h.Verify(testBudget(), strings.NewReader(typesXML)); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("Verify = %v, want ErrUnsupported", err)
	}
}
