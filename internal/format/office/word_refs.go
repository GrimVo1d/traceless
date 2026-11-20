package office

import (
	"encoding/xml"

	"traceless/internal/format"
)

const (
	wordprocessingNS      = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	drawingMainNS         = "http://schemas.openxmlformats.org/drawingml/2006/main"
	officeRelationshipsNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
)

type referenceKind struct {
	relType  string
	external bool
}

// wordReferenceKinds is intentionally small. A relationship attribute on an
// unrecognized element can refer to content the Word parser cannot rebuild.
var wordReferenceKinds = map[xml.Name]map[string]referenceKind{
	{Space: wordprocessingNS, Local: "hyperlink"}: {
		"id": {officeRelationshipPrefix + "hyperlink", true},
	},
	{Space: wordprocessingNS, Local: "headerReference"}: {
		"id": {officeRelationshipPrefix + "header", false},
	},
	{Space: wordprocessingNS, Local: "footerReference"}: {
		"id": {officeRelationshipPrefix + "footer", false},
	},
	{Space: drawingMainNS, Local: "blip"}: {
		"embed": {officeRelationshipPrefix + "image", false},
	},
}

// remapWordReferenceAttrs checks known relationship-bearing attributes and
// replaces their IDs using the owner's canonical relationship plan. It does
// not validate the rest of the XML element; the document-part parser must do
// that before emitting the element.
func remapWordReferenceAttrs(b *format.Budget, start xml.StartElement, plan *relationshipPlan) (xml.StartElement, error) {
	if err := b.Work(int64(len(start.Attr))); err != nil {
		return start, err
	}
	seen := false
	for i, attr := range start.Attr {
		if attr.Name.Space != officeRelationshipsNS {
			continue
		}
		kind, understood := wordReferenceKinds[start.Name][attr.Name.Local]
		if !understood {
			return start, unsupported("relationship attribute is not understood")
		}
		if seen {
			return start, malformed("duplicate relationship attribute")
		}
		seen = true
		if plan == nil {
			return start, malformed("relationship reference without a table")
		}
		rel, exists := plan.ByID[attr.Value]
		newID := plan.IDs[attr.Value]
		if !exists || newID == "" {
			return start, malformed("relationship reference has no target")
		}
		if rel.Type != kind.relType || rel.External != kind.external {
			return start, malformed("relationship reference has the wrong type")
		}
		start.Attr[i].Value = newID
	}
	return start, nil
}
