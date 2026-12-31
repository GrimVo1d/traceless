package office

import (
	"bytes"
	"io"
	"strings"

	"traceless/internal/format"
	zipformat "traceless/internal/format/zip"
)

// capturedPackage retains each decompressed part until ZIP's central
// directory and the OPC graph are validated. This costs memory, but makes
// output decisions independent of the order of parts in the source archive.
type capturedPackage struct {
	budget       *format.Budget
	parts        map[string]*format.Buffer
	ct           *ContentTypes
	rels         map[string]*Relationships
	main         string
	held         int64
	ready        bool
	presentation bool
	spreadsheet  bool
}

func (p *capturedPackage) Resolve(name string, _ []byte) (format.Handler, bool, error) {
	part := "/" + name
	if !validPartName(part) {
		return nil, true, malformed("invalid package part name")
	}
	if p.parts == nil {
		p.parts = make(map[string]*format.Buffer)
	}
	if p.parts[part] != nil {
		return nil, true, malformed("duplicate package part")
	}
	n := int64(256 + len(part))
	if err := p.budget.Hold(n); err != nil {
		return nil, true, err
	}
	p.held += n
	p.parts[part] = format.NewBuffer(p.budget)
	return capturedPart{p.parts[part]}, true, nil
}

func (p *capturedPackage) Finish() error {
	ctPart := p.parts["/[Content_Types].xml"]
	if ctPart == nil {
		return malformed("missing content types part")
	}
	ct, err := ParseContentTypes(p.budget, bytes.NewReader(ctPart.Bytes()))
	if err != nil {
		return err
	}
	p.ct = ct
	p.rels = make(map[string]*Relationships)
	names := make(map[string]bool, len(p.parts))
	for part, data := range p.parts {
		names[part] = true
		if !strings.HasSuffix(part, ".rels") {
			continue
		}
		source, err := RelationshipSource(part)
		if err != nil {
			return err
		}
		if p.rels[source] != nil {
			return malformed("duplicate relationships part")
		}
		rels, err := ParseRelationships(p.budget, bytes.NewReader(data.Bytes()))
		if err != nil {
			return err
		}
		p.rels[source] = rels
	}
	types := docxRelationshipTypes
	if root := p.rels["/"]; root != nil {
		for _, rel := range root.Items {
			if rel.Type == officeDocumentRelationship && !rel.External {
				target, err := ResolveTarget("/", rel.Target)
				if err != nil {
					return err
				}
				if ct.TypeOf(target) == xlMain {
					p.spreadsheet = true
					types = xlTypes
					break
				}
				if ct.TypeOf(target) == pptMain {
					p.presentation = true
					types = pptRelationshipTypes
					break
				}
			}
		}
	}
	main, err := validateGraph(p.ct, names, p.rels, types)
	if err != nil {
		return err
	}
	p.main = main
	p.ready = true
	return nil
}

func (p *capturedPackage) Close() {
	if !p.ready {
		p.Release()
	}
}

// Release returns all retained part and graph memory to the shared budget.
func (p *capturedPackage) Release() {
	for _, data := range p.parts {
		data.Release()
	}
	p.parts = nil
	if p.ct != nil {
		p.ct.Release()
		p.ct = nil
	}
	for _, rels := range p.rels {
		rels.Release()
	}
	p.rels = nil
	if p.budget != nil {
		p.budget.Release(p.held)
		p.held = 0
		p.budget = nil
	}
}

type capturedPart struct{ data *format.Buffer }

// captureCopyMemory bounds the one scratch buffer used to retain an entry.
const captureCopyMemory = 32 << 10

func (capturedPart) Name() string      { return "DOCX part" }
func (capturedPart) Match([]byte) bool { return false }
func (h capturedPart) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	if err := b.Hold(captureCopyMemory); err != nil {
		return nil, err
	}
	defer b.Release(captureCopyMemory)
	_, err := io.CopyBuffer(h.data, r, make([]byte, captureCopyMemory))
	return nil, err
}
func (capturedPart) Strip(*format.Budget, io.Reader, io.Writer) error {
	return unsupported("DOCX part must be rebuilt after package validation")
}
func (capturedPart) Verify(*format.Budget, io.Reader) error {
	return unsupported("DOCX part must be verified after package validation")
}

// capturePackage uses the existing ZIP walker as the only archive reader.
func capturePackage(b *format.Budget, r io.Reader) (*capturedPackage, []format.Field, error) {
	p := &capturedPackage{budget: b}
	h := zipformat.Handler{Parts: func(*format.Budget) zipformat.PartPolicy { return p }}
	fields, err := h.Inspect(b, r)
	if err != nil {
		p.Release()
		return nil, nil, err
	}
	return p, fields, nil
}
