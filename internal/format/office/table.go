package office

import (
	"encoding/xml"
	"io"
	"maps"
	"strconv"
)

// Word limits the logical grid to 63 columns, including spanned columns.
const maxColumns = 63

type simpleTable struct {
	styled, widthHint, lookHint      bool
	outer                            *simpleTable
	depth                            int
	borders                          bool
	columns, cells                   int
	properties, grid, row, paragraph bool
	widths                           [maxColumns]int
	previous, current                [maxColumns]int
	cell                             cellLayout
}

type cellLayout struct {
	seen, open           bool
	leaf                 string
	width, span          int
	merge, borders, fill string
}

func (s *simpleTable) start(parent string, t xml.StartElement) error {
	switch t.Name.Local {
	case "tbl":
		if parent == "tc" {
			if s.depth >= 8 {
				return unsupported("nested table depth exceeded")
			}
			outer := *s
			outer.paragraph = false
			outer.cell.seen = true // Properties cannot follow a nested table.
			*s = simpleTable{outer: &outer, depth: s.depth + 1}
		} else {
			*s = simpleTable{depth: 1}
		}
	case "tblPr":
		if s.properties || s.grid {
			return malformed("duplicate or misplaced table properties")
		}
		s.properties = true
	case "tblGrid":
		if s.grid {
			return malformed("duplicate table grid")
		}
		s.grid = true
	case "gridCol":
		if s.columns >= maxColumns {
			return unsupported("table exceeds Word column limit")
		}
		width, err := gridWidth(t)
		if err != nil {
			return err
		}
		s.widths[s.columns] = width
		s.columns++
	case "tr":
		if s.columns == 0 {
			return malformed("table row without columns")
		}
		s.row = true
		s.cells = 0
		s.previous, s.current = s.current, [maxColumns]int{}
	case "tc":
		if s.cells >= s.columns {
			return malformed("extra table cell")
		}
		s.cell = cellLayout{span: 1}
		s.paragraph = false
	case "p":
		if parent == "tc" {
			s.paragraph = true
		}
	}
	return nil
}

func (s *simpleTable) end(name string) error {
	switch name {
	case "tc":
		if !s.paragraph {
			return malformed("table cell without a paragraph")
		}
		s.cells += s.cell.span
		s.cell = cellLayout{}
	case "tr":
		if s.cells != s.columns {
			return unsupported("table row does not match its grid")
		}
	case "tbl":
		if !s.row {
			return malformed("table without rows")
		}
		if s.outer != nil {
			*s = *s.outer
		} else {
			*s = simpleTable{}
		}
	}
	return nil
}

func gridWidth(t xml.StartElement) (int, error) {
	v, err := oneWordAttr(t, "w")
	if err != nil {
		return 0, err
	}
	width, err := strconv.ParseUint(v, 10, 16)
	if err != nil || width == 0 || width > 31680 {
		return 0, unsupported("unsupported table grid width")
	}
	return int(width), nil
}

// Only an empty paragraph may occupy the invisible continuation of a
// vertical merge. Check before dispatching annotations or other markup.
func (s *simpleTable) beginProperties(parent string, t xml.StartElement) (bool, error) {
	if s.cell.merge == "continue" && (parent != "tc" || s.paragraph || t.Name.Local != "p") {
		return false, unsupported("content in a merged continuation cell")
	}
	if parent != "tc" || t.Name.Local != "tcPr" || t.Name.Space != wordprocessingNS {
		return false, nil
	}
	a, err := styleAttrs(t)
	if err != nil || len(a) != 0 || s.cell.seen || s.paragraph {
		return false, unsupported("misplaced or unsupported cell properties")
	}
	s.cell.open, s.cell.seen = true, true
	return true, nil
}

func (s *simpleTable) property(token xml.Token, out io.Writer) error {
	c := &s.cell
	switch t := token.(type) {
	case xml.CharData:
		return onlyWhitespace(t)
	case xml.StartElement:
		if c.leaf != "" || t.Name.Space != wordprocessingNS {
			return unsupported("nested or foreign cell property")
		}
		c.leaf = t.Name.Local
		a, err := styleAttrs(t)
		if err != nil {
			return err
		}
		if c.fill != "" || c.borders != "" && c.leaf != "shd" {
			return unsupported("reordered cell properties")
		}
		switch c.leaf {
		case "shd":
			return c.shade(a)
		case "tcW":
			width, e := strconv.ParseUint(a["w"], 10, 32)
			if e != nil || width == 0 || width > 31680 || len(a) != 2 || a["type"] != "dxa" || c.width != 0 || c.span != 1 || c.merge != "" {
				return unsupported("invalid table cell width")
			}
			c.width = int(width)
		case "gridSpan":
			n, e := strconv.ParseUint(a["val"], 10, 8)
			if e != nil || len(a) != 1 || n < 2 || int(n) > s.columns-s.cells || c.span != 1 || c.merge != "" {
				return unsupported("invalid table grid span")
			}
			c.span = int(n)
		case "vMerge":
			if c.merge != "" {
				return malformed("duplicate vertical merge")
			}
			c.merge = a["val"]
			if len(a) == 0 {
				c.merge = "continue"
			} else if len(a) != 1 || c.merge != "restart" && c.merge != "continue" {
				return unsupported("invalid vertical merge")
			}
		default:
			return unsupported("unknown cell property")
		}
		return nil
	case xml.EndElement:
		if c.leaf != "" {
			c.leaf = ""
			return nil
		}
		c.open = false
		return s.writeCellLayout(out)
	default:
		return unsupported("unknown table cell markup")
	}
}

func (s *simpleTable) writeCellLayout(out io.Writer) error {
	c := s.cell
	width := 0
	for _, w := range s.widths[s.cells : s.cells+c.span] {
		width += w
	}
	if c.width != 0 && width != c.width {
		return unsupported("cell width differs from table grid")
	}
	if c.merge == "continue" && s.previous[s.cells] != c.span {
		return malformed("vertical merge does not match preceding row")
	}
	var body string
	if c.span > 1 {
		body = `<w:gridSpan w:val="` + strconv.Itoa(c.span) + `"/>`
	}
	if c.merge != "" {
		s.current[s.cells] = c.span
		body += `<w:vMerge w:val="` + c.merge + `"/>`
	}
	body += c.borders
	if c.fill != "" {
		body += `<w:shd w:val="clear" w:color="auto" w:fill="` + c.fill + `"/>`
	}
	if body == "" {
		return nil
	}
	return writeString(out, "<w:tcPr>"+body+"</w:tcPr>")
}

// No conditional table style is active in the supported layouts.
func (s *simpleTable) hint(t xml.StartElement) error {
	a, err := styleAttrs(t)
	if err != nil {
		return err
	}
	if t.Name.Local == "tblW" {
		if s.widthHint || s.lookHint || s.borders || len(a) != 2 || a["type"] != "auto" || a["w"] != "0" {
			return unsupported("unsupported table width")
		}
		s.widthHint = true
		return nil
	}
	if s.lookHint || !maps.Equal(a, map[string]string{"firstColumn": "1", "firstRow": "1", "lastColumn": "0", "lastRow": "0", "noHBand": "0", "noVBand": "1", "val": "04A0"}) {
		return unsupported("unsupported table look")
	}
	s.lookHint = true
	return nil
}
