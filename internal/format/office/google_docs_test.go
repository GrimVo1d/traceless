package office

import (
	"bytes"
	"strings"
	"testing"
)

func TestDocsExportStory(t *testing.T) {
	const mark = `<w:rPr><w:spacing w:val="0"/><w:highlight w:val="black"/></w:rPr>`
	const direction = `<w:rtl w:val="0"/>`
	const story = `<w:document xmlns:w="` + wordprocessingNS + `"><w:body><w:p><w:pPr>` + mark + `</w:pPr><w:r><w:rPr>` + direction + `</w:rPr></w:r></w:p><w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:left="1440" w:top="1440" w:right="1440" w:bottom="1440" w:header="720" w:footer="720"/><w:pgNumType w:start="1"/></w:sectPr></w:body></w:document>`
	rewrite := func(input string) (string, error) {
		d := docBuilder{choices: &storyChoices{}, docRels: &Relationships{}}
		d.useDocsLayout()
		b := testBudget()
		var out bytes.Buffer
		err := rewriteStyledStory(b, strings.NewReader(input), &out, "document", nil, nil, nil, d.choices)
		if b.Held() != 0 {
			t.Fatalf("retained %d bytes", b.Held())
		}
		return out.String(), err
	}
	for _, text := range []string{"", "Visible text"} {
		input := story
		if text != "" {
			input = strings.Replace(input, "</w:r>", "<w:t>"+text+"</w:t></w:r>", 1)
		}
		clean, err := rewrite(input)
		if err != nil || !strings.Contains(clean, text) || !strings.Contains(clean, `w:gutter="0"`) || strings.Contains(clean, "highlight") || strings.Contains(clean, "rtl") {
			t.Fatalf("cleanup: %v %s", err, clean)
		}
		again, err := rewrite(clean)
		if err != nil || again != clean {
			t.Fatal("unstable export", err)
		}
	}
	for _, pair := range [][2]string{
		{mark, mark + mark}, {direction, direction + direction}, {direction, `<w:rtl w:val="1"/>`}, {"black", "green"}, {`w:start="1"`, `w:start="2"`}, {mark, `<w:rPr><w:vanish/></w:rPr>`}, {direction, `<w:rtl w:val="0"><w:t>Secret</w:t></w:rtl>`},
	} {
		if _, err := rewrite(strings.Replace(story, pair[0], pair[1], 1)); err == nil {
			t.Errorf("accepted %s", pair[1])
		}
	}
}
