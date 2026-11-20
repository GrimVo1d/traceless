package office

import (
	"strings"
	"testing"
)

func TestRelationshipPaths(t *testing.T) {
	for name, want := range map[string]string{
		"/_rels/.rels":                   "/",
		"/_rels/document.xml.rels":       "/document.xml",
		"/word/_rels/document.xml.rels":  "/word/document.xml",
		"/word/header/_rels/h1.xml.rels": "/word/header/h1.xml",
	} {
		got, err := RelationshipSource(name)
		if err != nil || got != want {
			t.Errorf("RelationshipSource(%q) = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"/word/document.xml.rels", "/word/_rels/.rels"} {
		if _, err := RelationshipSource(name); err == nil {
			t.Errorf("RelationshipSource(%q) succeeded", name)
		}
	}
	for _, tt := range []struct{ source, target, want string }{
		{"/", "word/document.xml", "/word/document.xml"},
		{"/document.xml", "media/image1.png", "/media/image1.png"},
		{"/word/document.xml", "media/image1.png", "/word/media/image1.png"},
		{"/word/header/h1.xml", "../media/image1.png", "/word/media/image1.png"},
		{"/", "/word/document.xml", "/word/document.xml"},
	} {
		got, err := ResolveTarget(tt.source, tt.target)
		if err != nil || got != tt.want {
			t.Errorf("ResolveTarget(%q, %q) = %q, %v", tt.source, tt.target, got, err)
		}
	}
	for _, target := range []string{"../secret.xml", "word/../../secret.xml", "word//document.xml", "word/%2e%2e/secret.xml", "http://example.org/x"} {
		if _, err := ResolveTarget("/", target); err == nil {
			t.Errorf("ResolveTarget(%q) succeeded", target)
		}
	}
	if _, err := ResolveTarget("/document.xml", "../secret.xml"); err == nil {
		t.Error("root-level source can traverse above the package root")
	}
}

func TestValidateDOCX(t *testing.T) {
	b := testBudget()
	ct, err := ParseContentTypes(b, strings.NewReader(typesXML))
	if err != nil {
		t.Fatal(err)
	}
	defer ct.Release()
	rels, err := ParseRelationships(b, strings.NewReader(rootRelsXML))
	if err != nil {
		t.Fatal(err)
	}
	defer rels.Release()
	parts := map[string]bool{"/[Content_Types].xml": true, "/_rels/.rels": true, "/word/document.xml": true}
	main, err := ValidateDOCX(ct, parts, map[string]*Relationships{"/": rels})
	if err != nil || main != "/word/document.xml" {
		t.Fatalf("ValidateDOCX = %q, %v", main, err)
	}
	ct.Defaults["rels"] = "application/xml"
	if _, err := ValidateDOCX(ct, parts, map[string]*Relationships{"/": rels}); err == nil {
		t.Error("accepted a relationship part with the wrong content type")
	}
	ct.Defaults["rels"] = relationshipsContentType
	delete(parts, "/word/document.xml")
	if _, err := ValidateDOCX(ct, parts, map[string]*Relationships{"/": rels}); err == nil {
		t.Error("accepted a package without its main document")
	}
}

func TestValidateRootLevelDocumentRelationships(t *testing.T) {
	ct := &ContentTypes{
		Defaults:  map[string]string{"rels": relationshipsContentType},
		Overrides: map[string]string{"/document.xml": wordDocumentContentType},
	}
	parts := map[string]bool{
		"/[Content_Types].xml": true, "/_rels/.rels": true,
		"/document.xml": true, "/_rels/document.xml.rels": true,
	}
	rels := map[string]*Relationships{
		"/":             {Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: "document.xml"}}},
		"/document.xml": {},
	}
	if main, err := ValidateDOCX(ct, parts, rels); err != nil || main != "/document.xml" {
		t.Errorf("ValidateDOCX = %q, %v", main, err)
	}
}

func TestValidateDOCXRelationshipContentType(t *testing.T) {
	ct := &ContentTypes{
		Defaults: map[string]string{"rels": relationshipsContentType},
		Overrides: map[string]string{
			"/word/document.xml": wordDocumentContentType,
			"/word/styles.xml":   "application/xml",
		},
	}
	parts := map[string]bool{
		"/[Content_Types].xml": true, "/_rels/.rels": true,
		"/word/document.xml": true, "/word/_rels/document.xml.rels": true,
		"/word/styles.xml": true,
	}
	rels := map[string]*Relationships{
		"/":                  {Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: "word/document.xml"}}},
		"/word/document.xml": {Items: []Relationship{{ID: "rId2", Type: officeRelationshipPrefix + "styles", Target: "styles.xml"}}},
	}
	if _, err := ValidateDOCX(ct, parts, rels); err == nil {
		t.Error("accepted a style relationship to a non-style content type")
	}
	ct.Overrides["/word/styles.xml"] = docxRelationshipTypes[officeRelationshipPrefix+"styles"]
	if main, err := ValidateDOCX(ct, parts, rels); err != nil || main != "/word/document.xml" {
		t.Errorf("correct style relationship = %q, %v", main, err)
	}
	rels["/word/document.xml"].Items[0].Type = officeRelationshipPrefix + "unknown"
	if _, err := ValidateDOCX(ct, parts, rels); err == nil {
		t.Error("accepted an unknown relationship type")
	}
}
