package office

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"io"
	"maps"
	"strconv"

	"traceless/internal/format"
)

// The python-docx stock template has fixed rendering defaults. Match the
// complete decompressed bytes before replacing them with reduced styles and
// settings. Unrecognized templates continue through the general parser.
var stockWordHashes = map[string]string{
	"/word/styles.xml":                "02d71a68ddb92c055e84526d6a9e45700be3872781ababf759241694bc30e384",
	"/word/stylesWithEffects.xml":     "463ae0928cf0d84775dbf8cf18d6c3029f6707c81bf590f6d6dd8757a5e93f15",
	"/word/settings.xml":              "51a0d348fe85965c66e4748a03c3c0d055d78455514f03cb121c334af7d73689",
	"/word/webSettings.xml":           "349d36de7434d09f86987ff671d8814964a0588c1e630c06e562cda7e75e9f95",
	"/word/fontTable.xml":             "79385fb7f60247507ecaffc292e9ebd52ea0657b8634f629ba6fccc54011d6bb",
	"/word/theme/theme1.xml":          "e3a8ab7db9ca7afca56f5f2820a56e8b660016c647773555b060b0a02ac76941",
	"/customXml/item1.xml":            "a86086ffc5d8e83ebd6c71a55d1d2efaa31b137977f5f3a752366e1023612144",
	"/customXml/_rels/item1.xml.rels": "1ca6c9a64edcebe24ee703a54403611b322d96da33371779e742d2d3f7ed7a6c",
	"/customXml/itemProps1.xml":       "c542307b13ec29a8b546217bb37936ab4822e044b265d2952985ec3d6afed24e",
	"/word/numbering.xml":             "70976f19cbcd896e51890859fe6ecb3467a5a7ad0c040160fedc5a1993cb09ce",
	"/docProps/thumbnail.jpeg":        "96367138dc44ce09bf2c8f0f8e49348a1478d2c5c0af69bbc2bbc38b63cdcead",
}

//go:embed word_defaults.xml
var stockWordStyles []byte

//go:embed word_settings.xml
var stockWordSettings []byte

const stockTheme = "/word/theme/theme1.xml"

var wordTemplateParts = map[string]string{
	canonicalStyles:               officeRelationshipPrefix + "styles",
	canonicalSettings:             officeRelationshipPrefix + "settings",
	canonicalFonts:                officeRelationshipPrefix + "fontTable",
	stockTheme:                    officeRelationshipPrefix + "theme",
	"/word/stylesWithEffects.xml": "http://schemas.microsoft.com/office/2007/relationships/stylesWithEffects",
	"/word/webSettings.xml":       officeRelationshipPrefix + "webSettings",
	"/word/numbering.xml":         officeRelationshipPrefix + "numbering",
	"/customXml/item1.xml":        officeRelationshipPrefix + "customXml",
}

func stockWordLayout(p *capturedPackage) bool {
	s := p.parts[canonicalStyles]
	return s != nil && (bytes.Equal(s.Bytes(), stockWordStyles) || matchesLayout(s.Bytes(), stockWordHashes[canonicalStyles]))
}

func checkWordTemplate(p *capturedPackage, allowed map[string]bool) error {
	if p.rels[p.main] == nil {
		return malformed("missing Word template relationships")
	}
	for _, rel := range p.rels[p.main].Items {
		if rel.External {
			continue
		}
		name, err := ResolveTarget(p.main, rel.Target)
		if err != nil {
			return err
		}
		kind, ok := wordTemplateParts[name]
		if !ok {
			for _, expected := range wordTemplateParts {
				if rel.Type == expected {
					return unsupported("additional template relationship")
				}
			}
			continue
		}
		if rel.Type != kind || allowed[name] {
			return unsupported("unexpected Word template relationship")
		}
		data := p.parts[name].Bytes()
		if !(name == canonicalStyles && bytes.Equal(data, stockWordStyles) || name == canonicalSettings && bytes.Equal(data, stockWordSettings) || matchesLayout(data, stockWordHashes[name])) {
			return unsupported("modified Word template part")
		}
		allowed[name] = true
	}
	for _, name := range []string{canonicalStyles, canonicalSettings, canonicalFonts, stockTheme} {
		if !allowed[name] {
			return unsupported("incomplete Word template")
		}
	}
	if allowed["/customXml/item1.xml"] {
		for _, name := range []string{"/customXml/_rels/item1.xml.rels", "/customXml/itemProps1.xml"} {
			part := p.parts[name]
			if part == nil || !matchesLayout(part.Bytes(), stockWordHashes[name]) {
				return unsupported("unknown bibliography data")
			}
			allowed[name] = true
		}
	}
	return nil
}

func wordTemplateOutput(b *format.Budget, p *capturedPackage, out map[string]*format.Buffer, origins map[string]string, ct *ContentTypes, kept map[string]bool) error {
	for _, name := range []string{canonicalStyles, canonicalSettings, canonicalFonts, stockTheme} {
		data := p.parts[name].Bytes()
		switch name {
		case canonicalStyles:
			data = stockWordStyles
		case canonicalSettings:
			data = stockWordSettings
		}
		ct.Overrides[name] = p.ct.TypeOf(name)
		kept[name] = true
		if origins != nil {
			origins[name] = name
		}
		if err := addOutputPart(b, out, name, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
			return err
		}
	}
	return nil
}

// templateTokens checks optional table hints against the actual rectangular
// grid. The supported default table style has no conditional formatting.
func templateTokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	var stack []string
	var drawingDepth int
	var widths []int
	var cell int
	seen := map[string]bool{}
	return wordTokens(b, r, func(tok xml.Token) error {
		// The inline image parser validates the complete DrawingML subtree.
		if drawingDepth > 0 {
			switch tok.(type) {
			case xml.StartElement:
				drawingDepth++
			case xml.EndElement:
				drawingDepth--
			}
			if drawingDepth > 0 {
				return visit(tok)
			}
		}
		parent := simpleParent(stack)
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Space != wordprocessingNS {
				return unsupported("unsupported template markup")
			}
			name := t.Name.Local
			if name == "drawing" {
				drawingDepth = 1
			}
			if name == "document" {
				v, e := withoutEditorHints(t)
				if e != nil {
					return e
				}
				tok = v
			}
			switch parent {
			case "tcPr":
				if name != "tcW" {
					return unsupported("unknown table cell property")
				}
			case "tblPr":
				if name != "tblW" && name != "tblLook" {
					return unsupported("unknown table property")
				}
			case "tblW", "tblLook", "tcW":
				return malformed("nested table property")
			}
			stack = append(stack, name)
			switch name {
			case "tbl":
				widths = nil
			case "gridCol":
				a, e := styleAttrs(t)
				if e != nil {
					return e
				}
				width, _ := strconv.Atoi(a["w"])
				widths = append(widths, width)
			case "tr":
				cell = 0
			case "tc":
				cell++
				seen = map[string]bool{}
			case "p":
				if parent == "tc" {
					seen["p"] = true
				}
			case "tblPr":
				seen = map[string]bool{}
			case "tblW", "tblLook", "tcPr", "tcW":
				if seen[name] {
					return malformed("duplicate table hint")
				}
				seen[name] = true
				a, e := styleAttrs(t)
				if e != nil {
					return e
				}
				switch name {
				case "tblW":
					if parent != "tblPr" || len(a) != 2 || a["type"] != "auto" || a["w"] != "0" {
						return unsupported("nondefault table width")
					}
				case "tblLook":
					if parent != "tblPr" || !maps.Equal(a, map[string]string{"firstColumn": "1", "firstRow": "1", "lastColumn": "0", "lastRow": "0", "noHBand": "0", "noVBand": "1", "val": "04A0"}) {
						return unsupported("unsupported table look")
					}
				case "tcPr":
					if parent != "tc" || len(a) != 0 || seen["p"] {
						return malformed("misplaced table cell properties")
					}
				case "tcW":
					if parent != "tcPr" || cell < 1 || cell > len(widths) || len(a) != 2 || a["type"] != "dxa" || a["w"] != strconv.Itoa(widths[cell-1]) {
						return unsupported("cell width differs from table grid")
					}
				}
				return nil
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			switch t.Name.Local {
			case "tblW", "tblLook", "tcPr", "tcW":
				return nil
			}
		case xml.CharData:
			if parent == "tcPr" || parent == "tblW" || parent == "tcW" || parent == "tblLook" {
				return onlyWhitespace(t)
			}
		}
		return visit(tok)
	})
}
