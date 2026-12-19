package office

import (
	"encoding/xml"
	"strconv"
)

// revisionState handles text insertions and deletions inside one paragraph.
// A revision with non-text content may affect layout or package references.
type revisionState struct {
	kind     string
	sequence int
	text     bool
}

func (s *revisionState) begin(t xml.StartElement, parent string, choices *storyChoices) error {
	if parent != "p" || s.kind != "" {
		return unsupported("nested or misplaced revision")
	}
	a, err := styleAttrs(t)
	if err != nil {
		return err
	}
	if _, err := strconv.ParseUint(a["id"], 10, 32); err != nil {
		return malformed("invalid revision ID")
	}
	if _, ok := a["author"]; !ok {
		return malformed("missing revision author")
	}
	for name := range a {
		if name != "id" && name != "author" && name != "date" {
			return unsupported("unknown revision attribute")
		}
	}
	if choices == nil || choices.revisions != Remove && choices.revisions != Keep {
		return ErrRevisionDecision
	}
	choices.foundRevisions = true
	s.kind, s.text = t.Name.Local, false
	s.sequence++
	return nil
}

func (s *revisionState) attrs() string {
	return ` w:id="` + strconv.Itoa(s.sequence) + `" w:author=""`
}

// ErrRevisionDecision signals that tracked changes need a per-file choice.
var ErrRevisionDecision = unsupported("tracked changes require a cleanup decision")

// RevisionField identifies tracked text in an inspection report.
const RevisionField = "Tracked changes"

// Formatting revisions hold the previous properties. Accepting the change
// drops that snapshot while retaining the active formatting.
type propertyChange struct {
	group                string
	opened, closed, leaf bool
	order                int
}

func (s *storyWriter) beginChange(t xml.StartElement, parent string) error {
	if parent+"Change" != t.Name.Local || s.root != "document" || s.revision.kind != "" {
		return unsupported("misplaced property change")
	}
	order, written := &s.pPrOrder, &s.pPrWritten
	if parent == "rPr" {
		order, written = &s.rPrOrder, &s.rPrWritten
	}
	if *order >= 100 {
		return malformed("duplicate property change")
	}
	*order = 100
	if err := s.revision.begin(t, "p", s.choices); err != nil {
		return err
	}
	s.change = propertyChange{group: parent}
	if s.choices.revisions == Remove {
		return nil
	}
	if !*written {
		if err := writeString(s.out, "<w:"+parent+">"); err != nil {
			return err
		}
		*written = true
	}
	return writeString(s.out, "<w:"+t.Name.Local+s.revision.attrs()+"><w:"+parent+">")
}

func (s *storyWriter) readChange(token xml.Token) error {
	c := &s.change
	switch t := token.(type) {
	case xml.StartElement:
		if t.Name.Space != wordprocessingNS || c.closed || c.leaf {
			return unsupported("invalid property snapshot")
		}
		if !c.opened {
			if t.Name.Local != c.group || len(t.Attr) != 0 {
				return malformed("missing previous properties")
			}
			c.opened = true
			return nil
		}
		name := t.Name.Local
		order := paragraphPropertyOrder(name)
		if c.group == "rPr" {
			order = runPropertyOrder(name)
		}
		if order <= c.order || name == "vanish" || name == "rStyle" || name == "pStyle" || name == "numPr" {
			return unsupported("unsupported previous formatting")
		}
		attrs, err := propertyAttributes(t, true)
		if err != nil {
			return err
		}
		c.order, c.leaf = order, true
		if s.choices.revisions == Keep && !(name == "jc" && attrs == "") {
			return writeString(s.out, "<w:"+name+attrs+"/>")
		}
	case xml.EndElement:
		if c.leaf {
			c.leaf = false
			return nil
		}
		if !c.opened {
			return malformed("empty property change")
		}
		if !c.closed {
			c.closed = true
			return nil
		}
		s.revision.kind = ""
		group := c.group
		*c = propertyChange{}
		if s.choices.revisions == Keep {
			return writeString(s.out, "</w:"+group+"></w:"+group+"Change>")
		}
	case xml.CharData:
		return onlyWhitespace(t)
	default:
		return unsupported("unexpected change markup")
	}
	return nil
}
