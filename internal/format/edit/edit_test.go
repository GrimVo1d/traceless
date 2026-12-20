package edit

import (
	"bytes"
	"errors"
	"testing"

	"traceless/internal/format"
)

func TestOfficeInsertion(t *testing.T) {
	got, err := insert([]byte("<Types></Types><!-- </ -->"), "<Override/>")
	if err != nil || string(got) != "<Types><Override/></Types><!-- </ -->" {
		t.Fatalf("insert: %s, %v", got, err)
	}
	raw := []byte(`<cp:coreProperties xmlns:cp="` + coreNS + `"/>`)
	got, err = properties(raw, Changes{"author": "A&B"})
	if err != nil || !bytes.Contains(got, []byte(">A&amp;B</creator></cp:coreProperties>")) {
		t.Fatalf("properties: %s, %v", got, err)
	}
}

func TestRejectMPF(t *testing.T) {
	data := append([]byte{255, 216}, segment(226, []byte("MPF\x00"))...)
	_, err := jpegText(append(data, 255, 218), Changes{"comment": "test"})
	if !errors.Is(err, format.ErrUnsupported) {
		t.Fatalf("MPF: %v", err)
	}
}

func TestKeepLocalizedPNG(t *testing.T) {
	body := []byte("iTXtTitle\x00\x00\x00en\x00\x00translated")
	data := make([]byte, 8)
	data = be.AppendUint32(data, uint32(len(body)-4))
	data = append(data, body...)
	data = append(data, make([]byte, 8)...)
	data = append(data, "IEND0000"...)
	got, err := pngText(data, Changes{"title": ""})
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("localized title changed: %v", err)
	}
}
