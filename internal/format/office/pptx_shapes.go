package office

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type slideRect struct{ x, y, w, h int }

func (r slideRect) overlaps(s slideRect) bool {
	return r.x < s.x+s.w && s.x < r.x+r.w && r.y < s.y+s.h && s.y < r.y+r.h
}

type deckSlide struct {
	plan          *relationshipPlan
	used          map[string]bool
	ids           map[int]bool
	rect          slideRect
	boxes         []slideRect
	width, height int
	font          int
	listBody      bool
}

func pptNumber(v string, low, high int) (int, error) {
	n, e := strconv.ParseUint(v, 10, 31)
	if e != nil || int(n) < low || int(n) > high {
		return 0, unsupported("presentation number outside supported range")
	}
	return int(n), nil
}
func soleNumber(n *deckNode, k string, low, high int) (int, error) {
	if len(n.attrs) != 1 {
		return 0, unsupported("unexpected numeric attributes")
	}
	v, e := pptNumber(n.attrs[k], low, high)
	if e == nil {
		n.attrs[k] = strconv.Itoa(v)
	}
	return v, e
}

func (s *deckSlide) ref(n *deckNode, k, kind string) error {
	id := n.attrs[k]
	if len(n.attrs) != 1 || len(n.children) != 0 || s.plan == nil {
		return unsupported("unexpected relationship reference")
	}
	r, ok := s.plan.ByID[id]
	if !ok || r.Type != officeRelationshipPrefix+kind || r.External != (kind == "hyperlink") {
		return malformed("slide relationship has incorrect type")
	}
	n.attrs[k] = s.plan.IDs[id]
	s.used[id] = true
	return nil
}

// shape compares the structure and all constant properties with one trusted
// shape. Only explicitly decoded fields may vary between two presentations.
func (s *deckSlide) shape(n, w *deckNode) error {
	if n.tag != w.tag {
		return unsupported("unexpected shape element")
	}
	switch n.tag {
	case "p:cNvPr":
		if len(n.children) > 0 {
			return unsupported("shape extensions")
		}
		for k := range n.attrs {
			if k != "id" && k != "name" && k != "descr" && k != "title" {
				return unsupported("hidden or unknown shape property")
			}
		}
		if _, ok := n.attrs["name"]; !ok {
			return malformed("missing shape name")
		}
		id, e := pptNumber(n.attrs["id"], 1, 2147483647)
		if e != nil {
			return e
		}
		if s.ids[id] {
			return malformed("duplicate shape ID")
		}
		s.ids[id] = true
		n.attrs = map[string]string{"id": strconv.Itoa(len(s.ids)), "name": ""}
		return nil
	case "a:off", "a:ext":
		if len(n.attrs) != 2 || len(n.children) != 0 {
			return unsupported("invalid shape transform")
		}
		ax, ay, lo := "x", "y", 0
		if n.tag == "a:ext" {
			ax, ay, lo = "cx", "cy", minPictureExtent
		}
		x, e := pptNumber(n.attrs[ax], lo, s.width)
		if e != nil {
			return e
		}
		y, e := pptNumber(n.attrs[ay], lo, s.height)
		if e != nil {
			return e
		}
		n.attrs[ax] = strconv.Itoa(x)
		n.attrs[ay] = strconv.Itoa(y)
		if lo == 0 {
			s.rect.x, s.rect.y = x, y
		} else {
			s.rect.w, s.rect.h = x, y
		}
		return nil
	case "p:txBody", "a:txBody":
		return s.body(n, w)
	case "a:tbl":
		return s.table(n, w)
	case "a:blip":
		return s.ref(n, "r:embed", "image")
	}
	if !maps.Equal(n.attrs, w.attrs) || n.text != w.text || len(n.children) != len(w.children) {
		return unsupported("unsupported slide formatting")
	}
	for i, c := range n.children {
		if e := s.shape(c, w.children[i]); e != nil {
			return e
		}
	}
	return nil
}

func (s *deckSlide) body(n, w *deckNode) error {
	if len(n.attrs) != 0 || len(n.children) < 3 || !n.children[0].same(w.children[0]) || !n.children[1].same(w.children[1]) {
		return unsupported("unsupported text frame properties")
	}
	var height int64
	for _, p := range n.children[2:] {
		h, err := s.paragraphHeight(p, n.children[0].attrs["wrap"] == "none")
		if err != nil {
			return err
		}
		height += h
	}
	if height+91440 > int64(s.rect.h) {
		return unsupported("text exceeds the shape height")
	}
	return nil
}

func (s *deckSlide) paragraphHeight(p *deckNode, noWrap bool) (int64, error) {
	if p.tag != "a:p" || len(p.attrs) != 0 {
		return 0, unsupported("unsupported text paragraph")
	}
	runs := p.children
	indent := 0
	if len(runs) > 0 && runs[0].tag == "a:pPr" {
		pr := runs[0]
		if !pr.tags() {
			return 0, unsupported("unsupported list properties")
		}
		level, e := soleNumber(pr, "lvl", 0, 4)
		if e != nil {
			return 0, e
		}
		if level > 0 && !s.listBody {
			return 0, unsupported("list level outside a content placeholder")
		}
		indent = level * 457200
		runs = runs[1:]
		if level == 0 {
			p.children = runs
		}
	}
	if len(runs) == 0 {
		return 0, unsupported("empty paragraph")
	}
	var joined strings.Builder
	kept := p.children[:len(p.children)-len(runs)]
	var prev *deckNode
	var width int64
	maxSize := 0
	for _, r := range runs {

		t, size, err := s.textRun(r, noWrap)
		if err != nil {
			return 0, err
		}
		for _, c := range t.text {
			// Narrow Latin glyphs occupy at most two thirds of an em in the fixed Office fonts.
			switch {
			case strings.ContainsRune(" iljft.,:;!", c):
				width += int64(size * 85)
			case c >= 'a' && c <= 'z' && c != 'm' && c != 'w':
				width += int64(size * 108)
			default:
				width += int64(size * 127)
			}
		}

		maxSize = max(maxSize, size)
		joined.WriteString(t.text)
		if prev != nil && len(prev.children) == len(r.children) && (len(r.children) == 1 || prev.children[0].same(r.children[0])) {
			prior := prev.children[len(prev.children)-1]
			// Join groups once below to avoid quadratic repeated text concatenation.
			prior.children = append(prior.children, &deckNode{text: t.text})
		} else {
			kept = append(kept, r)
			prev = r
		}
	}
	str := joined.String()
	if str != strings.TrimSpace(str) || strings.Contains(str, "  ") {
		return 0, unsupported("redundant slide whitespace")
	}
	for _, r := range kept {
		if r.tag != "a:r" {
			continue
		}
		t := r.children[len(r.children)-1]
		if len(t.children) > 0 {
			var joined strings.Builder
			joined.WriteString(t.text)
			for _, more := range t.children {
				joined.WriteString(more.text)
			}
			t.text = joined.String()
			t.children = nil
		}
	}
	p.children = kept
	available := int64(s.rect.w - indent - 182880)
	if available < minPictureExtent {
		return 0, unsupported("text column too narrow")
	}
	// Text in a fixed-size box must fit. Wrap-none text boxes get a single
	// line; placeholder paragraphs may wrap within the inherited geometry.
	if noWrap && width > available {
		return 0, unsupported("text exceeds the shape width")
	}
	lines := max(1, (width+available-1)/available)

	return lines * int64(maxSize*160), nil
}

func (s *deckSlide) textRun(r *deckNode, noWrap bool) (*deckNode, int, error) {
	if r.tag != "a:r" || len(r.attrs) != 0 || !(r.tags("a:t") || r.tags("a:rPr", "a:t")) {
		return nil, 0, unsupported("unsupported text run")
	}
	t := r.children[len(r.children)-1]
	if len(t.attrs) != 0 || len(t.children) != 0 || t.text == "" {
		return nil, 0, unsupported("invalid slide text")
	}
	for _, ch := range t.text {
		if !(ch == ' ' || unicode.IsLetter(ch) && unicode.In(ch, unicode.Latin, unicode.Cyrillic) || ch >= '0' && ch <= '9' || unicode.IsPunct(ch) || ch < 127 && unicode.IsSymbol(ch)) || unicode.In(ch, unicode.Other_Default_Ignorable_Code_Point) {
			return nil, 0, unsupported("unsupported slide text character")
		}
	}
	size := s.font
	if len(r.children) == 2 {
		pr := r.children[0]
		for k, v := range pr.attrs {
			if !noWrap {
				return nil, 0, unsupported("explicit formatting with inherited layout style")
			}
			switch k {
			case "b", "i":
				if v != "1" {
					return nil, 0, unsupported("unsupported run emphasis")
				}
			case "sz":
				n, e := pptNumber(v, 1200, 5400)
				if e != nil {
					return nil, 0, e
				}
				if n == s.font {
					delete(pr.attrs, k)
				} else {
					pr.attrs[k] = strconv.Itoa(n)
				}
				size = n
			default:
				return nil, 0, unsupported("unsupported text style")
			}
		}
		if len(pr.children) != 0 {
			if !pr.tags("a:hlinkClick") {
				return nil, 0, unsupported("unsupported run property")
			}
			if e := s.ref(pr.children[0], "r:id", "hyperlink"); e != nil {
				return nil, 0, e
			}
		}
		if len(pr.attrs) == 0 && len(pr.children) == 0 {
			r.children = r.children[1:]
		}
	}
	if strings.TrimSpace(t.text) == "" && len(r.children) > 1 {
		return nil, 0, unsupported("formatting on blank text")
	}

	return t, size, nil
}

func (s *deckSlide) table(n, w *deckNode) error {
	if len(n.attrs) != 0 || len(n.children) < 3 || !n.children[0].same(w.children[0]) || n.children[1].tag != "a:tblGrid" {
		return unsupported("unsupported table style")
	}
	grid := n.children[1]
	if len(grid.attrs) != 0 || len(grid.children) == 0 || len(grid.children) > 64 {
		return unsupported("unsupported column count")
	}
	widths := make([]int, 0, len(grid.children))
	width := 0
	for _, col := range grid.children {
		if col.tag != "a:gridCol" || !col.tags() {
			return malformed("invalid table column")
		}
		v, e := soleNumber(col, "w", minPictureExtent, s.width)
		if e != nil {
			return e
		}
		width += v
		widths = append(widths, v)
	}
	frame := s.rect
	if width != frame.w {
		return unsupported("table widths differ from frame")
	}
	height := 0
	for _, row := range n.children[2:] {
		if row.tag != "a:tr" || len(row.children) != len(widths) {
			return unsupported("irregular slide table")
		}
		h, e := soleNumber(row, "h", minPictureExtent, s.height)
		if e != nil {
			return e
		}
		if h > frame.h-height {
			return unsupported("table rows exceed frame height")
		}
		height += h
		for i, cell := range row.children {
			if cell.tag != "a:tc" || len(cell.attrs) != 0 || !cell.tags("a:txBody", "a:tcPr") || !cell.children[1].same(w.children[2].children[0].children[1]) {
				return unsupported("unsupported slide table cell")
			}
			s.rect = slideRect{w: widths[i], h: h}
			if e := s.body(cell.children[0], w.children[2].children[0].children[0]); e != nil {
				return e
			}
		}
	}
	s.rect = frame
	if height != frame.h {
		return unsupported("table heights differ from frame")
	}
	return nil
}

func (s *deckSlide) slide(n, pattern *deckNode, layout int) error {
	if n.tag != "p:sld" || len(n.attrs) != 0 || !n.tags("p:cSld", "p:clrMapOvr") || !n.children[1].same(pattern.children[1]) {
		return unsupported("unsupported slide settings")
	}
	content := n.children[0]
	if len(content.attrs) != 0 || !content.tags("p:spTree") {
		return unsupported("unsupported slide content")
	}
	tree := content.children[0]
	sample := pattern.children[0].children[0]
	if len(tree.attrs) != 0 || len(tree.children) < 3 || len(tree.children) > 128 || !tree.children[1].same(sample.children[1]) {
		return unsupported("unsupported slide shape tree")
	}
	if e := s.shape(tree.children[0], sample.children[0]); e != nil {
		return e
	}
	for i, shape := range tree.children[2:] {
		var model *deckNode
		s.listBody = layout == 2 && i == 1
		s.font = 1800
		s.rect = slideRect{}
		if layout == 7 {
			for _, m := range sample.children[2:] {
				if m.tag == shape.tag {
					model = m
					break
				}
			}
		} else {
			if i >= len(sample.children)-2 {
				return unsupported("extra placeholder")
			}
			model = sample.children[i+2]
			switch {
			case layout == 1 && i == 0:
				s.rect = slideRect{685800, 2130425, 7772400, 1470025}
				s.font = 4400
			case layout == 1:
				s.rect = slideRect{1371600, 3886200, 6400800, 1752600}
				s.font = 3200
			case i == 0:
				s.rect = slideRect{457200, 274638, 8229600, 1143000}
				s.font = 4400
			default:
				s.rect = slideRect{457200, 1600200, 8229600, 4525963}
				s.font = 3200
			}
		}
		if model == nil {
			return unsupported("unsupported slide shape")
		}
		if e := s.shape(shape, model); e != nil {
			return e
		}
		if s.rect.w == 0 || s.rect.h == 0 || s.rect.x+s.rect.w > s.width || s.rect.y+s.rect.h > s.height {
			return unsupported("shape lies outside slide")
		}
		if slices.ContainsFunc(s.boxes, s.rect.overlaps) {
			return unsupported("overlapping slide shapes")
		}
		s.boxes = append(s.boxes, s.rect)
	}
	return nil
}
