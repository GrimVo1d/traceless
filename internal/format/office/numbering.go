package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"

	"traceless/internal/format"
)

const canonicalNumbering = "/word/numbering.xml"

type listLevel struct {
	start, kind, label string
}

type numbering struct {
	levels    map[string]*listLevel
	instances map[string]string
	assigned  map[string]int
	order     []string
}

func oneWordAttr(t xml.StartElement, key string) (string, error) {
	a, err := styleAttrs(t)
	if err != nil {
		return "", err
	}
	if len(a) != 1 || a[key] == "" {
		return "", unsupported("unexpected list attributes")
	}
	return a[key], nil
}

// parseNumbering validates each list instance and its single visible level.
// Level overrides, custom fonts, picture bullets and indentation are refused.
func parseNumbering(b *format.Budget, data []byte) (*numbering, error) {
	n := &numbering{levels: make(map[string]*listLevel), instances: make(map[string]string)}
	var stack []string
	var level *listLevel
	var instance string
	multi, opened := false, false
	order := 0
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			parent, name := simpleParent(stack), t.Name.Local
			if t.Name.Space != wordprocessingNS {
				return unsupported("unknown list namespace")
			}
			switch {
			case parent == "" && name == "numbering":
				a, err := styleAttrs(t)
				if err != nil {
					return err
				}
				if len(a) != 0 {
					return unsupported("numbering root attributes")
				}
			case parent == "numbering" && (name == "abstractNum" || name == "num"):
				key := "abstractNumId"
				if name == "num" {
					key = "numId"
				}
				v, err := oneWordAttr(t, key)
				if err != nil {
					return err
				}
				id, err := decimalID(v)
				if err != nil {
					return err
				}
				if len(n.levels)+len(n.instances) >= 512 {
					return unsupported("too many lists")
				}
				if name == "num" {
					if _, exists := n.instances[id]; exists || id == "0" {
						return malformed("invalid list instance")
					}
					instance = id
					n.instances[id] = ""
				} else {
					if n.levels[id] != nil {
						return malformed("duplicate list definition")
					}
					level = &listLevel{}
					n.levels[id] = level
					multi, opened = false, false
					order = 0
				}
			case parent == "abstractNum" && name == "multiLevelType":
				v, err := oneWordAttr(t, "val")
				if err != nil {
					return err
				}
				if v != "singleLevel" || multi || opened {
					return unsupported("unsupported multilevel list")
				}
				multi = true
			case parent == "abstractNum" && name == "lvl":
				v, err := oneWordAttr(t, "ilvl")
				if err != nil {
					return err
				}
				if v != "0" || opened {
					return unsupported("unsupported list level")
				}
				opened = true
			case parent == "lvl":
				v, err := oneWordAttr(t, "val")
				if err != nil {
					return err
				}
				switch name {
				case "start":
					if order != 0 {
						return unsupported("reordered list start")
					}
					i, err := strconv.ParseUint(v, 10, 16)
					if err != nil {
						return unsupported("invalid list start")
					}
					level.start = strconv.FormatUint(i, 10)
					order = 1
				case "numFmt":
					if order != 1 || v != "decimal" && v != "bullet" {
						return unsupported("unsupported list numbering format")
					}
					level.kind = v
					order = 2
				case "lvlText":
					if order != 2 || level.kind == "decimal" && !slices.Contains([]string{"%1.", "%1)", "(%1)", "%1"}, v) || level.kind == "bullet" && !slices.Contains([]string{"•", "◦", "▪"}, v) {
						return unsupported("unsupported list label")
					}
					level.label = v
					order = 3
				case "lvlJc":
					if order != 3 || v != "left" {
						return unsupported("unsupported list alignment")
					}
					order = 4
				default:
					return unsupported("unsupported list properties")
				}
			case parent == "num" && name == "abstractNumId":
				v, err := oneWordAttr(t, "val")
				if err != nil {
					return err
				}
				id, err := decimalID(v)
				if err != nil {
					return err
				}
				if n.instances[instance] != "" {
					return malformed("duplicate list definition reference")
				}
				n.instances[instance] = id
			default:
				return unsupported("unsupported list markup")
			}
			stack = append(stack, name)
		case xml.EndElement:
			if t.Name.Local == "abstractNum" && (level.label == "" || level.kind == "bullet" && level.start != "1") {
				return unsupported("incomplete or noncanonical list definition")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			return onlyWhitespace(t)
		default:
			return unsupported("unknown numbering markup")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range n.instances {
		if n.levels[id] == nil {
			return nil, malformed("unresolved list definition")
		}
	}
	return n, nil
}

func (n *numbering) reset() { n.assigned = make(map[string]int); n.order = nil }

func (n *numbering) use(raw string) (string, error) {
	id, err := decimalID(raw)
	if err != nil {
		return "", err
	}
	if _, ok := n.instances[id]; !ok {
		return "", malformed("unknown list instance")
	}
	i := n.assigned[id]
	if i == 0 {
		i = len(n.order) + 1
		n.assigned[id] = i
		n.order = append(n.order, id)
	}
	return strconv.Itoa(i), nil
}

func (n *numbering) write(w io.Writer) error {
	if err := writeString(w, `<w:numbering xmlns:w="`+wordprocessingNS+`">`); err != nil {
		return err
	}
	defs := make(map[listLevel]string)
	for _, id := range n.order {
		l := *n.levels[n.instances[id]]
		if _, ok := defs[l]; ok {
			continue
		}
		key := strconv.Itoa(len(defs))
		defs[l] = key
		if err := writeString(w, `<w:abstractNum w:abstractNumId="`+key+`"><w:multiLevelType w:val="singleLevel"/><w:lvl w:ilvl="0"><w:start w:val="`+l.start+`"/><w:numFmt w:val="`+l.kind+`"/><w:lvlText w:val="`+l.label+`"/><w:lvlJc w:val="left"/></w:lvl></w:abstractNum>`); err != nil {
			return err
		}
	}
	for _, id := range n.order {
		if err := writeString(w, `<w:num w:numId="`+strconv.Itoa(n.assigned[id])+`"><w:abstractNumId w:val="`+defs[*n.levels[n.instances[id]]]+`"/></w:num>`); err != nil {
			return err
		}
	}
	return writeString(w, "</w:numbering>")
}
