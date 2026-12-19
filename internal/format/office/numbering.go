package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"

	"traceless/internal/format"
)

const canonicalNumbering = "/word/numbering.xml"

type listLevel struct {
	start, kind, label string
}

// Word defines levels 0 through 8. Fixed arrays also bound the keys
// used to deduplicate equivalent definitions during serialization.
const maxListLevels = 9

type listDefinition [maxListLevels]listLevel

type numbering struct {
	depth     map[string]int
	levels    map[string]*listDefinition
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

// parseNumbering accepts contiguous definitions and canonicalizes their IDs.
// Overrides, picture bullets and arbitrary label strings are refused.
func parseNumbering(b *format.Budget, data []byte) (*numbering, error) {
	n := &numbering{levels: make(map[string]*listDefinition), instances: make(map[string]string)}
	var stack []string
	var level *listLevel
	var instance string
	var definition *listDefinition
	var mode string
	count := 0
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
					definition = &listDefinition{}
					n.levels[id] = definition
					mode, count = "", 0
					order = 0
				}
			case parent == "abstractNum" && name == "multiLevelType":
				v, err := oneWordAttr(t, "val")
				if err != nil {
					return err
				}
				if !slices.Contains([]string{"singleLevel", "multilevel", "hybridMultilevel"}, v) || mode != "" || count != 0 {
					return unsupported("unsupported multilevel list")
				}
				mode = v
			case parent == "abstractNum" && name == "lvl":
				v, err := oneWordAttr(t, "ilvl")
				if err != nil {
					return err
				}
				if count >= maxListLevels || v != strconv.Itoa(count) || count > 0 && mode == "singleLevel" {
					return unsupported("unsupported list level")
				}
				level = &definition[count]
				count++
				order = 0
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
					if order != 1 || !slices.Contains([]string{"decimal", "upperRoman", "lowerRoman", "upperLetter", "lowerLetter", "bullet"}, v) {
						return unsupported("unsupported list numbering format")
					}
					level.kind = v
					order = 2
				case "lvlText":
					if order != 2 || !validListLabel(level.kind, v, count) {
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
			if t.Name.Local == "abstractNum" && count == 0 {
				return malformed("empty list definition")
			}
			if t.Name.Local == "lvl" && (level.label == "" || level.kind == "bullet" && level.start != "1") {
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

func validListLabel(kind, v string, count int) bool {
	if kind == "bullet" {
		return slices.Contains([]string{"•", "◦", "▪"}, v)
	}
	own := "%" + strconv.Itoa(count)
	if v == own || v == own+"." || v == own+")" || v == "("+own+")" {
		return true
	}
	for i := count - 1; i >= 1; i-- {
		own = "%" + strconv.Itoa(i) + "." + own
		if v == own || v == own+"." || v == own+")" {
			return true
		}
	}
	return false
}

func (n *numbering) reset() {
	n.assigned = make(map[string]int)
	n.depth = make(map[string]int)
	n.order = nil
}

func (n *numbering) use(raw string, level int) (string, error) {
	id, err := decimalID(raw)
	if err != nil {
		return "", err
	}
	def := n.levels[n.instances[id]]
	if def == nil || level < 0 || level >= len(def) || def[level].kind == "" {
		return "", malformed("unknown list or level")
	}
	if n.assigned[id] == 0 {
		n.order = append(n.order, id)
		n.assigned[id] = len(n.order)
	}
	n.depth[id] = max(n.depth[id], level+1)
	return strconv.Itoa(n.assigned[id]), nil
}

// Retain only the referenced prefix. Higher levels can affect a nested
// counter even when no paragraph uses the parent level explicitly.
func (n *numbering) definition(id string) listDefinition {
	d := *n.levels[n.instances[id]]
	clear(d[n.depth[id]:])
	return d
}

func (n *numbering) write(w io.Writer) error {
	if err := writeString(w, `<w:numbering xmlns:w="`+wordprocessingNS+`">`); err != nil {
		return err
	}
	defs := make(map[listDefinition]string)
	for _, id := range n.order {
		d := n.definition(id)
		if _, ok := defs[d]; ok {
			continue
		}
		key := strconv.Itoa(len(defs))
		defs[d] = key
		if err := d.write(w, key); err != nil {
			return err
		}
	}
	for _, id := range n.order {
		if err := writeString(w, `<w:num w:numId="`+strconv.Itoa(n.assigned[id])+`"><w:abstractNumId w:val="`+defs[n.definition(id)]+`"/></w:num>`); err != nil {
			return err
		}
	}
	return writeString(w, "</w:numbering>")
}

func (d *listDefinition) write(w io.Writer, id string) error {
	mode := "singleLevel"
	if d[1].kind != "" {
		mode = "multilevel"
	}
	var body strings.Builder
	body.WriteString(`<w:abstractNum w:abstractNumId="` + id + `"><w:multiLevelType w:val="` + mode + `"/>`)
	for i, l := range d {
		if l.kind == "" {
			break
		}
		body.WriteString(`<w:lvl w:ilvl="` + strconv.Itoa(i) + `"><w:start w:val="` + l.start + `"/><w:numFmt w:val="` + l.kind + `"/><w:lvlText w:val="` + l.label + `"/><w:lvlJc w:val="left"/></w:lvl>`)
	}
	return writeString(w, body.String()+"</w:abstractNum>")
}
