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
	for _, k := range []string{"worksheet", "styles", "sharedStrings", "calcChain", "comments", "table"} {
		m[officeRelationshipPrefix+k] = xlPrefix + k + "+xml"
	}
	m[officeRelationshipPrefix+"vmlDrawing"] = "application/vnd.openxmlformats-officedocument.vmlDrawing"
	return m
}()

// Spreadsheet identifies a workbook by its validated root relationship.
type Spreadsheet struct{}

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
func (Spreadsheet) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	p, _, err := capturePackage(b, r)
	if err != nil {
		return err
	}
	defer p.Release()
	if !p.spreadsheet {
		return unsupported("expected XLSX")
	}
	return stripBook(b, p, w)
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
	for _, name := range sortedPartsBuffers(p.parts) {
		typ := p.ct.TypeOf(name)
		if typ == xlPrefix+"comments+xml" {
			report.Add(format.Field{Name: "Worksheet comments", Value: "present"}, false, 0)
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
			for _, a := range t.Attr {
				if a.Name.Local == "state" && a.Value != "visible" || a.Name.Local == "hidden" && (a.Value == "1" || a.Value == "true") {
					report.Add(format.Field{Name: "Hidden spreadsheet content", Value: "present"}, true, 0)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err := stripBook(b, p, io.Discard); err != nil {
		if !errors.Is(err, format.ErrUnsupported) {
			return nil, err
		}
		report.Add(format.Field{Name: "Inspection scope", Value: "Workbook properties and structural indicators only. " + err.Error()}, false, 0)
	}
	return report.Result(), nil
}

type book struct {
	p                          *capturedPackage
	nodes, remaining, expanded int
	shared                     []string
	styles                     sheetStyles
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
			if t.Name.Space != xlNS {
				return unsupported("spreadsheet extension")
			}
			n := &deckNode{tag: t.Name.Local, attrs: map[string]string{}}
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
			case "t", "v", "f":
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
	if first == nil || first.tag != root {
		return nil, malformed("unexpected spreadsheet root")
	}
	return first, nil
}

func stripBook(b *format.Budget, p *capturedPackage, w io.Writer) error {
	if err := inspectWordProperties(b, p, &format.Report{}); err != nil {
		return err
	}
	if err := b.Hold(bookMemory); err != nil {
		return err
	}
	defer b.Release(bookMemory)
	x := book{p: p, remaining: maxBookBytes}
	root, err := x.tree(p.main, "workbook")
	if err != nil {
		return err
	}
	var sheets *deckNode
	for _, n := range root.children {
		switch n.tag {
		case "sheets":
			if sheets != nil {
				return malformed("duplicate sheet list")
			}
			sheets = n
		case "workbookPr":
			if !xlFalse(n.attrs["date1904"]) {
				return unsupported("1904 dates")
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
		case "definedNames":
			if len(n.children) > 0 {
				return unsupported("defined names")
			}
		default:
			return unsupported("unsupported workbook feature")
		}
	}
	if sheets == nil || len(sheets.children) == 0 || len(sheets.children) > maxSheets || p.rels[p.main] == nil {
		return malformed("invalid sheet list")
	}
	targets := map[string]string{}
	for _, r := range p.rels[p.main].Items {
		if r.External {
			return unsupported("external workbook link")
		}
		target, e := ResolveTarget(p.main, r.Target)
		if e != nil {
			return e
		}
		switch strings.TrimPrefix(r.Type, officeRelationshipPrefix) {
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
	styleID := "styles"
	for targets[styleID] != "" {
		styleID += "X"
	}
	edges := []Relationship{{ID: styleID, Type: officeRelationshipPrefix + "styles", Target: xlStyles}}
	seen := map[string]bool{}
	for i, n := range sheets.children {
		id, name := n.attrs["r:id"], n.attrs["name"]
		src := targets[id]
		if len(n.children) != 0 || n.tag != "sheet" || src == "" || name == "" || len([]rune(name)) > 31 || strings.ContainsAny(name, "[]:*?/\\") || seen[strings.ToUpper(name)] || seen[src] {
			return malformed("invalid sheet identity")
		}
		seen[strings.ToUpper(name)], seen[src] = true, true
		if state := n.attrs["state"]; state != "" && state != "visible" {
			return unsupported("hidden worksheet")
		}
		if p.rels[src] != nil && len(p.rels[src].Items) > 0 {
			return unsupported("worksheet links, tables or comments")
		}
		sheet, e := x.tree(src, "worksheet")
		if e != nil {
			return e
		}
		dst := fmt.Sprintf("/xl/worksheets/sheet%d.xml", i+1)
		if err = addOutputPart(b, out, dst, func(w io.Writer) error { return x.writeSheet(w, sheet) }); err != nil {
			return err
		}
		types.Overrides[dst] = xlPrefix + "worksheet+xml"
		edges = append(edges, Relationship{ID: id, Type: officeRelationshipPrefix + "worksheet", Target: dst})
	}
	plan, err := planRelationships(b, xlBook, edges)
	if err != nil {
		return err
	}
	defer plan.Release()
	var doc strings.Builder
	doc.WriteString(`<workbook xmlns="` + xlNS + `" xmlns:r="` + officeRelationshipsNS + `"><sheets>`)
	for i, n := range sheets.children {
		doc.WriteString(`<sheet name="`)
		writeDeckEscaped(&doc, n.attrs["name"])
		doc.WriteString(`" sheetId="` + strconv.Itoa(i+1) + `" r:id="` + plan.IDs[n.attrs["r:id"]] + `"/>`)
	}
	doc.WriteString(`</sheets><calcPr fullCalcOnLoad="1"/></workbook>`)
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
