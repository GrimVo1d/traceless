package office

import (
	"fmt"
	"strconv"
	"strings"

	"traceless/internal/format"
)

// Cache records and shared items can contain deleted source rows. Recreate
// the schema from the worksheet and let Excel refresh from the local range.
type xlCache struct {
	id, rel, src, dst string
	width             int
	used              bool
}

func (x *book) loadCaches(list *deckNode, targets map[string]string) error {
	x.caches = map[string]*xlCache{}
	if list == nil {
		return nil
	}
	for _, n := range list.children {
		id, rel := n.attrs["cacheId"], n.attrs["r:id"]
		if _, err := xlIndex(id, 2147483647); err != nil || n.tag != "pivotCache" || targets[rel] == "" || x.caches[id] != nil {
			return malformed("pivot cache reference")
		}
		x.caches[id] = &xlCache{src: targets[rel], rel: rel}
		delete(targets, rel)
	}
	return nil
}

func (x *book) headers(sheet *deckNode, area xlRect) ([]string, error) {
	data := xlChild(sheet, "sheetData")
	if data == nil {
		return nil, malformed("missing source data")
	}
	if err := x.p.budget.Work(int64(len(sheet.children) + len(data.children))); err != nil {
		return nil, err
	}
	var headers []string
	for _, row := range data.children {
		if row.attrs["r"] != strconv.Itoa(area.top) {
			continue
		}
		if err := x.p.budget.Work(int64(len(row.children))); err != nil {
			return nil, err
		}
		for _, c := range row.children {
			_, col, err := xlCoordinate(c.attrs["r"])
			if err != nil {
				return nil, err
			}
			if col < area.left || col > area.right {
				continue
			}
			var title string
			switch {
			case c.attrs["t"] == "s" && c.tags("v"):
				i, e := xlIndex(c.children[0].text, len(x.shared))
				if e != nil {
					return nil, e
				}
				title = x.shared[i]
			case c.attrs["t"] == "inlineStr" && c.tags("is"):
				title, err = xlText(c.children[0])
				if err != nil {
					return nil, err
				}
			}
			if title == "" || len(title) > 255 {
				return nil, unsupported("non-text source header")
			}
			headers = append(headers, title)
		}
		break
	}
	if len(headers) != area.right-area.left+1 {
		return nil, unsupported("missing headers")
	}
	return headers, nil
}
func (x *book) cache(c *xlCache) error {
	if c.used {
		return nil
	}
	root, e := x.tree(c.src, "pivotCacheDefinition")
	if e != nil {
		return e
	}
	source := xlChild(root, "cacheSource")
	ws := xlChild(source, "worksheetSource")
	if ws == nil || source.attrs["type"] != "worksheet" || ws.attrs["r:id"] != "" {
		return unsupported("non-local pivot")
	}
	sheet, ref := ws.attrs["sheet"], ws.attrs["ref"]
	area, e := xlRange(ref)
	if e != nil || x.worksheets[sheet] == nil || area.bottom == area.top {
		return unsupported("pivot source")
	}
	if x.choices.Hidden == Remove {
		for _, n := range x.worksheets[sheet].children {
			if n.tag == "cols" || n.tag == "sheetData" {
				for _, item := range n.children {
					if xlOn(item.attrs["hidden"]) {
						return unsupported("hidden pivot source")
					}
				}
			}
		}
	}
	headers, e := x.headers(x.worksheets[sheet], area)
	if e != nil {
		return e
	}
	fields := xlChild(root, "cacheFields")
	if fields == nil || len(fields.children) != len(headers) {
		return unsupported("calculated pivot fields")
	}
	var b strings.Builder
	for i, title := range headers {
		f := fields.children[i]
		if f.tag != "cacheField" || f.attrs["name"] != title || f.attrs["formula"] != "" {
			return unsupported("pivot field mapping")
		}
		b.WriteString(`<cacheField name="` + xlEscape(title) + `"><sharedItems/></cacheField>`)
	}
	c.used = true
	c.width = len(headers)
	c.id = strconv.Itoa(x.pivots)
	c.dst = "/xl/pivotCache/pivotCacheDefinition" + c.id + ".xml"
	return x.part(c.dst, xlPrefix+"pivotCacheDefinition+xml", `<pivotCacheDefinition xmlns="`+xlNS+`" saveData="0" refreshOnLoad="1" recordCount="0"><cacheSource type="worksheet"><worksheetSource ref="`+ref+`" sheet="`+xlEscape(sheet)+`"/></cacheSource>`+xlList("cacheFields", len(headers), b.String())+"</pivotCacheDefinition>")
}

func (x *book) pivot(r *Relationship) error {
	// Limit cache regeneration and repeated scans of the same source sheet.
	const maxPivots = 32
	x.pivots++
	if x.pivots > maxPivots {
		return format.ErrLimit
	}
	n, err := x.tree(r.Target, "pivotTableDefinition")
	if err != nil {
		return err
	}
	c := x.caches[n.attrs["cacheId"]]
	rels := x.p.rels[r.Target]
	if c == nil || rels == nil || len(rels.Items) != 1 || rels.Items[0].Type != officeRelationshipPrefix+"pivotCacheDefinition" {
		return malformed("pivot cache link")
	}
	target, e := ResolveTarget(r.Target, rels.Items[0].Target)
	if e != nil || target != c.src {
		return malformed("pivot cache mismatch")
	}
	if err = x.cache(c); err != nil {
		return err
	}
	for _, child := range n.children {
		switch child.tag {
		case "location", "pivotFields", "rowFields", "rowItems", "colItems", "dataFields", "pivotTableStyleInfo":
		default:
			return unsupported("advanced pivot layout")
		}
	}
	loc := xlChild(n, "location")
	fields := xlChild(n, "pivotFields")
	rows := xlChild(n, "rowFields")
	values := xlChild(n, "dataFields")
	if loc == nil || fields == nil || len(fields.children) != c.width || rows == nil || !rows.tags("field") || values == nil || !values.tags("dataField") {
		return unsupported("pivot layout")
	}
	ref := loc.attrs["ref"]
	area, e := xlRange(ref)
	if e != nil {
		return e
	}
	if x.hidden(area) {
		return unsupported("removed data inside pivot layout")
	}
	row, e := xlIndex(rows.children[0].attrs["x"], c.width)
	value := values.children[0]
	col, f := xlIndex(value.attrs["fld"], c.width)
	if e != nil || f != nil || col == row {
		return malformed("pivot indexes")
	}
	if mode := value.attrs["showDataAs"]; mode != "" && mode != "normal" {
		return unsupported("pivot calculation")
	}
	op := value.attrs["subtotal"]
	switch op {
	case "":
		op = "sum"
	case "sum", "count", "average", "min", "max":
	default:
		return unsupported("pivot aggregation")
	}
	var body strings.Builder
	for i, field := range fields.children {
		if field.tag != "pivotField" || xlOn(field.attrs["multipleItemSelectionAllowed"]) {
			return unsupported("pivot field")
		}
		for _, items := range field.children {
			if items.tag != "items" {
				return unsupported("pivot field feature")
			}
			for _, item := range items.children {
				if !xlFalse(item.attrs["h"]) {
					return unsupported("filtered pivot")
				}
			}
		}
		switch i {
		case row:
			body.WriteString(`<pivotField axis="axisRow" showAll="0"/>`)
		case col:
			body.WriteString(`<pivotField dataField="1" showAll="0"/>`)
		default:
			body.WriteString("<pivotField/>")
		}
	}
	id := strconv.Itoa(x.pivots)
	r.Target = "/xl/pivotTables/pivotTable" + id + ".xml"
	if _, err = x.relations(r.Target, []Relationship{{ID: "cache", Type: officeRelationshipPrefix + "pivotCacheDefinition", Target: c.dst}}); err != nil {
		return err
	}
	return x.part(r.Target, xlPrefix+"pivotTable+xml", fmt.Sprintf(`<pivotTableDefinition xmlns="%s" name="PivotTable%s" cacheId="%s" dataCaption="Values"><location ref="%s" firstHeaderRow="1" firstDataRow="1" firstDataCol="1"/>%s<rowFields count="1"><field x="%d"/></rowFields><dataFields count="1"><dataField name="Result" fld="%d" subtotal="%s"/></dataFields></pivotTableDefinition>`, xlNS, id, c.id, ref, xlList("pivotFields", c.width, body.String()), row, col, op))
}
