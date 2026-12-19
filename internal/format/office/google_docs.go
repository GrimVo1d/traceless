package office

import (
	"encoding/xml"
	"io"

	"traceless/internal/format"
)

// These are fixed Google Docs layout resources only. Never fingerprint the
// main story, relationships, ZIP entries or user properties. A change to any
// resource sends the package back through the general layout parsers.
var docsDefaults = map[string]string{
	stockTheme:         "b2295d3198893d2c03f5e584c749a15751b798aefdcd9bee2889f13903d68cb2",
	canonicalStyles:    "0ef31b53a7e9ea9fc08dcb7948023d88d53dd4109bfbd3225793ab60f1517392",
	canonicalSettings:  "26f2853fde05b88d4b0a9da0bb016d56a896901f60c9272dddf33c3f3fa61e4a",
	canonicalFonts:     "737a2c4505c65fcb20fe02f634fd01b6f57f2990fafa86fdb4b5d5cb5a87abe5",
	canonicalNumbering: "d2a3e08465525eee874ea10d780540816951a37b115e90f1cd56aefdd76adc2e",
}

func (d *docBuilder) docsLayout() bool {
	if d.docRels == nil || len(d.docRels.Items) != len(docsDefaults) {
		return false
	}
	seen := map[string]bool{}
	for _, rel := range d.docRels.Items {
		name, err := ResolveTarget(d.p.main, rel.Target)
		if err != nil || rel.External || seen[name] || docsDefaults[name] == "" || wordTemplateParts[name] != rel.Type {
			return false
		}
		seen[name] = true
	}
	for name, digest := range docsDefaults {
		if part := d.p.parts[name]; part == nil || !matchesLayout(part.Bytes(), digest) {
			return false
		}
	}
	return true
}

// No numbering definitions or font substitution hints are active in this
// template. Rebuild the effective normal style and compatibility mode.
func (d *docBuilder) useDocsLayout() {
	d.choices.writer = &writerLayout{docs: true, defaults: map[string]string{
		"rPr/rFonts":         ` w:ascii="Arial" w:hAnsi="Arial"`,
		"rPr/sz":             ` w:val="22"`,
		"spacing/w:line":     ` w:line="276"`,
		"spacing/w:lineRule": ` w:lineRule="auto"`,
	}}
	d.settings = &wordSettings{compatibility: "15", tabStop: "720"}
	for _, rel := range d.docRels.Items {
		name, _ := ResolveTarget(d.p.main, rel.Target)
		d.allowed[name] = true
		switch name {
		case canonicalStyles:
			d.styleSource, d.styleID = name, rel.ID
		case canonicalSettings:
			d.settingsSource, d.settingsID = name, rel.ID
		}
	}
}

// Adapt only default export hints. All body content still passes through
// the ordinary layout and story validators.
func docsTokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	var stack []string
	var skip string
	var mark int
	var sections int
	var paragraphMark, direction bool
	return wordTokens(b, r, func(tok xml.Token) error {
		if skip != "" {
			end, ok := tok.(xml.EndElement)
			if !ok || end.Name.Local != skip {
				return malformed("nonempty export hint")
			}
			skip = ""
			return nil
		}
		parent := simpleParent(stack)
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Space != wordprocessingNS {
				return unsupported("foreign export markup")
			}
			name := t.Name.Local
			if mark != 0 {
				v, err := oneWordAttr(t, "val")
				if err != nil || !(mark == 1 && name == "spacing" && v == "0" || mark == 2 && name == "highlight" && v == "black") {
					return unsupported("unknown paragraph mark formatting")
				}
				mark++
				skip = name
				return nil
			}
			switch {
			case name == "pPr":
				paragraphMark = false
			case parent == "r" && name == "rPr":
				direction = false
			case parent == "pPr" && name == "rPr":
				if paragraphMark || len(t.Attr) != 0 {
					return unsupported("paragraph mark attributes")
				}
				paragraphMark = true
				mark = 1
				return nil
			case parent == "rPr" && name == "rtl":
				v, err := oneWordAttr(t, "val")
				if err != nil || v != "0" || direction {
					return unsupported("unsupported direction override")
				}
				direction = true
				skip = name
				return nil
			case name == "sectPr":
				sections++
				if parent != "body" || sections > 1 {
					return unsupported("multiple export sections")
				}
			case parent == "sectPr" && name == "pgNumType":
				v, err := oneWordAttr(t, "start")
				if err != nil || v != "1" {
					return unsupported("nondefault page start")
				}
				t.Attr = []xml.Attr{{Name: xml.Name{Space: wordprocessingNS, Local: "fmt"}, Value: "decimal"}}
				tok = t
			case parent == "sectPr" && name == "pgMar":
				a, err := styleAttrs(t)
				if err != nil {
					return err
				}
				if _, ok := a["gutter"]; !ok {
					t.Attr = append(t.Attr, xml.Attr{Name: xml.Name{Space: wordprocessingNS, Local: "gutter"}, Value: "0"})
					tok = t
				}
			}
			stack = append(stack, name)
		case xml.EndElement:
			if mark != 0 {
				if mark != 3 || t.Name.Local != "rPr" {
					return malformed("incomplete paragraph mark")
				}
				mark = 0
				return nil
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if mark != 0 {
				return onlyWhitespace(t)
			}
		}
		return visit(tok)
	})
}
