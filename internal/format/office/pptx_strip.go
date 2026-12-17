package office

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"traceless/internal/format"
)

// impressBlank contains the fixed master, layouts, theme and shape formatting
// of a one-slide Impress export. It has no document property parts. Build
// output from this reference, so no layout XML supplied by a file survives.
//
//go:embed impress-blank.pptx
var impressBlank []byte

const textSlide = "/ppt/slides/slide1.xml"

// maxTextSlideBytes bounds XML decoder tokens and comparison scratch space.
const maxTextSlideBytes = 64 << 10

func (h Presentation) strip(b *format.Budget, p *capturedPackage, w io.Writer) error {
	if !p.presentation {
		return unsupported("expected PPTX")
	}
	if officeDeck(p) {
		out, err := prepareOfficeDeck(b, p, h)
		if err != nil {
			return err
		}
		defer releaseParts(out)
		return writeOfficePackage(b, w, out)
	}
	ref, _, err := capturePackage(b, bytes.NewReader(impressBlank))
	if err != nil {
		return err
	}
	defer ref.Release()
	if err := prepareTextSlide(b, p, ref); err != nil {
		return err
	}
	return writeOfficePackage(b, w, ref.parts)
}

func prepareTextSlide(b *format.Budget, p, ref *capturedPackage) error {
	if err := checkTextPackage(p, ref); err != nil {
		return err
	}
	if err := b.Hold(8 * maxTextSlideBytes); err != nil {
		return err
	}
	defer b.Release(8 * maxTextSlideBytes)
	src, template := p.parts[textSlide].Bytes(), ref.parts[textSlide].Bytes()
	if len(src) > maxTextSlideBytes {
		return unsupported("slide exceeds text layout limit")
	}
	if err := wordTokens(b, bytes.NewReader(src), func(xml.Token) error { return nil }); err != nil {
		return err
	}
	slide, err := rebuildTextSlide(src, template)
	if err != nil {
		return err
	}
	ref.parts[textSlide].Release()
	return addOutputPart(b, ref.parts, textSlide, func(w io.Writer) error { _, err := io.WriteString(w, slide); return err })
}

func checkTextPackage(p, ref *capturedPackage) error {
	if p.main != ref.main {
		return unsupported("unrecognized presentation layout")
	}
	// Only property parts reached directly from the root may disappear. A
	// property relationship cannot mask a slide, theme or another used part.
	properties := make(map[string]bool)
	for _, r := range p.rels["/"].Items {
		if r.Type == officeDocumentRelationship {
			continue
		}
		switch r.Type {
		case standardCoreProperties, writerCoreProperties, officeRelationshipPrefix + "extended-properties", officeRelationshipPrefix + "custom-properties":
		default:
			return unsupported("unsupported presentation package relationship")
		}
		target, err := ResolveTarget("/", r.Target)
		if err != nil {
			return err
		}
		if ref.parts[target] != nil {
			return unsupported("property overlaps a presentation part")
		}
		root := xml.Name{Space: coreNS, Local: "coreProperties"}
		if r.Type == officeRelationshipPrefix+"extended-properties" {
			root = xml.Name{Space: propsBase + "extended-properties", Local: "Properties"}
		}
		if r.Type == officeRelationshipPrefix+"custom-properties" {
			root = xml.Name{Space: propsBase + "custom-properties", Local: "Properties"}
		}
		if !properties[target] {
			if err := inspectOfficeXML(p.budget, bytes.NewReader(p.parts[target].Bytes()), root, &format.Report{}); err != nil {
				return err
			}
		}
		properties[target] = true
	}
	for n := range p.parts {
		if ref.parts[n] == nil && !properties[n] {
			return unsupported("additional presentation parts require an unsupported feature")
		}
	}
	for n, v := range ref.parts {
		part := p.parts[n]
		if part == nil || p.ct.TypeOf(n) != ref.ct.TypeOf(n) {
			return unsupported("presentation layout part missing or of another type")
		}
		switch n {
		case canonicalTypes, canonicalRootRels, textSlide:
			continue
		}
		if !bytes.Equal(part.Bytes(), v.Bytes()) {
			return unsupported("presentation uses a different master, layout or slide structure")
		}
	}
	return nil
}

// slideToken skips source formatting and comments between elements. Text
// inside a:t is consumed separately so whitespace there stays significant.
func slideToken(d *xml.Decoder) (xml.Token, error) {
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch v := t.(type) {
		case xml.CharData:
			if len(bytes.Trim(v, " \t\n\r")) == 0 {
				continue
			}
		case xml.Comment:
			continue
		}
		return t, nil
	}
}

func rebuildTextSlide(src, template []byte) (string, error) {
	// The main XML guard must run before encoding/xml builds a namespace stack.
	// This token comparison bounds depth independently: divergence ends the scan.
	in, ref := xml.NewDecoder(bytes.NewReader(src)), xml.NewDecoder(bytes.NewReader(template))
	var text string
	firstID := ""
	var box [4]int
	for {
		want, err := slideToken(ref)
		got, e := slideToken(in)
		if errors.Is(err, io.EOF) && errors.Is(e, io.EOF) {
			break
		}
		if err != nil || e != nil {
			return "", malformed("incomplete or additional slide XML")
		}
		switch v := want.(type) {
		case xml.StartElement:
			x, ok := got.(xml.StartElement)
			if !ok || x.Name != v.Name {
				return "", unsupported("slide uses another shape or layout")
			}
			switch {
			case v.Name == (xml.Name{Space: pptNS, Local: "cNvPr"}):
				a, e := attributes(x)
				if e != nil {
					return "", e
				}
				if _, ok := a["name"]; !ok {
					return "", malformed("missing shape name")
				}
				id, e := strconv.ParseUint(a["id"], 10, 32)
				if e != nil || id == 0 {
					return "", malformed("invalid shape ID")
				}
				key := strconv.FormatUint(id, 10)
				if key == firstID {
					return "", malformed("duplicate shape ID")
				}
				if firstID == "" {
					firstID = key
				}
				for k := range a {
					if k != "id" && k != "name" && k != "descr" && k != "title" {
						return "", unsupported("unsupported shape property")
					}
				}
			case v.Name.Space == drawingMainNS && (v.Name.Local == "off" || v.Name.Local == "ext") && v.Attr[0].Value != "0":
				if len(x.Attr) != 2 {
					return "", unsupported("unsupported shape geometry")
				}
				for i, attr := range x.Attr {
					if attr.Name != v.Attr[i].Name {
						return "", unsupported("unsupported shape coordinate")
					}
					n, e := strconv.ParseUint(attr.Value, 10, 24)
					if e != nil {
						return "", unsupported("invalid shape coordinate")
					}
					index := i
					if v.Name.Local == "ext" {
						index += 2
					}
					box[index] = int(n)
				}
			default:
				if !slices.Equal(x.Attr, v.Attr) {
					return "", unsupported("unsupported slide formatting")
				}
			}
			if v.Name == (xml.Name{Space: drawingMainNS, Local: "t"}) {
				_, err := ref.Token()
				if err != nil {
					return "", err
				}
				data, err := in.Token()
				if err != nil {
					return "", malformed("invalid slide text")
				}
				t, ok := data.(xml.CharData)
				if !ok || !fitsTextBox(t, box) {
					return "", unsupported("text or box outside the supported visible layout")
				}
				var escaped bytes.Buffer
				if err := xml.EscapeText(&escaped, t); err != nil {
					return "", err
				}
				text = escaped.String()
				end, e := in.Token()
				if e != nil || end != v.End() {
					return "", unsupported("fragmented slide text")
				}
				if _, err := ref.Token(); err != nil {
					return "", err
				}
			}
		case xml.EndElement:
			x, ok := got.(xml.EndElement)
			if !ok || x.Name != v.Name {
				return "", unsupported("unexpected slide content")
			}
		case xml.ProcInst:
			x, ok := got.(xml.ProcInst)
			if !ok || x.Target != v.Target || !bytes.Equal(x.Inst, v.Inst) {
				return "", unsupported("unsupported slide XML declaration")
			}
		default:
			return "", unsupported("unexpected slide XML")
		}
	}
	// A single pass substitutes only the trusted template's placeholders.
	replacer := strings.NewReplacer(`x="720000" y="720000"`, `x="`+strconv.Itoa(box[0])+`" y="`+strconv.Itoa(box[1])+`"`,
		`cx="7200000" cy="1440000"`, `cx="`+strconv.Itoa(box[2])+`" cy="`+strconv.Itoa(box[3])+`"`,
		">Text<", ">"+text+"<")
	return replacer.Replace(string(template)), nil
}

func fitsTextBox(text []byte, box [4]int) bool {
	// The fixed layout uses 18 pt DejaVu Sans. Reserve 24 pt per ASCII
	// character, the template's inner margins and one full line of height.
	if len(text) == 0 || len(text) > 64 || text[0] == ' ' || text[len(text)-1] == ' ' || bytes.Contains(text, []byte("  ")) {
		return false
	}
	for _, c := range text {
		if c < 32 || c > 126 {
			return false
		}
	}
	return box[0]+box[2] <= 10080625 && box[1]+box[3] <= 5670550 && box[2] >= 180000+len(text)*304800 && box[3] >= 600000
}
