package office

import (
	"fmt"
	"io"
	"strings"

	"traceless/internal/format"
	zipformat "traceless/internal/format/zip"
)

// InspectDOCXPackage validates the ZIP and OPC structure of a DOCX candidate
// and returns the path of its main document. It does not clean document
// parts; the returned ZIP findings include entries with no content handler.
func InspectDOCXPackage(b *format.Budget, r io.Reader) (string, []format.Field, error) {
	p := &packagePolicy{}
	h := zipformat.Handler{Parts: func(b *format.Budget) zipformat.PartPolicy {
		p.budget = b
		return p
	}}
	fields, err := h.Inspect(b, r)
	if err != nil {
		return "", nil, err
	}
	return p.main, fields, nil
}

// packagePolicy retains only names and control records until the ZIP central
// directory has confirmed the archive's view of every entry.
type packagePolicy struct {
	budget *format.Budget
	parts  map[string]bool
	ct     *ContentTypes
	rels   map[string]*Relationships
	held   int64
	main   string
}

func (p *packagePolicy) Resolve(name string, _ []byte) (format.Handler, bool, error) {
	part := "/" + name
	if !validPartName(part) {
		return nil, true, malformed("invalid package part name")
	}
	if p.parts == nil {
		p.parts = make(map[string]bool)
	}
	if p.parts[part] {
		return nil, true, malformed("duplicate package part")
	}
	n := int64(128 + len(part))
	if err := p.budget.Hold(n); err != nil {
		return nil, true, err
	}
	p.held += n
	p.parts[part] = true
	if part == "/[Content_Types].xml" || strings.HasSuffix(part, ".rels") {
		return controlPart{p: p, name: part}, true, nil
	}
	return nil, false, nil
}

func (p *packagePolicy) Finish() error {
	main, err := ValidateDOCX(p.ct, p.parts, p.rels)
	if err != nil {
		return err
	}
	p.main = main
	return nil
}

func (p *packagePolicy) Close() {
	if p.ct != nil {
		p.ct.Release()
		p.ct = nil
	}
	for _, rels := range p.rels {
		rels.Release()
	}
	p.rels = nil
	p.parts = nil
	if p.budget != nil {
		p.budget.Release(p.held)
		p.held = 0
	}
}

// controlPart parses OPC records during Inspect. Strip and Verify refuse
// them until the package and document parts can be rebuilt together.
type controlPart struct {
	p    *packagePolicy
	name string
}

func (controlPart) Name() string      { return "Office control part" }
func (controlPart) Match([]byte) bool { return false }
func (h controlPart) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	if err := h.parse(b, r); err != nil {
		return nil, err
	}
	if h.name == "/[Content_Types].xml" {
		return nil, nil
	}
	source, _ := RelationshipSource(h.name) // parse already checked the name.
	rels := h.p.rels[source]
	fields := make([]format.Field, 0, min(len(rels.Items), maxExternalFindings))
	extra := 0
	for _, rel := range rels.Items {
		if !rel.External {
			continue
		}
		if len(fields) >= maxExternalFindings {
			extra++
			continue
		}
		fields = append(fields, format.Field{Name: "External relationship", Value: rel.Target})
	}
	if extra > 0 {
		fields = append(fields, format.Field{Name: "Additional external relationships", Value: fmt.Sprintf("%d not listed", extra)})
	}
	return fields, nil
}

func (h controlPart) parse(b *format.Budget, r io.Reader) error {
	if h.name == "/[Content_Types].xml" {
		if h.p.ct != nil {
			return malformed("duplicate content types part")
		}
		ct, err := ParseContentTypes(b, r)
		if err != nil {
			return err
		}
		h.p.ct = ct
		return nil
	}
	source, err := RelationshipSource(h.name)
	if err != nil {
		return err
	}
	if h.p.rels == nil {
		h.p.rels = make(map[string]*Relationships)
	}
	if h.p.rels[source] != nil {
		return malformed("duplicate relationships part")
	}
	rels, err := ParseRelationships(b, r)
	if err != nil {
		return err
	}
	h.p.rels[source] = rels
	return nil
}

// maxExternalFindings bounds the temporary inspection report for one table.
const maxExternalFindings = 64

func (controlPart) Strip(*format.Budget, io.Reader, io.Writer) error {
	return unsupported("DOCX stripping is not implemented")
}
func (controlPart) Verify(*format.Budget, io.Reader) error {
	return unsupported("DOCX verification is not implemented")
}
