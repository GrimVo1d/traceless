package office

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"traceless/internal/format"
)

type sheetStyles struct {
	fonts, fills, borders, formats          []*deckNode
	used                                    map[string]int
	ids                                     map[string]int
	outputFonts, outputFills, outputFormats []string
}

func (x *book) loadTable(name, kind string) error {
	if kind == officeRelationshipPrefix+"sharedStrings" {
		if x.shared != nil {
			return malformed("duplicate shared strings")
		}
		root, err := x.tree(name, "sst")
		if err != nil {
			return err
		}
		x.shared = make([]string, len(root.children))
		for i, n := range root.children {
			if n.tag != "si" {
				return unsupported("shared string feature")
			}
			x.shared[i], err = xlText(n)
			if err != nil {
				return err
			}
		}
		return nil
	}
	root, err := x.tree(name, "styleSheet")
	if err != nil {
		return err
	}
	s := &x.styles
	if s.formats != nil {
		return malformed("duplicate styles")
	}
	for _, n := range root.children {
		switch n.tag {
		case "numFmts":
			for _, item := range n.children {
				id, err := xlIndex(item.attrs["numFmtId"], 65536)
				if err != nil || id < 164 {
					return unsupported("overridden number format")
				}
			}
		case "fonts":
			s.fonts = n.children
		case "fills":
			s.fills = n.children
		case "borders":
			s.borders = n.children
		case "cellXfs":
			s.formats = n.children
		}
	}
	if len(s.formats) == 0 {
		return malformed("empty cell format table")
	}
	return nil
}

const (
	xlFont    = `<font><name val="Calibri"/><sz val="11"/></font>`
	xlFill    = `<fill><patternFill patternType="none"/></fill>`
	xlDefault = `<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>`
)

var xlRGB = regexp.MustCompile(`^[0-9A-Fa-f]{8}$`)

func xlFontXML(n *deckNode) (string, error) {
	if n.tag != "font" || len(n.children) > 16 {
		return "", malformed("font record")
	}
	name, size := "Calibri", "11"
	extra := ""
	seen := map[string]bool{}
	for _, c := range n.children {
		if seen[c.tag] || len(c.children) > 0 {
			return "", malformed("ambiguous spreadsheet font")
		}
		seen[c.tag] = true
		val := c.attrs["val"]
		switch c.tag {
		case "name":
			switch val {
			case "Calibri", "Arial", "Times New Roman", "Aptos", "Verdana", "Courier New", "Cambria", "Tahoma":
				name = val
			default:
				return "", unsupported("unknown spreadsheet font")
			}
		case "sz":
			v, err := xlDimension(val, 409)
			if err != nil {
				return "", err
			}
			size = v
		case "b", "i", "strike":
			if val == "" || val == "1" || val == "true" {
				extra += "<" + c.tag + "/>"
			} else if !xlFalse(val) {
				return "", unsupported("font switch")
			}
		case "u":
			if val != "" && val != "single" {
				return "", unsupported("underline style")
			}
			extra += "<u/>"
		case "color":
			if c.attrs["theme"] == "1" && len(c.attrs) == 1 {
				continue
			}
			if !xlRGB.MatchString(c.attrs["rgb"]) || len(c.attrs) != 1 {
				return "", unsupported("font color")
			}
			extra += `<color rgb="` + strings.ToUpper(c.attrs["rgb"]) + `"/>`
		case "family", "scheme", "charset":
		default:
			return "", unsupported("font feature")
		}
		if len(extra) > 256 {
			return "", format.ErrLimit
		}
	}
	return `<font><name val="` + name + `"/><sz val="` + size + `"/>` + extra + "</font>", nil
}

func xlFillXML(n *deckNode) (string, error) {
	if n.tag != "fill" || !n.tags("patternFill") {
		return "", unsupported("cell fill")
	}
	pat := n.children[0]
	switch pat.attrs["patternType"] {
	case "", "none":
		return xlFill, nil
	case "solid":
		if len(pat.children) == 0 || pat.children[0].tag != "fgColor" {
			return "", unsupported("missing fill color")
		}
		color := pat.children[0].attrs["rgb"]
		if !xlRGB.MatchString(color) {
			return "", unsupported("theme fill")
		}
		return `<fill><patternFill patternType="solid"><fgColor rgb="` + strings.ToUpper(color) + `"/></patternFill></fill>`, nil
	}
	return "", unsupported("cell pattern")
}

func (s *sheetStyles) init() {
	if s.ids != nil {
		return
	}
	s.outputFonts = []string{xlFont}
	s.outputFills = []string{xlFill, `<fill><patternFill patternType="gray125"/></fill>`}
	s.outputFormats = []string{xlDefault}
	s.used = map[string]int{xlFont: 0, xlFill: 0, xlDefault: 0}
	s.ids = map[string]int{}
}

func (s *sheetStyles) intern(table *[]string, body string) int {
	if id, ok := s.used[body]; ok {
		return id
	}
	index := len(*table)
	*table = append(*table, body)
	s.used[body] = index
	return index
}

func xlZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func (s *sheetStyles) style(key string) (int, error) {
	s.init()
	key = xlZero(key)
	if len(s.formats) == 0 && key == "0" {
		return 0, nil
	}
	if id, ok := s.ids[key]; ok {
		return id, nil
	}
	i, err := xlIndex(key, len(s.formats))
	if err != nil {
		return 0, err
	}
	xf := s.formats[i]
	if xf.tag != "xf" || len(xf.children) != 0 || !xlFalse(xf.attrs["xfId"]) {
		return 0, unsupported("extended cell style")
	}
	num, e := xlIndex(xlZero(xf.attrs["numFmtId"]), 50)
	font, f := xlIndex(xlZero(xf.attrs["fontId"]), len(s.fonts))
	fill, g := xlIndex(xlZero(xf.attrs["fillId"]), len(s.fills))
	border, h := xlIndex(xlZero(xf.attrs["borderId"]), len(s.borders))
	if e != nil || f != nil || g != nil || h != nil {
		return 0, unsupported("custom or invalid cell format")
	}
	if len(s.borders[border].children) > 16 {
		return 0, unsupported("complex border")
	}
	for _, side := range s.borders[border].children {
		if side.attrs["style"] != "" {
			return 0, unsupported("cell borders")
		}
	}
	fontXML, err := xlFontXML(s.fonts[font])
	if err != nil {
		return 0, err
	}
	fillXML, err := xlFillXML(s.fills[fill])
	if err != nil {
		return 0, err
	}
	formatXML := fmt.Sprintf(`<xf numFmtId="%d" fontId="%d" fillId="%d" borderId="0" xfId="0"/>`, num, s.intern(&s.outputFonts, fontXML), s.intern(&s.outputFills, fillXML))
	id := s.intern(&s.outputFormats, formatXML)
	s.ids[key] = id
	return id, nil
}

func (s *sheetStyles) output() string {
	s.init()
	table := func(name string, items []string) string {
		return "<" + name + ` count="` + strconv.Itoa(len(items)) + `">` + strings.Join(items, "") + "</" + name + ">"
	}
	return `<styleSheet xmlns="` + xlNS + `">` + table("fonts", s.outputFonts) + table("fills", s.outputFills) +
		`<borders count="1"><border/></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` + table("cellXfs", s.outputFormats) +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`
}
