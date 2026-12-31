package office

import (
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

type xlSheet struct {
	groups     map[int]*xlGroup
	rows, cols map[int]bool
	merged     []xlRect
	extra      map[*deckNode]string
}

func (x *book) hidden(r xlRect) bool {
	if x.choices.Hidden != Remove {
		return false
	}
	for i := range x.sheet.rows {
		if i >= r.top && i <= r.bottom {
			return true
		}
	}
	for i := range x.sheet.cols {
		if i >= r.left && i <= r.right {
			return true
		}
	}
	return false
}

func (x *book) dimensions(sheet *deckNode) error {
	s := x.sheet
	last := 0
	for _, group := range sheet.children {
		switch group.tag {
		case "cols", "sheetData":
			for _, n := range group.children {
				if !xlFalse(n.attrs["hidden"]) {
					if !xlOn(n.attrs["hidden"]) {
						return malformed("hidden dimension")
					}
					if x.choices.Hidden == Ask {
						return ErrHiddenDecision
					}
					if group.tag == "sheetData" {
						r, e := xlIndex(n.attrs["r"], 1048577)
						if e != nil {
							return e
						}
						s.rows[r] = true
					}
				}
				if group.tag == "cols" {
					a, e := xlIndex(n.attrs["min"], 16385)
					b, f := xlIndex(n.attrs["max"], 16385)
					if e != nil || f != nil || a <= last || b < a {
						return malformed("overlapping column settings")
					}
					last = b
					if xlOn(n.attrs["hidden"]) {
						for j := a; j <= b; j++ {
							s.cols[j] = true
						}
					}
				}
			}
		case "mergeCells":
			v, e := x.merges(group)
			if e != nil {
				return e
			}
			s.extra[group] = v
		}
	}
	return nil
}

func (x *book) part(path, typ, body string) error {
	x.types.Overrides[path] = typ
	return addOutputPart(x.p.budget, x.out, path, func(w io.Writer) error { return writeString(w, body) })
}

func (x *book) relations(dst string, edges []Relationship) (map[string]string, error) {
	if len(edges) == 0 {
		return nil, nil
	}
	plan, e := planRelationships(x.p.budget, dst, edges)
	if e != nil {
		return nil, e
	}
	defer plan.Release()
	return plan.IDs, addOutputPart(x.p.budget, x.out, relationshipPartName(dst), plan.Write)
}

func (x *book) prepareSheet(sheet *deckNode, src, dst string, index int) error {
	s := &xlSheet{groups: map[int]*xlGroup{}, rows: map[int]bool{}, cols: map[int]bool{}, extra: map[*deckNode]string{}}
	x.sheet = s
	if err := x.dimensions(sheet); err != nil {
		return err
	}
	rels := map[string]Relationship{}
	var edges []Relationship
	var comments, vml string
	hasPivot := false
	if rs := x.p.rels[src]; rs != nil {
		for _, r := range rs.Items {
			if !r.External {
				target, err := ResolveTarget(src, r.Target)
				if err != nil {
					return err
				}
				r.Target = target
			}
			switch strings.TrimPrefix(r.Type, officeRelationshipPrefix) {
			case "comments":
				if comments != "" {
					return malformed("multiple comment lists")
				}
				if x.choices.Comments == Ask {
					return ErrCommentDecision
				}
				comments = r.Target
				if x.choices.Comments == Keep {
					target, err := x.comments(comments, index)
					if err != nil {
						return err
					}
					if target != "" {
						r.Target = target
						edges = append(edges, r)
						vml = fmt.Sprintf("/xl/drawings/comments%d.vml", index)
					}
				}
			case "pivotTable":
				if hasPivot {
					return unsupported("multiple pivots on a worksheet")
				}
				hasPivot = true
				if err := x.pivot(&r); err != nil {
					return err
				}
				edges = append(edges, r)
			case "table", "drawing", "hyperlink", "vmlDrawing":
				rels[r.ID] = r
			default:
				return unsupported("worksheet relationship")
			}
		}
	}
	var links []*deckNode
	var tables []*deckNode
	var drawing, legacy *deckNode
	seen := map[string]bool{}
	for _, n := range sheet.children {
		if seen[n.tag] && n.tag != "conditionalFormatting" {
			return malformed("duplicate worksheet element")
		}
		seen[n.tag] = true
		switch n.tag {
		case "hyperlinks":
			if x.choices.Links == Ask {
				return ErrLinksDecision
			}
			used := map[string]bool{}
			for _, link := range n.children {
				ref, e := xlRange(link.attrs["ref"])
				if e != nil || link.tag != "hyperlink" {
					return malformed("worksheet hyperlink")
				}
				if err := x.p.budget.Work(int64(len(s.rows) + len(s.cols))); err != nil {
					return err
				}
				if x.choices.Links == Remove || x.hidden(ref) {
					continue
				}
				id := link.attrs["r:id"]
				if id != "" {
					r := rels[id]
					u, err := url.Parse(r.Target)
					if !r.External || err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || link.attrs["location"] != "" {
						return unsupported("unsafe hyperlink")
					}
					if !used[id] {
						edges = append(edges, r)
						used[id] = true
					}
				} else if !x.reference(link.attrs["location"]) {
					return unsupported("internal hyperlink")
				}
				links = append(links, link)
			}
		case "tableParts":
			for _, t := range n.children {
				r := rels[t.attrs["r:id"]]
				if t.tag != "tablePart" || r.Type != officeRelationshipPrefix+"table" {
					return malformed("missing table")
				}
				if err := x.table(&r, sheet); err != nil {
					return err
				}
				edges = append(edges, r)
				tables = append(tables, t)
				delete(rels, r.ID)
			}
		case "drawing", "legacyDrawing":
			r := rels[n.attrs["r:id"]]
			if n.tag == "drawing" {
				if r.Type != officeRelationshipPrefix+"drawing" {
					return malformed("missing drawing")
				}
				if err := x.drawing(&r); err != nil {
					return err
				}
				drawing = n
			} else {
				if r.Type != officeRelationshipPrefix+"vmlDrawing" || comments == "" {
					return unsupported("legacy drawing")
				}
				legacy = n
				if vml == "" {
					continue
				}
				r.Target = vml
			}
			edges = append(edges, r)
		case "autoFilter":
			value, err := x.xlFilter(n)
			if err != nil {
				return err
			}
			s.extra[n] = value
		case "conditionalFormatting":
			value, err := x.conditional(n)
			if err != nil {
				return err
			}
			s.extra[n] = value
		}
	}
	if vml != "" && legacy == nil {
		return unsupported("missing comment drawing")
	}
	ids, err := x.relations(dst, edges)
	if err != nil {
		return err
	}
	for _, n := range sheet.children {
		switch n.tag {
		case "drawing", "legacyDrawing":
			if n == drawing || n == legacy && vml != "" {
				s.extra[n] = "<" + n.tag + ` r:id="` + ids[n.attrs["r:id"]] + `"/>`
			}
		case "tableParts":
			var b strings.Builder
			for _, t := range tables {
				b.WriteString(`<tablePart r:id="` + ids[t.attrs["r:id"]] + `"/>`)
			}
			s.extra[n] = xlList(n.tag, len(tables), b.String())
		case "hyperlinks":
			var b strings.Builder
			for _, link := range links {
				b.WriteString(`<hyperlink ref="` + link.attrs["ref"] + `"`)
				if id := link.attrs["r:id"]; id != "" {
					b.WriteString(` r:id="` + ids[id] + `"/>`)
				} else {
					b.WriteString(` location="` + xlEscape(link.attrs["location"]) + `"/>`)
				}
			}
			if b.Len() > 0 {
				s.extra[n] = "<hyperlinks>" + b.String() + "</hyperlinks>"
			}
		}
	}
	return nil
}

func (x *book) comments(src string, index int) (string, error) {
	n, e := x.tree(src, "comments")
	if e != nil {
		return "", e
	}
	if !n.tags("authors", "commentList") {
		return "", unsupported("comment format")
	}
	var text, shapes strings.Builder
	count := 0
	for _, c := range n.children[1].children {
		ref := c.attrs["ref"]
		r, col, err := xlCoordinate(ref)
		if err != nil || c.tag != "comment" || !c.tags("text") {
			return "", malformed("worksheet note")
		}
		if x.choices.Hidden == Remove && (x.sheet.rows[r] || x.sheet.cols[col]) {
			continue
		}
		var body strings.Builder
		for _, run := range c.children[0].children {
			if run.tag == "r" && (run.tags("rPr", "t") || run.tags("t")) {
				run = run.children[len(run.children)-1]
			}
			if run.tag != "t" || len(run.children) > 0 {
				return "", unsupported("comment text")
			}
			body.WriteString(run.text)
		}
		if body.Len() > 32767 {
			return "", unsupported("long comment")
		}
		count++
		text.WriteString(`<comment ref="` + ref + `" authorId="0"><text><t xml:space="preserve">` + xlEscape(body.String()) + `</t></text></comment>`)
		fmt.Fprintf(&shapes, `<v:shape id="_x0000_s%d" type="#_x0000_t202" style="position:absolute;width:108pt;height:60pt;visibility:hidden" fillcolor="#ffffe1"><v:textbox/><x:ClientData ObjectType="Note"><x:AutoFill>False</x:AutoFill><x:Row>%d</x:Row><x:Column>%d</x:Column></x:ClientData></v:shape>`, 1024+count, r-1, col-1)
	}
	if count == 0 {
		return "", nil
	}
	path := "/xl/comments/comment" + strconv.Itoa(index) + ".xml"
	if err := x.part(path, xlPrefix+"comments+xml", `<comments xmlns="`+xlNS+`"><authors><author>Anonymous</author></authors><commentList>`+text.String()+"</commentList></comments>"); err != nil {
		return "", err
	}
	return path, x.part(fmt.Sprintf("/xl/drawings/comments%d.vml", index), xlTypes[officeRelationshipPrefix+"vmlDrawing"], `<xml xmlns:v="urn:schemas-microsoft-com:vml" xmlns:x="urn:schemas-microsoft-com:office:excel"><v:shapetype id="_x0000_t202" coordsize="21600,21600" path="m,l,21600r21600,l21600,xe"><v:stroke joinstyle="miter"/></v:shapetype>`+shapes.String()+"</xml>")
}
