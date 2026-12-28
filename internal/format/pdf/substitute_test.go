package pdf

import (
	"strings"
	"testing"
)

func TestSubstitution(t *testing.T) {
	const cmap = "begincmap 1 begincodespacerange <00> <FF> endcodespacerange 2 beginbfchar <01> <0041> <02> <0042> endbfchar endcmap"
	g, err := parseGlyphs([]byte(cmap), 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.translate("\x02\x01")
	if err != nil || got != "BA" {
		t.Fatal(got, err)
	}
	if _, err = g.translate("\x03"); err == nil {
		t.Fatal("unknown code")
	}
	for _, bad := range []string{"%" + cmap, strings.Replace(cmap, "<02>", "<01>", 1), strings.Replace(cmap, "2 begin", "4 begin", 1), strings.Replace(cmap, "<FF>", "<FFFF>", 1)} {
		if _, err = parseGlyphs([]byte(bad), 1); err == nil {
			t.Fatal(bad)
		}
	}
	d, err := open(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	pages, err := d.pages(false)
	if err != nil {
		t.Fatal(err)
	}
	d.substituteFonts = true
	d.objects[5].dict["Subtype"] = value{kind: "name", text: "TrueType"}
	d.objects[5].dict["ToUnicode"] = value{kind: "ref", ref: 7}
	d.objects[7] = object{stream: []byte(cmap)}
	for _, shift := range []string{"2", "9999", strings.Repeat("20 ", 30)} {
		data := []byte("BT /F1 12 Tf 40 740 Td [<01> " + shift + " <02>] TJ ET")
		err = d.textPage(&builder{}, pages[0], "0 0 612 792", data)
		if (err == nil) != (shift == "2") {
			t.Fatal(shift, err)
		}
	}
}
