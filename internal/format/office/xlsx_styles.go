package office

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"traceless/internal/format"
)

type sheetStyles struct {
	hyperlink                            string
	custom                               map[int]string
	dxfs                                 []*deckNode
	outputBorders, outputDXF, outputNums []string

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
		case "dxfs":
			s.dxfs = n.children
		case "numFmts":
			s.custom = map[int]string{}
			for _, item := range n.children {
				id, err := xlIndex(item.attrs["numFmtId"], 65536)
				if err != nil || id < 164 || s.custom[id] != "" {
					return unsupported("overridden number format")
				}
				s.custom[id] = item.attrs["formatCode"]
			}
		case "fonts":
			s.fonts = n.children
		case "fills":
			s.fills = n.children
		case "borders":
			s.borders = n.children
		case "cellStyles":
			for _, item := range n.children {
				if item.tag == "cellStyle" && item.attrs["builtinId"] == "8" {
					s.hyperlink = item.attrs["xfId"]
				}
			}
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
			if c.attrs["theme"] == "10" && len(c.attrs) == 1 {
				extra += `<color rgb="FF0563C1"/>`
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
	s.outputBorders = []string{"<border/>"}
	s.used["<border/>"] = 0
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
	if xf.tag != "xf" || len(xf.children) > 0 && !xf.tags("alignment") || !xlFalse(xf.attrs["xfId"]) && xf.attrs["xfId"] != s.hyperlink {
		return 0, unsupported("extended cell style")
	}
	num, e := xlIndex(xlZero(xf.attrs["numFmtId"]), 65536)
	font, f := xlIndex(xlZero(xf.attrs["fontId"]), len(s.fonts))
	fill, g := xlIndex(xlZero(xf.attrs["fillId"]), len(s.fills))
	border, h := xlIndex(xlZero(xf.attrs["borderId"]), len(s.borders))
	if e != nil || f != nil || g != nil || h != nil {
		return 0, unsupported("custom or invalid cell format")
	}
	if num >= 50 {
		code := s.custom[num]
		if len(code) > 64 || !xlCode.MatchString(code) {
			return 0, unsupported("custom number format")
		}
		num = 164 + s.intern(&s.outputNums, xlEscape(code))
	}
	borderXML, err := xlBorder(s.borders[border])
	if err != nil {
		return 0, err
	}
	alignment, err := xlAlign(xf)
	if err != nil {
		return 0, err
	}
	fontXML, err := xlFontXML(s.fonts[font])
	if err != nil {
		return 0, err
	}
	fillXML, err := xlFillXML(s.fills[fill])
	if err != nil {
		return 0, err
	}
	formatXML := fmt.Sprintf(`<xf numFmtId="%d" fontId="%d" fillId="%d" borderId="%d" xfId="0"%s`, num, s.intern(&s.outputFonts, fontXML), s.intern(&s.outputFills, fillXML), s.intern(&s.outputBorders, borderXML), alignment)
	id := s.intern(&s.outputFormats, formatXML)
	s.ids[key] = id
	return id, nil
}

func (s *sheetStyles) output() string {
	s.init()
	table := func(name string, items []string) string {
		return "<" + name + ` count="` + strconv.Itoa(len(items)) + `">` + strings.Join(items, "") + "</" + name + ">"
	}
	var nums strings.Builder
	for i, code := range s.outputNums {
		fmt.Fprintf(&nums, `<numFmt numFmtId="%d" formatCode="%s"/>`, 164+i, code)
	}
	return `<styleSheet xmlns="` + xlNS + `">` + xlList("numFmts", len(s.outputNums), nums.String()) + table("fonts", s.outputFonts) + table("fills", s.outputFills) +
		table("borders", s.outputBorders) + `<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` + table("cellXfs", s.outputFormats) +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` + table("dxfs", s.outputDXF) + "</styleSheet>"
}

// Restrict literal text to currency symbols. Sections and arbitrary quoted
// strings can hide the value or carry unrelated text.
var xlCode = regexp.MustCompile(`^(?:(?:"[$€£¥₽]"|[$€£¥₽])? ?(?:#,##)?0(?:\.0{1,6})?%?|(?i:yyyy-mm-dd|yyyy/mm/dd|mm/dd/yyyy|dd/mm/yyyy|dd\.mm\.yyyy|m/d/yy|dd-mmm-yy|yyyy-mm-dd h[h]?:mm(?::ss)?|hh?:mm(?::ss)?))$`)

func xlBorder(n *deckNode) (string, error) {
	if n.tag != "border" || len(n.children) > 8 {
		return "", unsupported("complex border")
	}
	var b strings.Builder
	seen := map[string]bool{}
	for _, c := range n.children {
		if seen[c.tag] {
			return "", malformed("duplicate border")
		}
		seen[c.tag] = true
		style := c.attrs["style"]
		if style == "" {
			continue
		}
		switch c.tag {
		case "left", "right", "top", "bottom":
		default:
			return "", unsupported("border direction")
		}
		switch style {
		case "thin", "thick", "medium", "double", "dotted", "dashed", "hair", "dashDot", "dashDotDot", "mediumDashed", "mediumDashDot", "mediumDashDotDot", "slantDashDot":
		default:
			return "", unsupported("border style")
		}
		b.WriteString("<" + c.tag + ` style="` + style + `">`)
		if len(c.children) > 0 {
			if !c.tags("color") {
				return "", unsupported("border color")
			}
			color := c.children[0]
			switch {
			case xlRGB.MatchString(color.attrs["rgb"]):
				b.WriteString(`<color rgb="` + strings.ToUpper(color.attrs["rgb"]) + `"/>`)
			case color.attrs["indexed"] == "64" || xlOn(color.attrs["auto"]) || color.attrs["theme"] == "1":
			default:
				return "", unsupported("border color")
			}
		}
		b.WriteString("</" + c.tag + ">")
	}
	if b.Len() == 0 {
		return "<border/>", nil
	}
	return "<border>" + b.String() + "</border>", nil
}
func xlAlign(n *deckNode) (string, error) {
	if len(n.children) == 0 {
		return "/>", nil
	}
	a := n.children[0].attrs
	var b strings.Builder
	for _, k := range []string{"horizontal", "vertical", "wrapText", "shrinkToFit", "textRotation", "indent"} {
		v, ok := a[k]
		if !ok {
			continue
		}
		switch k {
		case "horizontal":
			switch v {
			case "general", "left", "right", "center", "justify", "fill", "distributed", "centerContinuous":
			default:
				return "", unsupported("horizontal alignment")
			}
		case "vertical":
			switch v {
			case "top", "bottom", "center", "justify", "distributed":
			default:
				return "", unsupported("vertical alignment")
			}
		case "textRotation", "indent":
			if _, e := xlIndex(v, 181); e != nil {
				return "", e
			}
		default:
			if xlFalse(v) {
				continue
			}
			if !xlOn(v) {
				return "", unsupported("alignment flag")
			}
			v = "1"
		}
		b.WriteString(" " + k + `="` + v + `"`)
	}
	return ` applyAlignment="1"><alignment` + b.String() + "/></xf>", nil
}

func (s *sheetStyles) differential(raw string) (int, error) {
	s.init()
	i, e := xlIndex(raw, len(s.dxfs))
	if e != nil {
		return 0, e
	}
	n := s.dxfs[i]
	if len(n.children) > 3 {
		return 0, unsupported("conditional style")
	}
	var b strings.Builder
	for _, child := range n.children {
		var body string
		switch child.tag {
		case "font":
			body, e = xlFontXML(child)
		case "fill":
			if child.tags("patternFill") && child.children[0].tags("bgColor") {
				color := child.children[0].children[0].attrs["rgb"]
				if !xlRGB.MatchString(color) {
					return 0, unsupported("conditional color")
				}
				body = `<fill><patternFill><bgColor rgb="` + strings.ToUpper(color) + `"/></patternFill></fill>`
			} else {
				body, e = xlFillXML(child)
			}
		case "border":
			body, e = xlBorder(child)
		default:
			return 0, unsupported("conditional style feature")
		}
		if e != nil {
			return 0, e
		}
		b.WriteString(body)
	}
	return s.intern(&s.outputDXF, "<dxf>"+b.String()+"</dxf>"), nil
}

func (x *book) conditional(n *deckNode) (string, error) {
	// Bound the temporary slice for disjoint conditional ranges.
	const maxConditionalRefs = 8192
	if len(n.attrs["sqref"]) > maxConditionalRefs {
		return "", format.ErrLimit
	}
	refs := strings.Fields(n.attrs["sqref"])
	if len(refs) == 0 {
		return "", malformed("conditional range")
	}
	for _, ref := range refs {
		area, err := xlRange(ref)
		if err != nil {
			return "", err
		}
		if x.hidden(area) {
			return "", unsupported("conditional formatting across removed data")
		}
		if err = x.p.budget.Work(int64(len(x.sheet.rows) + len(x.sheet.cols))); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	b.WriteString(`<conditionalFormatting sqref="` + strings.Join(refs, " ") + `">`)
	for _, rule := range n.children {
		p, e := xlIndex(rule.attrs["priority"], maxBookNodes)
		if rule.tag != "cfRule" || e != nil || p == 0 {
			return "", malformed("conditional priority")
		}
		kind := rule.attrs["type"]
		op := ""
		count := 1
		switch kind {
		case "colorScale", "dataBar":
			body, err := xlColorRule(rule)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, `<cfRule type="%s" priority="%d">%s</cfRule>`, kind, p, body)
			continue
		case "expression":
		case "cellIs":
			v := rule.attrs["operator"]
			switch v {
			case "between", "notBetween":
				count = 2
			case "equal", "notEqual", "lessThan", "greaterThan", "lessThanOrEqual", "greaterThanOrEqual":
			default:
				return "", unsupported("conditional comparison")
			}
			op = ` operator="` + v + `"`
		default:
			return "", unsupported("conditional rule")
		}
		if len(rule.children) != count {
			return "", malformed("conditional formulas")
		}
		if xlOn(rule.attrs["stopIfTrue"]) {
			op += ` stopIfTrue="1"`
		}
		id, err := x.styles.differential(rule.attrs["dxfId"])
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, `<cfRule type="%s" priority="%d" dxfId="%d"%s>`, kind, p, id, op)
		for _, f := range rule.children {
			if f.tag != "formula" || !x.formula(f.text) {
				return "", unsupported("conditional formula")
			}
			b.WriteString("<formula>" + xlEscape(f.text) + "</formula>")
		}
		b.WriteString("</cfRule>")
	}
	return b.String() + "</conditionalFormatting>", nil
}

func xlColorRule(rule *deckNode) (string, error) {
	kind := rule.attrs["type"]
	if !rule.tags(kind) {
		return "", malformed("conditional color rule")
	}
	n := rule.children[0]
	if kind == "dataBar" {
		if !n.tags("cfvo", "cfvo", "color") || n.attrs["showValue"] != "" && !xlOn(n.attrs["showValue"]) {
			return "", unsupported("data bar layout")
		}
	} else if !n.tags("cfvo", "cfvo", "color", "color") && !n.tags("cfvo", "cfvo", "cfvo", "color", "color", "color") {
		return "", unsupported("color scale layout")
	}
	var b strings.Builder
	for _, c := range n.children {
		if c.tag == "color" {
			color := c.attrs["rgb"]
			if !xlRGB.MatchString(color) {
				return "", unsupported("conditional color")
			}
			b.WriteString(`<color rgb="` + strings.ToUpper(color) + `"/>`)
			continue
		}
		typ := c.attrs["type"]
		switch typ {
		case "min", "max":
			b.WriteString(`<cfvo type="` + typ + `"/>`)
		case "num", "percentile", "percent":
			raw := c.attrs["val"]
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || !xlNumber.MatchString(raw) || typ != "num" && (v < 0 || v > 100) {
				return "", malformed("conditional threshold")
			}
			b.WriteString(`<cfvo type="` + typ + `" val="` + strconv.FormatFloat(v, 'g', -1, 64) + `"/>`)
		default:
			return "", unsupported("conditional threshold type")
		}
	}
	return "<" + kind + ">" + b.String() + "</" + kind + ">", nil
}
