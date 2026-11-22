package office

import (
	"io"
	"strconv"
	"strings"
	"unicode"
)

// NotesField is reported once when speaker notes need a per-file choice.
const NotesField = "Speaker notes"

// ErrNotesDecision requires an explicit decision before processing speaker notes.
var ErrNotesDecision = unsupported("speaker notes require a cleanup decision")

const canonicalAuthors = "/ppt/commentAuthors.xml"

func (d *deckBuilder) reviewParts() error {
	rels := d.p.rels[d.p.main]
	if rels == nil {
		return malformed("missing presentation relationships")
	}
	for _, r := range rels.Items {
		switch r.Type {
		case officeRelationshipPrefix + "notesMaster":
			if d.notesMaster {
				return malformed("duplicate notes master")
			}
			d.notesMaster = true
			for name, hash := range notesLayoutHashes {
				part := d.p.parts[name]
				if part == nil || !matchesLayout(part.Bytes(), hash) {
					return unsupported("unsupported notes master")
				}
				d.seen[name] = true
				if d.choices.Notes == Keep {
					d.types[name] = d.p.ct.TypeOf(name)
					if e := addOutputPart(d.b, d.out, name, func(w io.Writer) error { _, err := w.Write(part.Bytes()); return err }); e != nil {
						return e
					}
				}
			}
		case officeRelationshipPrefix + "commentAuthors":
			if d.authorTarget != "" {
				return malformed("multiple comment author lists")
			}
			t, e := ResolveTarget(d.p.main, r.Target)
			if e != nil {
				return e
			}
			d.authorTarget = t
			d.seen[t] = true
			n, free, e := parseDeckXML(d.b, d.p.parts[t].Bytes())
			if e != nil {
				return e
			}
			defer free()
			if n.tag != "p:cmAuthorLst" || len(n.attrs) != 0 {
				return malformed("invalid comment author list")
			}
			d.authors = map[string]bool{}
			for _, c := range n.children {
				if c.tag != "p:cmAuthor" || len(c.attrs) != 5 || !c.tags() {
					return unsupported("unsupported comment author")
				}
				for _, k := range []string{"name", "initials"} {
					if _, ok := c.attrs[k]; !ok {
						return malformed("missing author property")
					}
				}
				for _, k := range []string{"id", "lastIdx", "clrIdx"} {
					if _, e := pptNumber(c.attrs[k], 0, 2147483647); e != nil {
						return e
					}
				}
				i, _ := pptNumber(c.attrs["id"], 0, 2147483647)
				id := strconv.Itoa(i)
				if d.authors[id] {
					return malformed("duplicate comment author")
				}
				d.authors[id] = true
			}
		}
	}
	return nil
}

func (d *deckBuilder) notes(src, slide, dst string) (string, bool, error) {
	if !d.notesMaster {
		return "", false, malformed("missing notes master")
	}
	n, free, e := parseDeckXML(d.b, d.p.parts[src].Bytes())
	if e != nil {
		return "", false, e
	}
	defer free()
	model := d.patterns.children[3]
	if n.tag != model.tag || len(n.attrs) != 0 || !n.tags("p:cSld", "p:clrMapOvr") || !n.children[1].same(model.children[1]) {
		return "", false, unsupported("unsupported speaker notes")
	}
	cs := n.children[0]
	if len(cs.attrs) != 0 || !cs.tags("p:spTree") {
		return "", false, unsupported("unsupported notes content")
	}
	tree := cs.children[0]
	if len(tree.attrs) != 0 || !tree.tags("p:nvGrpSpPr", "p:grpSpPr", "p:sp", "p:sp", "p:sp") {
		return "", false, unsupported("unsupported notes shapes")
	}
	m := model.children[0].children[0]
	s := deckSlide{ids: map[int]bool{}, rect: slideRect{w: 6300000, h: 7000000}, font: 1800}
	for i, c := range tree.children {
		if i == 1 {
			if !c.same(m.children[i]) {
				return "", false, unsupported("unsupported notes transform")
			}
			continue
		}
		if e := s.shape(c, m.children[i]); e != nil {
			return "", false, e
		}
	}
	rels := d.p.rels[src]
	if rels == nil || len(rels.Items) != 2 {
		return "", false, malformed("missing notes references")
	}
	selected := make([]Relationship, 0, 2)
	seen := map[string]bool{}
	for _, r := range rels.Items {
		t, e := ResolveTarget(src, r.Target)
		if e != nil {
			return "", false, e
		}
		if seen[r.Type] {
			return "", false, malformed("duplicate notes reference")
		}
		seen[r.Type] = true
		switch r.Type {
		case officeRelationshipPrefix + "slide":
			if t != slide {
				return "", false, malformed("notes reference another slide")
			}
			r.Target = dst
		case officeRelationshipPrefix + "notesMaster":
			if t != "/ppt/notesMasters/notesMaster1.xml" {
				return "", false, malformed("unknown notes master")
			}
			r.Target = t
		default:
			return "", false, unsupported("unsupported notes relationship")
		}
		selected = append(selected, r)
	}
	d.seen[src] = true
	d.seen[relationshipPartName(src)] = true
	switch d.choices.Notes {
	case Ask:
		return "", false, ErrNotesDecision
	case Remove:
		return "", false, nil
	case Keep:
	default:
		return "", false, unsupported("invalid notes choice")
	}
	name := "/ppt/notesSlides/notesSlide" + strconv.Itoa(d.notesCount) + ".xml"
	plan, e := planRelationships(d.b, name, selected)
	if e != nil {
		return "", false, e
	}
	defer plan.Release()
	if e := d.writePlan(name, plan); e != nil {
		return "", false, e
	}
	d.types[name] = pptType + "notesSlide+xml"
	return name, true, storeDeckNode(d.b, d.out, name, n)
}

func (d *deckBuilder) comments(src, dst string) (string, bool, error) {
	n, free, e := parseDeckXML(d.b, d.p.parts[src].Bytes())
	if e != nil {
		return "", false, e
	}
	defer free()
	if n.tag != "p:cmLst" || len(n.attrs) != 0 || len(n.children) == 0 || len(d.authors) == 0 {
		return "", false, unsupported("unsupported slide comment list")
	}
	for _, c := range n.children {
		if c.tag != "p:cm" || !c.tags("p:pos", "p:text") {
			return "", false, malformed("invalid slide comment")
		}
		author, e := pptNumber(c.attrs["authorId"], 0, 2147483647)
		if e != nil || !d.authors[strconv.Itoa(author)] {
			return "", false, malformed("unknown comment author")
		}
		for k := range c.attrs {
			if k != "authorId" && k != "idx" && k != "dt" {
				return "", false, unsupported("unsupported comment metadata")
			}
		}
		if _, e := pptNumber(c.attrs["idx"], 1, 2147483647); e != nil {
			return "", false, e
		}
		pos, txt := c.children[0], c.children[1]
		if len(pos.attrs) != 2 || !pos.tags() || len(txt.attrs) != 0 || !txt.tags() || strings.TrimSpace(txt.text) == "" {
			return "", false, unsupported("unsupported slide comment")
		}
		for _, k := range []string{"x", "y"} {
			v, e := pptNumber(pos.attrs[k], 0, 2147483647)
			if e != nil {
				return "", false, e
			}
			pos.attrs[k] = strconv.Itoa(v)
		}
		for _, ch := range txt.text {
			if unicode.IsControl(ch) && ch != '\n' || unicode.In(ch, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
				return "", false, unsupported("invisible character in slide comment")
			}
		}
		d.commentCount++
		c.attrs = map[string]string{"authorId": "0", "idx": strconv.Itoa(d.commentCount)}
	}
	d.seen[src] = true
	switch d.choices.Comments {
	case Ask:
		return "", false, ErrCommentDecision
	case Remove:
		return "", false, nil
	case Keep:
	default:
		return "", false, unsupported("invalid comment choice")
	}
	name := "/ppt/comments/comment" + strings.TrimSuffix(strings.TrimPrefix(dst, "/ppt/slides/slide"), ".xml") + ".xml"
	d.types[name] = pptType + "comments+xml"
	return name, true, storeDeckNode(d.b, d.out, name, n)
}
func (d *deckBuilder) writeAuthors() error {
	d.types[canonicalAuthors] = pptType + "commentAuthors+xml"
	n := deckNode{tag: "p:cmAuthorLst", children: []*deckNode{{tag: "p:cmAuthor", attrs: map[string]string{"id": "0", "name": "Anonymous", "initials": "A", "lastIdx": strconv.Itoa(d.commentCount), "clrIdx": "0"}}}}
	return storeDeckNode(d.b, d.out, canonicalAuthors, &n)
}
