package office

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"traceless/internal/format"
)

const xmlNamespace = "http://www.w3.org/XML/1998/namespace"

func rewriteStyledStory(b *format.Budget, r io.Reader, w io.Writer, root string, plan *relationshipPlan, used func(string), styles map[string]*flatStyle, choices *storyChoices) error {
	if root != "document" && root != "hdr" && root != "ftr" {
		return unsupported("Word story type is not understood")
	}
	var stack []string
	var table simpleTable
	if root == "document" && choices != nil && choices.notes != nil {
		choices.notes.reset()
	}
	if root == "document" && choices != nil && choices.footnotes != nil {
		choices.footnotes.reset()
	}
	keepReference := false
	if root == "document" && choices != nil && choices.lists != nil {
		choices.lists.reset()
	}
	listStage := 0
	referenceRun := false
	var emptyAnchor xml.Name
	var revision revisionState
	textTag := "t"
	runHasLetter := false
	hiddenRun := false
	var picture *inlinePicture
	pictureIndex := 0
	bodySeen, sectionSeen, sectionOrder := false, false, 0
	pContentSeen, rContentSeen, pPrOrder, rPrOrder := false, false, 0, 0
	pPrWritten, rPrWritten, runHasContent := false, false, false
	textHasContent, runHasText, linkHasText := false, false, false
	textOpen := false
	textBytes := 0
	skipProperty := ""
	var pendingRun *format.Buffer
	pendingProps := ""
	flushRun := func() error {
		if pendingRun == nil {
			return nil
		}
		if err := writeString(pendingRun, "</w:r>"); err != nil {
			return err
		}
		n, err := w.Write(pendingRun.Bytes())
		if err == nil && n != pendingRun.Len() {
			err = io.ErrShortWrite
		}
		pendingRun.Release()
		pendingRun = nil
		pendingProps = ""
		return err
	}
	runBodyOffset := -1
	linkID := ""
	lastLinkID := ""
	var runBuf *format.Buffer
	out := w
	defer func() {
		if runBuf != nil {
			runBuf.Release()
		}
		if pendingRun != nil {
			pendingRun.Release()
		}
	}()
	pageSizeSeen, marginsSeen := false, false
	var pageW, pageH, left, right, top, bottom, gutter int64
	textPreserve, textStarted, lastSpace := false, false, false
	tokens := func(visit func(xml.Token) error) error { return expandStyleTokens(b, r, styles, visit) }
	if choices != nil && choices.writer != nil {
		if root != "document" {
			return unsupported("Writer layout across multiple stories")
		}
		tokens = func(visit func(xml.Token) error) error { return choices.writer.tokens(b, r, visit) }
	}
	err := tokens(func(token xml.Token) error {
		if emptyAnchor.Local != "" {
			end, ok := token.(xml.EndElement)
			if !ok || end.Name != emptyAnchor {
				return malformed("nonempty comment anchor")
			}
			emptyAnchor = xml.Name{}
			return nil
		}
		if picture != nil {
			end, ok := token.(xml.EndElement)
			if !ok || end.Name != (xml.Name{Space: wordprocessingNS, Local: "drawing"}) {
				return picture.read(b, token, plan)
			}
			if err := picture.write(out, pictureIndex); err != nil {
				return err
			}
			if used != nil {
				used(picture.id)
			}
			picture = nil
		}
		switch t := token.(type) {
		case xml.StartElement:
			parent := simpleParent(stack)
			if parent == "r" && referenceRun {
				return unsupported("content after a comment reference")
			}
			if t.Name.Space == wordprocessingNS && (t.Name.Local == "footnoteReference" || t.Name.Local == "commentReference" || t.Name.Local == "commentRangeStart" || t.Name.Local == "commentRangeEnd") {
				foot := t.Name.Local == "footnoteReference"
				ref := foot || t.Name.Local == "commentReference"
				if choices == nil {
					return unsupported("annotation outside document")
				}
				notes := choices.notes
				keep := choices.comments == Keep
				if foot {
					notes = choices.footnotes
					keep = true
				}
				if root != "document" || notes == nil || ref && (parent != "r" || rPrWritten || hiddenRun || revision.kind != "" || textOpen || runHasContent) || !ref && parent != "p" {
					return unsupported("misplaced comment anchor")
				}
				id, err := notes.anchor(t)
				if err != nil {
					return err
				}
				emptyAnchor = t.Name
				if ref {
					referenceRun = true
					keepReference = keep
				}
				if keep {
					if err := flushRun(); err != nil {
						return err
					}
					if ref {
						if runBodyOffset < 0 {
							runBodyOffset = runBuf.Len()
						}
						runHasContent = true
						rContentSeen = true
					}
					return writeString(out, "<w:"+t.Name.Local+` w:id="`+id+`"/>`)
				}
				return nil
			}
			if t.Name.Space == wordprocessingNS && (t.Name.Local == "ins" || t.Name.Local == "del") {
				if err := revision.begin(t, parent, choices); err != nil {
					return err
				}
				if choices.revisions == Keep {
					if err := flushRun(); err != nil {
						return err
					}
					if err := writeString(out, "<w:"+revision.kind+revision.attrs()+">"); err != nil {
						return err
					}
				}
				pContentSeen = true
				stack = append(stack, t.Name.Local)
				return nil
			}
			if revision.kind != "" {
				switch t.Name.Local {
				case "r", "rPr", "b", "i", "u", "color", "sz", "vanish":
				case "t", "delText":
					if (t.Name.Local == "delText") != (revision.kind == "del") {
						return unsupported("unexpected revision text element")
					}
					textTag = t.Name.Local
					t.Name.Local = "t"
				default:
					return unsupported("non-text revision content")
				}
			}
			if (parent == "p" || parent == "hyperlink") && t.Name.Local != "r" {
				if err := flushRun(); err != nil {
					return err
				}
			}
			if t.Name.Space != wordprocessingNS || !simpleChild(parent, t.Name.Local, root) {
				return unsupported("Word XML element is not understood")
			}
			if err := table.start(parent, t.Name.Local); err != nil {
				return err
			}
			if t.Name.Local == "drawing" {
				if hiddenRun {
					return unsupported("hidden pictures are not supported")
				}
				pictureIndex++
				picture = &inlinePicture{}
				runHasContent = true
			}
			if t.Name.Local == "body" {
				if bodySeen {
					return malformed("duplicate Word body")
				}
				bodySeen = true
			}
			if parent == "body" {
				if t.Name.Local == "sectPr" {
					if sectionSeen {
						return malformed("duplicate Word section properties")
					}
					sectionSeen = true
				} else if sectionSeen {
					return unsupported("paragraph after section properties")
				}
			}
			if parent == "sectPr" {
				order := sectionElementOrder(t.Name.Local)
				if order <= sectionOrder {
					return unsupported("duplicate or reordered section property")
				}
				sectionOrder = order
			}
			if t.Name.Local == "p" {
				pContentSeen = false
				lastLinkID = ""
			}
			if t.Name.Local == "r" {
				referenceRun = false
				textTag = "t"
				hiddenRun = false
				runHasLetter = false
				rContentSeen = false
				runHasContent = false
				runHasText = false
				rPrWritten = false
				textOpen = false
				textBytes = 0
				runBodyOffset = -1
				runBuf = format.NewBuffer(b)
				out = runBuf
			}
			if parent == "p" {
				if t.Name.Local == "pPr" {
					if pContentSeen {
						return unsupported("paragraph properties appear after content")
					}
					pContentSeen = true
					pPrOrder = 0
					pPrWritten = false
				} else {
					pContentSeen = true
				}
			}
			if parent == "r" {
				if t.Name.Local == "rPr" {
					if rContentSeen {
						return unsupported("run properties appear after content")
					}
					rContentSeen = true
					rPrOrder = 0
					rPrWritten = false
				} else {
					rContentSeen = true
				}
			}
			if parent == "pPr" {
				order := paragraphPropertyOrder(t.Name.Local)
				if order <= pPrOrder {
					return unsupported("duplicate or reordered paragraph property")
				}
				pPrOrder = order
			}
			if parent == "rPr" && t.Name.Local == "vanish" {
				if choices == nil || (choices.hidden != Keep && choices.hidden != Remove) {
					return ErrHiddenDecision
				}
				hiddenRun = true
				choices.foundHidden = true
			}
			if parent == "rPr" {
				order := runPropertyOrder(t.Name.Local)
				if order <= rPrOrder {
					return unsupported("duplicate or reordered run property")
				}
				rPrOrder = order
			}
			var attrs string
			var preserve bool
			var err error
			if parent == "numPr" {
				var val string
				val, err = oneWordAttr(t, "val")
				if err != nil {
					return err
				}
				switch t.Name.Local {
				case "ilvl":
					if listStage != 0 || val != "0" {
						return unsupported("unsupported paragraph list level")
					}
					listStage = 1
				case "numId":
					if listStage != 1 {
						return unsupported("missing paragraph list level")
					}
					val, err = choices.lists.use(val)
					listStage = 2
				}
				attrs = ` w:val="` + val + `"`
			} else {
				attrs, preserve, err = simpleAttributes(b, t, plan)
			}
			if err != nil {
				return err
			}
			if t.Name.Local == "numPr" {
				if root != "document" || choices == nil || choices.lists == nil {
					return unsupported("list properties without numbering")
				}
				listStage = 0
			}
			if (t.Name.Local == "jc" || t.Name.Local == "spacing") && attrs == "" {
				skipProperty = t.Name.Local
			}
			switch t.Name.Local {
			case "pgSz":
				pageSizeSeen = true
				pageW, pageH = sectionValue(t, "w"), sectionValue(t, "h")
			case "pgMar":
				marginsSeen = true
				left, right = sectionValue(t, "left"), sectionValue(t, "right")
				top, bottom = sectionValue(t, "top"), sectionValue(t, "bottom")
				gutter = sectionValue(t, "gutter")
			}
			if parent == "r" && t.Name.Local != "t" && textOpen {
				if err := writeString(out, "</w:"+textTag+">"); err != nil {
					return err
				}
				textOpen = false
				textBytes = 0
			}
			if t.Name.Local == "t" {
				textPreserve, textStarted, lastSpace = preserve, false, false
				textHasContent = false
			}
			if t.Name.Local == "hyperlink" {
				if attrs == lastLinkID {
					return unsupported("adjacent equivalent hyperlinks need canonical merging")
				}
				linkID, linkHasText = attrs, false
			}
			if parent == "pPr" && !pPrWritten && skipProperty != t.Name.Local {
				if err := writeString(out, "<w:pPr>"); err != nil {
					return err
				}
				pPrWritten = true
			}
			if parent == "rPr" && !rPrWritten {
				if err := writeString(out, "<w:rPr>"); err != nil {
					return err
				}
				rPrWritten = true
			}
			if t.Name.Local != "pPr" && t.Name.Local != "rPr" && skipProperty != t.Name.Local && (t.Name.Local != "t" || !textOpen) {
				if parent == "r" && t.Name.Local != "rPr" && runBodyOffset < 0 {
					runBodyOffset = runBuf.Len()
				}
				name := t.Name.Local
				if name == "t" {
					name = textTag
				}
				if err := writeSimpleStart(out, name, attrs); err != nil {
					return err
				}
			}
			if t.Name.Local == "t" {
				textOpen = true
			}
			if t.Name.Local == "tab" && choices != nil && !(hiddenRun && choices.hidden == Remove) {
				choices.hasTab = true
			}
			if t.Name.Local == "tab" || t.Name.Local == "br" {
				runHasContent = true
			}
			if (t.Name.Local == "headerReference" || t.Name.Local == "footerReference") && used != nil {
				used(attrs)
			}
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			if revision.kind != "" && revision.kind == t.Name.Local {
				if !revision.text {
					return unsupported("empty text revision")
				}
				if choices.revisions == Keep {
					if err := flushRun(); err != nil {
						return err
					}
					if err := writeString(out, "</w:"+revision.kind+">"); err != nil {
						return err
					}
				}
				revision.kind = ""
				stack = stack[:len(stack)-1]
				return nil
			}
			if revision.kind == "del" && t.Name.Local == "delText" {
				t.Name.Local = "t"
			}
			if t.Name.Local == "numPr" && listStage != 2 {
				return malformed("incomplete paragraph list reference")
			}
			if err := table.end(t.Name.Local); err != nil {
				return err
			}
			if len(stack) == 0 || stack[len(stack)-1] != t.Name.Local {
				return malformed("Word XML element mismatch")
			}
			if t.Name.Local == "t" && !textPreserve && lastSpace {
				return unsupported("Word text has whitespace without xml:space preserve")
			}
			if t.Name.Local == "t" && !textHasContent {
				return unsupported("empty Word text element")
			}
			if t.Name.Local == "r" && textOpen {
				if err := writeString(out, "</w:"+textTag+">"); err != nil {
					return err
				}
				textOpen = false
				textBytes = 0
			}
			if t.Name.Local == "hyperlink" {
				if err := flushRun(); err != nil {
					return err
				}
				if !linkHasText {
					return unsupported("Word hyperlink has no visible text")
				}
				if used != nil {
					used(linkID)
				}
				lastLinkID = linkID
			}
			if t.Name.Local == "p" {
				if err := flushRun(); err != nil {
					return err
				}
			}
			if t.Name.Local != "tblPr" && t.Name.Local != "t" && t.Name.Local != "cols" && t.Name.Local != "docGrid" && skipProperty != t.Name.Local &&
				(t.Name.Local != "pPr" || pPrWritten) && (t.Name.Local != "rPr" || rPrWritten) {
				if err := writeString(out, "</w:"+t.Name.Local+">"); err != nil {
					return err
				}
			}
			if t.Name.Local == "r" {
				if revision.kind != "" && runHasText {
					revision.text = true
				}
				if runHasContent && !(revision.kind == "del" && choices.revisions == Remove) && !(hiddenRun && choices.hidden == Remove) {
					if runHasLetter && choices != nil {
						choices.hasWord = true
					}
					if len(stack) >= 2 && (stack[len(stack)-2] == "p" || revision.kind != "") {
						lastLinkID = ""
					}
					if rPrWritten && !runHasText {
						return unsupported("formatting on a run without text")
					}
					if runBodyOffset < 0 {
						return malformed("Word run has no body")
					}
					props := string(runBuf.Bytes()[:runBodyOffset])
					if !hiddenRun && runHasText && len(stack) >= 2 && stack[len(stack)-2] == "hyperlink" {
						linkHasText = true
					}
					if pendingRun != nil && props != pendingProps {
						if err := flushRun(); err != nil {
							return err
						}
					}
					if pendingRun == nil {
						pendingRun = format.NewBuffer(b)
						pendingProps = props
						if _, err := pendingRun.Write(runBuf.Bytes()[:runBuf.Len()-len("</w:r>")]); err != nil {
							return err
						}
					} else {
						body := runBuf.Bytes()[runBodyOffset : runBuf.Len()-len("</w:r>")]
						textStart := "<w:" + textTag + ` xml:space="preserve">`
						textEnd := "</w:" + textTag + ">"
						if bytes.HasSuffix(pendingRun.Bytes(), []byte(textEnd)) && bytes.HasPrefix(body, []byte(textStart)) {
							tailStart := bytes.LastIndex(pendingRun.Bytes(), []byte(textStart))
							headEnd := bytes.Index(body, []byte(textEnd))
							if tailStart < 0 || headEnd < 0 ||
								pendingRun.Len()-len(textEnd)-tailStart-len(textStart)+headEnd-len(textStart) > maxCanonicalTextBytes {
								return unsupported("adjacent Word runs exceed canonical text size")
							}
							pendingRun.TrimEnd(len(textEnd))
							body = body[len(textStart):]
						}
						if _, err := pendingRun.Write(body); err != nil {
							return err
						}
					}
				}
				runBuf.Release()
				runBuf = nil
				out = w
				if referenceRun && keepReference {
					if err := flushRun(); err != nil {
						return err
					}
				}
			}
			if skipProperty == t.Name.Local {
				skipProperty = ""
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if simpleParent(stack) != "t" {
				if strings.TrimSpace(string(t)) != "" {
					return malformed("text outside a Word text element")
				}
				return nil
			}
			if !textPreserve {
				for _, c := range t {
					if c == '\t' || c == '\n' || c == '\r' || c == ' ' && (!textStarted || lastSpace) {
						return unsupported("Word text has whitespace without xml:space preserve")
					}
					textStarted = true
					lastSpace = c == ' '
				}
			}
			for _, c := range string(t) {
				if unicode.IsLetter(c) {
					runHasLetter = true
				}
				if unicode.In(c, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) || c == 0x2800 {
					return unsupported("Word text contains an invisible format character")
				}
			}
			if len(t) > 0 {
				runHasContent = true
				textHasContent = true
				for _, c := range string(t) {
					if unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.IsPunct(c) || unicode.IsSymbol(c) {
						runHasText = true
						break
					}
				}
			}
			for len(t) > 0 {
				if textBytes == maxCanonicalTextBytes {
					if err := writeString(out, "</w:"+textTag+"><w:"+textTag+` xml:space="preserve">`); err != nil {
						return err
					}
					textBytes = 0
				}
				n := min(len(t), maxCanonicalTextBytes-textBytes)
				if n < len(t) {
					for !utf8.RuneStart(t[n]) {
						n--
					}
				}
				if n == 0 {
					if err := writeString(out, "</w:"+textTag+"><w:"+textTag+` xml:space="preserve">`); err != nil {
						return err
					}
					textBytes = 0
					continue
				}
				if err := xml.EscapeText(out, t[:n]); err != nil {
					return err
				}
				textBytes += n
				t = t[n:]
			}
			return nil
		case xml.Comment:
			return unsupported("Word XML comments need a cleanup decision")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if root == "document" && !bodySeen || len(stack) != 0 {
		return malformed("Word document has no body")
	}
	if pageSizeSeen != marginsSeen || pageSizeSeen && (pageW <= left+right+gutter || pageH <= top+bottom) {
		return unsupported("page has no printable area")
	}
	return nil
}

const maxCanonicalTextBytes = 512 << 10

func sectionValue(start xml.StartElement, name string) int64 {
	for _, attr := range start.Attr {
		if attr.Name.Space == wordprocessingNS && attr.Name.Local == name {
			value, _ := strconv.ParseInt(attr.Value, 10, 32) // sectionAttributes checked it.
			return value
		}
	}
	return 0
}

func simpleParent(stack []string) string {
	if len(stack) == 0 {
		return ""
	}
	return stack[len(stack)-1]
}

func simpleChild(parent, child, root string) bool {
	switch parent {
	case "":
		return child == root
	case "document":
		return child == "body"
	case "hdr", "ftr":
		return child == "p"
	case "body":
		return child == "p" || child == "tbl" || child == "sectPr"
	case "tbl":
		return child == "tblGrid" || child == "tblPr" || child == "tr"
	case "tblGrid":
		return child == "gridCol"
	case "tr":
		return child == "tc"
	case "tc":
		return child == "p"
	case "sectPr":
		return sectionElementOrder(child) != 0
	case "p":
		return child == "pPr" || child == "r" || child == "hyperlink"
	case "numPr":
		return child == "ilvl" || child == "numId"
	case "pPr":
		return paragraphPropertyOrder(child) != 0
	case "hyperlink", "ins", "del":
		return child == "r"
	case "r":
		return child == "drawing" || child == "rPr" || child == "t" || child == "tab" || child == "br"
	case "rPr":
		return runPropertyOrder(child) != 0
	}
	return false
}

func paragraphPropertyOrder(name string) int {
	switch name {
	case "numPr":
		return 1
	case "spacing":
		return 2
	case "jc":
		return 3
	}
	return 0
}

func runPropertyOrder(name string) int {
	switch name {
	case "b":
		return 1
	case "i":
		return 2
	case "u":
		return 3
	case "vanish":
		return 4
	case "color":
		return 5
	case "sz":
		return 6
	}
	return 0
}

func sectionElementOrder(name string) int {
	switch name {
	case "headerReference":
		return 1
	case "footerReference":
		return 2
	case "pgSz":
		return 3
	case "pgMar":
		return 4
	case "cols":
		return 5
	case "docGrid":
		return 6
	}
	return 0
}

func simpleAttributes(b *format.Budget, start xml.StartElement, plan *relationshipPlan) (string, bool, error) {
	start, err := remapWordReferenceAttrs(b, start, plan)
	if err != nil {
		return "", false, err
	}
	if start.Name.Local == "gridCol" {
		attrs, err := gridColumnAttributes(start)
		return attrs, false, err
	}
	if sectionElementOrder(start.Name.Local) >= 3 {
		attrs, err := sectionAttributes(start)
		return attrs, false, err
	}
	if paragraphPropertyOrder(start.Name.Local) != 0 || runPropertyOrder(start.Name.Local) != 0 {
		attrs, err := simplePropertyAttributes(start)
		return attrs, false, err
	}
	linkID := ""
	preserve := false
	typeSeen := false
	for _, attr := range start.Attr {
		switch {
		case attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns":
			// Prefix spelling is not part of the document's content.
		case attr.Name.Space == wordprocessingNS && strings.HasPrefix(attr.Name.Local, "rsid"):
			// Revision session IDs are editing metadata.
		case start.Name.Local == "t" && attr.Name.Space == xmlNamespace && attr.Name.Local == "space" &&
			(attr.Value == "preserve" || attr.Value == "default"):
			preserve = attr.Value == "preserve"
		case (start.Name.Local == "hyperlink" || start.Name.Local == "headerReference" || start.Name.Local == "footerReference") &&
			attr.Name.Space == officeRelationshipsNS && attr.Name.Local == "id" && linkID == "":
			linkID = attr.Value
		case (start.Name.Local == "headerReference" || start.Name.Local == "footerReference") &&
			attr.Name.Space == wordprocessingNS && attr.Name.Local == "type" && attr.Value == "default":
			typeSeen = true
		default:
			return "", false, unsupported("Word XML attribute is not understood")
		}
	}
	if start.Name.Local == "hyperlink" && linkID == "" {
		return "", false, malformed("hyperlink has no relationship")
	}
	if (start.Name.Local == "headerReference" || start.Name.Local == "footerReference") && (linkID == "" || !typeSeen) {
		return "", false, malformed("header or footer reference is incomplete")
	}
	return linkID, preserve, nil
}

func sectionAttributes(start xml.StartElement) (string, error) {
	values := make(map[string]string)
	for _, attr := range start.Attr {
		if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
			continue
		}
		if attr.Name.Space != wordprocessingNS {
			return "", unsupported("section layout attribute is not understood")
		}
		values[attr.Name.Local] = attr.Value
	}
	var names []string
	switch start.Name.Local {
	case "pgSz":
		names = []string{"w", "h", "orient"}
		if values["w"] == "" || values["h"] == "" {
			return "", malformed("page size is incomplete")
		}
	case "pgMar":
		names = []string{"top", "right", "bottom", "left", "header", "footer", "gutter"}
		for _, name := range names {
			if values[name] == "" {
				return "", malformed("page margins are incomplete")
			}
		}
	case "cols":
		names = []string{"space"}
		if values["space"] != "720" {
			return "", unsupported("nondefault column layout")
		}
	case "docGrid":
		names = []string{"linePitch"}
		if values["linePitch"] == "" {
			return "", malformed("document grid has no line pitch")
		}
	}
	if len(values) > len(names) {
		return "", unsupported("section layout attribute is not understood")
	}
	for name := range values {
		if !slices.Contains(names, name) {
			return "", unsupported("section layout attribute is not understood")
		}
	}
	var out strings.Builder
	for _, name := range names {
		value := values[name]
		if value == "" {
			continue
		}
		if name == "orient" {
			if value != "portrait" && value != "landscape" {
				return "", unsupported("page orientation is not understood")
			}
			if value == "portrait" {
				continue // The default spelling is absence of this attribute.
			}
		} else {
			n, err := strconv.ParseInt(value, 10, 32)
			if err != nil || n < -31680 || n > 31680 ||
				(start.Name.Local == "pgSz" && n <= 0) ||
				(start.Name.Local == "pgMar" && n < 0) {
				return "", unsupported("section layout value is out of range")
			}
			value = strconv.FormatInt(n, 10)
		}
		out.WriteString(` w:` + name + `="` + value + `"`)
	}
	return out.String(), nil
}

func simplePropertyAttributes(start xml.StartElement) (string, error) {
	values := make(map[string]string)
	for _, attr := range start.Attr {
		if attr.Name.Space == "xmlns" || attr.Name.Space == "" && attr.Name.Local == "xmlns" {
			continue
		}
		if attr.Name.Space != wordprocessingNS {
			return "", unsupported("Word property attribute is not understood")
		}
		values[attr.Name.Local] = attr.Value
	}
	var names []string
	switch start.Name.Local {
	case "jc":
		names = []string{"val"}
		if !slices.Contains([]string{"left", "right", "center", "both", "distribute", "start", "end"}, values["val"]) {
			return "", unsupported("paragraph alignment is not understood")
		}
		if values["val"] == "start" {
			values["val"] = "left"
		}
		if values["val"] == "end" {
			values["val"] = "right"
		}
		if values["val"] == "left" && len(values) == 1 {
			return "", nil // Left is the default in the supported left-to-right subset.
		}
	case "spacing":
		names = []string{"before", "after", "line", "lineRule"}
		if values["before"] == "" && values["after"] == "" && values["line"] == "" {
			return "", malformed("empty paragraph spacing")
		}
		if rule := values["lineRule"]; rule != "" {
			if values["line"] == "" || !slices.Contains([]string{"auto", "exact", "atLeast"}, rule) {
				return "", unsupported("line spacing rule is not understood")
			}
		}
		if n, err := strconv.ParseInt(values["before"], 10, 32); err == nil && n == 0 {
			delete(values, "before")
		}
		if len(values) == 0 {
			return "", nil
		}
	case "b", "i", "vanish":
		for name := range values {
			if name != "val" {
				return "", unsupported("Word property attribute is not understood")
			}
		}
		if value := values["val"]; value != "" && value != "1" && value != "true" && value != "on" {
			return "", unsupported("disabled direct formatting is not supported")
		}
		return "", nil // Enabled is the canonical empty element.
	case "u":
		names = []string{"val"}
		if !slices.Contains([]string{"single", "double", "dotted", "dash", "wave"}, values["val"]) {
			return "", unsupported("underline style is not understood")
		}
	case "color":
		names = []string{"val"}
		value := values["val"]
		if value == "auto" {
			return "", unsupported("automatic text color is not supported")
		}
		if len(value) != 6 {
			return "", unsupported("text color is not RGB")
		}
		for _, c := range value {
			if c < '0' || c > '9' && (c < 'A' || c > 'F') && (c < 'a' || c > 'f') {
				return "", unsupported("text color is not RGB")
			}
		}
		values["val"] = strings.ToUpper(value)
		rgb, err := strconv.ParseUint(value, 16, 24)
		if err != nil || whiteContrast(rgb) < 4.5 {
			return "", unsupported("text color may conceal content")
		}
	case "sz":
		names = []string{"val"}
		if values["val"] == "" {
			return "", malformed("font size is absent")
		}
	}
	if len(values) > len(names) {
		return "", unsupported("Word property attribute is not understood")
	}
	for name := range values {
		if !slices.Contains(names, name) {
			return "", unsupported("Word property attribute is not understood")
		}
	}
	var out strings.Builder
	for _, name := range names {
		value := values[name]
		if value == "" {
			continue
		}
		if start.Name.Local == "spacing" && name != "lineRule" || start.Name.Local == "sz" {
			n, err := strconv.ParseInt(value, 10, 32)
			if err != nil || n < 0 || n > 31680 || start.Name.Local == "sz" && (n < 16 || n > 1638) {
				return "", unsupported("Word property value is out of range")
			}
			value = strconv.FormatInt(n, 10)
		}
		out.WriteString(` w:` + name + `="` + value + `"`)
	}
	return out.String(), nil
}

// whiteContrast measures readable contrast against the only page background
// accepted by this subset: the default white page.
func whiteContrast(rgb uint64) float64 {
	linear := func(c uint64) float64 {
		v := float64(c) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	y := 0.2126*linear(rgb>>16) + 0.7152*linear(rgb>>8&0xff) + 0.0722*linear(rgb&0xff)
	return 1.05 / (y + 0.05)
}

func writeSimpleStart(w io.Writer, name, linkID string) error {
	switch name {
	case "document", "hdr", "ftr":
		return writeString(w, "<w:"+name+` xmlns:w="`+wordprocessingNS+`" xmlns:r="`+officeRelationshipsNS+`">`)
	case "t", "delText":
		return writeString(w, "<w:"+name+` xml:space="preserve">`)
	case "hyperlink":
		return writeString(w, `<w:hyperlink r:id="`+linkID+`">`)
	case "headerReference", "footerReference":
		return writeString(w, "<w:"+name+` r:id="`+linkID+`" w:type="default">`)
	case "tbl":
		return writeString(w, "<w:tbl><w:tblPr></w:tblPr>")
	case "tblPr":
		return nil
	case "ilvl", "numId", "gridCol", "pgSz", "pgMar":
		return writeString(w, "<w:"+name+linkID+">")
	case "jc", "spacing", "b", "i", "u", "color", "sz":
		return writeString(w, "<w:"+name+linkID+">")
	case "cols", "docGrid":
		return nil // Their supported default forms have no layout effect.
	default:
		return writeString(w, "<w:"+name+">")
	}
}

func writeString(w io.Writer, s string) error {
	n, err := io.WriteString(w, s)
	if err == nil && n != len(s) {
		return io.ErrShortWrite
	}
	return err
}
