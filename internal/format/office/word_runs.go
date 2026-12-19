package office

import (
	"bytes"
	"io"

	"traceless/internal/format"
)

func (s *storyWriter) release() {
	if s.runBuf != nil {
		s.runBuf.Release()
	}
	if s.pendingRun != nil {
		s.pendingRun.Release()
	}
}

func (s *storyWriter) finishRun() error {
	if s.rPrOrder == 100 && !s.runHasText {
		return unsupported("formatting revision without text")
	}
	if s.rPrOrder == 100 && s.hiddenRun && s.choices.hidden == Remove {
		// An omitted snapshot must not create a gap in the surviving revision IDs.
		s.revision.sequence--
	}
	if s.revision.kind != "" && s.runHasText && !(s.hiddenRun && s.choices.hidden == Remove && s.choices.revisions == Keep) {
		s.revision.text = true
	}
	if s.runHasContent && !(s.revision.kind == "del" && s.choices.revisions == Remove) && !(s.hiddenRun && s.choices.hidden == Remove) {
		if s.runHasLetter && s.choices != nil {
			s.choices.hasWord = true
		}
		if len(s.stack) >= 2 && (s.stack[len(s.stack)-2] == "p" || s.revision.kind != "") {
			s.lastLinkID = ""
		}
		if s.rPrWritten && !s.runHasText {
			return unsupported("formatting on a run without text")
		}
		if s.runBodyOffset < 0 {
			return malformed("Word run has no body")
		}
		props := string(s.runBuf.Bytes()[:s.runBodyOffset])
		if !s.hiddenRun && s.runHasText && len(s.stack) >= 2 && s.stack[len(s.stack)-2] == "hyperlink" {
			s.linkHasText = true
		}
		if s.pendingRun != nil && props != s.pendingProps {
			if err := s.flushRun(); err != nil {
				return err
			}
		}
		if s.pendingRun == nil {
			s.pendingRun = format.NewBuffer(s.b)
			s.pendingProps = props
			if _, err := s.pendingRun.Write(s.runBuf.Bytes()[:s.runBuf.Len()-len("</w:r>")]); err != nil {
				return err
			}
		} else {
			body := s.runBuf.Bytes()[s.runBodyOffset : s.runBuf.Len()-len("</w:r>")]
			textStart := "<w:" + s.textTag + ` xml:space="preserve">`
			textEnd := "</w:" + s.textTag + ">"
			if bytes.HasSuffix(s.pendingRun.Bytes(), []byte(textEnd)) && bytes.HasPrefix(body, []byte(textStart)) {
				tailStart := bytes.LastIndex(s.pendingRun.Bytes(), []byte(textStart))
				headEnd := bytes.Index(body, []byte(textEnd))
				if tailStart < 0 || headEnd < 0 ||
					s.pendingRun.Len()-len(textEnd)-tailStart-len(textStart)+headEnd-len(textStart) > maxCanonicalTextBytes {
					return unsupported("adjacent Word runs exceed canonical text size")
				}
				s.pendingRun.TrimEnd(len(textEnd))
				body = body[len(textStart):]
			}
			if _, err := s.pendingRun.Write(body); err != nil {
				return err
			}
		}
	}
	s.runBuf.Release()
	s.runBuf = nil
	s.out = s.w
	if s.referenceRun && s.keepReference {
		if err := s.flushRun(); err != nil {
			return err
		}
	}
	return nil
}

func (s *storyWriter) flushRun() error {
	if s.pendingRun == nil {
		return nil
	}
	if err := writeString(s.pendingRun, "</w:r>"); err != nil {
		return err
	}
	n, err := s.w.Write(s.pendingRun.Bytes())
	if err == nil && n != s.pendingRun.Len() {
		err = io.ErrShortWrite
	}
	s.pendingRun.Release()
	s.pendingRun = nil
	s.pendingProps = ""
	return err

}
