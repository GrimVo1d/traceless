package office

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"traceless/internal/format"
)

func xlFalse(s string) bool { return s == "" || s == "0" || s == "false" }

func xlIndex(s string, limit int) (int, error) {
	i, err := strconv.Atoi(s)
	if err != nil || i < 0 || i >= limit || strconv.Itoa(i) != s {
		return 0, malformed("invalid spreadsheet index")
	}
	return i, nil
}

func xlText(n *deckNode) (string, error) {
	if len(n.children) == 0 {
		return "", nil
	}
	if !n.tags("t") || len(n.children[0].children) > 0 {
		return "", unsupported("rich cell text")
	}
	text := n.children[0].text
	if len(text) > 32767 {
		return "", format.ErrLimit
	}
	return text, nil
}

var xlRef = regexp.MustCompile(`^([A-Z]{1,3})([1-9][0-9]{0,6})$`)

func xlCoordinate(s string) (int, int, error) {
	m := xlRef.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, malformed("invalid cell address")
	}
	row, _ := strconv.Atoi(m[2])
	col := 0
	for _, c := range m[1] {
		col = col*26 + int(c-'A') + 1
	}
	if row > 1048576 || col > 16384 {
		return 0, 0, malformed("cell outside worksheet")
	}
	return row, col, nil
}

func (x *book) cell(w io.Writer, c *deckNode) error {
	style, err := x.styles.style(c.attrs["s"])
	if err != nil {
		return err
	}
	if len(c.attrs["cm"])+len(c.attrs["vm"]) > 0 {
		return unsupported("cell metadata")
	}
	typ := c.attrs["t"]
	var body strings.Builder
	switch {
	case len(c.children) == 0:
		if typ != "" && typ != "n" && typ != "inlineStr" {
			return malformed("missing cell value")
		}
		typ = ""
	case c.tags("f") || c.tags("f", "v"):
		formula, e := x.formulaXML(c.children[0], c.attrs["r"])
		if e != nil {
			return e
		}
		typ = ""
		body.WriteString(formula)
	default:
		v := c.children[0]
		text := v.text
		if typ == "inlineStr" {
			if !c.tags("is") {
				return malformed("invalid inline string")
			}
			text, err = xlText(v)
			if err != nil {
				return err
			}
		} else if !c.tags("v") || len(v.children) > 0 {
			return unsupported("complex cell")
		}
		switch typ {
		case "s", "inlineStr":
			if typ == "s" {
				i, e := xlIndex(text, len(x.shared))
				if e != nil {
					return e
				}
				text = x.shared[i]
			}
			// Many cells can reference the same long shared string.
			x.expanded += len(text)
			if x.expanded > maxBookBytes {
				return format.ErrLimit
			}
			if err = x.p.budget.Work(int64(len(text))); err != nil {
				return err
			}
			typ = "inlineStr"
			body.WriteString(`<is><t xml:space="preserve">`)
			if err = xml.EscapeText(&body, []byte(text)); err != nil {
				return err
			}
			body.WriteString("</t></is>")
		case "", "n":
			if !xlNumber.MatchString(text) {
				return malformed("invalid numeric cell")
			}
			value, e := strconv.ParseFloat(text, 64)
			if e != nil {
				return malformed("invalid numeric range")
			}
			typ = ""
			if value == 0 {
				value = 0
			}
			body.WriteString("<v>" + strconv.FormatFloat(value, 'g', -1, 64) + "</v>")
		case "d":
			_, e := time.Parse("2006-01-02", text)
			if e != nil {
				date, e := time.Parse("2006-01-02T15:04:05", text)
				if e != nil {
					return malformed("ISO cell date")
				}
				text = date.Format("2006-01-02T15:04:05.999999999")
			}
			body.WriteString("<v>" + text + "</v>")
		case "e":
			switch text {
			case "#N/A", "#VALUE!", "#REF!", "#NUM!", "#DIV/0!", "#NULL!", "#NAME?":
			default:
				return unsupported("cell error")
			}
			body.WriteString("<v>" + text + "</v>")
		case "b":
			if text != "0" && text != "1" {
				return malformed("invalid boolean cell")
			}
			body.WriteString("<v>" + text + "</v>")
		default:
			return unsupported("cell type")
		}
	}
	attr := ""
	if typ != "" {
		attr = ` t="` + typ + `"`
	}
	if style != 0 {
		attr += ` s="` + strconv.Itoa(style) + `"`
	}
	_, err = fmt.Fprintf(w, `<c r="%s"%s>%s</c>`, c.attrs["r"], attr, body.String())
	return err
}

var xlNumber = regexp.MustCompile(`^-?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

func xlDimension(s string, maxValue float64) (string, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || !(f > 0 && f <= maxValue) {
		return "", unsupported("invalid or hidden spreadsheet dimension")
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func (x *book) writeSheet(w io.Writer, sheet *deckNode) error {
	if err := writeString(w, `<worksheet xmlns="`+xlNS+`" xmlns:r="`+officeRelationshipsNS+`">`); err != nil {
		return err
	}
	data := false
	for _, n := range sheet.children {
		switch n.tag {
		case "mergeCells", "autoFilter", "hyperlinks", "drawing", "legacyDrawing", "tableParts", "conditionalFormatting":
			if !data {
				return malformed("early worksheet content")
			}
			if err := writeString(w, x.sheet.extra[n]); err != nil {
				return err
			}
		case "sheetViews":
			for _, v := range n.children {
				if zeros, ok := v.attrs["showZeros"]; ok && zeros != "true" && zeros != "1" {
					return unsupported("hidden zero values")
				}
			}
		case "sheetPr", "dimension", "pageMargins", "pageSetup", "printOptions", "headerFooter":
		case "sheetFormatPr":
			for _, k := range []string{"defaultColWidth", "defaultRowHeight"} {
				if s, ok := n.attrs[k]; ok {
					if _, err := xlDimension(s, 409); err != nil {
						return err
					}
				}
			}
			if !xlFalse(n.attrs["zeroHeight"]) {
				return unsupported("hidden default rows")
			}
		case "cols":
			if data {
				return malformed("late column settings")
			}
			started := false
			for _, col := range n.children {
				if col.tag != "col" {
					return malformed("column record")
				}
				a, e := xlIndex(col.attrs["min"], 16385)
				b, f := xlIndex(col.attrs["max"], 16385)
				attr := ""
				if x.sheet.cols[a] {
					if x.choices.Hidden == Remove {
						continue
					}
					attr = ` hidden="1"`
				}
				if !started {
					if err := writeString(w, "<cols>"); err != nil {
						return err
					}
					started = true
				}
				if key := col.attrs["style"]; key != "" {
					id, e := x.styles.style(key)
					if e != nil {
						return e
					}
					attr += ` style="` + strconv.Itoa(id) + `"`
				}
				raw := col.attrs["width"]
				if raw == "" || raw == "0" && attr != "" {
					raw = "8.43"
				}
				width, g := xlDimension(raw, 255)
				if e != nil || f != nil || g != nil || a == 0 || b < a {
					return unsupported("column dimensions")
				}
				if _, err := fmt.Fprintf(w, `<col min="%d" max="%d" width="%s" customWidth="1"%s/>`, a, b, width, attr); err != nil {
					return err
				}
			}
			if !started {
				continue
			}
			if err := writeString(w, "</cols>"); err != nil {
				return err
			}
		case "sheetData":
			if data {
				return malformed("duplicate worksheet data")
			}
			data = true
			if err := x.rows(w, n); err != nil {
				return err
			}
		default:
			return unsupported("complex worksheet feature")
		}
	}
	if !data {
		return malformed("missing worksheet data")
	}
	return writeString(w, "</worksheet>")
}

func (x *book) rows(w io.Writer, n *deckNode) error {
	if err := writeString(w, "<sheetData>"); err != nil {
		return err
	}
	last := 0
	for _, row := range n.children {
		r, err := xlIndex(row.attrs["r"], 1048577)
		if err != nil || row.tag != "row" || r <= last {
			return malformed("invalid row order")
		}

		last = r
		attr := ""
		if x.sheet.rows[r] {
			if x.choices.Hidden == Remove {
				continue
			}
			attr = ` hidden="1"`
		}
		if key := row.attrs["s"]; key != "" {
			id, e := x.styles.style(key)
			if e != nil {
				return e
			}
			attr += ` s="` + strconv.Itoa(id) + `" customFormat="1"`
		}
		if h, ok := row.attrs["ht"]; ok {
			height, e := xlDimension(h, 409)
			if e != nil {
				return e
			}
			attr += ` ht="` + height + `" customHeight="1"`
		}
		if _, err = fmt.Fprintf(w, `<row r="%d"%s>`, r, attr); err != nil {
			return err
		}
		prev := 0
		for _, c := range row.children {
			rr, col, e := xlCoordinate(c.attrs["r"])
			if e != nil || c.tag != "c" || rr != r || col <= prev {
				return malformed("invalid cell order")
			}
			prev = col
			if x.choices.Hidden == Remove && x.sheet.cols[col] {
				continue
			}
			if len(c.children) > 0 {
				if err = x.p.budget.Work(int64(len(x.sheet.merged))); err != nil {
					return err
				}
				for _, m := range x.sheet.merged {
					if r >= m.top && r <= m.bottom && col >= m.left && col <= m.right && (r != m.top || col != m.left) {
						return unsupported("concealed merged cell value")
					}
				}
			}
			if err = x.cell(w, c); err != nil {
				return err
			}
		}
		if err = writeString(w, "</row>"); err != nil {
			return err
		}
	}
	for _, g := range x.sheet.groups {
		if g.remaining != 0 {
			return unsupported("incomplete shared formula range")
		}
	}
	return writeString(w, "</sheetData>")
}
