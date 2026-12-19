package office

import (
	"encoding/xml"
	"strings"
)

const (
	w14NS  = "http://schemas.microsoft.com/office/word/2010/wordml"
	w15NS  = "http://schemas.microsoft.com/office/word/2012/wordml"
	wp14NS = "http://schemas.microsoft.com/office/word/2010/wordprocessingDrawing"
)

func hexID(value string, size int) bool {
	return len(value) == size && strings.Trim(value, "0123456789ABCDEFabcdef") == ""
}

// Ignore declarations only. Every element and attribute still needs
// independent validation, even when Word marks its namespace ignorable.
func wordEditorNamespace(uri string) bool {
	switch uri {
	case w14NS, w15NS, wp14NS,
		"http://schemas.microsoft.com/office/word/2016/wordml/cid",
		"http://schemas.microsoft.com/office/word/2018/wordml",
		"http://schemas.microsoft.com/office/word/2018/wordml/cex",
		"http://schemas.microsoft.com/office/word/2016/wordml/symex",
		"http://schemas.microsoft.com/office/word/2020/wordml/sdtdatahash",
		"http://schemas.microsoft.com/office/word/2023/wordml/word16du",
		"http://schemas.microsoft.com/office/word/2024/wordml/sdtformatlock":
		return true
	}
	return false
}

func validWordDocID(t xml.StartElement) bool {
	if len(t.Attr) != 1 || t.Attr[0].Name != (xml.Name{Space: t.Name.Space, Local: "val"}) {
		return false
	}
	v := t.Attr[0].Value
	if t.Name.Space == w14NS {
		return hexID(v, 8)
	}
	return t.Name.Space == w15NS && len(v) == 38 && v[0] == '{' && v[37] == '}' && v[9] == '-' && v[14] == '-' && v[19] == '-' && v[24] == '-' && hexID(strings.ReplaceAll(v[1:37], "-", ""), 32)
}
