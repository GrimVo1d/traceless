package office

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"traceless/internal/format"
	"traceless/internal/format/jpeg"
	"traceless/internal/format/png"
)

// HiddenSlideField identifies slides excluded from the slide show.
const HiddenSlideField = "Hidden slides"

const (
	pptType   = "application/vnd.openxmlformats-officedocument.presentationml."
	pptMain   = pptType + "presentation.main+xml"
	pptNS     = "http://schemas.openxmlformats.org/presentationml/2006/main"
	coreNS    = "http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
	propsBase = "http://schemas.openxmlformats.org/officeDocument/2006/"
	// maxPropertyText bounds each metadata field retained in the report.
	maxPropertyText = 1024
)

var pptRoots = map[string]string{
	"presentation.main": "presentation",
	"slide":             "sld",
	"slideMaster":       "sldMaster",
	"slideLayout":       "sldLayout",
	"notesSlide":        "notes",
	"notesMaster":       "notesMaster",
	"handoutMaster":     "handoutMaster",
	"comments":          "cmLst",
	"commentAuthors":    "cmAuthorLst",
	"presProps":         "presentationPr",
	"viewProps":         "viewPr",
}

var presentationAnnotations = map[string]string{
	"notes":       "Notes slide part",
	"cmLst":       "Slide comments part",
	"cmAuthorLst": "Comment authors part",
}

var pptRelationshipTypes = func() map[string]string {
	m := map[string]string{officeDocumentRelationship: pptMain}
	for _, k := range []string{"theme", "image", "extended-properties", "custom-properties"} {
		m[officeRelationshipPrefix+k] = docxRelationshipTypes[officeRelationshipPrefix+k]
	}
	for _, k := range []string{standardCoreProperties, writerCoreProperties} {
		m[k] = docxRelationshipTypes[k]
	}
	for k := range pptRoots {
		if k != "presentation.main" {
			m[officeRelationshipPrefix+k] = pptType + k + "+xml"
		}
	}
	m[officeRelationshipPrefix+"tableStyles"] = "application/vnd.openxmlformats-officedocument.presentationml.tableStyles+xml"
	m["http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail"] = "image/*"
	m[officeRelationshipPrefix+"printerSettings"] = printerType
	return m
}()

// Presentation identifies a validated presentation package for the CLI.
type Presentation struct{ Notes, Comments, Hidden Decision }

// Name identifies the presentation format in inspection results.
func (Presentation) Name() string { return "PPTX" }

// Match always defers identification to the OPC graph.
func (Presentation) Match([]byte) bool { return false }

// Inspect reports package properties and scans supported embedded images.
func (Presentation) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	p, fields, err := capturePackage(b, r)
	if err != nil {
		return nil, err
	}
	defer p.Release()
	if !p.presentation {
		return nil, unsupported("expected a presentation")
	}
	return inspectPresentation(b, p, fields)
}

// Strip rebuilds a supported single-slide text layout.
func (h Presentation) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	p, _, err := capturePackage(b, r)
	if err != nil {
		return err
	}
	defer p.Release()
	return h.strip(b, p, w)
}

// Verify compares the supplied package with its canonical rebuild.
func (h Presentation) Verify(b *format.Budget, r io.Reader) error {
	return verifyOfficeBytes(b, r, h.Strip)
}

func inspectPresentation(b *format.Budget, p *capturedPackage, archive []format.Field) ([]format.Field, error) {
	report := format.Report{Unit: "parts"}
	out, release, err := inspectionDeck(b, p)
	switch {
	case errors.Is(err, format.ErrUnsupported):
		report.Add(format.Field{Name: "Inspection scope", Value: "Document properties, notes and classic comment parts, external hyperlinks, PNG/JPEG metadata and ZIP fields. Slide and theme contents are outside this inspection."}, false, 0)
	case err != nil:
		return nil, err
	default:
		defer release()
		for n, v := range out {
			if strings.HasPrefix(n, "/ppt/slides/") && bytes.HasPrefix(v.Bytes(), []byte("<p:sld"+deckNamespaces+` show="0">`)) {
				report.Add(format.Field{Name: HiddenSlideField, Value: "present"}, false, 0)
				break
			}
		}
		for _, c := range []struct{ kind, label string }{{"notesSlide", NotesField}, {"comments", CommentField}} {
			for n := range p.parts {
				if p.ct.TypeOf(n) == pptType+c.kind+"+xml" {
					report.Add(format.Field{Name: c.label, Value: "present"}, false, 0)
					break
				}
			}
		}
		for _, n := range sortedPartsBuffers(p.parts) {
			part := out[n]
			if part == nil {
				report.Add(format.Field{Name: "Removed PPTX part", Value: n}, false, 0)
			} else if !bytes.Equal(p.parts[n].Bytes(), part.Bytes()) {
				report.Add(format.Field{Name: "Rebuilt PPTX part", Value: n}, false, 0)
			}
		}
	}

	names := sortedPartsBuffers(p.parts)
	for _, name := range names {
		if name == canonicalTypes || strings.HasSuffix(name, ".rels") {
			continue
		}
		typ := p.ct.TypeOf(name)
		data := bytes.NewReader(p.parts[name].Bytes())
		var root xml.Name
		switch typ {
		case docxRelationshipTypes[standardCoreProperties]:
			root = xml.Name{Space: coreNS, Local: "coreProperties"}
		case docxRelationshipTypes[officeRelationshipPrefix+"custom-properties"]:
			root = xml.Name{Space: propsBase + "custom-properties", Local: "Properties"}
		case docxRelationshipTypes[officeRelationshipPrefix+"extended-properties"]:
			root = xml.Name{Space: propsBase + "extended-properties", Local: "Properties"}
		case docxRelationshipTypes[officeRelationshipPrefix+"theme"]:
			root = xml.Name{Space: drawingMainNS, Local: "theme"}
		case pptRelationshipTypes[officeRelationshipPrefix+"tableStyles"]:
			root = xml.Name{Space: drawingMainNS, Local: "tblStyleLst"}
		case printerType:
			if !matchesLayout(p.parts[name].Bytes(), officeLayoutHashes[printerPart]) {
				return nil, unsupported("unsupported printer settings")
			}
			report.Add(format.Field{Name: "Printer settings", Value: name}, false, 0)
			continue
		case "image/png", "image/jpeg":
			if typ == "image/jpeg" && matchesLayout(p.parts[name].Bytes(), defaultPreviewHash) {
				report.Add(format.Field{Name: "Stock Office preview image", Value: name}, false, 0)
				continue
			}
			if err := inspectEmbeddedImage(b, data, typ, &report); err != nil {
				return nil, err
			}
			continue
		default:
			local := pptRoots[strings.TrimSuffix(strings.TrimPrefix(typ, pptType), "+xml")]
			if local == "" || !strings.HasPrefix(typ, pptType) || !strings.HasSuffix(typ, "+xml") {
				return nil, unsupported("unsupported presentation part type")
			}
			root = xml.Name{Space: pptNS, Local: local}
			if label := presentationAnnotations[local]; label != "" {
				report.Add(format.Field{Name: label, Value: name}, false, 0)
			}
		}
		if err := inspectOfficeXML(b, data, root, &report); err != nil {
			return nil, err
		}
	}
	for _, source := range names {
		if !strings.HasSuffix(source, ".rels") {
			continue
		}
		part, _ := RelationshipSource(source)
		for _, rel := range p.rels[part].Items {
			if rel.External {
				report.Add(format.Field{Name: "External hyperlink", Value: rel.Target}, false, 0)
			}
		}
	}
	for _, f := range archive {
		report.Add(f, false, 0)
	}
	return report.Result(), nil
}

func inspectOfficeXML(b *format.Budget, r io.Reader, root xml.Name, report *format.Report) error {
	depth := 0
	var label string
	var value strings.Builder
	truncated := false
	hasTypedValue := false
	structured := false
	custom := root.Space == propsBase+"custom-properties"
	properties := custom || root.Space == coreNS || root.Space == propsBase+"extended-properties"
	return wordTokens(b, r, func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 && t.Name != root {
				return malformed("incorrect Office XML root")
			}
			if properties {
				for _, attr := range t.Attr {
					if attr.Name.Space == "xmlns" || attr.Name == (xml.Name{Local: "xmlns"}) {
						continue
					}
					if len(attr.Name.Local) > maxPropertyText {
						return unsupported("property attribute name too long")
					}
					report.Add(format.Field{Name: "Property attribute: " + attr.Name.Local, Value: propertyAttributeValue(attr.Value)}, false, 0)
				}
			}
			if depth == 2 {
				var err error
				label, err = propertyLabel(root, t)
				if err != nil {
					return err
				}
				if len(label) > maxPropertyText {
					return unsupported("property name too long")
				}
			}
			if root.Space == propsBase+"extended-properties" && depth > 2 {
				structured = true
			}
			if custom && depth >= 3 && (depth != 3 || hasTypedValue || t.Name.Space != propsBase+"docPropsVTypes" || !scalarProperty(t.Name.Local)) {
				return unsupported("unsupported custom property value")
			}
			if custom && depth == 3 {
				hasTypedValue = true
			}
			if depth > 2 && root.Space == coreNS {
				return unsupported("nested core property")
			}
		case xml.Comment:
			if properties {
				return unsupported("XML comment in Office properties")
			}
		case xml.CharData:
			if (properties && depth == 1 || custom && depth == 2) && len(bytes.TrimSpace(t)) != 0 {
				return malformed("text outside Office property value")
			}
			if label != "" && !report.Full() && !structured && !truncated && (!custom || depth == 3) {
				n := min(len(t), maxPropertyText-value.Len())
				if n < len(t) {
					truncated = true
					for n > 0 && !utf8.RuneStart(t[n]) {
						n--
					}
				}
				value.Write(t[:n])
			}
		case xml.EndElement:
			if depth == 2 && label != "" {
				if custom && !hasTypedValue {
					return malformed("missing custom property value")
				}
				if structured {
					value.Reset()
					value.WriteString("(structured value)")
				} else if truncated {
					value.WriteString("…")
				}
				report.Add(format.Field{Name: strings.Clone(label), Value: value.String()}, false, 0)
				label = ""
				value.Reset()
				truncated = false
				hasTypedValue = false
				structured = false
			}
			depth--
		}
		return nil
	})
}

// scalarProperty lists simple custom-property variants with a text value.
func scalarProperty(local string) bool {
	switch local {
	case "lpstr", "lpwstr", "bstr", "bool", "i1", "i2", "i4", "i8", "int", "ui1", "ui2", "ui4", "ui8", "uint", "r4", "r8", "decimal", "date", "filetime", "cy", "error", "clsid":
		return true
	}
	return false
}

func propertyLabel(root xml.Name, t xml.StartElement) (string, error) {
	switch root.Space {
	case coreNS:
		switch t.Name.Space {
		case coreNS, "http://purl.org/dc/elements/1.1/", "http://purl.org/dc/terms/":
			return "Core property: " + t.Name.Local, nil
		default:
			return "", unsupported("unknown core property namespace")
		}
	case propsBase + "extended-properties":
		if t.Name.Space != root.Space {
			return "", unsupported("unknown extended property namespace")
		}
		return "Extended property: " + t.Name.Local, nil
	case propsBase + "custom-properties":
		if t.Name != (xml.Name{Space: root.Space, Local: "property"}) {
			return "", unsupported("unknown custom property element")
		}
		a, err := attributes(t)
		if err != nil {
			return "", err
		}
		if a["name"] == "" {
			return "", malformed("unnamed custom property")
		}
		return "Custom property: " + a["name"], nil
	}
	return "", nil
}

func propertyAttributeValue(s string) string {
	if len(s) <= maxPropertyText {
		return strings.Clone(s)
	}
	n := maxPropertyText
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func inspectionDeck(b *format.Budget, p *capturedPackage) (map[string]*format.Buffer, func(), error) {
	if officeDeck(p) {
		out, err := prepareOfficeDeck(b, p, Presentation{Notes: Keep, Comments: Keep, Hidden: Keep})
		return out, func() { releaseParts(out) }, err
	}
	ref, _, err := capturePackage(b, bytes.NewReader(impressBlank))
	if err != nil {
		return nil, nil, err
	}
	if err = prepareTextSlide(b, p, ref); err != nil {
		ref.Release()
		return nil, nil, err
	}
	return ref.parts, ref.Release, nil
}

func inspectEmbeddedImage(b *format.Budget, data io.Reader, typ string, report *format.Report) error {
	var h format.Handler = png.Handler{}
	if typ == "image/jpeg" {
		h = jpeg.Handler{}
	}
	leave, err := b.Enter()
	if err != nil {
		return err
	}
	fields, err := h.Inspect(b, data)
	leave()
	if err != nil {
		return err
	}
	for _, f := range fields {
		report.Add(format.Field{Name: "Embedded " + h.Name() + ": " + f.Name, Value: f.Value}, false, 0)
	}
	return nil
}
