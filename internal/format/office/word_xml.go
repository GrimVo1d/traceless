package office

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"traceless/internal/format"
)

const (
	// maxWordXMLPartBytes bounds one WordprocessingML part. Its decoder can
	// retain a token, so the whole part cannot be treated as free memory.
	maxWordXMLPartBytes = 32 << 20
	// maxWordXMLDepth prevents nested markup from consuming an unbounded
	// parser stack or causing deep work in later element validators.
	maxWordXMLDepth = 128
	// maxWordXMLAttributes bounds per-element copies and reference checks.
	maxWordXMLAttributes = 64
	// maxWordXMLTokenBytes bounds one text, comment, or attribute value.
	maxWordXMLTokenBytes = 1 << 20
	// wordXMLDecoderMemory reserves room for the decoder input and token.
	wordXMLDecoderMemory = 2 * maxWordXMLPartBytes
)

// wordTokens provides a bounded, single-root token stream for document parts.
// It passes comments to the part parser so Inspect can report them and Strip
// can remove them only under the user's decision. Unknown elements and
// attributes must still be refused by the part parser.
func wordTokens(b *format.Budget, r io.Reader, visit func(xml.Token) error) error {
	if err := b.Hold(wordXMLDecoderMemory); err != nil {
		return err
	}
	defer b.Release(wordXMLDecoderMemory)
	g := &guardedReader{r: r, b: b, limit: maxWordXMLPartBytes}
	d := xml.NewDecoder(g)
	declarationAllowed := true
	depth, root := 0, false
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			if !root || depth != 0 {
				return malformed("missing Word XML root")
			}
			return nil
		}
		if err != nil {
			if g.err != nil {
				return g.err
			}
			return malformed("invalid Word XML: %v", err)
		}
		switch t := token.(type) {
		case xml.Directive:
			return unsupported("Word XML contains a directive")
		case xml.ProcInst:
			if t.Target != "xml" || !declarationAllowed {
				return unsupported("Word XML contains a processing instruction")
			}
			declarationAllowed = false
			continue
		case xml.StartElement:
			declarationAllowed = false
			depth++
			if depth > maxWordXMLDepth {
				return unsupported("Word XML nests more than %d elements", maxWordXMLDepth)
			}
			if depth == 1 {
				if root {
					return malformed("multiple Word XML roots")
				}
				root = true
			}
			if len(t.Attr) > maxWordXMLAttributes {
				return unsupported("Word XML element has too many attributes")
			}
			if err := b.Work(int64(len(t.Attr) * len(t.Attr))); err != nil {
				return err
			}
			for _, attr := range t.Attr {
				if len(attr.Value) > maxWordXMLTokenBytes {
					return unsupported("Word XML attribute is too long")
				}
			}
			if duplicateXMLAttributes(t.Attr) {
				return malformed("duplicate Word XML attribute")
			}
		case xml.EndElement:
			declarationAllowed = false
			depth--
		case xml.CharData:
			if len(t) > maxWordXMLTokenBytes {
				return unsupported("Word XML text token is too long")
			}
			if depth == 0 && strings.TrimSpace(string(t)) != "" {
				return malformed("text outside Word XML root")
			}
			declarationAllowed = false
		case xml.Comment:
			if len(t) > maxWordXMLTokenBytes {
				return unsupported("Word XML comment is too long")
			}
			declarationAllowed = false
		}
		if err := visit(token); err != nil {
			return err
		}
	}
}
