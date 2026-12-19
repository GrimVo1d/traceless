package office

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"traceless/internal/format"
)

const canonicalComments = "/word/comments.xml"
const canonicalFootnotes = "/word/footnotes.xml"

// CommentField identifies Word review comments in an inspection report.
const CommentField = "Comments"

// ErrCommentDecision signals that review comments need a per-file choice.
var ErrCommentDecision = unsupported("comments require a cleanup decision")

// commentSet accepts plain-text review notes with one or more paragraphs.
// Anchors determine output order and IDs. Source authors and dates are omitted.
type commentSet struct {
	paragraphs, parents map[string]string
	threadOrder         []string
	hasWord             bool
	kind                string
	notes               map[string]*format.Buffer
	ids                 map[string]int
	order               []string
	active, ended       string
	seen                map[string]bool
}

func decimalID(s string) (string, error) {
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil {
		return "", malformed("invalid annotation ID")
	}
	return strconv.FormatUint(n, 10), nil
}

func (c *commentSet) release() { releaseParts(c.notes) }

func parseNotes(b *format.Budget, data []byte, kind string) (*commentSet, error) {
	c := &commentSet{kind: kind, paragraphs: map[string]string{}, notes: make(map[string]*format.Buffer)}
	var stack []string
	var note *format.Buffer
	var current string
	var text *format.Buffer
	defer func() {
		if text != nil {
			text.Release()
		}
	}()
	var hasParagraph, preserve, marker, bodyText bool
	err := wordTokens(b, bytes.NewReader(data), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.StartElement:
			parent, name := simpleParent(stack), t.Name.Local
			if t.Name.Space != wordprocessingNS {
				return unsupported("unknown comment namespace")
			}
			switch {
			case parent == "" && name == kind+"s", parent == kind && name == "p", parent == "p" && name == "r":
				if _, _, err := simpleAttributes(b, t, nil); err != nil {
					return err
				}
				if name == "r" {
					if err := writeString(note, "<w:r>"); err != nil {
						return err
					}
				}
				if name == "p" {
					hasParagraph = true
					delete(c.paragraphs, current)
					for _, a := range t.Attr {
						if a.Name == (xml.Name{Space: w14NS, Local: "paraId"}) {
							c.paragraphs[current] = strings.ToUpper(a.Value)
						}
					}
					if err := writeString(note, "<w:p>"); err != nil {
						return err
					}
				}
			case parent == "r" && name == "rPr":
				if _, _, err := simpleAttributes(b, t, nil); err != nil {
					return err
				}
				if err := writeString(note, "<w:rPr>"); err != nil {
					return err
				}
			case parent == "rPr" && runPropertyOrder(name) > 0 && name != "vanish" && name != "rStyle":
				attrs, err := simplePropertyAttributes(t)
				if err != nil {
					return err
				}
				if err := writeString(note, "<w:"+name+attrs+"/>"); err != nil {
					return err
				}
			case kind == "footnote" && parent == "r" && name == "footnoteRef":
				if marker || bodyText || note.Len() != len("<w:p><w:r>") {
					return unsupported("misplaced footnote label")
				}
				if _, _, err := simpleAttributes(b, t, nil); err != nil {
					return err
				}
				marker = true
			case parent == kind+"s" && name == kind:
				a, err := styleAttrs(t)
				if err != nil {
					return err
				}
				for k := range a {
					if k != "id" && (kind != "comment" || k != "author" && k != "date" && k != "initials") {
						return unsupported("unknown comment attribute")
					}
				}
				id, err := decimalID(a["id"])
				if err != nil {
					return err
				}
				if _, ok := a["author"]; (!ok && kind == "comment") || c.notes[id] != nil || len(c.notes) >= 256 {
					return unsupported("invalid or excessive comment records")
				}
				note = format.NewBuffer(b)
				current = id
				c.notes[id] = note
				hasParagraph, marker, bodyText = false, false, false
			case parent == "r" && name == "t":
				bodyText = true
				_, space, err := simpleAttributes(b, t, nil)
				if err != nil {
					return err
				}
				preserve = space
				text = format.NewBuffer(b)
			default:
				return unsupported("unsupported comment content")
			}
			stack = append(stack, name)
		case xml.CharData:
			if simpleParent(stack) != "t" {
				return onlyWhitespace(t)
			}
			_, err := text.Write(t)
			return err
		case xml.EndElement:
			switch t.Name.Local {
			case kind:
				if !hasParagraph || kind == "footnote" && !marker {
					return malformed("comment without paragraphs")
				}
			case "t":
				v := string(text.Bytes())
				if strings.IndexFunc(v, unicode.IsLetter) >= 0 {
					c.hasWord = true
				}
				if !preserve && strings.TrimSpace(v) != v {
					return unsupported("ambiguous comment whitespace")
				}
				// The paragraph is validated and rebuilt
				// by the same story parser used for document text.
				if err := writeString(note, `<w:t xml:space="preserve">`); err != nil {
					return err
				}
				if err := xml.EscapeText(note, text.Bytes()); err != nil {
					return err
				}
				if err := writeString(note, "</w:t>"); err != nil {
					return err
				}
				text.Release()
				text = nil
			case "p", "r", "rPr":
				if err := writeString(note, "</w:"+t.Name.Local+">"); err != nil {
					return err
				}
			}
			stack = stack[:len(stack)-1]
		default:
			return unsupported("unknown comment markup")
		}
		return nil
	})
	if err != nil {
		c.release()
		return nil, err
	}
	return c, nil
}

func (c *commentSet) reset() {
	c.ids = make(map[string]int)
	c.seen = make(map[string]bool)
	c.order = nil
	c.active, c.ended = "", ""
}

func (c *commentSet) anchor(t xml.StartElement) (string, error) {
	a, err := styleAttrs(t)
	if err != nil {
		return "", err
	}
	id, err := decimalID(a["id"])
	if err != nil {
		return "", err
	}
	if c.parents[id] != "" || len(a) != 1 || c.notes[id] == nil || c.seen[id] {
		return "", malformed("unresolved or duplicate comment anchor")
	}
	switch t.Name.Local {
	case "commentRangeStart":
		if c.active != "" || c.ended != "" {
			return "", unsupported("overlapping comment ranges")
		}
		c.active = id
	case "commentRangeEnd":
		if c.active != id {
			return "", malformed("unmatched comment range")
		}
		c.active, c.ended = "", id
	case "commentReference", "footnoteReference":
		if c.active != "" || c.ended != "" && c.ended != id {
			return "", malformed("unmatched comment reference")
		}
		c.ended = ""
		c.seen[id] = true
	}
	n, ok := c.ids[id]
	if !ok {
		n = len(c.order)
		if c.kind == "footnote" {
			n++
		}
		c.ids[id] = n
		c.order = append(c.order, id)
	}
	return strconv.Itoa(n), nil
}

func (c *commentSet) write(b *format.Budget, w io.Writer) error {
	if err := c.resolveReplies(); err != nil {
		return err
	}
	if len(c.seen) != len(c.notes) || c.active != "" || c.ended != "" {
		return unsupported("comments without matching references")
	}
	if err := writeString(w, "<w:"+c.kind+`s xmlns:w="`+wordprocessingNS+`">`); err != nil {
		return err
	}
	for _, id := range c.order {
		attrs := ` w:id="` + strconv.Itoa(c.ids[id]) + `"`
		if c.kind == "comment" {
			attrs += ` w:author=""`
		}
		if err := writeString(w, "<w:"+c.kind+attrs+">"); err != nil {
			return err
		}
		// Rebuild as a Word story to normalize run boundaries and validate text.
		buf := format.NewBuffer(b)
		err := rewriteStyledStory(b, io.MultiReader(strings.NewReader(`<w:hdr xmlns:w="`+wordprocessingNS+`">`), bytes.NewReader(c.notes[id].Bytes()), strings.NewReader("</w:hdr>")), buf, "hdr", nil, nil, nil, nil)
		if err == nil {
			body := buf.Bytes()
			start := bytes.IndexByte(body, '>') + 1
			body = body[start : len(body)-len("</w:hdr>")]
			if c.kind == "footnote" {
				if !bytes.HasPrefix(body, []byte("<w:p>")) {
					buf.Release()
					return malformed("missing first footnote paragraph")
				}
				err = writeString(w, "<w:p><w:r><w:footnoteRef/></w:r>")
				body = body[len("<w:p>"):]
			}
			if err == nil {
				if c.parents != nil {
					i := bytes.LastIndex(body, []byte("<w:p>"))
					if i < 0 {
						err = malformed("missing comment paragraph")
					} else {
						if _, err = w.Write(body[:i]); err == nil {
							err = writeString(w, fmt.Sprintf(`<w:p xmlns:w14="%s" w14:paraId="%08X">`, w14NS, c.ids[id]+1))
						}
						body = body[i+len("<w:p>"):]
					}
				}
				if err == nil {
					_, err = w.Write(body)
				}
			}
		}
		buf.Release()
		if err != nil {
			return err
		}
		if err := writeString(w, "</w:"+c.kind+">"); err != nil {
			return err
		}
	}
	return writeString(w, "</w:"+c.kind+"s>")
}
