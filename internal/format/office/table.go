package office

import (
	"encoding/xml"
	"strconv"
)

// simpleTable checks a rectangular grid. Nested tables, merged cells and
// omitted columns need their own layout rules before they can be rebuilt.
type simpleTable struct {
	columns, cells                   int
	properties, grid, row, paragraph bool
}

func (s *simpleTable) start(parent, name string) error {
	switch name {
	case "tbl":
		*s = simpleTable{}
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
		s.columns++
		if s.columns > 63 {
			return unsupported("table exceeds Word column limit")
		}
	case "tr":
		if s.columns == 0 {
			return malformed("table row without columns")
		}
		s.row = true
		s.cells = 0
	case "tc":
		s.cells++
		s.paragraph = false
	case "p":
		if parent == "tc" {
			s.paragraph = true
		}
	}
	return nil
}

func (s *simpleTable) end(name string) error {
	switch {
	case name == "tc" && !s.paragraph:
		return malformed("table cell without a paragraph")
	case name == "tr" && s.cells != s.columns:
		return unsupported("table row does not match its grid")
	case name == "tbl" && !s.row:
		return malformed("table without rows")
	}
	return nil
}

func gridColumnAttributes(t xml.StartElement) (string, error) {
	values, err := styleAttrs(t)
	if err != nil {
		return "", err
	}
	width, err := strconv.ParseUint(values["w"], 10, 16)
	if len(values) != 1 || err != nil || width == 0 || width > 31680 {
		return "", unsupported("unsupported table grid width")
	}
	return ` w:w="` + strconv.FormatUint(width, 10) + `"`, nil
}
