package office

import (
	"encoding/xml"
	"strings"
)

// Page fields can carry stale cached values. Match the entire field, then
// regenerate a numeric placeholder. Never copy instructions or cached text.
type pageField struct {
	sequence    []string
	text        string
	instruction string
}

var simplePage = []string{"r", "t", "/t", "/r", "/fldSimple"}
var complexPage = []string{"/fldChar", "/r", "r", "instrText", "/instrText", "/r", "r", "separate", "/fldChar", "/r", "r", "t", "/t", "/r", "r", "end", "/fldChar", "/r"}

func pageInstruction(v string) (string, error) {
	if len(v) > 64 {
		return "", unsupported("oversized field instruction")
	}
	command := strings.TrimSpace(v)
	command = strings.TrimSpace(strings.TrimSuffix(command, ` \* MERGEFORMAT`))
	switch command {
	case "PAGE", "NUMPAGES":
		return command, nil
	}
	return "", unsupported("unsupported field instruction")
}

func (s *storyWriter) beginPageField(t xml.StartElement, parent string) error {
	if s.root != "hdr" && s.root != "ftr" {
		return unsupported("field outside header or footer")
	}
	if t.Name.Local == "fldSimple" {
		if parent != "p" {
			return malformed("misplaced simple field")
		}
		instr, err := oneWordAttr(t, "instr")
		if err != nil {
			return err
		}
		kind, err := pageInstruction(instr)
		if err != nil {
			return err
		}
		s.field = pageField{sequence: simplePage, instruction: kind}
	} else {
		v, err := oneWordAttr(t, "fldCharType")
		if err != nil || v != "begin" || parent != "r" || len(s.stack) < 2 || s.stack[len(s.stack)-2] != "p" || s.rContentSeen || s.referenceRun {
			return unsupported("unsupported field start")
		}
		// The empty opening run is part of the field. The matcher consumes
		// its closing tag and the following field runs as a single unit.
		s.runBuf.Release()
		s.runBuf = nil
		s.out = s.w
		s.stack = s.stack[:len(s.stack)-1]
		s.field = pageField{sequence: complexPage}
	}
	s.pContentSeen = true
	s.lastLinkID = ""
	return s.flushRun()
}

func (s *storyWriter) readPageField(tok xml.Token) error {
	f := &s.field
	want := f.sequence[0]
	switch t := tok.(type) {
	case xml.StartElement:
		if t.Name.Space != wordprocessingNS {
			return unsupported("foreign field markup")
		}
		if want == "separate" || want == "end" {
			v, err := oneWordAttr(t, "fldCharType")
			if err != nil || v != want || t.Name.Local != "fldChar" {
				return unsupported("unsupported field delimiter")
			}
		} else {
			if t.Name.Local != want {
				return unsupported("unexpected field content")
			}
			if want == "instrText" {
				t.Name.Local = "t"
			}
			if _, _, err := simpleAttributes(s.b, t, nil); err != nil {
				return err
			}
		}
	case xml.CharData:
		if want != "/t" && want != "/instrText" {
			return onlyWhitespace(t)
		}
		// Both instructions and decimal page counters fit in a small token.
		const maxPageToken = 64
		if len(t) > maxPageToken-len(f.text) {
			return unsupported("oversized page field")
		}
		f.text += string(t)
		return nil
	case xml.EndElement:
		// A simple field may have no cached result at all.
		if len(f.sequence) == len(simplePage) && f.instruction != "" && t.Name.Local == "fldSimple" && want == "r" {
			f.sequence = f.sequence[len(f.sequence)-1:]
			want = f.sequence[0]
		}
		if t.Name.Space != wordprocessingNS || want != "/"+t.Name.Local {
			return malformed("incomplete page field")
		}
		switch want {
		case "/instrText":
			kind, err := pageInstruction(f.text)
			if err != nil {
				return err
			}
			f.instruction = kind
		case "/t":
			if f.text == "" || len(f.text) > 9 || strings.Trim(f.text, "0123456789") != "" {
				return unsupported("nonnumeric page field result")
			}
		}
		f.text = ""
	default:
		return unsupported("unexpected field markup")
	}
	f.sequence = f.sequence[1:]
	if len(f.sequence) != 0 {
		return nil
	}
	return writeString(s.out, `<w:fldSimple w:instr="`+f.instruction+`"><w:r><w:t>1</w:t></w:r></w:fldSimple>`)
}
