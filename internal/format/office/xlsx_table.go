package office

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var xlTableStyle = regexp.MustCompile(`^TableStyle(Light|Medium|Dark)[1-9][0-9]?$`)

func (x *book) xlFilter(n *deckNode) (string, error) {
	ref := n.attrs["ref"]
	area, err := xlRange(ref)
	if err != nil {
		return "", err
	}
	if x.hidden(area) {
		return `<autoFilter ref="` + ref + `"/>`, nil
	}
	var b strings.Builder
	for _, c := range n.children {
		id, e := xlIndex(c.attrs["colId"], area.right-area.left+1)
		if e != nil || c.tag != "filterColumn" || !c.tags("filters") {
			return "", unsupported("advanced filter")
		}
		f := c.children[0]
		fmt.Fprintf(&b, `<filterColumn colId="%d"><filters`, id)
		if xlOn(f.attrs["blank"]) {
			b.WriteString(` blank="1"`)
		}
		b.WriteString(">")
		for _, v := range f.children {
			if v.tag != "filter" || len(v.attrs["val"]) > 255 {
				return "", unsupported("filter criterion")
			}
			b.WriteString(`<filter val="` + xlEscape(v.attrs["val"]) + `"/>`)
		}
		b.WriteString("</filters></filterColumn>")
	}
	return `<autoFilter ref="` + ref + `">` + b.String() + "</autoFilter>", nil
}

func (x *book) table(r *Relationship, sheet *deckNode) error {
	t, e := x.tree(r.Target, "table")
	if e != nil {
		return e
	}
	ref, name := t.attrs["ref"], t.attrs["displayName"]
	a, e := xlRange(ref)
	if e != nil || !xlName.MatchString(name) || xlRef.MatchString(strings.ToUpper(name)) || x.names[strings.ToUpper(name)] || !xlFalse(t.attrs["totalsRowCount"]) || t.attrs["headerRowCount"] == "0" {
		return unsupported("table configuration")
	}
	if err := x.p.budget.Work(int64(len(x.sheet.rows) + len(x.sheet.cols))); err != nil {
		return err
	}
	if x.hidden(a) {
		return unsupported("remove hidden data inside a table separately")
	}
	headers, err := x.headers(sheet, a)
	if err != nil {
		return err
	}
	x.names[strings.ToUpper(name)] = true
	x.tables++
	var b strings.Builder
	fmt.Fprintf(&b, `<table xmlns="%s" id="%d" name="%s" displayName="%s" ref="%s">`, xlNS, x.tables, name, name, ref)
	cols := false
	for _, n := range t.children {
		switch n.tag {
		case "autoFilter":
			if n.attrs["ref"] != ref {
				return unsupported("table filter range")
			}
			body, err := x.xlFilter(n)
			if err != nil {
				return err
			}
			b.WriteString(body)
		case "tableColumns":
			if cols || len(n.children) != a.right-a.left+1 {
				return malformed("table width")
			}
			cols = true
			fmt.Fprintf(&b, `<tableColumns count="%d">`, len(n.children))
			for i, c := range n.children {
				title := c.attrs["name"]
				if c.tag != "tableColumn" || len(c.children) != 0 || title != headers[i] || len(title) > 255 {
					return unsupported("table column")
				}
				fmt.Fprintf(&b, `<tableColumn id="%d" name="%s"/>`, i+1, xlEscape(title))
			}
			b.WriteString("</tableColumns>")
		case "tableStyleInfo":
			style := n.attrs["name"]
			if !xlTableStyle.MatchString(style) {
				return unsupported("custom table style")
			}
			b.WriteString(`<tableStyleInfo name="` + style + `"`)
			for _, k := range []string{"showFirstColumn", "showLastColumn", "showRowStripes", "showColumnStripes"} {
				if xlOn(n.attrs[k]) {
					b.WriteString(" " + k + `="1"`)
				}
			}
			b.WriteString("/>")
		default:
			return unsupported("table feature")
		}
	}
	if !cols {
		return malformed("missing table columns")
	}
	r.Target = "/xl/tables/table" + strconv.Itoa(x.tables) + ".xml"
	return x.part(r.Target, xlPrefix+"table+xml", b.String()+"</table>")
}
