package office

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"io"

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

//go:embed word_numbering.xml
var stockNumbering []byte

//go:embed word_list_styles.xml
var listStyles []byte

//go:embed word_page_styles.xml
var pageStyles []byte

// These fragments come from the same fixed template. Only the original
// template or a complete, byte-identical reduced layout can use them.
var stockPageStyles = bytes.Replace(stockWordStyles, []byte("</w:styles>"), append(pageStyles, "</w:styles>"...), 1)
var stockListStyles = bytes.Replace(stockPageStyles, []byte("</w:styles>"), append(listStyles, "</w:styles>"...), 1)

//go:embed word_grid_style.xml
var gridStyle []byte

func withGrid(data []byte) []byte {
	return bytes.Replace(data, []byte("</w:styles>"), append(gridStyle, "</w:styles>"...), 1)
}

var gridVariants = [][]byte{withGrid(stockWordStyles), withGrid(stockPageStyles), withGrid(stockListStyles)}

func reducedStyles(data []byte) bool {
	for _, v := range gridVariants {
		if bytes.Equal(v, data) {
			return true
		}
	}
	return bytes.Equal(data, stockWordStyles) || bytes.Equal(data, stockPageStyles) || bytes.Equal(data, stockListStyles)
}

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
	return s != nil && (reducedStyles(s.Bytes()) || matchesLayout(s.Bytes(), stockWordHashes[canonicalStyles]))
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
		if !(name == canonicalStyles && reducedStyles(data) || name == canonicalNumbering && bytes.Equal(data, stockNumbering) || name == canonicalSettings && bytes.Equal(data, stockWordSettings) || matchesLayout(data, stockWordHashes[name])) {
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

func (d *docBuilder) wordTemplateOutput(out map[string]*format.Buffer, origins map[string]string, ct *ContentTypes, kept map[string]bool) error {
	b, p := d.b, d.p
	for _, name := range []string{canonicalStyles, canonicalSettings, canonicalFonts, stockTheme} {
		data := p.parts[name].Bytes()
		switch name {
		case canonicalStyles:
			data = stockWordStyles
			if d.choices.stockListUsed {
				data = stockListStyles
			} else if len(d.pages) > 0 {
				data = stockPageStyles
			}
			if d.choices.gridUsed {
				data = withGrid(data)
			}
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

func templateTokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	return wordTokens(b, r, func(token xml.Token) error {
		if t, ok := token.(xml.StartElement); ok && t.Name.Space == wordprocessingNS && (t.Name.Local == "document" || t.Name.Local == "hdr" || t.Name.Local == "ftr") {
			clean, err := withoutEditorHints(t)
			if err != nil {
				return err
			}
			return visit(clean)
		}
		return visit(token)
	})
}
