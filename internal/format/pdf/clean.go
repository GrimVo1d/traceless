package pdf

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const (
	// Bound the rebuilt page tree and the total uncompressed page program.
	maxPages   = 512
	maxProgram = 1 << 20
	// Coordinates outside the standard PDF page range require a renderer.
	maxPoints = 14400
)

type page struct{ box, resources, content value }
type builder struct {
	objects [][]byte
	pages   []int
	size    int
}

func (w *builder) add(body []byte) int {
	w.objects = append(w.objects, body)
	w.size += len(body)
	return len(w.objects) + 2
}

func (w *builder) page(box, res string, program []byte) error {
	id := w.add(streamBody("", program))
	pageID := w.add(fmt.Appendf(nil, "<< /Type /Page /Parent 2 0 R /MediaBox [%s] /Resources << %s >> /Contents %d 0 R >>", box, res, id))
	w.pages = append(w.pages, pageID)
	if w.size > maxFile || len(w.pages) > maxPages {
		return format.ErrLimit
	}
	return nil
}

func (w *builder) finish() ([]byte, error) {
	var kids strings.Builder
	for _, id := range w.pages {
		fmt.Fprintf(&kids, " %d 0 R", id)
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := []int{0}
	emit := func(body []byte) {
		fmt.Fprintf(&out, "%d 0 obj\n", len(offsets)-1)
		out.Write(body)
		out.WriteString("\nendobj\n")
	}
	offsets = append(offsets, out.Len())
	emit([]byte("<< /Type /Catalog /Pages 2 0 R >>"))
	offsets = append(offsets, out.Len())
	emit(fmt.Appendf(nil, "<< /Type /Pages /Count %d /Kids [%s ] >>", len(w.pages), kids.String()))
	for _, obj := range w.objects {
		offsets = append(offsets, out.Len())
		emit(obj)
	}
	x := writeIndex(&out, offsets, 1)
	fmt.Fprintf(&out, " >>\nstartxref\n%d\n%%%%EOF\n", x)
	if out.Len() > maxFile {
		return nil, format.ErrLimit
	}
	return out.Bytes(), nil
}

func (d *document) resolve(v value) value {
	if v.kind == "ref" {
		return d.objects[v.ref].value
	}
	return v
}

func (d *document) pages(raster bool) ([]page, error) {
	root := d.objects[d.trailer["Root"].ref].dict
	var widgets map[int]bool
	if form, ok := root["AcroForm"]; ok {
		if !raster {
			return nil, unsupported("forms require --rasterize, visible answers remain")
		}
		var err error
		widgets, err = d.formWidgets(form)
		if err != nil {
			return nil, err
		}
	}
	if !raster {
		for _, k := range []string{"OCProperties", "OutputIntents", "NeedsRendering"} {
			if _, ok := root[k]; ok {
				return nil, unsupported("complex catalog requires --rasterize")
			}
		}
	}
	var pages []page
	seen := map[int]bool{}
	var walk func(value, int, int, page) error
	walk = func(ref value, parent, depth int, inherited page) error {
		if depth > maxDepth || len(pages) >= maxPages {
			return format.ErrLimit
		}
		if ref.kind != "ref" || seen[ref.ref] {
			return malformed("invalid or repeated page node")
		}
		seen[ref.ref] = true
		o := d.objects[ref.ref]
		m := o.dict
		if o.stream != nil || m["Parent"].ref != parent || m["Type"].kind != "name" {
			return malformed("invalid page parent or type")
		}
		// Removing an opaque annotation could reveal confidential text.
		if v, ok := m["Annots"]; ok {
			annotations := d.resolve(v)
			if annotations.kind != "array" {
				return malformed("invalid annotations")
			}
			if err := d.budget.Work(int64(len(annotations.items))); err != nil {
				return err
			}
			for _, item := range annotations.items {
				annot := d.resolve(item).dict
				subtype := annot["Subtype"]
				if widgets != nil {
					if m["Type"].text != "Page" || !widgets[item.ref] {
						return unsupported("form with additional annotations")
					}
					if owner, ok := annot["P"]; ok && owner.ref != ref.ref {
						return malformed("widget page mismatch")
					}
					delete(widgets, item.ref)
					continue
				}
				_, appearance := annot["AP"]
				if subtype.kind != "name" || appearance || (subtype.text != "Text" && subtype.text != "Link") {
					return unsupported("visual annotation or unapplied redaction")
				}
			}
		}
		if v, ok := m["MediaBox"]; ok {
			inherited.box = d.resolve(v)
		}
		if v, ok := m["Resources"]; ok {
			inherited.resources = d.resolve(v)
		}
		if !raster {
			for k, v := range m {
				switch k {
				case "Type", "Parent", "Kids", "Count", "Resources", "MediaBox", "Contents", "Metadata", "Annots", "PieceInfo", "LastModified", "StructParents", "Tabs", "AA", "Thumb", "B", "Dur", "Trans", "PresSteps", "AF":
				case "Rotate":
					if v.unsigned() != 0 {
						return unsupported("rotated page requires --rasterize")
					}
				case "CropBox":
					if !sameBox(inherited.box, d.resolve(v)) {
						return unsupported("cropped page requires --rasterize")
					}
				default:
					return unsupported("complex page requires --rasterize")
				}
			}
		}
		switch m["Type"].text {
		case "Pages":
			before := len(pages)
			for _, child := range d.resolve(m["Kids"]).items {
				if err := walk(child, ref.ref, depth+1, inherited); err != nil {
					return err
				}
			}
			if len(pages) == before || m["Count"].unsigned() != len(pages)-before {
				return malformed("invalid page count")
			}
		case "Page":
			if parent == 0 {
				return malformed("page tree missing")
			}
			inherited.content = m["Contents"]
			pages = append(pages, inherited)
		default:
			return malformed("bad page type")
		}
		return nil
	}
	err := walk(root["Pages"], 0, 0, page{})
	if err == nil && len(widgets) > 0 {
		return nil, malformed("unplaced widget")
	}
	return pages, err
}

func sameBox(a, b value) bool {
	if len(a.items) != 4 || len(b.items) != 4 {
		return false
	}
	for i, v := range a.items {
		if v.kind != "number" || b.items[i].kind != "number" || v.text != b.items[i].text {
			return false
		}
	}
	return true
}

func decimal(v value) (string, error) {
	f, err := strconv.ParseFloat(v.text, 64)
	if v.kind != "number" || err != nil || f < -maxPoints || f > maxPoints {
		return "", unsupported("invalid coordinate")
	}
	if f == 0 {
		return "0", nil
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func (d *document) rebuild(p page, w *builder) error {
	if len(p.box.items) != 4 {
		return malformed("invalid page box")
	}
	var coords []string
	for _, v := range p.box.items {
		s, err := decimal(v)
		if err != nil {
			return err
		}
		coords = append(coords, s)
	}
	box := strings.Join(coords, " ")
	if coords[0] != "0" || coords[1] != "0" || strings.Contains(box, "-") || coords[2] == "0" || coords[3] == "0" {
		return unsupported("nonstandard page box")
	}
	var program bytes.Buffer
	contents := []value{p.content}
	if v := d.resolve(p.content); v.kind == "array" {
		contents = v.items
	} else if v.kind == "" {
		contents = nil
	}
	for _, ref := range contents {
		o := d.objects[ref.ref]
		if _, ok := o.dict["Type"]; ok {
			return unsupported("typed page stream")
		}
		data, err := d.decode(o, maxProgram-program.Len())
		if err != nil {
			return err
		}
		program.Write(data)
		program.WriteByte('\n')
		if program.Len() > maxProgram {
			return format.ErrLimit
		}
	}
	if bytes.Equal(program.Bytes(), []byte(imageProgram(coords[2], coords[3])+"\n")) {
		return d.rebuildImage(w, p, box, coords[2], coords[3])
	}
	return d.textPage(w, p, box, program.Bytes())
}

// Strip reconstructs only supported page content. Nothing from a prior
// revision, annotation, attachment or document dictionary is copied.
func (h Handler) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	return h.clean(b, r, w, nil)
}

// Verify requires byte identity with a fresh deterministic reconstruction.
func (Handler) Verify(b *format.Budget, r io.Reader) error { return (Handler{}).clean(b, r, nil, nil) }

// Render writes one binary PPM per page, in document order.
type Render func(data []byte, showWidgets bool, consume func(io.Reader) error) error

// Rasterize explicitly trades text selection and interactivity for pixels.
func Rasterize(b *format.Budget, r io.Reader, w io.Writer, render Render) error {
	return (Handler{}).clean(b, r, w, render)
}

func (h Handler) clean(b *format.Budget, r io.Reader, w io.Writer, render Render) error {
	const reservation = parserMemory + 6*maxFile
	if err := b.Hold(reservation); err != nil {
		return err
	}
	defer b.Release(reservation)
	data, err := io.ReadAll(io.LimitReader(r, maxFile+1))
	if err != nil {
		return err
	}
	if len(data) > maxFile {
		return format.ErrLimit
	}
	if err = b.Work(int64(len(data))); err != nil {
		return err
	}
	d, err := readDocument(b, data)
	if err != nil {
		return err
	}
	d.substituteFonts = h.SubstituteFonts
	if d.protected {
		return unsupported("signed or linearized PDF")
	}
	pages, err := d.pages(render != nil)
	if err != nil {
		return err
	}
	var result builder
	if render != nil {
		_, showWidgets := d.objects[d.trailer["Root"].ref].dict["AcroForm"]
		err = render(data, showWidgets, func(src io.Reader) error { return result.readImages(b, src, len(pages)) })
		if err != nil {
			return err
		}
	} else {
		for _, p := range pages {
			if err = d.rebuild(p, &result); err != nil {
				return err
			}
		}
	}
	if len(result.pages) != len(pages) {
		return malformed("page count changed")
	}
	out, err := result.finish()
	if err != nil {
		return err
	}
	if w == nil {
		if !bytes.Equal(data, out) {
			return format.ErrMetadataRemains
		}
		return nil
	}
	n, err := w.Write(out)
	if err == nil && n != len(out) {
		return io.ErrShortWrite
	}
	return err
}
