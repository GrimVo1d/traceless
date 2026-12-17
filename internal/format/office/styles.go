package office

import (
	"encoding/xml"
	"io"
	"slices"

	"traceless/internal/format"
)

// flatStyle contains direct properties from one independent paragraph or
// character style after resolving its supported inheritance chain.
type flatStyle struct {
	group string
	base  string
	props []xml.StartElement
}

func styleAttrs(t xml.StartElement) (map[string]string, error) {
	values := make(map[string]string)
	for _, a := range t.Attr {
		if a.Name.Space == "xmlns" || a.Name.Space == "" && a.Name.Local == "xmlns" {
			continue
		}
		if a.Name.Space != wordprocessingNS || len(a.Value) > 256 {
			return nil, unsupported("unknown style attribute")
		}
		values[a.Name.Local] = a.Value
	}
	return values, nil
}

func parseStyles(b *format.Budget, r io.Reader) (map[string]*flatStyle, error) {
	styles := make(map[string]*flatStyle)
	var stack []string
	var style *flatStyle
	order := 0
	nameSeen := false
	names := map[string]bool{}
	err := wordTokens(b, r, func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if len(stack) == 0 {
				var err error
				t, err = withoutEditorHints(t)
				if err != nil {
					return err
				}
			}
			a, err := styleAttrs(t)
			if err != nil {
				return err
			}
			if t.Name.Space != wordprocessingNS {
				return unsupported("unknown style namespace")
			}
			switch simpleParent(stack) {
			case "":
				if name != "styles" || len(a) != 0 {
					return malformed("invalid styles root")
				}
			case "styles":
				id := a["styleId"]
				if name != "style" || id == "" || len(a) != 2 || styles[id] != nil || len(styles) >= 256 {
					return unsupported("unknown or duplicate style definition")
				}
				style = &flatStyle{}
				switch a["type"] {
				case "paragraph":
					style.group = "pPr"
				case "character":
					style.group = "rPr"
				default:
					return unsupported("unknown style type")
				}
				nameSeen = false
				styles[id] = style
				order = 0
			case "style":
				if name == "name" && !nameSeen && order == 0 && len(a) == 1 && a["val"] != "" {
					if names[a["val"]] {
						return unsupported("duplicate style name")
					}
					names[a["val"]] = true
					nameSeen = true
					break
				}
				if name == "basedOn" && style.base == "" && order == 0 && len(a) == 1 && a["val"] != "" {
					style.base = a["val"]
					break
				}
				if name != style.group || len(a) != 0 || order != 0 {
					return unsupported("unsupported style property group")
				}
				order = 1
			case "pPr", "rPr":
				next := paragraphPropertyOrder(name)
				if style.group == "rPr" {
					next = runPropertyOrder(name)
				}
				if name == "rStyle" || name == "pStyle" || name == "numPr" || next == 0 || next+1 <= order {
					return unsupported("unknown or reordered style property")
				}
				order = next + 1
				if _, err := simplePropertyAttributes(t); err != nil {
					return err
				}
				prop := xml.StartElement{Name: t.Name}
				for _, attr := range t.Attr {
					if attr.Name.Space == wordprocessingNS {
						prop.Attr = append(prop.Attr, attr)
					}
				}
				style.props = append(style.props, prop)
			default:
				return unsupported("nested style property")
			}
			stack = append(stack, name)
		case xml.EndElement:
			// Writer ignores unnamed styles, so flattening them would apply
			// formatting that was not visible in the original.
			if t.Name.Local == "style" && !nameSeen {
				return unsupported("unnamed Word style")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			return onlyWhitespace(t)
		default:
			return unsupported("unknown styles markup")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := resolveStyles(b, styles); err != nil {
		return nil, err
	}
	return styles, nil
}

// resolveStyles flattens at most 256 definitions. Scalars replace the
// inherited value, while spacing inherits individual attributes.
func resolveStyles(b *format.Budget, styles map[string]*flatStyle) error {
	active := make(map[*flatStyle]bool)
	var resolve func(*flatStyle) error
	resolve = func(s *flatStyle) error {
		if s.base == "" {
			return nil
		}
		if err := b.Work(1); err != nil {
			return err
		}
		parent := styles[s.base]
		if parent == nil || parent.group != s.group || active[s] {
			return unsupported("unresolved or cyclic style inheritance")
		}
		active[s] = true
		if err := resolve(parent); err != nil {
			return err
		}
		delete(active, s)
		order := runPropertyOrder
		if s.group == "pPr" {
			order = paragraphPropertyOrder
		}
	inherited:
		for _, prop := range parent.props {
			for i, own := range s.props {
				if own.Name != prop.Name {
					continue
				}
				switch prop.Name.Local {
				case "b", "i", "vanish":
					return unsupported("overlapping inherited style toggles")
				case "spacing":
					s.props[i] = mergeSpacing(prop, own)
				}
				continue inherited
			}
			s.props = append(s.props, prop)
		}
		slices.SortFunc(s.props, func(a, b xml.StartElement) int { return order(a.Name.Local) - order(b.Name.Local) })
		s.base = ""
		return nil
	}
	for _, s := range styles {
		if err := resolve(s); err != nil {
			return err
		}
	}
	return nil
}

func mergeSpacing(base, own xml.StartElement) xml.StartElement {
	own = own.Copy()
	for _, a := range base.Attr {
		if a.Name.Space != wordprocessingNS {
			continue
		}
		if !slices.ContainsFunc(own.Attr, func(v xml.Attr) bool { return v.Name == a.Name }) {
			own.Attr = append(own.Attr, a)
		}
	}
	return own
}

// expandStyleTokens merges the sorted inherited properties with the direct
// properties as they arrive. The story validator still sees every direct
// property, including duplicates and invalid or out-of-order markup.
func expandStyleTokens(b *format.Budget, r io.Reader, styles map[string]*flatStyle, visit func(xml.Token) error) error {
	var parent string
	var reference xml.Name
	var pending []xml.StartElement
	var group string
	order := paragraphPropertyOrder
	return wordTokens(b, r, func(token xml.Token) error {
		if reference.Local != "" {
			if end, ok := token.(xml.EndElement); !ok || end.Name != reference {
				return malformed("nonempty style reference")
			}
			reference = xml.Name{}
			return nil
		}
		if len(pending) > 0 {
			t, start := token.(xml.StartElement)
			end, closing := token.(xml.EndElement)
			if start && t.Name.Space == wordprocessingNS && order(t.Name.Local) > 0 || closing && end.Name.Local == group {
				for len(pending) > 0 {
					prop := pending[0]
					if start && order(prop.Name.Local) > order(t.Name.Local) {
						break
					}
					pending = pending[1:]
					if start && prop.Name == t.Name {
						if t.Name.Local == "spacing" {
							token = mergeSpacing(prop, t)
						}
						break
					}
					if err := visit(prop); err != nil {
						return err
					}
					if err := visit(prop.End()); err != nil {
						return err
					}
				}
			}
		}
		if t, ok := token.(xml.StartElement); ok {
			if t.Name.Local == "document" || t.Name.Local == "hdr" || t.Name.Local == "ftr" {
				var err error
				token, err = withoutEditorHints(t)
				if err != nil {
					return err
				}
			}
			if t.Name.Space == wordprocessingNS && (t.Name.Local == "pStyle" || t.Name.Local == "rStyle") {
				a, err := styleAttrs(t)
				if err != nil {
					return err
				}
				s := styles[a["val"]]
				if len(a) != 1 || s == nil || parent != s.group || t.Name.Local[:1] != s.group[:1] {
					return unsupported("unresolved or misplaced style reference")
				}
				if err := b.Work(int64(1 + len(s.props))); err != nil {
					return err
				}
				pending = s.props
				group = s.group
				order = paragraphPropertyOrder
				if group == "rPr" {
					order = runPropertyOrder
				}
				reference = t.Name
				parent = ""
				return nil
			}
			parent = t.Name.Local
		} else if _, ok := token.(xml.EndElement); ok {
			parent = ""
		}
		return visit(token)
	})
}
