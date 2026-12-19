package office

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strconv"

	"traceless/internal/format"
)

// docBuilder owns the source references and intermediate allocations for
// one rebuild. Only the returned output parts outlive the builder.
type docBuilder struct {
	threadSource, threadID string
	b                      *format.Budget
	p                      *capturedPackage
	choices                *storyChoices
	allowed, used          map[string]bool
	held                   int64

	commentSource, commentRelID string
	footSource, footRelID       string
	listSource, listRelID       string
	settingsSource, settingsID  string
	styleSource, styleID        string
	fontSource, fontID          string
	pages                       []pagePart
	referenceOrder              map[string]int

	settings     *wordSettings
	fonts        fontTable
	selectedFont string
	styles       map[string]*flatStyle
	media        map[string]*format.Buffer
	mediaNames   map[string]string

	docRels              *Relationships
	docRelsName          string
	firstPlan, finalPlan *relationshipPlan
	selected             []Relationship
}

type pagePart struct{ source, target, root, kind string }

func prepareSimpleDOCX(b *format.Budget, p *capturedPackage, origins map[string]string, choices *storyChoices) (map[string]*format.Buffer, error) {
	d := docBuilder{
		b: b, p: p, choices: choices,
		media: make(map[string]*format.Buffer), mediaNames: make(map[string]string),
		docRels: p.rels[p.main], docRelsName: relationshipPartName(p.main),
	}
	defer d.release()
	if err := d.validateParts(); err != nil {
		return nil, err
	}
	if err := d.collectReferences(); err != nil {
		return nil, err
	}
	if err := d.planOutput(); err != nil {
		return nil, err
	}
	return d.build(origins)
}

func (d *docBuilder) hold(n int64) error {
	if err := d.b.Hold(n); err != nil {
		return err
	}
	d.held += n
	return nil
}

func (d *docBuilder) release() {
	d.firstPlan.Release()
	d.finalPlan.Release()
	releaseParts(d.media)
	if d.choices.footnotes != nil {
		d.choices.footnotes.release()
		d.choices.footnotes = nil
	}
	if d.choices.notes != nil {
		d.choices.notes.release()
		d.choices.notes = nil
	}

	d.b.Release(d.held)
}

func (d *docBuilder) validateParts() error {
	if d.p.main == "" || d.p.parts[d.p.main] == nil {
		return malformed("missing main document")
	}
	root := d.p.rels["/"]
	if root == nil {
		return malformed("missing package relationships")
	}
	d.allowed = map[string]bool{canonicalTypes: true, canonicalRootRels: true, d.p.main: true}
	d.choices.template = stockWordLayout(d.p)
	if d.choices.template {
		styles := d.p.parts[canonicalStyles].Bytes()
		d.choices.gridAvailable = matchesLayout(styles, stockWordHashes[canonicalStyles])
		for i, v := range gridVariants {
			if bytes.Equal(styles, v) {
				d.choices.gridAvailable = true
				styles = [][]byte{stockWordStyles, stockPageStyles, stockListStyles}[i]
				break
			}
		}
		d.choices.stockPagesAvailable = !bytes.Equal(styles, stockWordStyles)
		d.choices.stockListsAvailable = d.choices.stockPagesAvailable && !bytes.Equal(styles, stockPageStyles)
		if err := checkWordTemplate(d.p, d.allowed); err != nil {
			return err
		}
	}
	for _, rel := range root.Items {
		if rel.Type == thumbRel {
			name, e := ResolveTarget("/", rel.Target)
			if e != nil {
				return e
			}
			if d.p.ct.TypeOf(name) != "image/jpeg" || name != "/docProps/thumbnail.jpeg" || !matchesLayout(d.p.parts[name].Bytes(), stockWordHashes[name]) {
				return unsupported("unrecognized document thumbnail")
			}
			d.allowed[name] = true
			continue
		}
		if rel.Type == officeDocumentRelationship {
			continue
		}
		if rel.External || rel.Type != officeRelationshipPrefix+"extended-properties" &&
			rel.Type != officeRelationshipPrefix+"custom-properties" &&
			rel.Type != standardCoreProperties && rel.Type != writerCoreProperties {
			return unsupported("package relationship is not supported by the text DOCX handler")
		}
		target, e := ResolveTarget("/", rel.Target)
		if e != nil {
			return e
		}
		d.allowed[target] = true // Property parts are removed, never copied.
	}
	if d.docRels != nil {
		d.allowed[d.docRelsName] = true
		if d.docsLayout() {
			d.useDocsLayout()
		} else {
			for _, rel := range d.docRels.Items {
				if err := d.readRelationship(rel); err != nil {
					return err
				}
			}
		}
	}
	if d.threadSource != "" {
		if d.choices.notes == nil || !d.choices.foundComments {
			return malformed("threads without comments")
		}
		if err := d.choices.notes.readThreads(d.b, d.p.parts[d.threadSource].Bytes()); err != nil {
			return err
		}
	}
	for part := range d.p.parts {
		if !d.allowed[part] {
			return unsupported("DOCX part is not supported by the text handler")
		}
	}

	return nil
}

func (d *docBuilder) readRelationship(rel Relationship) error {
	if rel.External {
		if rel.Type == officeRelationshipPrefix+"hyperlink" {
			return nil
		}
		return unsupported("unsupported external Word relationship")
	}
	target, e := ResolveTarget(d.p.main, rel.Target)
	if e != nil {
		return e
	}
	if d.choices.template && wordTemplateParts[target] == rel.Type {
		if target == canonicalNumbering {
			d.listRelID = rel.ID
		}
		return nil
	}
	d.allowed[target] = true
	data := d.p.parts[target]
	switch rel.Type {
	case threadRel:
		if d.threadSource != "" || data == nil || data.Len() > 1<<20 {
			return unsupported("duplicate or oversized comment threads")
		}
		d.threadSource, d.threadID = target, rel.ID
		return nil
	case officeRelationshipPrefix + "header", officeRelationshipPrefix + "footer":
		return nil
	case officeRelationshipPrefix + "image":
		return d.readImage(target)
	case officeRelationshipPrefix + "settings":
		if d.settings != nil || data == nil || data.Len() > 1<<20 {
			return unsupported("duplicate or oversized settings part")
		}
		d.settings, e = parseSettings(d.b, data.Bytes())
		d.settingsSource, d.settingsID = target, rel.ID

	case officeRelationshipPrefix + "numbering":
		if d.listSource != "" || data == nil || data.Len() > 1<<20 {
			return unsupported("duplicate or oversized numbering part")
		}
		if e := d.hold(1 << 20); e != nil {
			return e
		}
		d.choices.lists, e = parseNumbering(d.b, data.Bytes())
		d.listSource, d.listRelID = target, rel.ID

	case officeRelationshipPrefix + "comments", officeRelationshipPrefix + "footnotes":
		return d.readNotes(rel, target, data)
	case officeRelationshipPrefix + "fontTable":
		if d.fonts != nil || data == nil || data.Len() > 1<<20 {
			return unsupported("duplicate or oversized font table")
		}
		const fontMemory = 4 << 20
		if e := d.hold(fontMemory); e != nil {
			return e
		}
		d.fonts, e = parseFonts(d.b, data.Bytes())
		d.fontSource, d.fontID = target, rel.ID

	case officeRelationshipPrefix + "styles":
		if d.styleSource != "" || data == nil || data.Len() > 1<<20 {
			return unsupported("duplicate or oversized styles part")
		}
		const styleMemory = 4 << 20
		if e := d.hold(styleMemory); e != nil {
			return e
		}
		d.styleSource, d.styleID = target, rel.ID
		d.styles, e = parseStyles(d.b, bytes.NewReader(data.Bytes()))
		if errors.Is(e, format.ErrUnsupported) {
			d.choices.writer, e = parseWriterLayout(d.b, data.Bytes())
		}

	default:
		return unsupported("unsupported Word document relationship")
	}
	return e
}

func (d *docBuilder) readNotes(rel Relationship, target string, data *format.Buffer) error {
	isFootnote := rel.Type == officeRelationshipPrefix+"footnotes"
	if (!isFootnote && d.commentSource != "") || (isFootnote && d.footSource != "") || data == nil || data.Len() > 1<<20 {
		return unsupported("duplicate or oversized comments part")
	}
	if e := d.hold(512 << 10); e != nil {
		return e
	}
	kind := "comment"
	if isFootnote {
		kind = "footnote"
	}
	notes, e := parseNotes(d.b, data.Bytes(), kind)
	if e != nil {
		return e
	}
	if isFootnote {
		d.choices.footnotes = notes
		d.footSource, d.footRelID = target, rel.ID
		return nil
	}
	d.choices.notes = notes
	d.choices.foundComments = len(notes.notes) > 0
	if d.choices.foundComments && d.choices.comments != Keep && d.choices.comments != Remove {
		return ErrCommentDecision
	}
	d.commentSource, d.commentRelID = target, rel.ID

	return nil
}

func (d *docBuilder) readImage(target string) error {
	if d.mediaNames[target] != "" {
		return nil
	}
	name, data, e := rebuildImage(d.b, d.p.ct.TypeOf(target), d.p.parts[target])
	if e != nil {
		return e
	}
	if d.media[name] == nil {
		d.media[name] = data
	} else {
		data.Release()
	}
	d.mediaNames[target] = name

	return nil
}

// The first pass visits the main story without output. It determines
// which relationships and settings survive the user's cleanup choices.
func (d *docBuilder) collectReferences() error {
	var err error
	if d.docRels != nil {
		d.firstPlan, err = planRelationships(d.b, d.p.main, d.docRels.Items)
		if err != nil {
			return err
		}
	}
	usedMemory := int64(0)
	if d.docRels != nil {
		usedMemory = int64(64 * len(d.docRels.Items))
	}
	if err = d.hold(usedMemory); err != nil {
		return err
	}
	d.used = make(map[string]bool)
	if d.choices.template {
		for _, rel := range d.firstPlan.Items {
			switch rel.Target {
			case canonicalSettings, canonicalStyles, canonicalFonts, stockTheme:
				d.used[rel.ID] = true
			}
		}
	}
	if d.choices.writer != nil {
		d.choices.writer.autoHyphenation = d.settings != nil && d.settings.hyphenation != ""
	}
	if err = rewriteStyledStory(d.b, bytes.NewReader(d.p.parts[d.p.main].Bytes()), io.Discard, "document", d.firstPlan,
		func(id string) {
			if d.referenceOrder == nil {
				d.referenceOrder = make(map[string]int)
			}
			if d.referenceOrder[id] == 0 {
				d.referenceOrder[id] = len(d.referenceOrder) + 1
			}
			d.used[id] = true
		}, d.styles, d.choices); err != nil {
		return err
	}
	if d.choices.notes != nil {
		if err := d.choices.notes.write(d.b, io.Discard); err != nil {
			return err
		}
		if d.choices.comments == Keep && d.choices.foundComments {
			d.used[d.firstPlan.IDs[d.commentRelID]] = true
			if d.threadID != "" {
				d.used[d.firstPlan.IDs[d.threadID]] = true
			}
		}
	}
	if d.choices.footnotes != nil {
		if len(d.choices.footnotes.notes) != len(d.choices.footnotes.seen) {
			return unsupported("unreferenced footnotes")
		}
		if len(d.choices.footnotes.seen) > 0 {
			d.used[d.firstPlan.IDs[d.footRelID]] = true
		}
	}
	if d.choices.stockListUsed && d.listRelID == "" {
		return malformed("missing template numbering")
	}
	if d.choices.stockListUsed || d.choices.lists != nil && len(d.choices.lists.order) > 0 {
		d.used[d.firstPlan.IDs[d.listRelID]] = true
	}
	if d.settings != nil {
		hasList := d.choices.lists != nil && len(d.choices.lists.order) > 0
		d.choices.hasWord = d.choices.hasWord || d.choices.footnotes != nil && d.choices.footnotes.hasWord || d.choices.notes != nil && d.choices.comments == Keep && d.choices.notes.hasWord
		// Header and footer text uses the same settings as body text. Look
		// only at stories actually selected by the document's references.
		for _, rel := range d.firstPlan.Items {
			if (d.settings.tabStop == "" || d.choices.hasTab || hasList) && (d.settings.hyphenation == "" || d.choices.hasWord) {
				break
			}
			if !d.used[rel.ID] {
				continue
			}
			var root string
			switch rel.Type {
			case officeRelationshipPrefix + "header":
				root = "hdr"
			case officeRelationshipPrefix + "footer":
				root = "ftr"
			default:
				continue
			}
			if err := rewriteStyledStory(d.b, bytes.NewReader(d.p.parts[rel.Target].Bytes()), io.Discard, root, nil, nil, d.styles, d.choices); err != nil {
				return err
			}
		}
		if !d.choices.hasTab && !hasList {
			d.settings.tabStop = ""
		}
		if d.choices.writer == nil && !d.choices.hasWord || d.choices.writer != nil && !d.choices.writer.usesHyphenation {
			d.settings.hyphenation = ""
		}
		// Even an empty settings part affects paragraph spacing in Writer.
		// Keep its presence after dropping all editor-specific values.
		d.used[d.firstPlan.IDs[d.settingsID]] = true
	}
	if d.choices.writer != nil {
		if d.choices.writer.active == nil {
			return unsupported("empty Writer document")
		}
		d.used[d.firstPlan.IDs[d.styleID]] = true
	}
	if d.fonts != nil {
		d.selectedFont, err = d.fonts.selected(d.choices.writer)
		if err != nil {
			return err
		}
		d.used[d.firstPlan.IDs[d.fontID]] = true
	}

	return nil
}

func (d *docBuilder) planOutput() error {
	counts := map[string]int{}
	pages := map[string]string{}

	if d.docRels == nil {
		return nil
	}
	items := slices.Clone(d.docRels.Items)
	// Assign header and footer names in document order, independent of source filenames.
	slices.SortStableFunc(items, func(a, b Relationship) int {
		return d.referenceOrder[d.firstPlan.IDs[a.ID]] - d.referenceOrder[d.firstPlan.IDs[b.ID]]
	})
	for _, rel := range items {
		if !d.used[d.firstPlan.IDs[rel.ID]] {
			continue
		}
		if !rel.External {
			target, e := ResolveTarget(d.p.main, rel.Target)
			if e != nil {
				return e
			}
			switch rel.Type {
			case officeRelationshipPrefix + "styles":
				rel.Target = canonicalStyles
			case officeRelationshipPrefix + "fontTable":
				rel.Target = canonicalFonts
			case officeRelationshipPrefix + "settings":
				rel.Target = canonicalSettings
			case officeRelationshipPrefix + "numbering":
				rel.Target = canonicalNumbering
			case officeRelationshipPrefix + "footnotes":
				rel.Target = canonicalFootnotes
			case officeRelationshipPrefix + "comments":
				rel.Target = canonicalComments
			case threadRel:
				rel.Target = threadPart
			case officeRelationshipPrefix + "image":
				rel.Target = d.mediaNames[target]
			case officeRelationshipPrefix + "header", officeRelationshipPrefix + "footer":
				kind, root := "header", "hdr"
				if rel.Type == officeRelationshipPrefix+"footer" {
					kind, root = "footer", "ftr"
				}
				if pages[target] == "" {
					if len(d.pages) >= 64 {
						return unsupported("too many page stories")
					}
					counts[kind]++
					pages[target] = "/word/" + kind + strconv.Itoa(counts[kind]) + ".xml"
					d.pages = append(d.pages, pagePart{target, pages[target], root, kind})
				}
				rel.Target = pages[target]
			}
		}
		d.selected = append(d.selected, rel)
	}
	var err error
	if len(d.selected) > 0 {
		d.finalPlan, err = planRelationships(d.b, canonicalDocument, d.selected)
		if err != nil {
			return err
		}
	}

	return nil
}
