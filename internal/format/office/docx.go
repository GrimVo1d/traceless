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
	Links     Decision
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
	gridAvailable, gridUsed bool
	template                bool
	stockListUsed           bool
	stockListsAvailable     bool
	stockPagesAvailable     bool
	writer                  *writerLayout
	hasTab                  bool
	hasWord                 bool
	lists                   *numbering
	hidden                  Decision
	foundHidden             bool
	revisions               Decision
	foundRevisions          bool
	comments                Decision
	foundComments           bool
	notes                   *commentSet
	footnotes               *commentSet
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
	if p.presentation || p.spreadsheet {
		return nil, unsupported("expected DOCX package")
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
	if p.spreadsheet {
		fields, err = inspectBook(b, p, fields)
		return Spreadsheet{}, fields, err
	}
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
	if errors.Is(err, format.ErrUnsupported) {
		return inspectWordPackage(b, p, archiveFields, err)
	}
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
	if err := inspectWordProperties(b, p, &report); err != nil {
		return nil, err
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
	for _, name := range sortedPartsBuffers(p.parts) {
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
	if p.presentation || p.spreadsheet {
		return unsupported("expected DOCX package")
	}
	return h.stripDocument(b, p, w)
}

func (h Handler) stripDocument(b *format.Budget, p *capturedPackage, w io.Writer) error {
	// Library callers can strip without running Inspect first. Validate
	// property parts even though none will appear in the output.
	if err := inspectWordProperties(b, p, &format.Report{Unit: "parts"}); err != nil {
		return err
	}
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
	if p.spreadsheet {
		book := Spreadsheet{Hidden: h.Hidden, Comments: h.Comments, Links: h.Links}
		return book, book.stripBook(b, p, w)
	}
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
