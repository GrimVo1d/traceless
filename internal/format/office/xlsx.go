package office

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const (
	xlNS     = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	xlPrefix = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	xlMain   = xlPrefix + "sheet.main+xml"
	xlBook   = "/xl/workbook.xml"
	xlStyles = "/xl/styles.xml"
	// Bound retained XML trees, including many tiny cells or attributes.
	maxBookNodes = 180000
	maxBookBytes = 16 << 20
	maxSheets    = 128
	bookMemory   = 240 << 20
)

var xlTypes = func() map[string]string {
	m := map[string]string{officeDocumentRelationship: xlMain}
	for _, k := range []string{standardCoreProperties, writerCoreProperties, officeRelationshipPrefix + "extended-properties", officeRelationshipPrefix + "custom-properties", officeRelationshipPrefix + "theme", thumbRel} {
		m[k] = docxRelationshipTypes[k]
	}
	for _, k := range []string{"worksheet", "styles", "sharedStrings", "calcChain", "comments", "table", "pivotTable", "pivotCacheDefinition", "pivotCacheRecords"} {
		m[officeRelationshipPrefix+k] = xlPrefix + k + "+xml"
	}
	m[officeRelationshipPrefix+"image"] = "image/*"
	m[officeRelationshipPrefix+"drawing"] = xlDrawingType
	m[officeRelationshipPrefix+"chart"] = xlChartType
	m[officeRelationshipPrefix+"vmlDrawing"] = "application/vnd.openxmlformats-officedocument.vmlDrawing"
	return m
}()

// Spreadsheet identifies a workbook by its validated root relationship.
type Spreadsheet struct{ Hidden, Comments, Links Decision }

// HiddenCellsField marks hidden sheets and dimensions for a per-file decision.
const HiddenCellsField = "Hidden spreadsheet content"

// LinksField marks hyperlinks for a per-file decision.
const LinksField = "Spreadsheet hyperlinks"

// ErrLinksDecision requires explicit consent before removing or retaining links.
var ErrLinksDecision = unsupported("spreadsheet hyperlinks require a decision")

// Name reports the format to the CLI.
func (Spreadsheet) Name() string { return "XLSX" }

// Match leaves identification to the Office package parser.
func (Spreadsheet) Match([]byte) bool { return false }

// Inspect reports document properties and workbook features.
func (Spreadsheet) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	p, fields, err := capturePackage(b, r)
	if err != nil {
		return nil, err
	}
	defer p.Release()
	if !p.spreadsheet {
		return nil, unsupported("expected XLSX")
	}
	return inspectBook(b, p, fields)
}

// Strip writes a newly constructed spreadsheet.
func (h Spreadsheet) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	p, _, err := capturePackage(b, r)
	if err != nil {
		return err
	}
	defer p.Release()
	if !p.spreadsheet {
		return unsupported("expected XLSX")
	}
	return h.stripBook(b, p, w)
}

// Verify checks exact equality against the rebuilt package.
func (h Spreadsheet) Verify(b *format.Budget, r io.Reader) error {
	return verifyOfficeBytes(b, r, h.Strip)
}

func inspectBook(b *format.Budget, p *capturedPackage, fields []format.Field) ([]format.Field, error) {
	report := format.Report{Unit: "parts"}
	if err := inspectWordProperties(b, p, &report); err != nil {
		return nil, err
	}
	for _, field := range fields {
		report.Add(field, false, 0)
	}
	hidden, comments, links := false, false, false
	for _, name := range sortedPartsBuffers(p.parts) {
		typ := p.ct.TypeOf(name)
		switch typ {
		case "image/png", "image/jpeg":
			if err := inspectEmbeddedImage(b, bytes.NewReader(p.parts[name].Bytes()), typ, &report); err != nil {
				return nil, err
			}
		case xlPrefix + "pivotCacheRecords+xml":
			report.Add(format.Field{Name: "Stored pivot records", Value: "present"}, false, 0)
		case xlChartType:
			report.Add(format.Field{Name: "Chart", Value: "present"}, false, 0)
		}
		if typ == xlPrefix+"comments+xml" {
			comments = true
		}
		if rels := p.rels[name]; rels != nil {
			for _, r := range rels.Items {
				if r.External {
					report.Add(format.Field{Name: "External hyperlink", Value: r.Target}, false, 0)
				}
			}
		}
		if typ != xlMain && typ != xlPrefix+"worksheet+xml" {
			continue
		}
		err := wordTokens(b, bytes.NewReader(p.parts[name].Bytes()), func(tok xml.Token) error {
			t, ok := tok.(xml.StartElement)
			if !ok || t.Name.Space != xlNS {
				return nil
			}
			if t.Name.Local == "hyperlinks" {
				links = true
			}
			for _, a := range t.Attr {
				if a.Name.Space != "" {
					continue
				}
				if t.Name.Local == "sheet" && a.Name.Local == "state" && a.Value != "visible" || (t.Name.Local == "row" || t.Name.Local == "col") && a.Name.Local == "hidden" && xlOn(a.Value) {
					hidden = true
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	result := format.Report{Unit: "parts"}
	for _, item := range []struct {
		name    string
		present bool
	}{{HiddenCellsField, hidden}, {CommentField, comments}, {LinksField, links}} {
		if item.present {
			result.Add(format.Field{Name: item.name, Value: "present"}, false, 0)
		}
	}
	if err := (Spreadsheet{Hidden: Keep, Comments: Keep, Links: Keep}).stripBook(b, p, io.Discard); err != nil {
		if !errors.Is(err, format.ErrUnsupported) {
			return nil, err
		}
		result.Add(format.Field{Name: "Inspection scope", Value: "Workbook properties and structural indicators only. " + err.Error()}, false, 0)
	}
	for _, f := range report.Result() {
		result.Add(f, false, 0)
	}
	return result.Result(), nil
}

type book struct {
	caches     map[string]*xlCache
	pivots     int
	worksheets map[string]*deckNode

	p                          *capturedPackage
	nodes, remaining, expanded int
	shared                     []string
	choices                    Spreadsheet
	out                        map[string]*format.Buffer
	types                      *ContentTypes
	names, sheets              map[string]bool
	sheet                      *xlSheet
	tables, drawings, charts   int

	styles sheetStyles
}

// Parse only SpreadsheetML elements. Serialization uses fresh, validated
// values, so unused attributes, comments and namespace declarations vanish.
func (x *book) tree(name, root string) (*deckNode, error) {
	part := x.p.parts[name]
	if part == nil {
		return nil, malformed("missing spreadsheet part")
	}
	x.remaining -= part.Len()
	if x.remaining < 0 {
		return nil, format.ErrLimit
	}
	var stack []*deckNode
	var first *deckNode
	err := wordTokens(x.p.budget, bytes.NewReader(part.Bytes()), func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			x.nodes += 1 + len(t.Attr)
			if x.nodes > maxBookNodes {
				return format.ErrLimit
			}
			tag := t.Name.Local
			switch root {
			case "wsDr", "chartSpace":
				switch t.Name.Space {
				case xlDrawingNS:
					tag = "xdr:" + tag
				case drawingMainNS:
					tag = "a:" + tag
				case xlChartNS:
					tag = "c:" + tag
				default:
					return unsupported("drawing extension")
				}
			default:
				if t.Name.Space != xlNS {
					return unsupported("spreadsheet extension")
				}
			}
			n := &deckNode{tag: tag, attrs: map[string]string{}}
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				key := a.Name.Local
				switch a.Name.Space {
				case "":
				case officeRelationshipsNS:
					key = "r:" + key
				case "http://www.w3.org/XML/1998/namespace":
					key = "xml:" + key
				default:
					continue
				}
				if _, dup := n.attrs[key]; dup {
					return malformed("duplicate spreadsheet attribute")
				}
				n.attrs[key] = a.Value
			}
			if len(stack) == 0 {
				first = n
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) == 0 {
				return nil
			}
			n := stack[len(stack)-1]
			switch n.tag {
			case "xdr:col", "xdr:colOff", "xdr:row", "xdr:rowOff", "c:f", "c:v", "a:t", "c:formatCode", "t", "v", "f", "definedName", "formula", "author":
				if n.text != "" {
					return unsupported("fragmented cell value")
				}
				n.text = string(t)
			default:
				if len(bytes.TrimSpace(t)) > 0 {
					return unsupported("unexpected workbook text")
				}
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	switch root {
	case "wsDr":
		root = "xdr:wsDr"
	case "chartSpace":
		root = "c:chartSpace"
	}
	if first == nil || first.tag != root {
		return nil, malformed("unexpected spreadsheet root")
	}
	return first, nil
}

func (h Spreadsheet) stripBook(b *format.Budget, p *capturedPackage, w io.Writer) error {
	if h.Hidden > Keep || h.Comments > Keep || h.Links > Keep {
		return unsupported("invalid workbook choice")
	}
	if err := inspectWordProperties(b, p, &format.Report{}); err != nil {
		return err
	}
	if err := b.Hold(bookMemory); err != nil {
		return err
	}
	defer b.Release(bookMemory)
	x := book{p: p, remaining: maxBookBytes, choices: h, names: map[string]bool{}, sheets: map[string]bool{}}
	root, err := x.tree(p.main, "workbook")
	if err != nil {
		return err
	}
	var sheets, names, caches *deckNode
	date := ""
	for _, n := range root.children {
		switch n.tag {
		case "sheets":
			if sheets != nil {
				return malformed("duplicate sheet list")
			}
			sheets = n
		case "workbookPr":
			if !xlFalse(n.attrs["date1904"]) {
				if !xlOn(n.attrs["date1904"]) {
					return malformed("date base")
				}
				date = `<workbookPr date1904="1"/>`
			}
		case "workbookProtection":
			if len(n.attrs) > 0 || len(n.children) > 0 {
				return unsupported("protected workbook")
			}
		case "bookViews":
			for _, view := range n.children {
				if state := view.attrs["visibility"]; state != "" && state != "visible" {
					return unsupported("hidden workbook")
				}
			}
		case "fileVersion", "calcPr":
		case "pivotCaches":
			caches = n
		case "definedNames":
			if names != nil {
				return malformed("duplicate defined names")
			}
			names = n
		default:
			return unsupported("unsupported workbook feature")
		}
	}
	if sheets == nil || len(sheets.children) == 0 || len(sheets.children) > maxSheets || p.rels[p.main] == nil {
		return malformed("invalid sheet list")
	}
	targets := map[string]string{}
	cacheTargets := map[string]string{}
	for _, r := range p.rels[p.main].Items {
		if r.External {
			return unsupported("external workbook link")
		}
		target, e := ResolveTarget(p.main, r.Target)
		if e != nil {
			return e
		}
		switch strings.TrimPrefix(r.Type, officeRelationshipPrefix) {
		case "pivotCacheDefinition":
			cacheTargets[r.ID] = target
		case "worksheet":
			targets[r.ID] = target
		case "styles", "sharedStrings":
			if err = x.loadTable(target, r.Type); err != nil {
				return err
			}
		case "theme", "calcChain":
		default:
			return unsupported("unexpected workbook relationship")
		}
	}
	if len(targets) != len(sheets.children) {
		return malformed("unlisted worksheet")
	}
	out := map[string]*format.Buffer{}
	defer releaseParts(out)
	types := &ContentTypes{Defaults: map[string]string{"rels": relationshipsContentType}, Overrides: map[string]string{xlBook: xlMain, xlStyles: xlTypes[officeRelationshipPrefix+"styles"]}}
	x.out, x.types = out, types
	styleID := "styles"
	for targets[styleID] != "" || cacheTargets[styleID] != "" {
		styleID += "X"
	}
	edges := []Relationship{{ID: styleID, Type: officeRelationshipPrefix + "styles", Target: xlStyles}}
	seen := map[string]bool{}
	var keptSheets []*deckNode
	visible := false
	for _, n := range sheets.children {
		id, name := n.attrs["r:id"], n.attrs["name"]
		src := targets[id]
		if len(n.children) != 0 || n.tag != "sheet" || src == "" || name == "" || len(name) > 124 || len([]rune(name)) > 31 || strings.ContainsAny(name, "[]:*?/\\") || seen[strings.ToUpper(name)] || seen[src] {
			return malformed("invalid sheet identity")
		}
		seen[strings.ToUpper(name)], seen[src] = true, true
		if state := n.attrs["state"]; state != "" && state != "visible" {
			if state != "hidden" && state != "veryHidden" {
				return malformed("worksheet state")
			}
			switch h.Hidden {
			case Ask:
				return ErrHiddenDecision
			case Remove:
				continue
			}
		} else {
			visible = true
		}
		x.sheets[strings.ToUpper(name)] = true
		keptSheets = append(keptSheets, n)
	}
	if !visible {
		return malformed("no visible worksheet")
	}
	defs, err := x.definedNames(names, sheets.children, keptSheets)
	if err != nil {
		return err
	}
	x.worksheets = map[string]*deckNode{}
	for _, n := range keptSheets {
		id := n.attrs["r:id"]
		src := targets[id]
		sheet, e := x.tree(src, "worksheet")
		if e != nil {
			return e
		}
		x.worksheets[n.attrs["name"]] = sheet
	}
	if err = x.loadCaches(caches, cacheTargets); err != nil {
		return err
	}
	for i, n := range keptSheets {
		id := n.attrs["r:id"]
		src := targets[id]
		sheet := x.worksheets[n.attrs["name"]]
		dst := fmt.Sprintf("/xl/worksheets/sheet%d.xml", i+1)
		if err = x.prepareSheet(sheet, src, dst, i+1); err != nil {
			return err
		}
		if err = addOutputPart(b, out, dst, func(w io.Writer) error { return x.writeSheet(w, sheet) }); err != nil {
			return err
		}
		types.Overrides[dst] = xlPrefix + "worksheet+xml"
		edges = append(edges, Relationship{ID: id, Type: officeRelationshipPrefix + "worksheet", Target: dst})
	}
	var used []*xlCache
	if caches != nil {
		for _, n := range caches.children {
			c := x.caches[n.attrs["cacheId"]]
			if !c.used {
				continue
			}
			used = append(used, c)
			edges = append(edges, Relationship{ID: c.rel, Type: officeRelationshipPrefix + "pivotCacheDefinition", Target: c.dst})
		}
	}
	plan, err := planRelationships(b, xlBook, edges)
	if err != nil {
		return err
	}
	defer plan.Release()
	var doc strings.Builder
	doc.WriteString(`<workbook xmlns="` + xlNS + `" xmlns:r="` + officeRelationshipsNS + `">` + date + `<sheets>`)
	for i, n := range keptSheets {
		doc.WriteString(`<sheet name="`)
		writeDeckEscaped(&doc, n.attrs["name"])
		if state := n.attrs["state"]; state == "hidden" || state == "veryHidden" {
			doc.WriteString(`" state="` + state)
		}
		doc.WriteString(`" sheetId="` + strconv.Itoa(i+1) + `" r:id="` + plan.IDs[n.attrs["r:id"]] + `"/>`)
	}
	doc.WriteString(`</sheets>` + defs + `<calcPr fullCalcOnLoad="1"/>`)
	if len(used) > 0 {
		doc.WriteString("<pivotCaches>")
		for _, c := range used {
			doc.WriteString(`<pivotCache cacheId="` + c.id + `" r:id="` + plan.IDs[c.rel] + `"/>`)
		}
		doc.WriteString("</pivotCaches>")
	}
	doc.WriteString("</workbook>")
	for name, body := range map[string]string{xlBook: doc.String(), xlStyles: x.styles.output()} {
		if err = addOutputPart(b, out, name, func(w io.Writer) error { return writeString(w, body) }); err != nil {
			return err
		}
	}
	if err = addOutputPart(b, out, relationshipPartName(xlBook), plan.Write); err != nil {
		return err
	}
	if err = addOutputPart(b, out, canonicalRootRels, func(w io.Writer) error {
		return writeRelationships(w, "/", &Relationships{Items: []Relationship{{ID: "rId1", Type: officeDocumentRelationship, Target: xlBook}}})
	}); err != nil {
		return err
	}
	kept := map[string]bool{}
	for name := range out {
		kept[name] = true
	}
	if err = addOutputPart(b, out, canonicalTypes, func(w io.Writer) error { return writeContentTypes(w, types, kept) }); err != nil {
		return err
	}
	return writeOfficePackage(b, w, out)
}
