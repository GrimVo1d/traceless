package office

import (
	"encoding/xml"
	"strconv"
	"strings"
	"unicode"
)

// Number by first encounter, including forward links in a table of contents.
type navigation struct {
	names  map[string]string
	ids    map[string]string
	closed int
	active string
}

func (n *navigation) target(name string) (string, error) {
	if len(name) == 0 || len(name) > 160 {
		return "", unsupported("invalid bookmark length")
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return "", unsupported("unsupported bookmark name")
		}
	}
	if n.names == nil {
		n.names = make(map[string]string)
		n.ids = make(map[string]string)
	}
	if n.names[name] == "" {
		if len(n.names) >= 512 {
			return "", unsupported("too many bookmarks")
		}
		n.names[name] = "Mark" + strconv.Itoa(len(n.names)+1)
	}
	return n.names[name], nil
}

func (s *storyWriter) bookmark(t xml.StartElement, parent string) error {
	if parent != "p" || s.root != "document" {
		return unsupported("misplaced bookmark")
	}
	a, err := styleAttrs(t)
	if err != nil {
		return err
	}
	id, err := decimalID(a["id"])
	if err != nil {
		return err
	}
	n := &s.navigation
	if err := s.flushRun(); err != nil {
		return err
	}
	s.emptyAnchor = t.Name
	s.pContentSeen = true
	s.lastLinkID = ""
	if t.Name.Local == "bookmarkEnd" {
		if len(a) != 1 || n.active != id {
			return malformed("unmatched bookmark end")
		}
		n.active = ""
		n.closed++
		return writeString(s.out, `<w:bookmarkEnd w:id="`+strconv.Itoa(n.closed)+`"/>`)
	}
	if len(a) != 2 || n.active != "" || n.ids[id] != "" {
		return unsupported("duplicate or overlapping bookmark")
	}
	name, err := n.target(a["name"])
	if err != nil {
		return err
	}
	for _, v := range n.ids {
		if v == name {
			return malformed("duplicate bookmark name")
		}
	}
	n.ids[id] = name
	n.active = id
	return writeString(s.out, `<w:bookmarkStart w:id="`+strconv.Itoa(n.closed+1)+`" w:name="`+name+`"/>`)
}

func (s *storyWriter) link(t xml.StartElement) (string, error) {
	for _, a := range t.Attr {
		if a.Name == (xml.Name{Space: wordprocessingNS, Local: "anchor"}) {
			attrs, err := styleAttrs(t)
			if err != nil || s.root != "document" || len(attrs) != 1 && !(len(attrs) == 2 && attrs["history"] == "1") {
				return "", unsupported("unsupported internal link")
			}
			name, err := s.navigation.target(a.Value)
			return "#" + name, err
		}
	}
	id, _, err := simpleAttributes(s.b, t, s.plan)
	return id, err
}

func linkMarkup(id string) string {
	if strings.HasPrefix(id, "#") {
		return `<w:hyperlink w:anchor="` + id[1:] + `">`
	}
	return `<w:hyperlink r:id="` + id + `">`
}
