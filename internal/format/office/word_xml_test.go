package office

import (
	"context"
	"encoding/xml"
	"errors"
	"strings"
	"testing"

	"traceless/internal/format"
)

func TestWordTokens(t *testing.T) {
	b := testBudget()
	input := `<?xml version="1.0"?><w:document xmlns:w="` + wordprocessingNS + `"><w:body><!--author note--><w:p><w:r><w:t>Hello</w:t></w:r></w:p></w:body></w:document>`
	comments, text := 0, ""
	err := wordTokens(b, strings.NewReader(input), func(token xml.Token) error {
		switch t := token.(type) {
		case xml.Comment:
			comments++
		case xml.CharData:
			text += string(t)
		}
		return nil
	})
	if err != nil || comments != 1 || text != "Hello" {
		t.Errorf("wordTokens = comments %d, text %q, err %v", comments, text, err)
	}
	if b.Held() != 0 {
		t.Errorf("Word XML parser holds %d bytes", b.Held())
	}
}

func TestWordTokensRejectsUnsafeXML(t *testing.T) {
	for name, input := range map[string]string{
		"DTD":                 `<!DOCTYPE document [<!ENTITY secret "hidden">]><document/>`,
		"processing":          `<document><?hidden value?></document>`,
		"two roots":           `<document/><document/>`,
		"outside text":        `<document/>secret`,
		"missing root":        `  `,
		"too deep":            strings.Repeat("<a>", maxWordXMLDepth+1) + strings.Repeat("</a>", maxWordXMLDepth+1),
		"long text":           `<document>` + strings.Repeat("x", maxWordXMLTokenBytes+1) + `</document>`,
		"long attribute":      `<document a="` + strings.Repeat("x", maxWordXMLTokenBytes+1) + `"/>`,
		"duplicate space":     `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:r><w:t xml:space="preserve" xml:space="default">x</w:t></w:r></w:p></w:body></w:document>`,
		"duplicate namespace": `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:w="` + wordprocessingNS + `"/>`,
		"alias attributes":    `<w:document xmlns:w="` + wordprocessingNS + `" xmlns:a="urn:test" xmlns:b="urn:test" a:id="1" b:id="2"/>`,
	} {
		t.Run(name, func(t *testing.T) {
			b := testBudget()
			if err := wordTokens(b, strings.NewReader(input), func(xml.Token) error { return nil }); err == nil {
				t.Error("accepted unsafe Word XML")
			}
			if b.Held() != 0 {
				t.Errorf("Word XML parser holds %d bytes after error", b.Held())
			}
		})
	}
}

func TestWordTokensBudgetAndReadError(t *testing.T) {
	want := errors.New("read failed")
	b := testBudget()
	if err := wordTokens(b, failingReader{want}, func(xml.Token) error { return nil }); !errors.Is(err, want) {
		t.Errorf("read error = %v, want original error", err)
	}
	if b.Held() != 0 {
		t.Errorf("failed read holds %d bytes", b.Held())
	}
	l := format.DefaultLimits
	l.Memory = wordXMLDecoderMemory - 1
	b = format.NewBudget(context.Background(), l)
	if err := wordTokens(b, strings.NewReader("<document/>"), func(xml.Token) error { return nil }); !errors.Is(err, format.ErrLimit) {
		t.Errorf("memory limit = %v, want ErrLimit", err)
	}
	if b.Held() != 0 {
		t.Errorf("memory limit holds %d bytes", b.Held())
	}
}
