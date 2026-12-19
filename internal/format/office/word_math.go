package office

import (
	"encoding/xml"
	"unicode"
)

const mathNS = "http://schemas.openxmlformats.org/officeDocument/2006/math"

type mathNode struct {
	name  string
	count int
}

// Only visible, unformatted Office Math. Argument order determines meaning.
func (n mathNode) args() []string {
	switch n.name {
	case "f":
		return []string{"num", "den"}
	case "sSup":
		return []string{"e", "sup"}
	case "sSub":
		return []string{"e", "sub"}
	case "sSubSup":
		return []string{"e", "sub", "sup"}
	case "r":
		return []string{"t"}
	}
	return nil
}

func (n mathNode) allows(child string) bool {
	if args := n.args(); args != nil {
		return n.count < len(args) && args[n.count] == child
	}
	if n.name == "t" {
		return false
	}
	switch child {
	case "r", "f", "sSup", "sSub", "sSubSup":
		return true
	}
	return false
}

func (s *storyWriter) equation(t xml.StartElement, parent string) error {
	if parent != "p" || s.root != "document" {
		return unsupported("misplaced equation")
	}
	if err := s.flushRun(); err != nil {
		return err
	}
	s.lastLinkID = ""
	s.pContentSeen = true
	return s.mathToken(t)
}

func (s *storyWriter) mathToken(token xml.Token) error {
	var n *mathNode
	if len(s.mathStack) > 0 {
		n = &s.mathStack[len(s.mathStack)-1]
	}
	switch t := token.(type) {
	case xml.StartElement:
		if t.Name.Space != mathNS || len(s.mathStack) >= 32 {
			return unsupported("unsupported equation structure")
		}
		for _, a := range t.Attr {
			if a.Name.Space != "xmlns" {
				return unsupported("unsupported equation attribute")
			}
		}
		attrs := ""
		if n == nil {
			attrs = ` xmlns:m="` + mathNS + `"`
		} else {
			if !n.allows(t.Name.Local) {
				return unsupported("unsupported equation argument")
			}
			n.count++
		}
		s.mathStack = append(s.mathStack, mathNode{name: t.Name.Local})
		if t.Name.Local == "r" || t.Name.Local == "t" {
			return nil
		}
		if err := s.flushMath(); err != nil {
			return err
		}
		return writeString(s.out, "<m:"+t.Name.Local+attrs+">")
	case xml.CharData:
		if n == nil || n.name != "t" {
			return onlyWhitespace(t)
		}
		for _, r := range string(t) {
			if !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSymbol(r) || unicode.IsPunct(r)) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point) || r == 0x2800 {
				return unsupported("unsupported equation character")
			}
			if unicode.IsLetter(r) && s.choices != nil {
				s.choices.hasWord = true
			}
		}
		if len(t) > maxCanonicalTextBytes-s.mathBytes {
			return unsupported("oversized equation text")
		}
		if s.mathBytes == 0 && len(t) > 0 {
			if err := writeString(s.out, "<m:r><m:t>"); err != nil {
				return err
			}
		}
		s.mathBytes += len(t)
		n.count += len(t)
		return xml.EscapeText(s.out, t)
	case xml.EndElement:
		if n == nil || n.count == 0 || n.args() != nil && n.count != len(n.args()) {
			return malformed("missing equation argument")
		}
		s.mathStack = s.mathStack[:len(s.mathStack)-1]
		if n.name == "r" || n.name == "t" {
			return nil
		}
		if err := s.flushMath(); err != nil {
			return err
		}
		return writeString(s.out, "</m:"+n.name+">")
	default:
		return unsupported("unsupported equation markup")
	}
}

// Adjacent unformatted runs represent a single expression, regardless of
// how many runs or CDATA fragments the source used to store its text.
func (s *storyWriter) flushMath() error {
	if s.mathBytes == 0 {
		return nil
	}
	s.mathBytes = 0
	return writeString(s.out, "</m:t></m:r>")
}
