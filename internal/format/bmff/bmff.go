// Package bmff handles top-level HEIC, MP4 and QuickTime containers.
package bmff

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"

	"traceless/internal/format"
)

const (
	// Bound random access input and encoded copies independently.
	maxFile = 128 << 20
	// Bound inspection output even for files with very large text tags.
	maxReport = 1 << 20
	maxBoxes  = 65536
)

// Handler selects one format from a shared family of compatible brands.
type Handler string

// Name is the CLI format name.
func (h Handler) Name() string { return string(h) }

// Match requires a recognized major brand. A generic HEIF brand still
// needs a decoder check because it can also describe other codecs.
func (h Handler) Match(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	switch string(b[8:12]) {
	case "qt  ":
		return h == "MOV"
	case "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "M4V ", "MSNV":
		return h == "MP4"
	case "heic", "heix", "mif1":
		return h == "HEIC"
	}
	return false
}

func invalid(s string) error { return fmt.Errorf("bmff: %w: %s", format.ErrMalformed, s) }

func (h Handler) validate(data []byte) error {
	if !h.Match(data) {
		return invalid("wrong brand")
	}
	seen := map[string]bool{}
	for count := 0; len(data) > 0; count++ {
		if count >= maxBoxes {
			return format.ErrLimit
		}
		name, body, rest, err := nextBox(data)
		if err != nil {
			return err
		}
		switch name {
		case "ftyp", "moov", "meta":
			if seen[name] {
				return invalid("duplicate structural box")
			}
			if name == "ftyp" && (len(body) < 8 || len(body)%4 != 0) {
				return invalid("invalid brand table")
			}
			seen[name] = true
		case "mdat":
			if len(body) > 0 {
				seen[name] = true
			}
		case "moof", "pssh", "mfra":
			return fmt.Errorf("%w: fragmented or protected media", format.ErrUnsupported)
		}
		data = rest
	}
	if !seen["mdat"] || h == "HEIC" && (!seen["meta"] || seen["moov"]) || h != "HEIC" && !seen["moov"] {
		return invalid("missing or conflicting media structure")
	}
	return nil
}

func (h Handler) process(b *format.Budget, r io.Reader, w io.Writer, op string) ([]format.Field, error) {
	src := format.NewBuffer(b)
	defer src.Release()
	if _, err := io.Copy(src, io.LimitReader(r, maxFile+1)); err != nil {
		return nil, err
	}
	if src.Len() > maxFile {
		return nil, format.ErrLimit
	}
	out := format.NewBuffer(b)
	defer out.Release()
	if err := h.run(b, src.Bytes(), out, op, nil); err != nil {
		return nil, err
	}
	if op == "inspect" {
		var fields []format.Field
		if err := json.Unmarshal(out.Bytes(), &fields); err != nil || len(fields) > format.MaxFields {
			return nil, invalid("invalid metadata report")
		}
		return fields, nil
	}
	if err := h.validate(out.Bytes()); err != nil {
		return nil, err
	}
	if op == "verify" {
		if !bytes.Equal(src.Bytes(), out.Bytes()) {
			return nil, format.ErrMetadataRemains
		}
		return nil, nil
	}
	n, err := w.Write(out.Bytes())
	if err == nil && n != out.Len() {
		err = io.ErrShortWrite
	}
	return nil, err
}

// Inspect reports embedded metadata without exposing filesystem attributes.
func (h Handler) Inspect(b *format.Budget, r io.Reader) ([]format.Field, error) {
	return h.process(b, r, nil, "inspect")
}

// Strip decodes and reconstructs supported media in an isolated worker.
func (h Handler) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	_, err := h.process(b, r, w, "strip")
	return err
}

// Verify accepts only byte-identical deterministic rebuilds.
func (h Handler) Verify(b *format.Budget, r io.Reader) error {
	_, err := h.process(b, r, nil, "verify")
	return err
}

// Edit updates explicit XMP properties, retaining other metadata.
func (h Handler) Edit(b *format.Budget, data []byte, c map[string]string) ([]byte, error) {
	var out bytes.Buffer
	if err := h.run(b, data, &out, "set", c); err != nil {
		return nil, err
	}
	return out.Bytes(), h.validate(out.Bytes())
}

// nextBox applies the same length checks to nested and top-level boxes.
func nextBox(data []byte) (string, []byte, []byte, error) {
	if len(data) < 8 {
		return "", nil, nil, invalid("short box")
	}
	size := uint64(binary.BigEndian.Uint32(data))
	name := string(data[4:8])
	header := uint64(8)
	switch size {
	case 0:
		size = uint64(len(data))
	case 1:
		if len(data) < 16 {
			return "", nil, nil, invalid("short extended box")
		}
		size = binary.BigEndian.Uint64(data[8:])
		header = 16
	}
	if size < header || size > uint64(len(data)) {
		return "", nil, nil, invalid("box exceeds file")
	}

	return name, data[header:size], data[size:], nil
}
