package office

import (
	"encoding/xml"
	"errors"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestRemapWordReferenceAttrs(t *testing.T) {
	b := testBudget()
	selected := []Relationship{
		{ID: "head", Type: officeRelationshipPrefix + "header", Target: "header1.xml"},
		{ID: "foot", Type: officeRelationshipPrefix + "footer", Target: "footer1.xml"},
		{ID: "image", Type: officeRelationshipPrefix + "image", Target: "media/a.png"},
		{ID: "link", Type: officeRelationshipPrefix + "hyperlink", Target: "https://example.org/", External: true},
	}
	plan, err := planRelationships(b, "/word/document.xml", selected)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Release()
	for _, tt := range []struct {
		space, element, attr, old string
	}{
		{wordprocessingNS, "headerReference", "id", "head"},
		{wordprocessingNS, "footerReference", "id", "foot"},
		{wordprocessingNS, "hyperlink", "id", "link"},
		{drawingMainNS, "blip", "embed", "image"},
	} {
		start := xml.StartElement{
			Name: xml.Name{Space: tt.space, Local: tt.element},
			Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: tt.attr}, Value: tt.old}},
		}
		got, err := remapWordReferenceAttrs(b, start, plan)
		if err != nil || got.Attr[0].Value != plan.IDs[tt.old] {
			t.Errorf("%s: remapped %v, %v; want %q", tt.element, got.Attr, err, plan.IDs[tt.old])
		}
	}
}

func TestRemapWordReferenceFromRealXMLNamespace(t *testing.T) {
	b := testBudget()
	plan, err := planRelationships(b, "/word/document.xml", []Relationship{
		{ID: "oldHeader", Type: officeRelationshipPrefix + "header", Target: "header1.xml"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Release()
	d := xml.NewDecoder(strings.NewReader(`<w:headerReference xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:id="oldHeader" w:type="first"/>`))
	token, err := d.Token()
	if err != nil {
		t.Fatal(err)
	}
	start := token.(xml.StartElement)
	got, err := remapWordReferenceAttrs(b, start, plan)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, attr := range got.Attr {
		if attr.Name.Space == officeRelationshipsNS && attr.Name.Local == "id" {
			found = true
			if attr.Value != "rId1" {
				t.Errorf("r:id = %q, want rId1", attr.Value)
			}
		}
	}
	if !found {
		t.Error("decoded r:id attribute was not found")
	}
}

func TestRemapWordReferenceAttrsRefusesUnknownReferences(t *testing.T) {
	b := testBudget()
	plan, err := planRelationships(b, "/word/document.xml", []Relationship{
		{ID: "image", Type: officeRelationshipPrefix + "image", Target: "media/a.png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Release()
	for name, start := range map[string]xml.StartElement{
		"missing ID": {
			Name: xml.Name{Space: drawingMainNS, Local: "blip"},
			Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: "embed"}, Value: "absent"}},
		},
		"wrong type": {
			Name: xml.Name{Space: wordprocessingNS, Local: "hyperlink"},
			Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: "id"}, Value: "image"}},
		},
		"unknown element": {
			Name: xml.Name{Space: wordprocessingNS, Local: "altChunk"},
			Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: "id"}, Value: "image"}},
		},
		"linked image": {
			Name: xml.Name{Space: drawingMainNS, Local: "blip"},
			Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: "link"}, Value: "image"}},
		},
		"duplicate attribute": {
			Name: xml.Name{Space: drawingMainNS, Local: "blip"},
			Attr: []xml.Attr{
				{Name: xml.Name{Space: officeRelationshipsNS, Local: "embed"}, Value: "image"},
				{Name: xml.Name{Space: officeRelationshipsNS, Local: "embed"}, Value: "image"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := remapWordReferenceAttrs(b, start, plan); err == nil {
				t.Error("accepted invalid relationship reference")
			}
		})
	}
	start := xml.StartElement{
		Name: xml.Name{Space: wordprocessingNS, Local: "headerReference"},
		Attr: []xml.Attr{{Name: xml.Name{Space: officeRelationshipsNS, Local: "id"}, Value: "image"}},
	}
	if _, err := remapWordReferenceAttrs(b, start, nil); !errors.Is(err, format.ErrMalformed) {
		t.Errorf("missing relationship table = %v", err)
	}
}
