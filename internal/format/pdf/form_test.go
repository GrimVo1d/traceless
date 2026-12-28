package pdf

import (
	"bytes"
	"os"
	"testing"
)

func TestForms(t *testing.T) {
	data, err := os.ReadFile("testdata/form.pdf")
	if err != nil {
		t.Fatal(err)
	}
	d, err := open(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.pages(false); err == nil {
		t.Fatal("lost interactive field without consent")
	}
	if _, err = d.pages(true); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"XFA", "NeedAppearances", "duplicate", "zero area", "optional", "inherited password", "password", "hidden", "missing appearance", "extra annotation", "cycle"} {
		t.Run(key, func(t *testing.T) {
			doc, e := open(data)
			if e != nil {
				t.Fatal(e)
			}
			m := doc.objects[1].dict["AcroForm"].dict
			widget := doc.objects[4].dict
			switch key {
			case "duplicate", "extra annotation":
				a := doc.objects[3].dict["Annots"]
				extra := a.items[0]
				if key == "extra annotation" {
					extra = value{kind: "dict"}
				}
				a.items = append(a.items, extra)
				doc.objects[3].dict["Annots"] = a
			case "zero area":
				widget["Rect"].items[2] = widget["Rect"].items[0]
			case "optional":
				widget["OC"] = value{kind: "dict"}
			case "inherited password":
				m["Fields"] = value{kind: "array", items: []value{{kind: "ref", ref: 8}}}
				doc.objects[8] = object{value: value{kind: "dict", dict: map[string]value{"FT": widget["FT"], "Ff": {kind: "number", text: "8192"}, "Kids": {kind: "array", items: []value{{kind: "ref", ref: 4}}}}}}
				widget["Parent"] = value{kind: "ref", ref: 8}
				widget["Ff"] = value{kind: "number", text: "0"}
			case "password":
				widget["Ff"] = value{kind: "number", text: "8192"}
			case "hidden":
				widget["F"] = value{kind: "number", text: "2"}
			case "missing appearance":
				delete(widget, "AP")
			case "cycle":
				widget["Kids"] = m["Fields"]
				delete(widget, "Subtype")
			default:
				m[key] = value{kind: "keyword", text: "true"}
			}
			if _, e = doc.pages(true); e == nil {
				t.Fatal("unsafe form accepted")
			}
		})
	}
}

func TestIndexPrediction(t *testing.T) {
	params := map[string]value{"Columns": {kind: "number", text: "3"}, "Predictor": {kind: "number", text: "15"}}
	for _, tc := range []struct{ data, want []byte }{
		{[]byte{0, 3, 7, 11, 3, 2, 3, 5}, []byte{3, 7, 11, 3, 8, 14}},
		{[]byte{0, 3, 7, 11, 4, 1, 1, 1}, []byte{3, 7, 11, 4, 8, 12}},
	} {
		got, err := predictor(tc.data, params)
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Fatal(got, err)
		}
	}
}
