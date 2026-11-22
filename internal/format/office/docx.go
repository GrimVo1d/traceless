// Package office handles the Open Packaging Conventions used by DOCX.
// The current DOCX handler accepts a strict text-and-hyperlink subset and
// refuses every Word feature whose content or metadata it cannot rebuild.
package office

import (
	stdzip "archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"

	"traceless/internal/format"
	"traceless/internal/format/jpeg"
	"traceless/internal/format/png"
)

const (
	canonicalDocument = "/word/document.xml"
	canonicalHeader   = "/word/header1.xml"
	canonicalFooter   = "/word/footer1.xml"
	canonicalRootRels = "/_rels/.rels"
	canonicalTypes    = "/[Content_Types].xml"
	// officeZIPWriterMemory covers the deflater and archive/zip's small
	// central-directory state for the four-part text subset.
	officeZIPWriterMemory = 2 << 20
)

// Handler handles a DOCX whose first local ZIP entry is the OPC content type
// part. Other ZIPs remain with the generic ZIP handler and fail closed if
// their entries are not understood.
type Handler struct {
	Notes     Decision
	Hidden    Decision
	Revisions Decision
	Comments  Decision
}

// Decision describes how to handle one optional category of Word content.
type Decision uint8

const (
	// Ask requires an explicit choice before stripping or verifying.
	Ask Decision = iota
	// Remove deletes optional content or accepts tracked changes.
	Remove
	// Keep retains the optional content in the partial document.
	Keep
)

// HiddenField is reported once per document containing hidden text.
const HiddenField = "Hidden text"

// ErrHiddenDecision signals that a file needs its own hidden-text choice.
var ErrHiddenDecision = unsupported("hidden text requires a cleanup decision")

type storyChoices struct {
	writer         *writerLayout
	hasTab         bool
	hasWord        bool
	lists          *numbering
	hidden         Decision
	foundHidden    bool
	revisions      Decision
	foundRevisions bool
	comments       Decision
	foundComments  bool
	notes          *commentSet
	footnotes      *commentSet
}

// Name implements format.Handler.
func (Handler) Name() string { return "DOCX" }

// Match recognizes an OPC content-types part in the first ZIP local header.
func (Handler) Match(header []byte) bool {
	if len(header) < 30 || string(header[:4]) != "PK\x03\x04" {
		return false
	}
	n := int(binary.LittleEndian.Uint16(header[26:28]))
	return n == len("[Content_Types].xml") && len(header) >= 30+n &&
		string(header[30:30+n]) == "[Content_Types].xml"
}

// Inspect reports package and part changes a strip would make. External
// hyperlinks are reported even when kept, so users can review their targets.
func (Handler) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	p, archiveFields, err := capturePackage(b, r)
	if err != nil {
		return nil, err
	}
	defer p.Release()
	if p.presentation {
		return nil, unsupported("expected DOCX, found PPTX")
	}
	return inspectDocument(b, p, archiveFields)
}

// InspectOffice identifies the Office family from the validated package graph.
func InspectOffice(b *format.Budget, r io.Reader) (format.Handler, []format.Field, error) {
	p, fields, err := capturePackage(b, r)
	if err != nil {
		return nil, nil, err
	}
	defer p.Release()
	if p.presentation {
		fields, err = inspectPresentation(b, p, fields)
		return Presentation{}, fields, err
	}
	fields, err = inspectDocument(b, p, fields)
	return Handler{}, fields, err
}

func inspectDocument(b *format.Budget, p *capturedPackage, archiveFields []format.Field) ([]format.Field, error) {
	origins := make(map[string]string)
	choices := storyChoices{hidden: Keep, revisions: Keep, comments: Keep}
	out, err := prepareSimpleDOCX(b, p, origins, &choices)
	if err != nil {
		return nil, err
	}
	defer releaseParts(out)
	report := format.Report{Unit: "parts"}
	if choices.foundHidden {
		report.Add(format.Field{Name: HiddenField, Value: "present"}, false, 0)
	}
	if choices.foundRevisions {
		report.Add(format.Field{Name: RevisionField, Value: "present"}, false, 0)
	}
	if choices.foundComments {
		report.Add(format.Field{Name: CommentField, Value: "present"}, false, 0)
	}
	for _, field := range archiveFields {
		report.Add(field, false, 0)
	}
	keptOriginal := make(map[string]bool, len(origins))
	for _, original := range origins {
		keptOriginal[original] = true
	}
	for _, name := range sortedPartsBuffers(out) {
		original := origins[name]
		old := p.parts[original]
		if old == nil || !bytes.Equal(old.Bytes(), out[name].Bytes()) || original != name {
			report.Add(format.Field{Name: "Rebuilt DOCX part", Value: original}, false, 0)
		}
	}
	for name := range p.parts {
		if !keptOriginal[name] {
			report.Add(format.Field{Name: "Removed DOCX part", Value: name}, false, 0)
		}
	}
	if rels := p.rels[p.main]; rels != nil {
		for _, rel := range rels.Items {
			if rel.External {
				report.Add(format.Field{Name: "External hyperlink", Value: rel.Target}, false, 0)
			}
		}
	}
	return report.Result(), nil
}

// Strip rebuilds the selected package parts in fixed order after validating
// the entire ZIP and OPC graph. No source ZIP payload is copied verbatim.
func (h Handler) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	p, _, err := capturePackage(b, r)
	if err != nil {
		return err
	}
	defer p.Release()
	if p.presentation {
		return unsupported("expected DOCX, found PPTX")
	}
	return h.stripDocument(b, p, w)
}

func (h Handler) stripDocument(b *format.Budget, p *capturedPackage, w io.Writer) error {
	out, err := prepareSimpleDOCX(b, p, nil, &storyChoices{hidden: h.Hidden, revisions: h.Revisions, comments: h.Comments})
	if err != nil {
		return err
	}
	defer releaseParts(out)
	return writeOfficePackage(b, w, out)
}

var errOfficeMetadata = fmt.Errorf("office: %w: Office package differs from rebuilt output", format.ErrMetadataRemains)

// Verify holds the input under the shared memory budget, then compares the
// full rebuild against it. DOCX validation needs the whole package before it
// can write output, which exceeds VerifyFixedPoint's 4 MiB streaming lag.
func (h Handler) Verify(b *format.Budget, r io.Reader) error {
	return verifyOfficeBytes(b, r, h.Strip)
}

func verifyOfficeBytes(b *format.Budget, r io.Reader, strip func(*format.Budget, io.Reader, io.Writer) error) error {
	raw := format.NewBuffer(b)
	defer raw.Release()
	if err := b.Hold(captureCopyMemory); err != nil {
		return err
	}
	_, err := io.CopyBuffer(raw, r, make([]byte, captureCopyMemory))
	b.Release(captureCopyMemory)
	if err != nil {
		return err
	}
	compare := &docxCompareWriter{original: raw.Bytes()}
	if err := strip(b, bytes.NewReader(raw.Bytes()), b.Writer(compare)); err != nil {
		return err
	}
	if compare.offset != len(compare.original) {
		return errOfficeMetadata
	}
	return nil
}

type docxCompareWriter struct {
	original []byte
	offset   int
}

func (w *docxCompareWriter) Write(p []byte) (int, error) {
	if len(p) > len(w.original)-w.offset || !bytes.Equal(p, w.original[w.offset:w.offset+len(p)]) {
		return 0, errOfficeMetadata
	}
	w.offset += len(p)
	return len(p), nil
}

func relationshipPartName(source string) string {
	dir := path.Dir(source)
	if dir == "/" {
		dir = ""
	}
	return dir + "/_rels/" + path.Base(source) + ".rels"
}

func releaseParts(parts map[string]*format.Buffer) {
	for _, part := range parts {
		part.Release()
	}
}

func sortedPartsBuffers(parts map[string]*format.Buffer) []string {
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func writeOfficePackage(b *format.Budget, w io.Writer, parts map[string]*format.Buffer) error {
	if err := b.Hold(officeZIPWriterMemory); err != nil {
		return err
	}
	defer b.Release(officeZIPWriterMemory)
	zw := stdzip.NewWriter(w)
	order := []string{canonicalTypes, canonicalRootRels, canonicalDocument, canonicalHeader, canonicalFooter, relationshipPartName(canonicalDocument)}
	for _, name := range sortedPartsBuffers(parts) {
		if !slices.Contains(order[:6], name) {
			order = append(order, name)
		}
	}
	for _, name := range order {
		part := parts[name]
		if part == nil {
			continue
		}
		h := &stdzip.FileHeader{Name: name[1:], Method: stdzip.Deflate}
		//nolint:staticcheck // Modified adds a metadata-bearing timestamp extra field.
		h.ModifiedDate = 0x21 // 1980-01-01, the fixed ZIP epoch.
		h.SetMode(0o644)
		entry, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := io.Copy(entry, bytes.NewReader(part.Bytes())); err != nil {
			return err
		}
	}
	return zw.Close()
}

func addOutputPart(b *format.Budget, out map[string]*format.Buffer, name string, write func(io.Writer) error) error {
	part := format.NewBuffer(b)
	if err := write(part); err != nil {
		part.Release()
		return err
	}
	out[name] = part
	return nil
}

func prepareSimpleDOCX(b *format.Budget, p *capturedPackage, origins map[string]string, choices *storyChoices) (_ map[string]*format.Buffer, err error) {
	if p.main == "" || p.parts[p.main] == nil {
		return nil, malformed("missing main document")
	}
	root := p.rels["/"]
	if root == nil {
		return nil, malformed("missing package relationships")
	}
	allowed := map[string]bool{canonicalTypes: true, canonicalRootRels: true, p.main: true}
	for _, rel := range root.Items {
		if rel.Type == officeDocumentRelationship {
			continue
		}
		if rel.External || rel.Type != officeRelationshipPrefix+"extended-properties" &&
			rel.Type != officeRelationshipPrefix+"custom-properties" &&
			rel.Type != standardCoreProperties && rel.Type != writerCoreProperties {
			return nil, unsupported("package relationship is not supported by the text DOCX handler")
		}
		target, e := ResolveTarget("/", rel.Target)
		if e != nil {
			return nil, e
		}
		allowed[target] = true // Property parts are removed, never copied.
	}
	docRelsName := relationshipPartName(p.main)
	var commentSource, commentRelID, footSource, footRelID, listSource, listRelID string
	defer func() {
		if choices.footnotes != nil {
			choices.footnotes.release()
			choices.footnotes = nil
		}
		if choices.notes != nil {
			choices.notes.release()
			choices.notes = nil
		}
	}()
	var settings *wordSettings
	var settingsSource, settingsID string
	var styleSource, styleID, fontSource, fontID, selectedFont string
	var fonts fontTable
	var styles map[string]*flatStyle
	media := make(map[string]*format.Buffer)
	defer releaseParts(media)
	mediaNames := make(map[string]string)
	docRels := p.rels[p.main]
	if docRels != nil {
		allowed[docRelsName] = true
		for _, rel := range docRels.Items {
			if rel.External && rel.Type == officeRelationshipPrefix+"hyperlink" {
				continue
			}
			if !rel.External && rel.Type == officeRelationshipPrefix+"settings" {
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				data := p.parts[target]
				if settings != nil || data == nil || data.Len() > 1<<20 {
					return nil, unsupported("duplicate or oversized settings part")
				}
				settings, e = parseSettings(b, data.Bytes())
				if e != nil {
					return nil, e
				}
				allowed[target] = true
				settingsSource, settingsID = target, rel.ID
				continue
			}
			if !rel.External && rel.Type == officeRelationshipPrefix+"numbering" {
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				data := p.parts[target]
				if listSource != "" || data == nil || data.Len() > 1<<20 {
					return nil, unsupported("duplicate or oversized numbering part")
				}
				if e := b.Hold(1 << 20); e != nil {
					return nil, e
				}
				defer b.Release(1 << 20)
				choices.lists, e = parseNumbering(b, data.Bytes())
				if e != nil {
					return nil, e
				}
				allowed[target] = true
				listSource, listRelID = target, rel.ID
				continue
			}
			if !rel.External && (rel.Type == officeRelationshipPrefix+"comments" || rel.Type == officeRelationshipPrefix+"footnotes") {
				isFootnote := rel.Type == officeRelationshipPrefix+"footnotes"
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				data := p.parts[target]
				if (!isFootnote && commentSource != "") || (isFootnote && footSource != "") || data == nil || data.Len() > 1<<20 {
					return nil, unsupported("duplicate or oversized comments part")
				}
				if e := b.Hold(512 << 10); e != nil {
					return nil, e
				}
				defer b.Release(512 << 10)
				kind := "comment"
				if isFootnote {
					kind = "footnote"
				}
				notes, e := parseNotes(b, data.Bytes(), kind)
				if e != nil {
					return nil, e
				}
				if isFootnote {
					choices.footnotes = notes
					footSource, footRelID = target, rel.ID
					allowed[target] = true
					continue
				}
				choices.notes = notes
				choices.foundComments = len(notes.notes) > 0
				if choices.foundComments && choices.comments != Keep && choices.comments != Remove {
					return nil, ErrCommentDecision
				}
				allowed[target] = true
				commentSource, commentRelID = target, rel.ID
				continue
			}
			if !rel.External && rel.Type == officeRelationshipPrefix+"image" {
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				if mediaNames[target] != "" {
					continue
				}
				name, data, e := rebuildImage(b, p.ct.TypeOf(target), p.parts[target])
				if e != nil {
					return nil, e
				}
				if media[name] == nil {
					media[name] = data
				} else {
					data.Release()
				}
				allowed[target] = true
				mediaNames[target] = name
				continue
			}
			if !rel.External && rel.Type == officeRelationshipPrefix+"fontTable" {
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				data := p.parts[target]
				if fonts != nil || data == nil || data.Len() > 1<<20 {
					return nil, unsupported("duplicate or oversized font table")
				}
				const fontMemory = 4 << 20
				if e := b.Hold(fontMemory); e != nil {
					return nil, e
				}
				defer b.Release(fontMemory)
				fonts, e = parseFonts(b, data.Bytes())
				if e != nil {
					return nil, e
				}
				fontSource, fontID = target, rel.ID
				allowed[target] = true
				continue
			}
			if !rel.External && rel.Type == officeRelationshipPrefix+"styles" {
				target, e := ResolveTarget(p.main, rel.Target)
				if e != nil {
					return nil, e
				}
				data := p.parts[target]
				if styleSource != "" || data == nil || data.Len() > 1<<20 {
					return nil, unsupported("duplicate or oversized styles part")
				}
				const styleMemory = 4 << 20
				if e := b.Hold(styleMemory); e != nil {
					return nil, e
				}
				defer b.Release(styleMemory)
				styleSource, styleID = target, rel.ID
				styles, e = parseStyles(b, bytes.NewReader(data.Bytes()))
				if errors.Is(e, format.ErrUnsupported) {
					choices.writer, e = parseWriterLayout(b, data.Bytes())
				}
				if e != nil {
					return nil, e
				}
				allowed[target] = true
				continue
			}
			if rel.External || rel.Type != officeRelationshipPrefix+"header" && rel.Type != officeRelationshipPrefix+"footer" {
				return nil, unsupported("document relationship is not supported by the text DOCX handler")
			}
			target, e := ResolveTarget(p.main, rel.Target)
			if e != nil {
				return nil, e
			}
			allowed[target] = true
		}
	}
	for part := range p.parts {
		if !allowed[part] {
			return nil, unsupported("DOCX part is not supported by the text handler")
		}
	}
	var firstPlan *relationshipPlan
	if docRels != nil {
		firstPlan, err = planRelationships(b, p.main, docRels.Items)
		if err != nil {
			return nil, err
		}
		defer firstPlan.Release()
	}
	usedMemory := int64(0)
	if docRels != nil {
		usedMemory = int64(64 * len(docRels.Items))
	}
	if err = b.Hold(usedMemory); err != nil {
		return nil, err
	}
	defer b.Release(usedMemory)
	used := make(map[string]bool)
	if choices.writer != nil {
		choices.writer.autoHyphenation = settings != nil && settings.hyphenation != ""
	}
	if err = rewriteStyledStory(b, bytes.NewReader(p.parts[p.main].Bytes()), io.Discard, "document", firstPlan,
		func(id string) { used[id] = true }, styles, choices); err != nil {
		return nil, err
	}
	if choices.notes != nil {
		if err := choices.notes.write(b, io.Discard); err != nil {
			return nil, err
		}
		if choices.comments == Keep && choices.foundComments {
			used[firstPlan.IDs[commentRelID]] = true
		}
	}
	if choices.footnotes != nil {
		if len(choices.footnotes.notes) != len(choices.footnotes.seen) {
			return nil, unsupported("unreferenced footnotes")
		}
		if len(choices.footnotes.seen) > 0 {
			used[firstPlan.IDs[footRelID]] = true
		}
	}
	if choices.lists != nil && len(choices.lists.order) > 0 {
		used[firstPlan.IDs[listRelID]] = true
	}
	if settings != nil {
		hasList := choices.lists != nil && len(choices.lists.order) > 0
		choices.hasWord = choices.hasWord || choices.footnotes != nil && choices.footnotes.hasWord || choices.notes != nil && choices.comments == Keep && choices.notes.hasWord
		// Header and footer text uses the same settings as body text. Look
		// only at stories actually selected by the document's references.
		for _, rel := range firstPlan.Items {
			if (settings.tabStop == "" || choices.hasTab || hasList) && (settings.hyphenation == "" || choices.hasWord) {
				break
			}
			if !used[rel.ID] {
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
			if err := rewriteStyledStory(b, bytes.NewReader(p.parts[rel.Target].Bytes()), io.Discard, root, nil, nil, styles, choices); err != nil {
				return nil, err
			}
		}
		if !choices.hasTab && !hasList {
			settings.tabStop = ""
		}
		if !choices.hasWord || choices.writer != nil && !choices.writer.usesHyphenation {
			settings.hyphenation = ""
		}
		if *settings != (wordSettings{}) {
			used[firstPlan.IDs[settingsID]] = true
		}
	}
	if choices.writer != nil {
		if choices.writer.active == nil {
			return nil, unsupported("empty Writer document")
		}
		used[firstPlan.IDs[styleID]] = true
	}
	if fonts != nil {
		selectedFont, err = fonts.selected(choices.writer)
		if err != nil {
			return nil, err
		}
		used[firstPlan.IDs[fontID]] = true
	}
	var selected []Relationship
	var headerSource, footerSource string
	if docRels != nil {
		for _, rel := range docRels.Items {
			if used[firstPlan.IDs[rel.ID]] {
				if !rel.External {
					target, e := ResolveTarget(p.main, rel.Target)
					if e != nil {
						return nil, e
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
					case officeRelationshipPrefix + "image":
						rel.Target = mediaNames[target]
					case officeRelationshipPrefix + "header":
						headerSource = target
						rel.Target = canonicalHeader
					case officeRelationshipPrefix + "footer":
						footerSource = target
						rel.Target = canonicalFooter
					}
				}
				selected = append(selected, rel)
			}
		}
	}
	var finalPlan *relationshipPlan
	if len(selected) > 0 {
		finalPlan, err = planRelationships(b, canonicalDocument, selected)
		if err != nil {
			return nil, err
		}
		defer finalPlan.Release()
	}
	out := make(map[string]*format.Buffer, 4)
	defer func() {
		if err != nil {
			releaseParts(out)
		}
	}()
	ct := &ContentTypes{Defaults: map[string]string{"rels": relationshipsContentType}, Overrides: map[string]string{canonicalDocument: wordDocumentContentType}}
	kept := map[string]bool{canonicalTypes: true, canonicalRootRels: true, canonicalDocument: true}
	if headerSource != "" {
		ct.Overrides[canonicalHeader] = docxRelationshipTypes[officeRelationshipPrefix+"header"]
		kept[canonicalHeader] = true
	}
	if footerSource != "" {
		ct.Overrides[canonicalFooter] = docxRelationshipTypes[officeRelationshipPrefix+"footer"]
		kept[canonicalFooter] = true
	}
	if choices.writer != nil {
		ct.Overrides[canonicalStyles] = docxRelationshipTypes[officeRelationshipPrefix+"styles"]
		kept[canonicalStyles] = true
		if origins != nil {
			origins[canonicalStyles] = styleSource
		}
		if err := addOutputPart(b, out, canonicalStyles, choices.writer.write); err != nil {
			return nil, err
		}
	}
	if selectedFont != "" {
		ct.Overrides[canonicalFonts] = docxRelationshipTypes[officeRelationshipPrefix+"fontTable"]
		kept[canonicalFonts] = true
		if origins != nil {
			origins[canonicalFonts] = fontSource
		}
		if err := addOutputPart(b, out, canonicalFonts, func(w io.Writer) error { return writeString(w, selectedFont) }); err != nil {
			return nil, err
		}
	}
	if settings != nil && *settings != (wordSettings{}) {
		ct.Overrides[canonicalSettings] = docxRelationshipTypes[officeRelationshipPrefix+"settings"]
		kept[canonicalSettings] = true
		if origins != nil {
			origins[canonicalSettings] = settingsSource
		}
		if err := addOutputPart(b, out, canonicalSettings, settings.write); err != nil {
			return nil, err
		}
	}
	if choices.lists != nil && len(choices.lists.order) > 0 {
		ct.Overrides[canonicalNumbering] = docxRelationshipTypes[officeRelationshipPrefix+"numbering"]
		kept[canonicalNumbering] = true
		if origins != nil {
			origins[canonicalNumbering] = listSource
		}
		if err := addOutputPart(b, out, canonicalNumbering, choices.lists.write); err != nil {
			return nil, err
		}
	}
	if choices.footnotes != nil && len(choices.footnotes.seen) > 0 {
		ct.Overrides[canonicalFootnotes] = docxRelationshipTypes[officeRelationshipPrefix+"footnotes"]
		kept[canonicalFootnotes] = true
		if origins != nil {
			origins[canonicalFootnotes] = footSource
		}
		if err := addOutputPart(b, out, canonicalFootnotes, func(w io.Writer) error { return choices.footnotes.write(b, w) }); err != nil {
			return nil, err
		}
	}
	if choices.comments == Keep && choices.foundComments {
		ct.Overrides[canonicalComments] = docxRelationshipTypes[officeRelationshipPrefix+"comments"]
		kept[canonicalComments] = true
		if origins != nil {
			origins[canonicalComments] = commentSource
		}
		if err := addOutputPart(b, out, canonicalComments, func(w io.Writer) error { return choices.notes.write(b, w) }); err != nil {
			return nil, err
		}
	}
	for _, rel := range selected {
		if rel.Type != officeRelationshipPrefix+"image" || kept[rel.Target] {
			continue
		}
		original, e := ResolveTarget(p.main, firstPlan.ByID[rel.ID].Target)
		if e != nil {
			return nil, e
		}
		name := rel.Target
		out[name] = media[name]
		delete(media, name)
		if origins != nil {
			origins[name] = original
		}
		ct.Overrides[name] = p.ct.TypeOf(original)
		kept[name] = true
	}
	if finalPlan != nil {
		kept[relationshipPartName(canonicalDocument)] = true
	}
	if err = addOutputPart(b, out, canonicalTypes, func(w io.Writer) error { return writeContentTypes(w, ct, kept) }); err != nil {
		return nil, err
	}
	if err = addOutputPart(b, out, canonicalRootRels, func(w io.Writer) error {
		return writeRelationships(w, "/", &Relationships{Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: canonicalDocument}}})
	}); err != nil {
		return nil, err
	}
	if err = addOutputPart(b, out, canonicalDocument, func(w io.Writer) error {
		return rewriteStyledStory(b, bytes.NewReader(p.parts[p.main].Bytes()), w, "document", finalPlan, nil, styles, choices)
	}); err != nil {
		return nil, err
	}
	if headerSource != "" {
		if err = addOutputPart(b, out, canonicalHeader, func(w io.Writer) error {
			return rewriteStyledStory(b, bytes.NewReader(p.parts[headerSource].Bytes()), w, "hdr", nil, nil, styles, choices)
		}); err != nil {
			return nil, err
		}
	}
	if footerSource != "" {
		if err = addOutputPart(b, out, canonicalFooter, func(w io.Writer) error {
			return rewriteStyledStory(b, bytes.NewReader(p.parts[footerSource].Bytes()), w, "ftr", nil, nil, styles, choices)
		}); err != nil {
			return nil, err
		}
	}
	if finalPlan != nil {
		if err = addOutputPart(b, out, relationshipPartName(canonicalDocument), finalPlan.Write); err != nil {
			return nil, err
		}
	}
	if origins != nil {
		origins[canonicalTypes] = canonicalTypes
		origins[canonicalRootRels] = canonicalRootRels
		origins[canonicalDocument] = p.main
		if finalPlan != nil {
			origins[relationshipPartName(canonicalDocument)] = docRelsName
		}
		if headerSource != "" {
			origins[canonicalHeader] = headerSource
		}
		if footerSource != "" {
			origins[canonicalFooter] = footerSource
		}
	}
	return out, nil
}

// rebuildImage derives the part name from cleaned bytes so filenames and
// duplicate source parts cannot carry extra data.
func rebuildImage(b *format.Budget, typ string, input *format.Buffer) (string, *format.Buffer, error) {
	var handler format.Handler
	var ext string
	switch typ {
	case "image/png":
		handler, ext = png.Handler{}, "png"
	case "image/jpeg":
		handler, ext = jpeg.Handler{}, "jpg"
	default:
		return "", nil, unsupported("unsupported image type")
	}
	if input == nil || !handler.Match(input.Bytes()[:min(format.SniffLen, input.Len())]) {
		return "", nil, malformed("picture does not match its content type")
	}
	leave, err := b.Enter()
	if err != nil {
		return "", nil, err
	}
	defer leave()
	data := format.NewBuffer(b)
	if err := handler.Strip(b, bytes.NewReader(input.Bytes()), b.Writer(data)); err != nil {
		data.Release()
		return "", nil, err
	}
	if err := handler.Verify(b, bytes.NewReader(data.Bytes())); err != nil {
		data.Release()
		return "", nil, err
	}
	name := fmt.Sprintf("/word/media/%x.%s", sha256.Sum256(data.Bytes()), ext)
	return name, data, nil
}

// StripOffice selects the Office family after the shared ZIP walker validates
// the input. The returned handler verifies the resulting family's output.
func (h Handler) StripOffice(b *format.Budget, r io.Reader, w io.Writer) (format.Handler, error) {
	p, _, err := capturePackage(b, r)
	if err != nil {
		return h, err
	}
	defer p.Release()
	if p.presentation {
		ppt := Presentation{Notes: h.Notes, Comments: h.Comments, Hidden: h.Hidden}
		return ppt, ppt.strip(b, p, w)
	}
	return h, h.stripDocument(b, p, w)
}

// VerifyOffice identifies the family during the canonical byte comparison.
func (h Handler) VerifyOffice(b *format.Budget, r io.Reader) (format.Handler, error) {
	var family format.Handler = h
	err := verifyOfficeBytes(b, r, func(b *format.Budget, r io.Reader, w io.Writer) error {
		var err error
		family, err = h.StripOffice(b, r, w)
		return err
	})
	return family, err
}
