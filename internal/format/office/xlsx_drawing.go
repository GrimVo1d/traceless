package office

import (
	"fmt"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const (
	xlDrawingType = "application/vnd.openxmlformats-officedocument.drawing+xml"
	xlChartType   = "application/vnd.openxmlformats-officedocument.drawingml.chart+xml"
	xlDrawingNS   = "http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing"
	xlChartNS     = "http://schemas.openxmlformats.org/drawingml/2006/chart"
)

// xlChild returns nil for missing and ambiguous paths.
func xlChild(n *deckNode, path ...string) *deckNode {
	for _, tag := range path {
		if n == nil {
			return nil
		}
		var found *deckNode
		for _, child := range n.children {
			if child.tag == tag {
				if found != nil {
					return nil
				}
				found = child
			}
		}
		n = found
	}
	return n
}

func xlMarker(n *deckNode) (string, error) {
	if !n.tags("xdr:col", "xdr:colOff", "xdr:row", "xdr:rowOff") {
		return "", unsupported("drawing coordinates")
	}
	var b strings.Builder
	for i, c := range n.children {
		if _, err := xlIndex(c.text, []int{16384, 2147483647, 1048576, 2147483647}[i]); err != nil {
			return "", err
		}
		b.WriteString("<" + c.tag + ">" + c.text + "</" + c.tag + ">")
	}
	return "<" + n.tag + ">" + b.String() + "</" + n.tag + ">", nil
}

func xlAnchor(n *deckNode) (string, error) {
	if len(n.children) != 4 || n.children[0].tag != "xdr:from" || n.children[3].tag != "xdr:clientData" {
		return "", unsupported("drawing anchor")
	}
	start, err := xlMarker(n.children[0])
	if err != nil {
		return "", err
	}
	end := n.children[1]
	switch {
	case n.tag == "xdr:oneCellAnchor" && end.tag == "xdr:ext":
		for _, k := range []string{"cx", "cy"} {
			v, e := xlIndex(end.attrs[k], 2147483647)
			if e != nil || v == 0 {
				return "", malformed("drawing size")
			}
		}
		return start + `<xdr:ext cx="` + end.attrs["cx"] + `" cy="` + end.attrs["cy"] + `"/>`, nil
	case n.tag == "xdr:twoCellAnchor" && end.tag == "xdr:to":
		finish, e := xlMarker(end)
		return start + finish, e
	default:
		return "", unsupported("anchor type")
	}
}

func (x *book) drawing(r *Relationship) error {
	src := r.Target
	root, e := x.tree(src, "wsDr")
	if e != nil {
		return e
	}
	if x.p.rels[src] == nil || len(root.children) == 0 {
		return malformed("empty drawing")
	}
	rels := map[string]Relationship{}
	for _, item := range x.p.rels[src].Items {
		if item.External {
			return unsupported("linked drawing")
		}
		target, err := ResolveTarget(src, item.Target)
		if err != nil {
			return err
		}
		item.Target = target
		rels[item.ID] = item
	}
	x.drawings++
	r.Target = fmt.Sprintf("/xl/drawings/drawing%d.xml", x.drawings)
	var edges []Relationship
	var anchors, refs []string
	used := map[string]bool{}
	for _, a := range root.children {
		start, err := xlAnchor(a)
		if err != nil {
			return err
		}
		obj := a.children[2]
		from := a.children[0]
		col, _ := strconv.Atoi(from.children[0].text)
		row, _ := strconv.Atoi(from.children[2].text)
		if x.choices.Hidden == Remove && (x.sheet.rows[row+1] || x.sheet.cols[col+1]) {
			return unsupported("drawing anchored to removed data")
		}
		for _, nv := range obj.children {
			if nv.tag == "xdr:nvPicPr" || nv.tag == "xdr:nvGraphicFramePr" {
				for _, pr := range nv.children {
					if !xlFalse(pr.attrs["hidden"]) {
						return unsupported("hidden drawing")
					}
				}
			}
		}
		var id string
		switch obj.tag {
		case "xdr:pic":
			blip := xlChild(obj, "xdr:blipFill", "a:blip")
			if blip == nil || xlChild(obj, "xdr:blipFill", "a:srcRect") != nil {
				return unsupported("cropped or missing image")
			}
			id = blip.attrs["r:embed"]
		case "xdr:graphicFrame":
			chart := xlChild(obj, "a:graphic", "a:graphicData", "c:chart")
			if chart == nil {
				return unsupported("non-chart frame")
			}
			id = chart.attrs["r:id"]
		default:
			return unsupported("worksheet drawing object")
		}
		anchors = append(anchors, start)
		refs = append(refs, id)
		item := rels[id]
		if obj.tag == "xdr:pic" && item.Type != officeRelationshipPrefix+"image" || obj.tag == "xdr:graphicFrame" && item.Type != officeRelationshipPrefix+"chart" {
			return malformed("drawing reference")
		}
		if used[id] {
			continue
		}
		used[id] = true
		if item.Type == officeRelationshipPrefix+"image" {
			typ := x.p.ct.TypeOf(item.Target)
			path, buf, err := rebuildImage(x.p.budget, typ, x.p.parts[item.Target])
			if err != nil {
				return err
			}
			item.Target = strings.Replace(path, "/word/", "/xl/", 1)
			if x.out[item.Target] != nil {
				buf.Release()
			} else {
				x.out[item.Target] = buf
				x.types.Overrides[item.Target] = typ
			}
		} else if err = x.chart(&item); err != nil {
			return err
		}
		edges = append(edges, item)
	}
	ids, err := x.relations(r.Target, edges)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(`<xdr:wsDr xmlns:xdr="` + xlDrawingNS + `" xmlns:a="` + drawingMainNS + `" xmlns:r="` + officeRelationshipsNS + `" xmlns:c="` + xlChartNS + `">`)
	for i, a := range root.children {
		b.WriteString("<" + a.tag + ">" + anchors[i])
		id := ids[refs[i]]
		num := strconv.Itoa(i + 1)
		if a.children[2].tag == "xdr:pic" {
			b.WriteString(`<xdr:pic><xdr:nvPicPr><xdr:cNvPr id="` + num + `" name="Picture ` + num + `"/><xdr:cNvPicPr/></xdr:nvPicPr><xdr:blipFill><a:blip r:embed="` + id + `"/><a:stretch><a:fillRect/></a:stretch></xdr:blipFill><xdr:spPr><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></xdr:spPr></xdr:pic>`)
		} else {
			b.WriteString(`<xdr:graphicFrame><xdr:nvGraphicFramePr><xdr:cNvPr id="` + num + `" name="Chart ` + num + `"/><xdr:cNvGraphicFramePr/></xdr:nvGraphicFramePr><xdr:xfrm/><a:graphic><a:graphicData uri="` + xlChartNS + `"><c:chart r:id="` + id + `"/></a:graphicData></a:graphic></xdr:graphicFrame>`)
		}
		b.WriteString("<xdr:clientData/></" + a.tag + ">")
	}
	return x.part(r.Target, xlDrawingType, b.String()+"</xdr:wsDr>")
}

func (x *book) chart(r *Relationship) error {
	root, e := x.tree(r.Target, "chartSpace")
	if e != nil {
		return e
	}
	plot := xlChild(root, "c:chart", "c:plotArea")
	if plot == nil || x.p.rels[r.Target] != nil {
		return unsupported("chart source")
	}
	var chart *deckNode
	for _, c := range plot.children {
		switch c.tag {
		case "c:barChart", "c:lineChart", "c:pieChart":
			if chart != nil {
				return unsupported("combination chart")
			}
			chart = c
		case "c:catAx", "c:valAx", "c:layout", "c:spPr":
		default:
			return unsupported("chart type")
		}
	}
	if chart == nil {
		return malformed("empty chart")
	}
	var b strings.Builder
	b.WriteString(`<c:chartSpace xmlns:c="` + xlChartNS + `" xmlns:a="` + drawingMainNS + `"><c:chart>`)
	if title := xlChild(root, "c:chart", "c:title"); title != nil {
		text := xlChild(title, "c:tx", "c:rich", "a:p", "a:r", "a:t")
		if text == nil {
			return unsupported("chart title")
		}
		b.WriteString(`<c:title><c:tx><c:rich><a:bodyPr/><a:lstStyle/><a:p><a:r><a:t>` + xlEscape(text.text) + `</a:t></a:r></a:p></c:rich></c:tx></c:title>`)
	}
	b.WriteString("<c:plotArea><" + chart.tag + ">")
	if chart.tag == "c:barChart" {
		dir := xlChild(chart, "c:barDir")
		if dir == nil || dir.attrs["val"] != "bar" && dir.attrs["val"] != "col" {
			return malformed("bar direction")
		}
		b.WriteString(`<c:barDir val="` + dir.attrs["val"] + `"/>`)
	}
	if chart.tag != "c:pieChart" {
		group := xlChild(chart, "c:grouping")
		if group == nil {
			return unsupported("missing chart grouping")
		}
		v := group.attrs["val"]
		switch v {
		case "clustered", "standard", "stacked", "percentStacked":
		default:
			return unsupported("chart grouping")
		}
		b.WriteString(`<c:grouping val="` + v + `"/>`)
	}
	count := 0
	for _, ser := range chart.children {
		if ser.tag != "c:ser" {
			continue
		}
		if count >= 255 {
			return format.ErrLimit
		}
		fmt.Fprintf(&b, `<c:ser><c:idx val="%d"/><c:order val="%d"/>`, count, count)
		for _, k := range []string{"c:tx", "c:cat", "c:val"} {
			node := xlChild(ser, k)
			if node == nil && k != "c:val" {
				continue
			}
			if node == nil || len(node.children) != 1 {
				return unsupported("chart series")
			}
			ref := node.children[0]
			f := xlChild(ref, "c:f")
			if f == nil || ref.tag != "c:numRef" && ref.tag != "c:strRef" || !x.reference(f.text) {
				return unsupported("chart range")
			}
			b.WriteString("<" + k + "><" + ref.tag + "><c:f>" + xlEscape(f.text) + "</c:f></" + ref.tag + "></" + k + ">")
		}
		count++
		b.WriteString("</c:ser>")
	}
	if count == 0 {
		return malformed("empty chart series")
	}
	if chart.tag != "c:pieChart" {
		b.WriteString(`<c:axId val="1"/><c:axId val="2"/>`)
	}
	b.WriteString("</" + chart.tag + ">")
	if chart.tag != "c:pieChart" {
		b.WriteString(`<c:catAx><c:axId val="1"/><c:scaling><c:orientation val="minMax"/></c:scaling><c:axPos val="b"/><c:crossAx val="2"/></c:catAx><c:valAx><c:axId val="2"/><c:scaling><c:orientation val="minMax"/></c:scaling><c:axPos val="l"/><c:crossAx val="1"/></c:valAx>`)
	}
	b.WriteString("</c:plotArea>")
	if xlChild(root, "c:chart", "c:legend") != nil {
		b.WriteString(`<c:legend><c:legendPos val="r"/></c:legend>`)
	}
	b.WriteString(`<c:plotVisOnly val="1"/></c:chart></c:chartSpace>`)
	x.charts++
	r.Target = fmt.Sprintf("/xl/charts/chart%d.xml", x.charts)
	return x.part(r.Target, xlChartType, b.String())
}
