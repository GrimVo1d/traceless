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
