package office

import (
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
)

// Keep the six sides in schema order, independent of the input order.
var borderSides = []string{"top", "left", "bottom", "right", "insideH", "insideV"}

type tableBorders struct {
	element, leaf string
	sides         [6]string
}

func (b *tableBorders) begin(t xml.StartElement) error {
	a, err := styleAttrs(t)
	if err != nil || len(a) != 0 || b.element != "" {
		return unsupported("invalid or duplicate borders")
	}
	b.element = t.Name.Local
	return nil
}

func (b *tableBorders) read(tok xml.Token) (string, error) {
	switch t := tok.(type) {
	case xml.CharData:
		return "", onlyWhitespace(t)
	case xml.StartElement:
		i := slices.Index(borderSides, t.Name.Local)
		if t.Name.Space != wordprocessingNS || i < 0 || b.leaf != "" || b.sides[i] != "" {
			return "", unsupported("invalid table border side")
		}
		a, err := styleAttrs(t)
		if err != nil {
			return "", err
		}
		if space, ok := a["space"]; ok && space == "0" {
			delete(a, "space")
		}
		if len(a) != 3 || !slices.Contains([]string{"single", "double", "dotted", "dashed"}, a["val"]) {
			return "", unsupported("unsupported border style")
		}
		size, err := strconv.ParseUint(a["sz"], 10, 8)
		if err != nil || size < 2 || size > 96 {
			return "", unsupported("invalid border size")
		}
		color := a["color"]
		if color != "auto" {
			if !tableRGB(color) {
				return "", unsupported("invalid border color")
			}
			color = strings.ToUpper(color)
		}
		b.leaf = t.Name.Local
		b.sides[i] = "<w:" + b.leaf + ` w:val="` + a["val"] + `" w:sz="` + strconv.FormatUint(size, 10) + `" w:color="` + color + `"/>`
		return "", nil
	case xml.EndElement:
		if b.leaf != "" {
			b.leaf = ""
			return "", nil
		}
		body := strings.Join(b.sides[:], "")
		if body == "" {
			return "", malformed("empty borders")
		}
		return "<w:" + b.element + ">" + body + "</w:" + b.element + ">", nil
	default:
		return "", unsupported("unexpected border markup")
	}
}

func tableRGB(v string) bool {
	return len(v) == 6 && strings.Trim(v, "0123456789ABCDEFabcdef") == ""
}

func (c *cellLayout) shade(a map[string]string) error {
	if a["color"] == "auto" {
		delete(a, "color")
	}
	if c.fill != "" || c.merge == "continue" || len(a) != 2 || a["val"] != "clear" || !tableRGB(a["fill"]) {
		return unsupported("unsupported cell shading")
	}
	rgb, _ := strconv.ParseUint(a["fill"], 16, 24)
	if whiteContrast(rgb) > 1.5 {
		return unsupported("dark cell shading")
	}
	c.fill = strings.ToUpper(a["fill"])
	return nil
}

func sectionColor(t xml.StartElement) string {
	for _, a := range t.Attr {
		if a.Name.Space == wordprocessingNS && a.Name.Local == "val" {
			return a.Value
		}
	}
	return ""
}
