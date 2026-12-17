package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"traceless/internal/format"
)

const canonicalStyles = "/word/styles.xml"
const canonicalFonts = "/word/fontTable.xml"

// auxNode holds a bounded Word styles or font table tree. These parts have
// element-only content. Expanded names are checked before dropping prefixes.
type auxNode struct {
	name     string
	a        map[string]string
	children []*auxNode
}

func auxTree(b *format.Budget, data []byte, rootName string) (*auxNode, error) {
	var root *auxNode
	var stack []*auxNode
	count := 0
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			count++
			if count > 1024 || len(stack) > 8 || t.Name.Space != wordprocessingNS {
				return unsupported("unsupported Word layout tree")
			}
			if len(stack) == 0 {
				if t.Name.Local != rootName {
					return malformed("incorrect Word layout root")
				}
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
			n := &auxNode{name: t.Name.Local, a: a}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			return onlyWhitespace(t)
		default:
			return unsupported("unknown layout markup")
		}
		return nil
	})
	if err == nil && len(root.a) != 0 {
		return nil, unsupported("unexpected layout root attributes")
	}
	return root, err
}

// withoutEditorHints accepts only declarations of extension namespaces that
// the subsequent parser rejects wherever they are actually used.
func withoutEditorHints(t xml.StartElement) (xml.StartElement, error) {
	var attrs []xml.Attr
	for _, a := range t.Attr {
		if a.Name != (xml.Name{Space: "http://schemas.openxmlformats.org/markup-compatibility/2006", Local: "Ignorable"}) {
			attrs = append(attrs, a)
			continue
		}
		for _, prefix := range strings.Fields(a.Value) {
			valid := false
			for _, decl := range t.Attr {
				if decl.Name.Space != "xmlns" || decl.Name.Local != prefix {
					continue
				}
				switch decl.Value {
				case "http://schemas.microsoft.com/office/word/2010/wordml", "http://schemas.microsoft.com/office/word/2012/wordml", "http://schemas.microsoft.com/office/word/2010/wordprocessingDrawing":
					valid = true
				}
			}
			if !valid {
				return t, unsupported("unknown ignorable Word namespace")
			}
		}
	}
	t.Attr = attrs
	return t, nil
}

type writerStyle struct {
	base  string
	props map[string]string
}

type writerLayout struct {
	defaultID       string
	defaultOutput   string
	autoHyphenation bool
	usesHyphenation bool
	defaults        map[string]string
	styles          map[string]*writerStyle
	active          map[string]string
	layouts         []map[string]string
	current         int
}

func leafValue(n *auxNode) (string, error) {
	v, ok := n.a["val"]
	if !ok || len(n.a) != 1 || len(n.children) != 0 {
		return "", unsupported("invalid Word style property")
	}
	return v, nil
}

func knownFont(name string) bool {
	return slices.Contains([]string{"Calibri", "Arial", "Times New Roman", "DejaVu Serif", "DejaVu Sans", "DejaVu Sans Mono", "Liberation Serif", "Liberation Sans", "Liberation Mono", "Cambria", "Courier New"}, name)
}

// layoutProperties projects script-specific fields onto the Latin text
// supported by writerStory. Persisted property strings contain only
// allowlisted literals or normalized integers.
func layoutProperties(group *auxNode, props map[string]string) error {
	if len(group.a) != 0 {
		return unsupported("unexpected property group attributes")
	}
	seen := make(map[string]bool)
	for _, p := range group.children {
		if seen[p.name] {
			return malformed("duplicate style property")
		}
		seen[p.name] = true
		key := group.name + "/" + p.name
		if _, exists := props[key]; exists || len(p.children) != 0 {
			return unsupported("duplicate or nested layout property")
		}
		var attr string
		switch key {
		case "rPr/rFonts":
			font := p.a["ascii"]
			if !knownFont(font) || p.a["hAnsi"] != font {
				return unsupported("unknown primary typeface")
			}
			for k, v := range p.a {
				if !slices.Contains([]string{"ascii", "hAnsi", "eastAsia", "cs"}, k) || !knownFont(v) {
					return unsupported("unknown font attributes")
				}
			}
			attr = ` w:ascii="` + font + `" w:hAnsi="` + font + `"`
		case "rPr/lang":
			lang := p.a["val"]
			if !slices.Contains([]string{"en-US", "en-GB", "de-DE", "fr-FR", "ru-RU"}, lang) {
				return unsupported("unknown text language")
			}
			for k := range p.a {
				if k != "val" && k != "eastAsia" && k != "bidi" {
					return unsupported("unknown language attribute")
				}
			}
			attr = ` w:val="` + lang + `"`
		case "rPr/sz", "rPr/szCs", "rPr/kern":
			v, err := leafValue(p)
			if err != nil {
				return err
			}
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil || n > 288 || p.name != "kern" && n < 16 {
				return unsupported("unsupported text size or kerning")
			}
			if p.name == "szCs" {
				continue
			}
			attr = ` w:val="` + strconv.FormatUint(n, 10) + `"`
		case "rPr/color":
			v, err := leafValue(p)
			if err != nil || v != "auto" {
				return unsupported("unsupported style color")
			}
			continue
		case "pPr/bidi":
			v, err := leafValue(p)
			if err != nil || v != "0" && v != "false" {
				return unsupported("bidirectional paragraph layout")
			}
			continue
		case "pPr/keepNext", "pPr/widowControl", "pPr/suppressAutoHyphens", "pPr/suppressLineNumbers", "rPr/i", "rPr/iCs", "rPr/b", "rPr/bCs", "pPr/keepLines":
			v := "1"
			if len(p.a) > 0 {
				raw, err := leafValue(p)
				if err != nil {
					return err
				}
				switch raw {
				case "0", "false":
					v = "0"
				case "1", "true":
				default:
					return unsupported("unknown layout toggle")
				}
			}
			if p.name == "bCs" || p.name == "iCs" || p.name == "suppressLineNumbers" {
				continue
			}
			attr = ` w:val="` + v + `"`
		case "pPr/spacing":
			t := xml.StartElement{Name: xml.Name{Space: wordprocessingNS, Local: p.name}}
			for k, v := range p.a {
				t.Attr = append(t.Attr, xml.Attr{Name: xml.Name{Space: wordprocessingNS, Local: k}, Value: v})
			}
			var err error
			attr, err = propertyAttributes(t, true)
			if err != nil {
				return err
			}
			// Spacing inherits by attribute, including explicit zeroes.
			for _, field := range strings.Fields(attr) {
				key, _, _ := strings.Cut(field, "=")
				props["spacing/"+key] = " " + field
			}
			continue
		default:
			return unsupported("unknown Word style property")
		}
		props[key] = attr
	}
	return nil
}

func parseWriterLayout(b *format.Budget, data []byte) (*writerLayout, error) {
	root, err := auxTree(b, data, "styles")
	if err != nil {
		return nil, err
	}
	l := &writerLayout{defaults: make(map[string]string), styles: make(map[string]*writerStyle)}
	haveDefaults := false
	names := map[string]bool{}
	for _, n := range root.children {
		switch n.name {
		case "docDefaults":
			if haveDefaults || len(n.a) != 0 {
				return nil, malformed("duplicate or invalid document defaults")
			}
			haveDefaults = true
			seen := map[string]bool{}
			for _, g := range n.children {
				if !seen[g.name] && len(g.a) == 0 && len(g.children) == 0 && (g.name == "pPrDefault" || g.name == "rPrDefault") {
					seen[g.name] = true
					continue
				}
				if seen[g.name] || len(g.a) != 0 || len(g.children) != 1 || g.name != "pPrDefault" && g.name != "rPrDefault" || g.children[0].name != strings.TrimSuffix(g.name, "Default") {
					return nil, unsupported("unknown document defaults")
				}
				seen[g.name] = true
				if err := layoutProperties(g.children[0], l.defaults); err != nil {
					return nil, err
				}
			}
		case "style":
			id := n.a["styleId"]
			if flag, ok := n.a["default"]; ok {
				if (flag != "1" && flag != "true") || l.defaultID != "" {
					return nil, unsupported("ambiguous default paragraph style")
				}
				l.defaultID = id
				delete(n.a, "default")
			}
			if n.a["customStyle"] == "1" {
				delete(n.a, "customStyle")
			}
			if id == "" || len(n.a) != 2 || n.a["type"] != "paragraph" || l.styles[id] != nil || len(l.styles) >= 256 {
				return nil, unsupported("unsupported paragraph style")
			}
			s := &writerStyle{props: make(map[string]string)}
			l.styles[id] = s
			seen := map[string]bool{}
			for _, g := range n.children {
				if seen[g.name] {
					return nil, malformed("duplicate style group")
				}
				seen[g.name] = true
				switch g.name {
				case "name", "next", "basedOn":
					v, err := leafValue(g)
					if err != nil || v == "" {
						return nil, unsupported("invalid style record")
					}
					if g.name == "name" {
						if names[v] {
							return nil, unsupported("duplicate paragraph style name")
						}
						names[v] = true
					}
					if g.name == "basedOn" {
						s.base = v
					}
				case "rsid", "uiPriority":
					v, err := leafValue(g)
					if err != nil {
						return nil, err
					}
					if g.name == "rsid" {
						if _, err = strconv.ParseUint(v, 16, 32); err != nil || len(v) != 8 {
							return nil, malformed("invalid style editing ID")
						}
					} else if _, err = strconv.ParseUint(v, 10, 8); err != nil {
						return nil, malformed("invalid style priority")
					}
				case "qFormat", "semiHidden", "unhideWhenUsed":
					if len(g.a) != 0 || len(g.children) != 0 {
						return nil, unsupported("unknown style option")
					}
				case "pPr", "rPr":
					if err := layoutProperties(g, s.props); err != nil {
						return nil, err
					}
				default:
					return nil, unsupported("unknown style element")
				}
			}
			if !seen["name"] {
				return nil, unsupported("unnamed paragraph style")
			}
		default:
			return nil, unsupported("unknown styles element")
		}
	}
	if !haveDefaults {
		return nil, unsupported("missing document defaults")
	}
	for _, s := range l.styles {
		for steps := 0; s.base != ""; steps++ {
			if steps >= len(l.styles) || l.styles[s.base] == nil {
				return nil, malformed("unresolved or cyclic style base")
			}
			s = l.styles[s.base]
		}
	}
	return l, nil
}

func (l *writerLayout) selectStyle(b *format.Budget, id string) error {
	var chain []*writerStyle
	if id == "" {
		id = l.defaultID
	}
	if id == "" && len(l.styles) != 0 {
		return unsupported("implicit Writer paragraph style")
	}
	for id != "" {
		s := l.styles[id]
		if s == nil {
			return malformed("unknown paragraph style")
		}
		if err := b.Work(int64(len(s.props) + 1)); err != nil {
			return err
		}
		chain = append(chain, s)
		id = s.base
	}
	props := maps.Clone(l.defaults)
	for _, s := range slices.Backward(chain) {
		// Inherited toggle properties require Word's toggle semantics.
		for _, key := range []string{"rPr/i", "rPr/b"} {
			if _, ok := s.props[key]; ok && props[key] != "" {
				return unsupported("overlapping style toggles")
			}
		}
		maps.Copy(props, s.props)
	}
	for _, key := range []string{"w:before", "w:after", "w:line", "w:lineRule"} {
		if v, ok := props["spacing/"+key]; ok {
			// An explicit zero can cancel inherited spacing. Once inheritance
			// is resolved, zero before the paragraph is the default.
			if v != ` w:before="0"` {
				props["pPr/spacing"] += v
			}
			delete(props, "spacing/"+key)
		}
	}
	if props["rPr/rFonts"] == "" || props["rPr/sz"] == "" {
		return unsupported("incomplete Writer text layout")
	}
	hyphenates := l.autoHyphenation && props["pPr/suppressAutoHyphens"] != ` w:val="1"`
	delete(props, "pPr/suppressAutoHyphens")
	if !hyphenates {
		delete(props, "rPr/lang")
	}
	// Every run uses the same size. An enabled kerning threshold can be
	// represented by the actual font size; a larger threshold never applies.
	if k, ok := props["rPr/kern"]; ok {
		value := func(a string) int {
			v, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(a, ` w:val="`), `"`))
			return v
		}
		if value(k) <= value(props["rPr/sz"]) {
			props["rPr/kern"] = props["rPr/sz"]
		} else {
			delete(props, "rPr/kern")
		}
	}
	if l.active != nil && l.usesHyphenation != hyphenates {
		return unsupported("mixed Writer hyphenation")
	}
	l.usesHyphenation = hyphenates
	l.active = props
	for i, existing := range l.layouts {
		if err := b.Work(int64(1 + len(existing))); err != nil {
			return err
		}
		if maps.Equal(existing, props) {
			l.current = i
			return nil
		}
	}
	if len(l.layouts) >= 64 {
		return unsupported("too many effective paragraph styles")
	}
	l.current = len(l.layouts)
	l.layouts = append(l.layouts, props)
	return nil
}

func (l *writerLayout) styleID() string {
	return "P" + strconv.Itoa(l.current+1)
}

// Use generated IDs in first-use order. Never copy source names, unused
// definitions or the original inheritance graph into the rebuilt document.
func (l *writerLayout) write(w io.Writer) error {
	var s strings.Builder
	s.WriteString(`<w:styles xmlns:w="` + wordprocessingNS + `">`)
	if len(l.layouts) > 1 {
		s.WriteString("<w:docDefaults/>")
	}
	for i, props := range l.layouts {
		if len(l.layouts) == 1 {
			s.WriteString("<w:docDefaults>")
			for _, group := range []string{"rPr", "pPr"} {
				s.WriteString("<w:" + group + "Default>")
				writeLayoutGroup(&s, props, group)
				s.WriteString("</w:" + group + "Default>")
			}
			s.WriteString("</w:docDefaults>")
		} else {
			id := "P" + strconv.Itoa(i+1)
			flag := ""
			if id == l.defaultOutput {
				flag = ` w:default="1"`
			}
			s.WriteString(`<w:style w:type="paragraph"` + flag + ` w:styleId="` + id + `"><w:name w:val="` + id + `"/>`)
			writeLayoutGroup(&s, props, "pPr")
			writeLayoutGroup(&s, props, "rPr")
			s.WriteString("</w:style>")
		}
	}
	s.WriteString("</w:styles>")
	return writeString(w, s.String())
}

func writeLayoutGroup(s *strings.Builder, props map[string]string, group string) {
	s.WriteString("<w:" + group + ">")
	for _, name := range []string{"rFonts", "b", "i", "kern", "sz", "lang", "keepNext", "keepLines", "widowControl", "spacing"} {
		if a, ok := props[group+"/"+name]; ok {
			s.WriteString("<w:" + name + a + "/>")
		}
	}
	s.WriteString("</w:" + group + ">")
}

// tokens removes redundant editor defaults only in their defined contexts.
// The ordinary story parser checks the remaining markup and rebuilds the XML.
func (l *writerLayout) tokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	var stack []string
	var skipped xml.Name
	var style string
	mixed := len(l.layouts) > 1
	pPrFirst := false
	var seen map[string]bool
	return wordTokens(b, r, func(token xml.Token) error {
		if skipped.Local != "" {
			end, ok := token.(xml.EndElement)
			if !ok || end.Name != skipped {
				return unsupported("nonempty Writer layout property")
			}
			skipped = xml.Name{}
			return nil
		}
		parent := simpleParent(stack)
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Space != wordprocessingNS {
				return unsupported("non-Word layout markup")
			}
			name := t.Name.Local
			if name == "document" {
				var err error
				t, err = withoutEditorHints(t)
				if err != nil {
					return err
				}
				token = t
			}
			switch name {
			case "document", "body", "p", "r", "pPr", "rPr", "t", "b", "i", "u", "color", "sectPr", "pgSz", "pgMar", "tab", "br":
			case "spacing", "pStyle", "bidi", "jc", "type", "pgNumType", "formProt", "textDirection", "docGrid":
			default:
				return unsupported("unsupported Writer story markup")
			}
			if name == "p" {
				style = ""
			}
			if name == "pPr" || name == "sectPr" {
				pPrFirst = true
				seen = map[string]bool{}
			}
			if parent == "pPr" || parent == "sectPr" {
				if seen[name] {
					return malformed("duplicate Writer layout element")
				}
				seen[name] = true
				first := pPrFirst
				pPrFirst = false
				a, err := styleAttrs(t)
				if err != nil {
					return err
				}
				skip := true
				switch parent + "/" + name {
				case "pPr/pStyle":
					if !first || len(a) != 1 || a["val"] == "" {
						return malformed("misplaced paragraph style")
					}
					style = a["val"]
					if err := l.selectStyle(b, style); err != nil {
						return err
					}
					if mixed {
						t.Attr = []xml.Attr{{Name: xml.Name{Space: wordprocessingNS, Local: "val"}, Value: l.styleID()}}
						token = t
						skip = false
					}
				case "pPr/spacing":
					if style == "" {
						if err := l.selectStyle(b, style); err != nil {
							return err
						}
					}
					attr, err := propertyAttributes(t, strings.Contains(l.active["pPr/spacing"], ` w:before="`))
					if err != nil {
						return err
					}
					if attr != l.active["pPr/spacing"] {
						skip = false
					}
				case "pPr/rPr":
					if len(a) != 0 {
						return unsupported("paragraph mark formatting")
					}
				case "pPr/bidi":
					if len(a) != 1 || a["val"] != "0" {
						return unsupported("bidirectional paragraph")
					}
				case "pPr/jc":
					skip = false
				case "sectPr/type":
					if len(a) != 1 || a["val"] != "nextPage" {
						return unsupported("unsupported section break")
					}
				case "sectPr/pgNumType":
					if len(a) != 1 || a["fmt"] != "decimal" {
						return unsupported("custom page numbering")
					}
				case "sectPr/formProt":
					if len(a) != 1 || a["val"] != "false" {
						return unsupported("protected section")
					}
				case "sectPr/textDirection":
					if len(a) != 1 || a["val"] != "lrTb" {
						return unsupported("unsupported text direction")
					}
				case "sectPr/docGrid":
					if a["type"] != "default" || len(a) != 3 {
						return unsupported("active document grid")
					}
					for _, k := range []string{"linePitch", "charSpace"} {
						if _, err := strconv.ParseUint(a[k], 10, 16); err != nil {
							return unsupported("invalid default grid")
						}
					}
				default:
					skip = false
				}
				if skip {
					skipped = t.Name
					return nil
				}
			}
			stack = append(stack, name)
		case xml.EndElement:
			if t.Name.Local == "p" && style == "" {
				if err := l.selectStyle(b, style); err != nil {
					return err
				}
				l.defaultOutput = l.styleID()
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if parent == "t" {
				for _, c := range string(t) {
					if (c < 32 || c > 126) && !unicode.In(c, unicode.Latin, unicode.Cyrillic) && !strings.ContainsRune("«»–—‘’“”…№", c) {
						return unsupported("script-specific Writer text layout")
					}
				}
			}
		}
		return visit(token)
	})
}

type fontTable map[string]string

// parseFonts rebuilds ordinary substitution records. Embedded fonts, aliases
// and unknown descriptors must not be mistaken for simple display hints.
func parseFonts(b *format.Budget, data []byte) (fontTable, error) {
	root, err := auxTree(b, data, "fonts")
	if err != nil {
		return nil, err
	}
	table := make(fontTable)
	for _, f := range root.children {
		name := f.a["name"]
		if name == "" || len(f.a) != 1 || f.name != "font" || len(table) >= 128 {
			return nil, unsupported("unsupported font record")
		}
		if _, ok := table[name]; ok {
			return nil, malformed("duplicate font record")
		}
		props := map[string]string{}
		for _, p := range f.children {
			if _, ok := props[p.name]; ok || len(p.children) != 0 {
				return nil, malformed("duplicate or nested font descriptor")
			}
			val := p.a["val"]
			switch p.name {
			case "family":
				if len(p.a) != 1 || !slices.Contains([]string{"roman", "swiss", "modern", "auto"}, val) {
					return nil, unsupported("unknown font family")
				}
			case "pitch":
				if len(p.a) != 1 || !slices.Contains([]string{"variable", "fixed", "default"}, val) {
					return nil, unsupported("unknown font pitch")
				}
			case "charset":
				if val != "00" && val != "02" {
					return nil, unsupported("unknown font charset")
				}
				if len(p.a) > 1 {
					cs := p.a["characterSet"]
					if len(p.a) != 2 || !slices.Contains([]string{"iso-8859-1", "windows-1252"}, cs) {
						return nil, unsupported("unknown font character set")
					}
					val += `" w:characterSet="` + cs
				}
			default:
				return nil, unsupported("unsupported font descriptor")
			}
			props[p.name] = "<w:" + p.name + ` w:val="` + val + `"/>`
		}
		table[name] = props["charset"] + props["family"] + props["pitch"]
	}
	return table, nil
}

func (f fontTable) selected(l *writerLayout) (string, error) {
	if l == nil || l.active == nil {
		return "", unsupported("unresolved font table")
	}
	var records strings.Builder
	records.WriteString(`<w:fonts xmlns:w="` + wordprocessingNS + `">`)
	seen := map[string]bool{}
	for _, props := range l.layouts {
		font := props["rPr/rFonts"]
		if seen[font] {
			continue
		}
		seen[font] = true
		record, err := f.record(font)
		if err != nil {
			return "", err
		}
		records.WriteString(record)
	}
	return records.String() + "</w:fonts>", nil
}
func (f fontTable) record(font string) (string, error) {
	for name, desc := range f {
		if !knownFont(name) {
			continue
		}
		if font == ` w:ascii="`+name+`" w:hAnsi="`+name+`"` {
			// Substitution hints can affect fallback on another system.
			// Accept only the known descriptor for this font, so a chosen
			// rendering cannot carry arbitrary descriptor variants.
			family, pitch, charset := "roman", "variable", "iso-8859-1"
			switch name {
			case "DejaVu Sans", "Liberation Sans":
				family = "swiss"
			case "DejaVu Sans Mono", "Liberation Mono", "Courier New":
				family, pitch = "modern", "fixed"
			case "Arial":
				family, charset = "swiss", "windows-1252"
			case "Times New Roman":
				charset = "windows-1252"
			}
			canonical := `<w:charset w:val="00" w:characterSet="` + charset + `"/><w:family w:val="` + family + `"/><w:pitch w:val="` + pitch + `"/>`
			if desc != canonical {
				return "", unsupported("unrecognized active font substitution record")
			}
			return `<w:font w:name="` + name + `">` + canonical + `</w:font>`, nil
		}
	}
	return "", unsupported("missing active font record")
}
