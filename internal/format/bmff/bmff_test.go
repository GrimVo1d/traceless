package bmff

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"traceless/internal/format"
	"traceless/internal/format/icc"
)

func box(kind, payload string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(payload)+8)), kind+payload...)
}

func TestFraming(t *testing.T) {
	h := Handler("MP4")
	header := box("ftyp", "isom0000")
	body := append(box("moov", ""), box("mdat", "sample")...)
	good := append(bytes.Clone(header), body...)
	if err := h.validate(good); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, header, good[:len(good)-1], append(bytes.Clone(good), header...), append(bytes.Clone(good), box("moof", "")...), append(bytes.Clone(good), 1), append(bytes.Clone(good), []byte("\x00\x00\x00\x01mdat\xff\xff\xff\xff\xff\xff\xff\xff")...)} {
		if h.validate(data) == nil {
			t.Fatal("accepted invalid framing")
		}
	}
}

func FuzzBoxes(f *testing.F) {
	f.Add(box("ftyp", "isom0000"))
	for _, kind := range []string{"HEIC", "MP4", "MOV"} {
		data, err := os.ReadFile("testdata/in." + strings.ToLower(kind))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(_ *testing.T, data []byte) {
		for _, kind := range []Handler{"HEIC", "MP4", "MOV"} {
			_ = kind.validate(data)
			if kind == "HEIC" {
				_ = profile(data)
			}
		}
	})
}

func TestMedia(t *testing.T) {
	for _, kind := range []Handler{"HEIC", "MP4", "MOV"} {
		t.Run(kind.Name(), func(t *testing.T) {
			data, err := os.ReadFile("testdata/in." + strings.ToLower(kind.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err = kind.validate(data); err != nil {
				t.Fatal(err)
			}
			if os.Getenv("TRACELESS_MEDIA_TEST") != "1" {
				t.Skip("requires local Docker image")
			}
			b := format.NewBudget(t.Context(), format.DefaultLimits)
			var out bytes.Buffer
			if err = kind.Strip(b, bytes.NewReader(data), &out); err != nil {
				t.Fatal(err)
			}
			if err = kind.Verify(b, bytes.NewReader(out.Bytes())); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(out.Bytes(), []byte("Private")) {
				t.Fatal("private tag survived")
			}
			changes := map[string]string{"title": "Test", "author": "Editor"}
			edited, err := kind.Edit(b, data, changes)
			if err != nil {
				t.Fatal(err)
			}
			again, err := kind.Edit(b, edited, changes)
			if err != nil || !bytes.Equal(edited, again) {
				t.Fatal("unstable edit", err)
			}
			if b.Held() != 0 {
				t.Fatal("budget leak")
			}
		})
	}
}

func TestExtendedMediaProfile(t *testing.T) {
	want := icc.Profile(icc.DisplayP3)
	props := box("colr", "prof"+string(want))
	props = box("ipco", string(props))
	props = box("iprp", string(props))
	data := box("meta", string(make([]byte, 4))+string(props))
	data = append(data, 0, 0, 0, 1, 'm', 'd', 'a', 't')
	data = binary.BigEndian.AppendUint64(data, 17)
	data = append(data, 1)
	if !bytes.Equal(profile(data), want) {
		t.Fatal("lost Display P3 next to extended mdat")
	}
	if profile(data[:len(data)-1]) != nil {
		t.Fatal("accepted truncated mdat")
	}
}
