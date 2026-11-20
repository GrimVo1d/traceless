package office

import (
	"io"
	"slices"
	"strconv"

	"traceless/internal/format"
)

// relationshipPlan holds the edges that will be written and the replacements
// for relationship IDs referenced by the owning Word XML part. The caller
// must update those references before writing the package.
type relationshipPlan struct {
	Source string
	Items  []Relationship
	IDs    map[string]string
	ByID   map[string]Relationship
	budget *format.Budget
	held   int64
}

// Release returns the temporary graph memory to the shared budget.
func (p *relationshipPlan) Release() {
	if p == nil || p.budget == nil {
		return
	}
	p.Items = nil
	p.IDs = nil
	p.ByID = nil
	p.budget.Release(p.held)
	p.held = 0
	p.budget = nil
}

// Write emits the relationship table only after its owner has been rebuilt
// with the ID mapping. Internal targets are absolute and duplicate edges
// have one relationship and one canonical ID.
func (p *relationshipPlan) Write(w io.Writer) error {
	return writeRelationships(w, p.Source, &Relationships{Items: p.Items})
}

// planRelationships normalizes internal targets, orders edges by their
// meaning, collapses identical edges, and assigns rId1..rIdN. A source XML
// parser must use the returned IDs map for every relationship reference.
func planRelationships(b *format.Budget, source string, selected []Relationship) (_ *relationshipPlan, err error) {
	if source != "/" && !validPartName(source) {
		return nil, malformed("invalid relationship source")
	}
	if len(selected) > maxXMLRecords {
		return nil, unsupported("more than %d relationships", maxXMLRecords)
	}
	if err := b.Work(int64(len(selected)) * 16); err != nil {
		return nil, err
	}
	// This covers the working slice, ID map, output slice, normalized target
	// strings, and map growth at the maximum 4096 relationships.
	held := int64(0)
	for _, rel := range selected {
		held += int64(512 + len(source) + len(rel.ID) + len(rel.Type) + 2*len(rel.Target))
	}
	if err := b.Hold(held); err != nil {
		return nil, err
	}
	p := &relationshipPlan{Source: source, budget: b, held: held}
	defer func() {
		if err != nil {
			p.Release()
		}
	}()
	work := make([]Relationship, len(selected))
	p.IDs = make(map[string]string, len(selected))
	p.ByID = make(map[string]Relationship, len(selected))
	for i, rel := range selected {
		if !validID(rel.ID) || !validURI(rel.Type) || !validTarget(rel.Target) {
			return nil, malformed("invalid relationship")
		}
		if _, exists := p.IDs[rel.ID]; exists {
			return nil, malformed("duplicate relationship ID")
		}
		p.IDs[rel.ID] = ""
		p.ByID[rel.ID] = rel
		if !rel.External {
			rel.Target, err = ResolveTarget(source, rel.Target)
			if err != nil {
				return nil, err
			}
		}
		work[i] = rel
	}
	slices.SortFunc(work, compareRelationships)
	p.Items = make([]Relationship, 0, len(work))
	for _, rel := range work {
		oldID := rel.ID
		if len(p.Items) == 0 || compareRelationships(p.Items[len(p.Items)-1], rel) != 0 {
			rel.ID = "rId" + strconv.Itoa(len(p.Items)+1)
			p.Items = append(p.Items, rel)
		}
		p.IDs[oldID] = p.Items[len(p.Items)-1].ID
	}
	return p, nil
}
