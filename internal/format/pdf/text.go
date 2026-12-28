package pdf

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"traceless/internal/format"
)

// Only built-in fonts can be reconstructed without retaining font programs,
// private names, fallback mappings or unused glyph data.
func (d *document) font(resources value, key string) (string, error) {
	fonts := d.resolve(resources.dict["Font"])
	font := d.resolve(fonts.dict[key]).dict
	if font["Type"].text != "Font" || font["Subtype"].text != "Type1" || font["BaseFont"].kind != "name" {
		return "", unsupported("embedded or composite font requires --rasterize")
	}
	for k := range font {
		switch k {
		case "Type", "Subtype", "BaseFont", "Name", "Encoding":
		default:
			return "", unsupported("extended font requires --rasterize")
		}
	}
	name := font["BaseFont"].text
	if !slices.Contains([]string{"Helvetica", "Helvetica-Bold", "Helvetica-Oblique", "Helvetica-BoldOblique", "Times-Roman", "Times-Bold", "Times-Italic", "Times-BoldItalic", "Courier", "Courier-Bold", "Courier-Oblique", "Courier-BoldOblique", "Symbol", "ZapfDingbats"}, name) {
		return "", unsupported("nonstandard font")
	}
	body := "/Type /Font /Subtype /Type1 /BaseFont /" + name
	if enc, ok := font["Encoding"]; ok {
		if enc.kind != "name" || !slices.Contains([]string{"WinAnsiEncoding", "MacRomanEncoding", "StandardEncoding"}, enc.text) {
			return "", unsupported("custom font encoding")
		}
		body += " /Encoding /" + enc.text
	}
	return body, nil
}

func (d *document) textPage(w *builder, page page, box string, data []byte) error {
	p := parser{data: data}
	var program, resources bytes.Buffer
	var args []value
	inside, hasFont := false, false
	width, _ := strconv.ParseFloat(page.box.items[2].text, 64)
	height, _ := strconv.ParseFloat(page.box.items[3].text, 64)
	var x, y, lineX, leading, sizePoints float64
	fonts := map[string]int{}
	var glyphMap *glyphs
	var drift float64
	saves := 0
	clip := 0
	for {
		p.skip()
		if p.pos == len(data) {
			break
		}
		if strings.ContainsRune("/(<[0123456789+-.", rune(data[p.pos])) {
			v, err := p.parse(0)
			if err != nil {
				return err
			}
			if len(args) >= 6 {
				return malformed("too many operands")
			}
			args = append(args, v)
			continue
		}
		op := p.word()
		if clip == 1 && op != "W*" && op != "W" || clip == 2 && op != "n" {
			return malformed("invalid page clip")
		}
		if d.substituteFonts && !inside {
			switch op {
			case "q", "Q":
				if len(args) != 0 || op == "Q" && saves == 0 {
					return malformed("graphics stack")
				}
				if op == "q" {
					saves++
				} else {
					saves--
				}
				hasFont = false
				continue
			case "re":
				if len(args) != 4 {
					return malformed("clip rectangle")
				}
				var rect [4]float64
				for i, v := range args {
					s, e := decimal(v)
					if e != nil {
						return e
					}
					rect[i], _ = strconv.ParseFloat(s, 64)
				}
				if rect[0] < 0 || rect[1] < 0 || rect[0] > 0.1 || rect[1] > 0.1 || rect[2] < width-0.1 || rect[3] < height-0.1 {
					return unsupported("partial clipping")
				}
				clip = 1
				args = nil
				continue
			case "W", "W*", "n":
				if clip == 0 || len(args) != 0 {
					return malformed("invalid clip")
				}
				clip = (clip + 1) % 3
				continue
			case "w", "rg", "g":
				if op == "rg" && len(args) != 3 || op != "rg" && len(args) != 1 {
					return malformed("graphics operands")
				}
				for _, v := range args {
					s, e := decimal(v)
					if e != nil || op != "w" && s != "0" {
						return unsupported("colored text")
					}
				}
				args = nil
				continue
			}
		}
		switch op {
		case "BT", "ET":
			if len(args) != 0 || (op == "BT") == inside {
				return malformed("text nesting")
			}
			inside = !inside
			x, y, lineX = 0, 0, 0
		case "Tf":
			if !inside || len(args) != 2 || args[0].kind != "name" {
				return malformed("font operands")
			}
			glyphMap = nil
			font, err := d.font(page.resources, args[0].text)
			if err != nil && d.substituteFonts {
				glyphMap, err = d.substitute(page.resources, args[0].text)
				font = "/Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding"
			}
			if err != nil {
				return err
			}
			size, err := decimal(args[1])
			if err != nil || size == "0" || strings.HasPrefix(size, "-") {
				return unsupported("invalid font size")
			}
			sizePoints, _ = strconv.ParseFloat(size, 64)
			if sizePoints < 1 {
				return unsupported("tiny text requires --rasterize")
			}
			if fonts[font] == 0 {
				fonts[font] = len(fonts) + 1
				fmt.Fprintf(&resources, " /F%d %d 0 R", fonts[font], w.add([]byte("<< "+font+" >>")))
			}
			fmt.Fprintf(&program, "/F%d %s ", fonts[font], size)
			hasFont = true
		case "Td", "TD", "Tm", "TL", "Tc", "Tw", "T*":
			n := 1
			switch op {
			case "Td", "TD":
				n = 2
			case "Tm":
				n = 6
			case "T*":
				n = 0
			}
			if !inside || len(args) != n {
				return malformed("text positioning")
			}
			var params [6]float64
			for i, v := range args {
				s, err := decimal(v)
				if err != nil {
					return err
				}
				params[i], _ = strconv.ParseFloat(s, 64)
				program.WriteString(s + " ")
			}
			switch op {
			case "Tm":
				if params[0] != 1 || params[1] != 0 || params[2] != 0 || params[3] != 1 {
					return unsupported("transformed text requires --rasterize")
				}
				lineX, y = params[4], params[5]
			case "Td", "TD":
				lineX += params[0]
				y += params[1]
				if op == "TD" {
					leading = -params[1]
				}
			case "T*":
				y -= leading
			case "TL":
				leading = params[0]
			default:
				if params[0] != 0 {
					return unsupported("custom spacing requires --rasterize")
				}
			}
			if op != "Tc" && op != "Tw" && op != "TL" {
				x = lineX
			}
		case "Tj", "TJ":
			if !inside || !hasFont || len(args) != 1 {
				return malformed("text operands")
			}
			parts := args
			if op == "TJ" {
				if args[0].kind != "array" {
					return malformed("text array")
				}
				program.WriteString("[")
				parts = args[0].items
			}
			for _, v := range parts {
				switch {
				case v.kind == "string":
					if glyphMap != nil {
						translated, e := glyphMap.translate(v.text)
						if e != nil {
							return e
						}
						v.text = translated
					}
					// Use an upper bound on base-font advance. If a run may
					// extend past the page, require a pixel-only copy.
					advance := float64(len(v.text)) * sizePoints * 1.2
					if x < drift || y <= 0 || y >= height || x+advance+drift > width || strings.IndexFunc(v.text, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
						return unsupported("possibly hidden text requires --rasterize")
					}
					x += advance
					program.WriteString("<" + hex.EncodeToString([]byte(v.text)) + "> ")
				case v.kind == "number" && op == "TJ":
					s, err := decimal(v)
					if err != nil {
						return err
					}
					if s != "0" && glyphMap != nil {
						adjustment, _ := strconv.ParseFloat(s, 64)
						drift += math.Abs(adjustment) * sizePoints / 1000
						if math.Abs(adjustment) > 20 || drift > 4 {
							return unsupported("excessive glyph displacement")
						}
						continue
					}
					if s != "0" {
						return unsupported("positioned glyphs require --rasterize")
					}
					program.WriteString(s + " ")
				default:
					return malformed("text string")
				}
			}
			if op == "TJ" {
				program.WriteString("] ")
			}
		default:
			return unsupported("page operator requires --rasterize")
		}
		program.WriteString(op + "\n")
		if program.Len() >= maxProgram {
			return format.ErrLimit
		}
		args = nil
	}
	if saves != 0 || clip != 0 || inside || len(args) != 0 {
		return malformed("unfinished text program")
	}
	res := ""
	if len(fonts) > 0 {
		res = "/Font <<" + resources.String() + " >>"
	}
	return w.page(box, res, program.Bytes())
}
