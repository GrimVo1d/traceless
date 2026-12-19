package office

import (
	"bytes"
	"encoding/xml"
	"strings"

	"traceless/internal/format"
	"traceless/internal/format/jpeg"
	"traceless/internal/format/png"
)

func inspectWordProperties(b *format.Budget, p *capturedPackage, report *format.Report) error {
	for _, name := range sortedPartsBuffers(p.parts) {
		var root xml.Name
		switch p.ct.TypeOf(name) {
		case docxRelationshipTypes[standardCoreProperties]:
			root = xml.Name{Space: coreNS, Local: "coreProperties"}
		case docxRelationshipTypes[officeRelationshipPrefix+"extended-properties"]:
			root = xml.Name{Space: propsBase + "extended-properties", Local: "Properties"}
		case docxRelationshipTypes[officeRelationshipPrefix+"custom-properties"]:
			root = xml.Name{Space: propsBase + "custom-properties", Local: "Properties"}
		default:
			continue
		}
		if err := inspectOfficeXML(b, bytes.NewReader(p.parts[name].Bytes()), root, report); err != nil {
			return err
		}
	}
	return nil
}

// inspectWordPackage reports findings only. The restricted report cannot be
// used as evidence of cleanup or to supply decisions for the Word rebuilder.
func inspectWordPackage(b *format.Budget, p *capturedPackage, archive []format.Field, cause error) ([]format.Field, error) {
	report := format.Report{Unit: "parts"}
	report.Add(format.Field{Name: "Inspection scope", Value: "Partial DOCX inspection. Cleanup unavailable. " + propertyAttributeValue(cause.Error())}, false, 0)
	if err := inspectWordProperties(b, p, &report); err != nil {
		return nil, err
	}
	for _, name := range sortedPartsBuffers(p.parts) {
		data := p.parts[name].Bytes()
		typ := p.ct.TypeOf(name)
		switch {
		case name == canonicalTypes:
			continue
		case strings.HasSuffix(name, ".rels"):
			src, err := RelationshipSource(name)
			if err != nil {
				return nil, err
			}
			for _, r := range p.rels[src].Items {
				if r.External {
					report.Add(format.Field{Name: "External hyperlink", Value: r.Target}, false, 0)
				}
			}
		case typ == "image/jpeg" || typ == "image/png":
			var h format.Handler = jpeg.Handler{}
			if typ == "image/png" {
				h = png.Handler{}
			}
			leave, err := b.Enter()
			if err != nil {
				return nil, err
			}
			fields, err := h.Inspect(b, bytes.NewReader(data))
			leave()
			if err != nil {
				return nil, err
			}
			for _, f := range fields {
				report.Add(format.Field{Name: "Embedded " + h.Name() + ": " + f.Name, Value: f.Value}, false, 0)
			}
		case typ == docxRelationshipTypes[standardCoreProperties] || typ == docxRelationshipTypes[officeRelationshipPrefix+"extended-properties"] || typ == docxRelationshipTypes[officeRelationshipPrefix+"custom-properties"]:
			continue
		case typ == "application/xml" || strings.HasSuffix(typ, "+xml"):
			if err := scanWordPart(b, data, name == p.main, &report); err != nil {
				return nil, err
			}
			if name != p.main {
				report.Add(format.Field{Name: "Additional XML part", Value: propertyAttributeValue(name)}, false, 0)
			}
		default:
			return nil, unsupported("uninspectable DOCX part")
		}
	}
	for _, f := range archive {
		report.Add(f, false, 0)
	}
	return report.Result(), nil
}

func scanWordPart(b *format.Budget, data []byte, main bool, report *format.Report) error {
	depth := 0
	body := false
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if main && depth == 1 && t.Name != (xml.Name{Space: wordprocessingNS, Local: "document"}) {
				return malformed("unexpected Word document root")
			}
			if main && depth == 2 && t.Name == (xml.Name{Space: wordprocessingNS, Local: "body"}) {
				if body {
					return malformed("duplicate document body")
				}
				body = true
			}
			if t.Name.Space != wordprocessingNS {
				return nil
			}
			switch t.Name.Local {
			case "vanish", "webHidden", "specVanish":
				report.Add(format.Field{Name: "Hidden formatting", Value: "present"}, false, 0)
			case "comment", "ins", "del", "moveFrom", "moveTo", "rPrChange", "pPrChange":
				report.Add(format.Field{Name: "Review markup: " + t.Name.Local, Value: "present"}, false, 0)
				for _, a := range t.Attr {
					if a.Name.Space == wordprocessingNS && (a.Name.Local == "author" || a.Name.Local == "date" || a.Name.Local == "initials") {
						report.Add(format.Field{Name: "Review " + a.Name.Local, Value: propertyAttributeValue(a.Value)}, false, 0)
					}
				}
			}
		case xml.EndElement:
			depth--
		}
		return nil
	})
	if err != nil {
		return err
	}
	if main && !body {
		return malformed("missing document body")
	}
	return nil
}
