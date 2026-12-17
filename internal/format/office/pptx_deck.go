package office

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const deckMain = "/ppt/presentation.xml"
const printerType = pptType + "printerSettings"
const thumbRel = "http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail"
const printerPart = "/ppt/printerSettings/printerSettings1.bin"

func matchesLayout(data []byte, digest string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == digest
}
func officeDeck(p *capturedPackage) bool {
	// Only the known theme selects this family. Its master and every layout
	// are independently checked before writing anything.
	const theme = "/ppt/theme/theme1.xml"
	part := p.parts[theme]
	return part != nil && matchesLayout(part.Bytes(), officeLayoutHashes[theme])
}

type deckBuilder struct {
	b                        *format.Budget
	p                        *capturedPackage
	out                      map[string]*format.Buffer
	types                    map[string]string
	seen                     map[string]bool
	patterns                 *deckNode
	media                    map[string]string
	width, height            int
	choices                  Presentation
	notesCount, commentCount int
	authors                  map[string]bool
	authorTarget             string
	notesMaster              bool
}

func prepareOfficeDeck(b *format.Budget, p *capturedPackage, h Presentation) (_ map[string]*format.Buffer, err error) {
	patterns, release, err := parseDeckXML(b, deckPatterns)
	if err != nil {
		return nil, err
	}
	defer release()
	held := int64(len(p.parts)) * 512
	if err := b.Hold(held); err != nil {
		return nil, err
	}
	defer b.Release(held)
	d := deckBuilder{choices: h, b: b, p: p, out: map[string]*format.Buffer{}, types: map[string]string{}, seen: map[string]bool{canonicalTypes: true, canonicalRootRels: true}, patterns: patterns, media: map[string]string{}}
	defer func() {
		if err != nil {
			releaseParts(d.out)
		}
	}()
	for name, digest := range officeLayoutHashes {
		part := p.parts[name]
		optional := name == printerPart || name == "/ppt/viewProps.xml" || name == "/ppt/presProps.xml"
		if part == nil && optional {
			continue
		}
		if part == nil || !matchesLayout(part.Bytes(), digest) {
			return nil, unsupported("unsupported Office master, layout or settings")
		}
		d.seen[name] = true
		if optional {
			continue
		}
		d.types[name] = p.ct.TypeOf(name)
		if err := addOutputPart(b, d.out, name, func(w io.Writer) error { _, e := w.Write(part.Bytes()); return e }); err != nil {
			return nil, err
		}
	}
	if err := d.root(); err != nil {
		return nil, err
	}
	if err := d.reviewParts(); err != nil {
		return nil, err
	}
	if err := d.presentation(); err != nil {
		return nil, err
	}
	for name := range p.parts {
		if !d.seen[name] {
			return nil, unsupported("unaccounted presentation part")
		}
	}
	names := map[string]bool{}
	for name := range d.out {
		names[name] = true
	}
	ct := ContentTypes{Defaults: map[string]string{"rels": relationshipsContentType}, Overrides: d.types}
	err = addOutputPart(b, d.out, canonicalTypes, func(w io.Writer) error { return writeContentTypes(w, &ct, names) })
	if err != nil {
		return nil, err
	}
	return d.out, nil
}

func (d *deckBuilder) root() error {
	for _, r := range d.p.rels["/"].Items {
		t, e := ResolveTarget("/", r.Target)
		if e != nil {
			return e
		}
		if r.Type == officeDocumentRelationship {
			continue
		}
		var root xml.Name
		switch r.Type {
		case thumbRel:
			if d.p.ct.TypeOf(t) != "image/jpeg" {
				return unsupported("unsupported preview image")
			}
			if matchesLayout(d.p.parts[t].Bytes(), defaultPreviewHash) {
				break
			}
			_, data, e := rebuildImage(d.b, "image/jpeg", d.p.parts[t])
			if e != nil {
				return e
			}
			data.Release()
		case standardCoreProperties, writerCoreProperties:
			root = xml.Name{Space: coreNS, Local: "coreProperties"}
		case officeRelationshipPrefix + "extended-properties":
			root = xml.Name{Space: propsBase + "extended-properties", Local: "Properties"}
		case officeRelationshipPrefix + "custom-properties":
			root = xml.Name{Space: propsBase + "custom-properties", Local: "Properties"}
		default:
			return unsupported("unsupported package relationship")
		}
		if root.Local != "" {
			if e := inspectOfficeXML(d.b, bytes.NewReader(d.p.parts[t].Bytes()), root, &format.Report{}); e != nil {
				return e
			}
		}
		d.seen[t] = true
	}
	return addOutputPart(d.b, d.out, canonicalRootRels, func(w io.Writer) error {
		return writeRelationships(w, "/", &Relationships{Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: deckMain}}})
	})
}
func (d *deckBuilder) writePlan(source string, plan *relationshipPlan) error {
	return addOutputPart(d.b, d.out, relationshipPartName(source), plan.Write)
}
func (d *deckBuilder) presentation() error {
	src := d.p.main
	n, release, e := parseDeckXML(d.b, d.p.parts[src].Bytes())
	if e != nil {
		return e
	}
	defer release()
	if err := d.presentationDefaults(n); err != nil {
		return err
	}
	master, list := n.children[0], n.children[1]
	if len(master.attrs) != 0 || !master.tags("p:sldMasterId") || len(list.attrs) != 0 || len(list.children) == 0 || len(list.children) > 256 {
		return unsupported("invalid master or slide list")
	}
	m := master.children[0]
	if !m.tags() || len(m.attrs) != 2 || m.attrs["id"] != "2147483648" {
		return unsupported("unsupported master reference")
	}

	byID, selected, err := d.presentationRelationships(m.attrs["r:id"])
	if err != nil {
		return err
	}
	selected, err = d.rebuildSlides(list, byID, selected)
	if err != nil {
		return err
	}
	plan, e := planRelationships(d.b, deckMain, selected)
	if e != nil {
		return e
	}
	defer plan.Release()
	for _, elem := range append(slices.Clone(list.children), m) {
		id := plan.IDs[elem.attrs["r:id"]]
		if id == "" {
			return malformed("missing main relationship")
		}
		elem.attrs["r:id"] = id
	}
	if e := d.writePlan(deckMain, plan); e != nil {
		return e
	}
	d.seen[src] = true
	d.seen[relationshipPartName(src)] = true
	d.types[deckMain] = pptMain
	return storeDeckNode(d.b, d.out, deckMain, n)
}

func (d *deckBuilder) presentationDefaults(n *deckNode) error {
	if n.tag != "p:presentation" || !n.tags("p:sldMasterIdLst", "p:sldIdLst", "p:sldSz", "p:notesSz", "p:defaultTextStyle") {
		return unsupported("unsupported presentation settings")
	}
	for k, v := range n.attrs {
		if !(k == "saveSubsetFonts" && v == "1" || k == "autoCompressPictures" && v == "0") {
			return unsupported("unknown presentation property")
		}
	}
	n.attrs = nil
	defaults, free, e := parseDeckXML(d.b, []byte("<defaults"+deckNamespaces+">"+officeDefaultTextStyle+"</defaults>"))
	if e != nil {
		return e
	}
	defer free()
	if !n.children[4].same(defaults.children[0]) || !maps.Equal(n.children[3].attrs, map[string]string{"cx": "6858000", "cy": "9144000"}) || !n.children[3].tags() {
		return unsupported("unsupported presentation text defaults")
	}
	sz := n.children[2]
	if !sz.tags() || len(sz.attrs) > 3 || sz.attrs["cy"] != "6858000" {
		return unsupported("unsupported slide size")
	}
	for k := range sz.attrs {
		if k != "cx" && k != "cy" && k != "type" {
			return unsupported("unsupported slide dimensions")
		}
	}
	switch sz.attrs["cx"] {
	case "9144000":
		d.width = 9144000
	case "12192000":
		d.width = 12192000
	default:
		return unsupported("unsupported slide width")
	}
	switch sz.attrs["type"] {
	case "screen4x3", "screen16x9", "custom", "":
	default:
		return unsupported("unsupported slide size preset")
	}
	// The physical size determines the page. Normalize the redundant preset.
	if d.width == 9144000 {
		sz.attrs["type"] = "screen4x3"
	} else {
		sz.attrs["type"] = "screen16x9"
	}
	d.height = 6858000
	return nil
}

func (d *deckBuilder) presentationRelationships(masterID string) (map[string]Relationship, []Relationship, error) {
	src := d.p.main
	byID := map[string]Relationship{}
	var selected []Relationship
	if d.p.rels[src] == nil {
		return nil, nil, malformed("missing presentation relationships")
	}
	for _, r := range d.p.rels[src].Items {
		target, e := ResolveTarget(src, r.Target)
		if e != nil {
			return nil, nil, e
		}
		r.Target = target
		kind := strings.TrimPrefix(r.Type, officeRelationshipPrefix)
		switch kind {
		case "notesMaster":
			if !d.notesMaster || target != "/ppt/notesMasters/notesMaster1.xml" {
				return nil, nil, unsupported("unknown notes master")
			}
			if d.choices.Notes != Keep {
				continue
			}
		case "commentAuthors":
			if target != d.authorTarget {
				return nil, nil, malformed("unknown comment author list")
			}
			if d.choices.Comments != Keep {
				continue
			}
			r.Target = canonicalAuthors
		case "slide":
			byID[r.ID] = r
			continue
		case "slideMaster":
			if target != "/ppt/slideMasters/slideMaster1.xml" || r.ID != masterID {
				return nil, nil, unsupported("unexpected slide master")
			}
		case "theme":
			if target != "/ppt/theme/theme1.xml" {
				return nil, nil, unsupported("unexpected theme")
			}
		case "tableStyles":
			if target != "/ppt/tableStyles.xml" {
				return nil, nil, unsupported("unexpected table styles")
			}
		case "printerSettings", "presProps", "viewProps":
			if !d.seen[target] {
				return nil, nil, unsupported("unknown editing settings")
			}
			continue
		default:
			return nil, nil, unsupported("unsupported presentation relationship")
		}
		selected = append(selected, r)
	}
	return byID, selected, nil
}

func (d *deckBuilder) rebuildSlides(list *deckNode, byID map[string]Relationship, selected []Relationship) ([]Relationship, error) {
	usedIDs := map[int]bool{}
	keptSlides := list.children[:0]
	for _, slide := range list.children {
		if slide.tag != "p:sldId" || len(slide.attrs) != 2 || !slide.tags() {
			return nil, malformed("invalid slide list entry")
		}
		original, e := pptNumber(slide.attrs["id"], 256, 2147483647)
		if e != nil || usedIDs[original] {
			return nil, malformed("invalid or repeated slide ID")
		}
		usedIDs[original] = true
		r, ok := byID[slide.attrs["r:id"]]
		if !ok || d.seen[r.Target] {
			return nil, malformed("duplicate or missing slide reference")
		}
		delete(byID, r.ID)
		i := len(keptSlides)
		name := fmt.Sprintf("/ppt/slides/slide%d.xml", i+1)
		drop, e := d.processSlide(r.Target, name)
		if e != nil {
			return nil, e
		}
		if drop {
			continue
		}
		keptSlides = append(keptSlides, slide)
		r.Target = name
		selected = append(selected, r)
		slide.attrs["id"] = strconv.Itoa(256 + i)
	}
	list.children = keptSlides
	if len(keptSlides) == 0 {
		return nil, unsupported("all slides would be deleted")
	}
	if d.authorTarget != "" && d.commentCount == 0 || d.notesMaster && d.notesCount == 0 {
		return nil, unsupported("unused review parts")
	}
	if d.commentCount > 0 && d.choices.Comments == Keep {
		if e := d.writeAuthors(); e != nil {
			return nil, e
		}
	}
	if len(byID) > 0 {
		return nil, unsupported("unreferenced slides")
	}
	return selected, nil
}

func (d *deckBuilder) processSlide(src, dst string) (bool, error) {
	slide, free, e := parseDeckXML(d.b, d.p.parts[src].Bytes())
	if e != nil {
		return false, e
	}
	defer free()
	hidden := slide.attrs["show"] == "0" || slide.attrs["show"] == "false"
	switch slide.attrs["show"] {
	case "0", "1", "false", "true":
		delete(slide.attrs, "show")
	case "":
		if _, ok := slide.attrs["show"]; ok {
			return false, malformed("empty slide visibility")
		}
	default:
		return false, unsupported("unknown slide visibility")
	}
	owner := d
	if hidden {
		switch d.choices.Hidden {
		case Ask:
			return false, ErrHiddenDecision
		case Remove:
			// Review content has independent choices. Refuse conflicting deletions.
			if rels := d.p.rels[src]; rels != nil {
				for _, r := range rels.Items {
					if r.Type == officeRelationshipPrefix+"comments" || r.Type == officeRelationshipPrefix+"notesSlide" {
						return false, unsupported("hidden slide with annotations cannot be deleted")
					}
				}
			}
			tmp := *d
			tmp.out = map[string]*format.Buffer{}
			tmp.types = map[string]string{}
			tmp.media = map[string]string{}
			defer releaseParts(tmp.out)
			owner = &tmp
		case Keep:
		default:
			return false, unsupported("invalid hidden slide choice")
		}
	}
	return owner != d, owner.slide(src, dst, slide, hidden)
}

func (d *deckBuilder) slide(src, dst string, slide *deckNode, hidden bool) error {
	table := d.p.rels[src]
	if table == nil {
		return malformed("missing slide layout")
	}
	selected := make([]Relationship, 0, len(table.Items))
	layout := 0
	seenKind := map[string]bool{}
	for _, r := range table.Items {
		kind := strings.TrimPrefix(r.Type, officeRelationshipPrefix)
		if r.External {
			if kind != "hyperlink" {
				return unsupported("unknown external slide target")
			}
			selected = append(selected, r)
			continue
		}
		t, e := ResolveTarget(src, r.Target)
		if e != nil {
			return e
		}
		switch kind {
		case "notesSlide", "comments":
			if seenKind[kind] || d.seen[t] {
				return malformed("duplicate or shared review part")
			}
			seenKind[kind] = true
			var keep bool
			if kind == "notesSlide" {
				d.notesCount++
				t, keep, e = d.notes(t, src, dst)
			} else {
				t, keep, e = d.comments(t, dst)
			}
			if e != nil {
				return e
			}
			if !keep {
				continue
			}
		case "slideLayout":
			if layout != 0 {
				return malformed("multiple slide layouts")
			}
			switch t {
			case "/ppt/slideLayouts/slideLayout1.xml":
				layout = 1
			case "/ppt/slideLayouts/slideLayout2.xml":
				layout = 2
			case "/ppt/slideLayouts/slideLayout7.xml":
				layout = 7
			default:
				return unsupported("unsupported slide layout")
			}
		case "image":
			if d.media[t] == "" {
				name, data, e := rebuildImage(d.b, d.p.ct.TypeOf(t), d.p.parts[t])
				if e != nil {
					return e
				}
				name = "/ppt/" + strings.TrimPrefix(name, "/word/")
				if d.out[name] != nil {
					data.Release()
				} else {
					d.out[name] = data
				}
				d.types[name] = d.p.ct.TypeOf(t)
				d.media[t] = name
			}
			d.seen[t] = true
			t = d.media[t]
		default:
			return unsupported("unsupported slide relationship")
		}
		r.Target = t
		selected = append(selected, r)
	}
	if layout == 0 {
		return malformed("missing slide layout")
	}
	plan, e := planRelationships(d.b, dst, selected)
	if e != nil {
		return e
	}
	defer plan.Release()
	idx := map[int]int{1: 0, 2: 1, 7: 2}[layout]
	s := deckSlide{plan: plan, used: map[string]bool{}, ids: map[int]bool{}, width: d.width, height: d.height}
	if e := s.slide(slide, d.patterns.children[idx], layout); e != nil {
		return e
	}
	for _, r := range selected {
		if (r.Type == officeRelationshipPrefix+"image" || r.Type == officeRelationshipPrefix+"hyperlink") && !s.used[r.ID] {
			return unsupported("unused slide image or hyperlink")
		}
	}
	if e := d.writePlan(dst, plan); e != nil {
		return e
	}
	d.seen[src] = true
	d.seen[relationshipPartName(src)] = true
	if hidden {
		slide.attrs["show"] = "0"
	}
	d.types[dst] = pptType + "slide+xml"
	return storeDeckNode(d.b, d.out, dst, slide)
}
