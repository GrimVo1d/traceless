package office

import (
	"regexp"
	"strconv"
	"strings"

	"traceless/internal/format"
)

func xlOn(v string) bool       { return v == "true" || v == "1" }
func xlEscape(s string) string { var b strings.Builder; writeDeckEscaped(&b, s); return b.String() }

type xlRect struct{ top, left, bottom, right int }

func xlRange(ref string) (xlRect, error) {
	a, b, ok := strings.Cut(ref, ":")
	if !ok {
		b = a
	}
	r, c, e := xlCoordinate(a)
	rr, cc, f := xlCoordinate(b)
	if e != nil || f != nil || rr < r || cc < c {
		return xlRect{}, malformed("spreadsheet range")
	}
	return xlRect{r, c, rr, cc}, nil
}
func (a xlRect) intersects(b xlRect) bool {
	return a.left <= b.right && b.left <= a.right && a.top <= b.bottom && b.top <= a.bottom
}
func (x *book) merges(n *deckNode) (string, error) {
	// Pairwise overlap checks are bounded independently of the sheet area.
	const maxMerges = 2048
	if len(n.children) > maxMerges {
		return "", format.ErrLimit
	}
	var ranges []xlRect
	var body strings.Builder
	for _, c := range n.children {
		ref := c.attrs["ref"]
		r, e := xlRange(ref)
		if e != nil || c.tag != "mergeCell" || r.top == r.bottom && r.left == r.right {
			return "", malformed("merged cells")
		}
		if err := x.p.budget.Work(int64(len(ranges))); err != nil {
			return "", err
		}
		for _, prev := range ranges {
			if r.intersects(prev) {
				return "", malformed("overlapping merges")
			}
		}
		ranges = append(ranges, r)
		body.WriteString(`<mergeCell ref="` + ref + `"/>`)
	}
	x.sheet.merged = ranges
	return xlList("mergeCells", len(ranges), body.String()), nil
}
func xlList(tag string, count int, body string) string {
	if count == 0 {
		return ""
	}
	return "<" + tag + ` count="` + strconv.Itoa(count) + `">` + body + "</" + tag + ">"
}

var xlName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]{0,254}$`)
var xlAddress = regexp.MustCompile(`^\$?[A-Z]{1,3}\$?[1-9][0-9]{0,6}$`)

func (x *book) reference(s string) bool {
	sheet, ref, ok := strings.Cut(s, "!")
	if !ok || len(ref) > 32 || len(sheet) > 128 {
		return false
	}
	if len(sheet) >= 2 && sheet[0] == '\'' && sheet[len(sheet)-1] == '\'' {
		sheet = strings.ReplaceAll(sheet[1:len(sheet)-1], "''", "'")
	} else if !xlName.MatchString(sheet) {
		return false
	}
	if !x.sheets[strings.ToUpper(sheet)] {
		return false
	}
	for _, a := range strings.Split(ref, ":") {
		if !xlAddress.MatchString(a) {
			return false
		}
	}
	_, err := xlRange(strings.ReplaceAll(ref, "$", ""))
	return err == nil
}
func (x *book) definedNames(n *deckNode, all, kept []*deckNode) (string, error) {
	if n == nil {
		return "", nil
	}
	var b strings.Builder
	for _, d := range n.children {
		name := d.attrs["name"]
		key := strings.ToUpper(name)
		if d.tag != "definedName" || len(d.children) > 0 {
			return "", unsupported("defined name structure")
		}
		if key == "_XLNM._FILTERDATABASE" || key == "_XLNM.PRINT_AREA" || key == "_XLNM.PRINT_TITLES" {
			continue
		}
		if !xlName.MatchString(name) || xlRef.MatchString(key) || !xlFalse(d.attrs["hidden"]) || x.names[key] || !x.reference(d.text) {
			return "", unsupported("non-range or hidden name")
		}
		scope := ""
		if raw, ok := d.attrs["localSheetId"]; ok {
			i, err := xlIndex(raw, len(all))
			if err != nil {
				return "", err
			}
			for j, s := range kept {
				if s == all[i] {
					scope = ` localSheetId="` + strconv.Itoa(j) + `"`
				}
			}
			if scope == "" {
				continue
			}
		}
		x.names[key] = true
		b.WriteString(`<definedName name="` + name + `"` + scope + ">" + xlEscape(d.text) + "</definedName>")
	}
	if b.Len() == 0 {
		return "", nil
	}
	return "<definedNames>" + b.String() + "</definedNames>", nil
}

// Only pure functions and references into the rebuilt workbook are admitted.
var xlToken = regexp.MustCompile(`^(?:(?:'(?:[^']|'')+'|[A-Za-z_][A-Za-z0-9_.]*)!\$?[A-Z]{1,3}\$?[1-9][0-9]{0,6}(?::\$?[A-Z]{1,3}\$?[1-9][0-9]{0,6})?|"(?:[^"]|"")*"|\$?[A-Z]{1,3}\$?[1-9][0-9]{0,6}|[A-Za-z_][A-Za-z0-9_.]*|[0-9]+(?:\.[0-9]+)?(?:[eE][-+]?[0-9]+)?|<>|<=|>=|[-+*/^%(),:<>=& ])`)

//nolint:misspell // Excel function names include the plural IFS suffix.
const xlFunctions = " SUM AVERAGE MIN MAX COUNT ROUND IF ABS SUMIF SUMIFS COUNTIF COUNTIFS COUNTA COUNTBLANK AVERAGEIF AVERAGEIFS PRODUCT SUBTOTAL SUMPRODUCT ROUNDUP ROUNDDOWN INT MOD SQRT POWER MEDIAN LARGE SMALL AND OR NOT IFERROR ISBLANK ISNUMBER ISTEXT ISERROR VLOOKUP HLOOKUP INDEX MATCH CHOOSE LEFT RIGHT MID LEN TRIM LOWER UPPER CONCATENATE SUBSTITUTE DATE YEAR MONTH DAY TIME HOUR MINUTE SECOND "

func (x *book) formula(s string) bool {
	if len(s) > 8192 || strings.TrimSpace(s) == "" {
		return false
	}
	// Track operand boundaries so adjacent names cannot form an unchecked call.
	var calls []bool
	operand, fn := true, false
	for s != "" {
		tok := xlToken.FindString(s)
		if tok == "" {
			return false
		}
		s = strings.TrimLeft(s[len(tok):], " ")
		switch tok {
		case " ":
			continue
		case "(":
			if !operand || len(calls) >= 64 {
				return false
			}
			calls = append(calls, fn)
			fn = false
		case ")":
			if len(calls) == 0 || operand {
				return false
			}
			calls = calls[:len(calls)-1]
		case ",":
			if len(calls) == 0 || !calls[len(calls)-1] || operand {
				return false
			}
			operand = true
		case "%":
			if operand {
				return false
			}
		case "+", "-":
			operand = true
		case "*", "/", "^", "&", ":", "=", "<", ">", "<>", "<=", ">=":
			if operand {
				return false
			}
			operand = true
		default:
			if !operand {
				return false
			}
			operand = false
			switch {
			case tok[0] == '"' || xlNumber.MatchString(tok):
			case strings.Contains(tok, "!"):
				if !x.reference(tok) {
					return false
				}
			case xlAddress.MatchString(tok):
				if _, e := xlRange(strings.ReplaceAll(tok, "$", "")); e != nil {
					return false
				}
			case xlName.MatchString(tok):
				key := strings.ToUpper(tok)
				if strings.HasPrefix(s, "(") {
					if !strings.Contains(xlFunctions, " "+key+" ") {
						return false
					}
					fn = true
					operand = true
				} else if key != "TRUE" && key != "FALSE" && !x.names[key] {
					return false
				}
			default:
				return false
			}
		}
	}
	return len(calls) == 0 && !operand
}

// Keep relative references in shared groups, but regenerate their indexes.
// A partially deleted group cannot safely reuse its original range.
type xlGroup struct {
	area          xlRect
	id, remaining int
}

func (x *book) formulaXML(f *deckNode, cell string) (string, error) {
	if len(f.children) > 0 {
		return "", unsupported("nested cell formula")
	}
	if len(f.attrs) == 0 || len(f.attrs) == 1 && f.attrs["t"] == "normal" {
		if !x.formula(f.text) {
			return "", unsupported("complex or external formula")
		}
		return "<f>" + xlEscape(f.text) + "</f>", nil
	}
	if f.attrs["t"] != "shared" {
		return "", unsupported("formula type")
	}
	key, err := xlIndex(f.attrs["si"], 65536)
	if err != nil {
		return "", err
	}
	r, c, err := xlCoordinate(cell)
	if err != nil {
		return "", err
	}
	groups := x.sheet.groups
	g := groups[key]
	if f.text != "" {
		ref := f.attrs["ref"]
		a, e := xlRange(ref)
		if e != nil || r != a.top || c != a.left || g != nil || !x.formula(f.text) {
			return "", unsupported("shared formula definition")
		}
		rows, cols := a.bottom-r+1, a.right-c+1
		if rows > maxBookNodes/cols {
			return "", format.ErrLimit
		}
		g = &xlGroup{area: a, id: len(groups), remaining: rows*cols - 1}
		groups[key] = g
		return `<f t="shared" si="` + strconv.Itoa(g.id) + `" ref="` + ref + `">` + xlEscape(f.text) + "</f>", nil
	}
	if g == nil || f.attrs["ref"] != "" || !g.area.intersects(xlRect{r, c, r, c}) {
		return "", malformed("orphan shared formula")
	}
	g.remaining--
	return `<f t="shared" si="` + strconv.Itoa(g.id) + `"/>`, nil
}
