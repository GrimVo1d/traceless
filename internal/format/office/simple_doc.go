package office

import (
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

// storyWriter validates one story and writes the canonical XML. A run
// remains buffered until adjacent formatting and cleanup decisions are known.
type storyWriter struct {
	mathBytes                                      int
	sectionBreak                                   bool
	change                                         propertyChange
	navigation                                     navigation
	mathStack                                      []mathNode
	field                                          pageField
	b                                              *format.Budget
	w, out                                         io.Writer
	root                                           string
	plan                                           *relationshipPlan
	used                                           func(string)
	choices                                        *storyChoices
	stack                                          []string
	table                                          simpleTable
	borders                                        tableBorders
	revision                                       revisionState
	emptyAnchor                                    xml.Name
	picture                                        *wordPicture
	anchorWidth, anchorHeight                      int64
	pictureIndex                                   int
	bodySeen, sectionSeen                          bool
	sectionOrder                                   int
	pageSizeSeen, marginsSeen                      bool
	pageW, pageH, left, right, top, bottom, gutter int64

	pContentSeen, pPrWritten, linkHasText bool
	pPrOrder, listStage, listLevel        int
	linkID, lastLinkID, skipProperty      string
	pendingRun                            *format.Buffer
	pendingProps                          string
	runState
}

type runState struct {
	referenceRun, keepReference, hiddenRun                         bool
	runHasLetter, runHasContent, runHasText                        bool
	rContentSeen, rPrWritten                                       bool
	rPrOrder, runBodyOffset                                        int
	runBuf                                                         *format.Buffer
	textTag                                                        string
	textBytes                                                      int
	textOpen, textHasContent, textPreserve, textStarted, lastSpace bool
}

func rewriteStyledStory(b *format.Budget, r io.Reader, w io.Writer, root string, plan *relationshipPlan, used func(string), styles map[string]*flatStyle, choices *storyChoices) error {
	if root != "document" && root != "hdr" && root != "ftr" {
		return unsupported("Word story type is not understood")
	}
	if root == "document" && choices != nil && choices.notes != nil {
		choices.notes.reset()
	}
	if root == "document" && choices != nil && choices.footnotes != nil {
		choices.footnotes.reset()
	}
	if root == "document" && choices != nil && choices.lists != nil {
		choices.lists.reset()
	}

	s := storyWriter{b: b, w: w, out: w, root: root, plan: plan, used: used, choices: choices}
	defer s.release()
	tokens := func(visit func(xml.Token) error) error { return expandStyleTokens(b, r, styles, visit) }
	if choices != nil && choices.template {
		tokens = func(visit func(xml.Token) error) error { return templateTokens(b, r, visit) }
	}
	if choices != nil && choices.writer != nil {
		if root != "document" {
			return unsupported("Writer layout across multiple stories")
		}
		tokens = func(visit func(xml.Token) error) error { return choices.writer.tokens(b, r, visit) }
	}
	err := tokens(s.visit)
	if err != nil {
		return err
	}
	if len(s.field.sequence) != 0 {
		return malformed("unterminated field")
	}
	if s.root == "document" && !s.bodySeen || len(s.stack) != 0 {
		return malformed("Word document has no body")
	}
	if s.navigation.closed != len(s.navigation.names) {
		return malformed("unresolved bookmark or internal link")
	}
	return s.checkPage()
}

func (s *storyWriter) checkPage() error {
	if s.pageSizeSeen != s.marginsSeen || s.pageSizeSeen && (s.pageW <= s.left+s.right+s.gutter || s.pageH <= s.top+s.bottom) {
		return unsupported("page has no printable area")
	}
	const emuPerTwip = 635
	if s.anchorWidth > 0 && (!s.pageSizeSeen || s.anchorWidth > (s.pageW-s.left-s.right-s.gutter)*emuPerTwip || s.anchorHeight > (s.pageH-s.top-s.bottom)*emuPerTwip) {
		return unsupported("floating image exceeds printable area")
	}
	return nil
}

func (s *storyWriter) visit(token xml.Token) error {
	if s.change.group != "" {
		return s.readChange(token)
	}
	if len(s.mathStack) > 0 {
		return s.mathToken(token)
	}
	if len(s.field.sequence) != 0 {
		return s.readPageField(token)
	}
	if s.borders.element != "" {
		body, err := s.borders.read(token)
		if err != nil || body == "" {
			return err
		}
		s.borders = tableBorders{}
		if s.table.cell.open {
			s.table.cell.borders = body
			return nil
		}
		return writeString(s.out, body)
	}
	if s.table.cell.open {
		if t, ok := token.(xml.StartElement); ok && t.Name == (xml.Name{Space: wordprocessingNS, Local: "tcBorders"}) {
			c := s.table.cell
			if c.leaf != "" || c.borders != "" || c.fill != "" {
				return unsupported("misplaced cell borders")
			}
			return s.borders.begin(t)
		}
		return s.table.property(token, s.out)
	}
	if s.emptyAnchor.Local != "" {
		end, ok := token.(xml.EndElement)
		if !ok || end.Name != s.emptyAnchor {
			return malformed("nonempty Word marker")
		}
		s.emptyAnchor = xml.Name{}
		return nil
	}
	if s.picture != nil {
		end, ok := token.(xml.EndElement)
		if !ok || end.Name != (xml.Name{Space: wordprocessingNS, Local: "drawing"}) {
			return s.picture.read(s.b, token, s.plan)
		}
		if err := s.picture.write(s.out, s.pictureIndex); err != nil {
			return err
		}
		if s.picture.floating {
			if s.root != "document" || len(s.stack) != 5 || s.stack[1] != "body" || s.stack[2] != "p" {
				return unsupported("floating picture outside body paragraph")
			}
			// The picture matcher validated both dimensions as 31-bit integers.
			width, _ := strconv.ParseInt(s.picture.width, 10, 32)
			height, _ := strconv.ParseInt(s.picture.height, 10, 32)
			s.anchorHeight = max(s.anchorHeight, height+s.picture.distances[0]+s.picture.distances[1])
			s.anchorWidth = max(s.anchorWidth, width+s.picture.distances[2]+s.picture.distances[3])
		}
		if s.used != nil {
			s.used(s.picture.id)
		}
		s.picture = nil
	}
	switch t := token.(type) {
	case xml.StartElement:
		return s.start(t)
	case xml.EndElement:
		return s.end(t)
	case xml.CharData:
		return s.text(t)
	case xml.Comment:
		return unsupported("Word XML comments need a cleanup decision")
	}
	return nil
}

func (s *storyWriter) start(t xml.StartElement) error {
	parent := simpleParent(s.stack)
	if parent == "tblPr" && t.Name == (xml.Name{Space: wordprocessingNS, Local: "tblBorders"}) {
		if s.table.borders {
			return malformed("duplicate table borders")
		}
		s.table.borders = true
		return s.borders.begin(t)
	}
	if handled, err := s.table.beginProperties(parent, t); handled || err != nil {
		return err
	}
	if t.Name == (xml.Name{Space: mathNS, Local: "oMath"}) {
		return s.equation(t, parent)
	}
	if t.Name.Space == wordprocessingNS {
		switch {
		case t.Name.Local == "rPrChange" || t.Name.Local == "pPrChange":
			return s.beginChange(t, parent)
		case parent == "tblPr" && t.Name.Local == "tblStyle":
			style, err := oneWordAttr(t, "val")
			if err != nil || s.choices == nil || !s.choices.gridAvailable || s.table.styled || s.table.widthHint || s.table.lookHint || s.table.borders || style != "TableGrid" && style != "TableNormal" {
				return unsupported("unavailable table style")
			}
			s.table.styled = true
			s.emptyAnchor = t.Name
			if style == "TableGrid" {
				s.choices.gridUsed = true
				return writeString(s.out, `<w:tblStyle w:val="TableGrid"/>`)
			}
			return nil
		case t.Name.Local == "bookmarkStart" || t.Name.Local == "bookmarkEnd":
			return s.bookmark(t, parent)
		case parent == "p" && t.Name.Local == "proofErr":
			v, err := oneWordAttr(t, "type")
			if err != nil || !slices.Contains([]string{"spellStart", "spellEnd", "gramStart", "gramEnd"}, v) {
				return unsupported("unknown proofing marker")
			}
			s.emptyAnchor = t.Name
			return nil
		case parent == "r" && t.Name.Local == "lastRenderedPageBreak":
			if _, _, err := simpleAttributes(s.b, t, nil); err != nil {
				return err
			}
			s.emptyAnchor = t.Name
			return nil
		case parent == "tblPr" && (t.Name.Local == "tblW" || t.Name.Local == "tblLook"):
			if err := s.table.hint(t); err != nil {
				return err
			}
			s.emptyAnchor = t.Name
			return nil
		}
	}
	if t.Name.Space == wordprocessingNS && (t.Name.Local == "fldSimple" || t.Name.Local == "fldChar") {
		return s.beginPageField(t, parent)
	}
	if parent == "r" && s.referenceRun {
		return unsupported("content after a comment reference")
	}
	if t.Name.Space == wordprocessingNS && (t.Name.Local == "footnoteReference" || t.Name.Local == "commentReference" || t.Name.Local == "commentRangeStart" || t.Name.Local == "commentRangeEnd") {
		return s.annotation(t, parent)
	}
	if t.Name.Space == wordprocessingNS && (t.Name.Local == "ins" || t.Name.Local == "del") {
		if err := s.revision.begin(t, parent, s.choices); err != nil {
			return err
		}
		if s.choices.revisions == Keep {
			if err := s.flushRun(); err != nil {
				return err
			}
			if err := writeString(s.out, "<w:"+s.revision.kind+s.revision.attrs()+">"); err != nil {
				return err
			}
		}
		s.pContentSeen = true
		s.stack = append(s.stack, t.Name.Local)
		return nil
	}
	if s.revision.kind != "" {
		switch t.Name.Local {
		case "r", "rPr", "b", "i", "u", "color", "sz", "vanish":
		case "t", "delText":
			if (t.Name.Local == "delText") != (s.revision.kind == "del") {
				return unsupported("unexpected revision text element")
			}
			s.textTag = t.Name.Local
			t.Name.Local = "t"
		default:
			return unsupported("non-text revision content")
		}
	}
	if (parent == "p" || parent == "hyperlink") && t.Name.Local != "r" {
		if err := s.flushRun(); err != nil {
			return err
		}
	}
	if t.Name.Space != wordprocessingNS || !simpleChild(parent, t.Name.Local, s.root) {
		return unsupported("Word XML element is not understood")
	}
	if parent == "tbl" && t.Name.Local == "tblGrid" && !s.table.properties {
		if err := writeString(s.out, "<w:tblPr></w:tblPr>"); err != nil {
			return err
		}
	}
	if err := s.table.start(parent, t); err != nil {
		return err
	}

	if err := s.checkStructure(t, parent); err != nil {
		return err
	}
	return s.properties(t, parent)

}

func (s *storyWriter) annotation(t xml.StartElement, parent string) error {
	foot := t.Name.Local == "footnoteReference"
	ref := foot || t.Name.Local == "commentReference"
	if s.choices == nil {
		return unsupported("annotation outside document")
	}
	notes := s.choices.notes
	keep := s.choices.comments == Keep
	if foot {
		notes = s.choices.footnotes
		keep = true
	}
	if s.root != "document" || notes == nil || ref && (parent != "r" || s.rPrWritten || s.hiddenRun || s.revision.kind != "" || s.textOpen || s.runHasContent) || !ref && parent != "p" {
		return unsupported("misplaced comment anchor")
	}
	id, err := notes.anchor(t)
	if err != nil {
		return err
	}
	s.emptyAnchor = t.Name
	if ref {
		s.referenceRun = true
		s.keepReference = keep
	}
	if keep {
		if err := s.flushRun(); err != nil {
			return err
		}
		if ref {
			if s.runBodyOffset < 0 {
				s.runBodyOffset = s.runBuf.Len()
			}
			s.runHasContent = true
			s.rContentSeen = true
		}
		return writeString(s.out, "<w:"+t.Name.Local+` w:id="`+id+`"/>`)
	}
	return nil
}

func (s *storyWriter) checkStructure(t xml.StartElement, parent string) error {
	if t.Name.Local == "drawing" {
		if s.hiddenRun {
			return unsupported("hidden pictures are not supported")
		}
		s.pictureIndex++
		s.picture = &wordPicture{}
		s.runHasContent = true
	}
	if t.Name.Local == "body" {
		if s.bodySeen {
			return malformed("duplicate Word body")
		}
		s.bodySeen = true
	}
	if parent == "body" {
		if t.Name.Local == "sectPr" {
			if s.sectionSeen {
				return malformed("duplicate Word section properties")
			}
			s.sectionSeen = true
		} else if s.sectionSeen {
			return unsupported("paragraph after section properties")
		}
	}
	if t.Name.Local == "sectPr" {
		if parent == "pPr" && (len(s.stack) != 4 || s.stack[1] != "body") {
			return unsupported("misplaced section break")
		}
		s.sectionOrder = 0
	}
	if parent == "sectPr" {
		order := sectionElementOrder(t.Name.Local)
		if order <= s.sectionOrder {
			return unsupported("duplicate or reordered section property")
		}
		s.sectionOrder = order
	}
	if t.Name.Local == "p" {
		s.pContentSeen = false
		s.lastLinkID = ""
	}
	if t.Name.Local == "r" {
		s.runState = runState{textTag: "t", runBodyOffset: -1, runBuf: format.NewBuffer(s.b)}
		s.out = s.runBuf
	}
	if parent == "p" {
		if t.Name.Local == "pPr" {
			if s.pContentSeen {
				return unsupported("paragraph properties appear after content")
			}
			s.pContentSeen = true
			s.pPrOrder = 0
			s.pPrWritten = false
		} else {
			s.pContentSeen = true
		}
	}
	if parent == "r" {
		if t.Name.Local == "rPr" {
			if s.rContentSeen {
				return unsupported("run properties appear after content")
			}
			s.rContentSeen = true
			s.rPrOrder = 0
			s.rPrWritten = false
		} else {
			s.rContentSeen = true
		}
	}
	if parent == "pPr" {
		order := paragraphPropertyOrder(t.Name.Local)
		if t.Name.Local == "sectPr" {
			order = 5
		}
		if order <= s.pPrOrder {
			return unsupported("duplicate or reordered paragraph property")
		}
		s.pPrOrder = order
	}
	if parent == "rPr" && t.Name.Local == "vanish" {
		if s.choices == nil || (s.choices.hidden != Keep && s.choices.hidden != Remove) {
			return ErrHiddenDecision
		}
		s.hiddenRun = true
		s.choices.foundHidden = true
	}
	if parent == "rPr" {
		order := runPropertyOrder(t.Name.Local)
		if order <= s.rPrOrder {
			return unsupported("duplicate or reordered run property")
		}
		s.rPrOrder = order
	}
	return nil
}

func (s *storyWriter) properties(t xml.StartElement, parent string) error {
	var attrs string
	var preserve bool
	var err error
	switch {
	case t.Name.Local == "hyperlink":
		attrs, err = s.link(t)
	case t.Name.Local == "rStyle":
		if s.choices == nil || !s.choices.template {
			return unsupported("unexpected character style")
		}
		style, e := oneWordAttr(t, "val")
		if e != nil {
			return e
		}
		if style != "Strong" && style != "Emphasis" {
			return unsupported("unsupported template character style")
		}
		attrs = ` w:val="` + style + `"`
	case t.Name.Local == "pStyle":
		if s.choices == nil || !s.choices.template && s.choices.writer == nil {
			return unsupported("unexpected paragraph style")
		}
		style, e := oneWordAttr(t, "val")
		if e != nil {
			return e
		}
		if s.choices.writer != nil {
			if style != s.choices.writer.styleID() {
				return malformed("unexpected generated style")
			}
			attrs = ` w:val="` + style + `"`
			break
		}
		switch style {
		case "Title", "Subtitle", "Heading1", "Heading2", "Heading3", "Heading4", "Heading5", "Heading6", "Heading7", "Heading8", "Heading9", "BodyText", "NoSpacing", "Quote":
			attrs = ` w:val="` + style + `"`
		case "Header", "Footer":
			if !s.choices.stockPagesAvailable || style == "Header" && s.root != "hdr" || style == "Footer" && s.root != "ftr" {
				return unsupported("unavailable header or footer style")
			}
			attrs = ` w:val="` + style + `"`
		case "ListBullet", "ListBullet2", "ListBullet3", "ListNumber", "ListNumber2", "ListNumber3":
			if !s.choices.stockListsAvailable || s.root != "document" {
				return unsupported("unavailable template list style")
			}
			s.choices.stockListUsed = true
			attrs = ` w:val="` + style + `"`
		case "Normal":
			s.skipProperty = "pStyle"
		default:
			return unsupported("unsupported template paragraph style")
		}
	case t.Name.Local == "spacing" && s.choices != nil && (s.choices.template || s.choices.writer != nil):
		attrs, err = propertyAttributes(t, true)
	case parent == "numPr":
		var val string
		val, err = oneWordAttr(t, "val")
		if err != nil {
			return err
		}
		switch t.Name.Local {
		case "ilvl":
			if s.listStage != 0 || len(val) != 1 || val[0] < '0' || val[0] >= '0'+maxListLevels {
				return unsupported("unsupported paragraph list level")
			}
			s.listLevel = int(val[0] - '0')
			s.listStage = 1
		case "numId":
			if s.listStage != 1 {
				return unsupported("missing paragraph list level")
			}
			val, err = s.choices.lists.use(val, s.listLevel)
			s.listStage = 2
		}
		attrs = ` w:val="` + val + `"`
	default:
		attrs, preserve, err = simpleAttributes(s.b, t, s.plan)
	}
	if err != nil {
		return err
	}
	if t.Name.Local == "numPr" {
		if s.root != "document" || s.choices == nil || s.choices.lists == nil {
			return unsupported("list properties without numbering")
		}
		s.listStage = 0
	}
	if (t.Name.Local == "jc" || t.Name.Local == "spacing") && attrs == "" {
		s.skipProperty = t.Name.Local
	}
	if t.Name.Local == "color" {
		for table := &s.table; table != nil; table = table.outer {
			if table.cell.fill != "" {
				bg, _ := strconv.ParseUint(table.cell.fill, 16, 24)
				fg, _ := strconv.ParseUint(sectionColor(t), 16, 24)
				if whiteContrast(fg)/whiteContrast(bg) < 4.5 {
					return unsupported("text lacks contrast on shaded cell")
				}
				break
			}
		}
	}
	switch t.Name.Local {
	case "pgSz":
		s.pageSizeSeen = true
		s.pageW, s.pageH = sectionValue(t, "w"), sectionValue(t, "h")
	case "pgMar":
		s.marginsSeen = true
		s.left, s.right = sectionValue(t, "left"), sectionValue(t, "right")
		s.top, s.bottom = sectionValue(t, "top"), sectionValue(t, "bottom")
		s.gutter = sectionValue(t, "gutter")
	}
	return s.writeStart(t, parent, attrs, preserve)
}

func (s *storyWriter) writeStart(t xml.StartElement, parent string, attrs string, preserve bool) error {
	if parent == "r" && t.Name.Local != "t" && s.textOpen {
		if err := writeString(s.out, "</w:"+s.textTag+">"); err != nil {
			return err
		}
		s.textOpen = false
		s.textBytes = 0
	}
	if t.Name.Local == "t" {
		s.textPreserve, s.textStarted, s.lastSpace = preserve, false, false
		s.textHasContent = false
	}
	if t.Name.Local == "hyperlink" {
		if attrs == s.lastLinkID {
			return unsupported("adjacent equivalent hyperlinks need canonical merging")
		}
		s.linkID, s.linkHasText = attrs, false
	}
	if parent == "pPr" && !s.pPrWritten && s.skipProperty != t.Name.Local {
		if err := writeString(s.out, "<w:pPr>"); err != nil {
			return err
		}
		s.pPrWritten = true
	}
	if parent == "rPr" && !s.rPrWritten {
		if err := writeString(s.out, "<w:rPr>"); err != nil {
			return err
		}
		s.rPrWritten = true
	}
	if t.Name.Local != "pPr" && t.Name.Local != "rPr" && s.skipProperty != t.Name.Local && (t.Name.Local != "t" || !s.textOpen) {
		if parent == "r" && t.Name.Local != "rPr" && s.runBodyOffset < 0 {
			s.runBodyOffset = s.runBuf.Len()
		}
		name := t.Name.Local
		if name == "t" {
			name = s.textTag
		}
		if err := writeSimpleStart(s.out, name, attrs); err != nil {
			return err
		}
	}
	if t.Name.Local == "t" {
		s.textOpen = true
	}
	if t.Name.Local == "tab" && s.choices != nil && !(s.hiddenRun && s.choices.hidden == Remove) {
		s.choices.hasTab = true
	}
	if t.Name.Local == "tab" || t.Name.Local == "br" {
		s.runHasContent = true
	}
	if (t.Name.Local == "headerReference" || t.Name.Local == "footerReference") && s.used != nil {
		s.used(attrs)
	}
	s.stack = append(s.stack, t.Name.Local)
	return nil
}

func (s *storyWriter) end(t xml.EndElement) error {
	if s.revision.kind != "" && s.revision.kind == t.Name.Local {
		if !s.revision.text {
			return unsupported("empty text revision")
		}
		if s.choices.revisions == Keep {
			if err := s.flushRun(); err != nil {
				return err
			}
			if err := writeString(s.out, "</w:"+s.revision.kind+">"); err != nil {
				return err
			}
		}
		s.revision.kind = ""
		s.stack = s.stack[:len(s.stack)-1]
		return nil
	}
	if s.revision.kind == "del" && t.Name.Local == "delText" {
		t.Name.Local = "t"
	}
	// A paragraph section break applies through the last run of that paragraph.
	if t.Name.Local == "sectPr" && len(s.stack) > 1 && s.stack[len(s.stack)-2] == "pPr" {
		s.sectionBreak = true
	}
	if t.Name.Local == "sectPr" && !s.sectionBreak || t.Name.Local == "p" && s.sectionBreak {
		s.sectionBreak = false
		if err := s.checkPage(); err != nil {
			return err
		}
		s.pageSizeSeen, s.marginsSeen = false, false
		s.anchorWidth, s.anchorHeight = 0, 0
	}
	if t.Name.Local == "numPr" && s.listStage != 2 {
		return malformed("incomplete paragraph list reference")
	}
	if err := s.table.end(t.Name.Local); err != nil {
		return err
	}
	if len(s.stack) == 0 || s.stack[len(s.stack)-1] != t.Name.Local {
		return malformed("Word XML element mismatch")
	}
	if t.Name.Local == "t" && !s.textPreserve && s.lastSpace {
		return unsupported("Word text has whitespace without xml:space preserve")
	}
	if t.Name.Local == "t" && !s.textHasContent {
		return unsupported("empty Word text element")
	}
	if t.Name.Local == "r" && s.textOpen {
		if err := writeString(s.out, "</w:"+s.textTag+">"); err != nil {
			return err
		}
		s.textOpen = false
		s.textBytes = 0
	}
	if t.Name.Local == "hyperlink" {
		if err := s.flushRun(); err != nil {
			return err
		}
		if !s.linkHasText {
			return unsupported("Word hyperlink has no visible text")
		}
		if s.used != nil && !strings.HasPrefix(s.linkID, "#") {
			s.used(s.linkID)
		}
		s.lastLinkID = s.linkID
	}
	if t.Name.Local == "p" {
		if err := s.flushRun(); err != nil {
			return err
		}
	}
	if t.Name.Local != "t" && t.Name.Local != "cols" && t.Name.Local != "docGrid" && s.skipProperty != t.Name.Local &&
		(t.Name.Local != "pPr" || s.pPrWritten) && (t.Name.Local != "rPr" || s.rPrWritten) {
		if err := writeString(s.out, "</w:"+t.Name.Local+">"); err != nil {
			return err
		}
	}
	if t.Name.Local == "r" {
		if err := s.finishRun(); err != nil {
			return err
		}
	}
	if s.skipProperty == t.Name.Local {
		s.skipProperty = ""
	}
	s.stack = s.stack[:len(s.stack)-1]
	return nil
}

func (s *storyWriter) text(t xml.CharData) error {
	if simpleParent(s.stack) != "t" {
		if strings.TrimSpace(string(t)) != "" {
			return malformed("text outside a Word text element")
		}
		return nil
	}
	if !s.textPreserve {
		for _, c := range t {
			if c == '\t' || c == '\n' || c == '\r' || c == ' ' && (!s.textStarted || s.lastSpace) {
				return unsupported("Word text has whitespace without xml:space preserve")
			}
			s.textStarted = true
			s.lastSpace = c == ' '
		}
	}
	for _, c := range string(t) {
		if unicode.IsLetter(c) {
			s.runHasLetter = true
		}
		if unicode.In(c, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) || c == 0x2800 {
			return unsupported("Word text contains an invisible format character")
		}
	}
	if len(t) > 0 {
		s.runHasContent = true
		s.textHasContent = true
		for _, c := range string(t) {
			if unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.IsPunct(c) || unicode.IsSymbol(c) {
				s.runHasText = true
				break
			}
		}
	}
	for len(t) > 0 {
		if s.textBytes == maxCanonicalTextBytes {
			if err := writeString(s.out, "</w:"+s.textTag+"><w:"+s.textTag+` xml:space="preserve">`); err != nil {
				return err
			}
			s.textBytes = 0
		}
		n := min(len(t), maxCanonicalTextBytes-s.textBytes)
		if n < len(t) {
			for !utf8.RuneStart(t[n]) {
				n--
			}
		}
		if n == 0 {
			if err := writeString(s.out, "</w:"+s.textTag+"><w:"+s.textTag+` xml:space="preserve">`); err != nil {
				return err
			}
			s.textBytes = 0
			continue
		}
		if err := xml.EscapeText(s.out, t[:n]); err != nil {
			return err
		}
		s.textBytes += n
		t = t[n:]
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
		return child == "p" || child == "tbl"
	case "sectPr":
		return sectionElementOrder(child) != 0
	case "p":
		return child == "pPr" || child == "r" || child == "hyperlink"
	case "numPr":
		return child == "ilvl" || child == "numId"
	case "pPr":
		return child == "sectPr" || paragraphPropertyOrder(child) != 0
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
	case "pStyle":
		return 1
	case "numPr":
		return 2
	case "spacing":
		return 3
	case "jc":
		return 4
	}
	return 0
}

func runPropertyOrder(name string) int {
	switch name {
	case "rStyle":
		return 1
	case "b":
		return 2
	case "i":
		return 3
	case "u":
		return 4
	case "vanish":
		return 5
	case "color":
		return 6
	case "sz":
		return 7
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
		width, err := gridWidth(start)
		return ` w:w="` + strconv.Itoa(width) + `"`, false, err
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
		case (start.Name.Local == "p" || start.Name.Local == "tr") && attr.Name.Space == w14NS && (attr.Name.Local == "paraId" || attr.Name.Local == "textId"):
			if _, e := strconv.ParseUint(attr.Value, 16, 32); len(attr.Value) != 8 || e != nil {
				return "", false, malformed("invalid paragraph editing ID")
			}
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
	return propertyAttributes(start, false)
}

func propertyAttributes(start xml.StartElement, preserveZero bool) (string, error) {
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
		if n, err := strconv.ParseInt(values["before"], 10, 32); err == nil && n == 0 && !preserveZero {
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
		return writeString(w, linkMarkup(linkID))
	case "headerReference", "footerReference":
		return writeString(w, "<w:"+name+` r:id="`+linkID+`" w:type="default">`)
	case "ilvl", "numId", "gridCol", "pgSz", "pgMar":
		return writeString(w, "<w:"+name+linkID+">")
	case "pStyle", "rStyle", "jc", "spacing", "b", "i", "u", "color", "sz":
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
