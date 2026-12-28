package pdf

import (
	"encoding/hex"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// Only explicit one-to-one Unicode mappings can be converted to WinAnsi.
// Never copy font names, font programs or unused glyphs to the output.
type glyphs struct {
	width int
	codes map[string]byte
}

func (d *document) substitute(resources value, key string) (*glyphs, error) {
	fonts := d.resolve(resources.dict["Font"])
	f := d.resolve(fonts.dict[key]).dict
	width := 1
	switch f["Subtype"].text {
	case "TrueType", "Type1":
	case "Type0":
		if f["Encoding"].text != "Identity-H" {
			return nil, unsupported("composite font encoding")
		}
		width = 2
	default:
		return nil, unsupported("font subtype")
	}
	data, err := d.decode(d.objects[f["ToUnicode"].ref], 256<<10)
	if err != nil {
		return nil, err
	}
	return parseGlyphs(data, width)
}

func parseGlyphs(data []byte, width int) (*glyphs, error) {
	g := &glyphs{width: width, codes: map[string]byte{}}
	raw := string(data)
	if strings.ContainsAny(raw, "%{}[]\\") || strings.Count(raw, "begincodespacerange") != 1 || strings.Count(raw, "endcodespacerange") != 1 || strings.Count(raw, "endcmap") != 1 {
		return nil, unsupported("complex Unicode map")
	}
	head, tail, ok := strings.Cut(raw, "begincodespacerange")
	head = strings.NewReplacer("(Adobe)", "", "(UCS)", "").Replace(head)
	if !ok || strings.ContainsAny(head, "()") || !strings.HasSuffix(strings.Join(strings.Fields(head), " "), " 1") {
		return nil, unsupported("Unicode map header")
	}
	space, body, _ := strings.Cut(tail, "endcodespacerange")
	if strings.ToUpper(strings.Join(strings.Fields(space), "")) != "<"+strings.Repeat("00", width)+"><"+strings.Repeat("FF", width)+">" {
		return nil, unsupported("Unicode codespace")
	}
	body, footer, ok := strings.Cut(body, "endcmap")
	if !ok || strings.ContainsAny(footer, "()<>") {
		return nil, unsupported("Unicode map footer")
	}
	words := strings.Fields(body)
	seen := map[string]bool{}
	for i := 1; i <= len(words); i += 3 {
		if i >= len(words) || words[i] != "beginbfchar" {
			return nil, unsupported("extended Unicode map")
		}
		n := number(words[i-1])
		if n <= 0 || n > 100 || i+2*n+1 >= len(words) || words[i+2*n+1] != "endbfchar" {
			return nil, malformed("invalid map length")
		}
		for range n {
			a, b := words[i+1], words[i+2]
			i += 2
			if len(a) != 2*width+2 || len(b) != 6 || a[0] != '<' || b[0] != '<' || a[len(a)-1] != '>' || b[5] != '>' {
				return nil, unsupported("complex glyph mapping")
			}
			code, e := hex.DecodeString(a[1 : len(a)-1])
			dest, e2 := hex.DecodeString(b[1:5])
			if e != nil || e2 != nil || seen[string(code)] {
				return nil, malformed("invalid glyph mapping")
			}
			seen[string(code)] = true
			c, ok := charmap.Windows1252.EncodeRune(rune(dest[0])*256 + rune(dest[1]))
			if !ok || c < 32 || c == 127 {
				continue
			}
			g.codes[string(code)] = c
		}
	}
	if len(g.codes) == 0 {
		return nil, unsupported("no usable character map")
	}
	return g, nil
}

func (g *glyphs) translate(s string) (string, error) {
	if len(s)%g.width != 0 {
		return "", malformed("partial glyph")
	}
	var out strings.Builder
	for len(s) > 0 {
		c := g.codes[s[:g.width]]
		if c == 0 {
			return "", unsupported("unmapped glyph requires --rasterize")
		}
		out.WriteByte(c)
		s = s[g.width:]
	}
	return out.String(), nil
}
