// Package edit updates explicitly selected metadata. Unlike strip, it
// intentionally preserves unrelated content and makes no cleanliness claim.
package edit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"traceless/internal/format"
	"traceless/internal/format/bmff"
	"traceless/internal/format/pdf"
)

// Changes maps lower-case field names to replacements. Empty means delete.
type Changes map[string]string

// Fields returns the editable keys for the detected container.
func Fields(kind string) []string {
	switch kind {
	case "PNG", "JPEG", "HEIC", "MP4", "MOV":
		return []string{"author", "title", "description", "keywords", "comment"}
	case "DOCX", "PPTX", "XLSX":
		return []string{"author", "title", "subject", "description", "keywords"}
	case "PDF":
		return []string{"author", "title", "subject", "keywords"}
	case "ZIP":
		return []string{"comment"}
	}
	return nil
}

const (
	// MaxFile bounds random-access editing and the size of a verified result.
	MaxFile = 32 << 20
	// maxValue keeps metadata within marker, XML and terminal display limits.
	maxValue = 1024
)

func invalid(reason string) error { return fmt.Errorf("set: %w: %s", format.ErrMalformed, reason) }
func unsupported(reason string) error {
	return fmt.Errorf("set: %w: %s", format.ErrUnsupported, reason)
}

// Apply performs the same edit twice. A result that cannot be parsed and
// reproduced by the editor must never be published.
func Apply(b *format.Budget, kind string, r io.Reader, w io.Writer, c Changes) error {
	if len(c) == 0 {
		return unsupported("no fields specified")
	}
	for k, v := range c {
		if !slices.Contains(Fields(kind), k) {
			return unsupported(kind + " does not support " + k)
		}
		if len(v) > maxValue || !utf8.ValidString(v) || strings.IndexFunc(v, func(ch rune) bool { return unicode.IsControl(ch) || ch == 0xfffe || ch == 0xffff }) >= 0 {
			return unsupported("invalid or oversized text")
		}
	}
	raw := format.NewBuffer(b)
	defer raw.Release()
	if _, err := io.Copy(raw, io.LimitReader(r, MaxFile+1)); err != nil {
		return err
	}
	if raw.Len() > MaxFile {
		return format.ErrLimit
	}
	// Reserve both rewrites, temporary XML, object indexes and compressor state.
	held := int64(8*raw.Len() + 32<<20)
	if err := b.Hold(held); err != nil {
		return err
	}
	defer b.Release(held)
	rewrite := func(data []byte) ([]byte, error) {
		if err := b.Work(int64(len(data))); err != nil {
			return nil, err
		}
		switch kind {
		case "HEIC", "MP4", "MOV":
			return bmff.Handler(kind).Edit(b, data, c)
		case "PDF":
			return pdf.Edit(b, data, c)
		case "PNG":
			return pngText(data, c)
		case "JPEG":
			return jpegText(data, c)
		case "ZIP":
			return zipComment(data, c["comment"])
		case "DOCX", "PPTX", "XLSX":
			return office(b, data, c)
		}
		return nil, unsupported("unknown file type")
	}
	data, err := rewrite(raw.Bytes())
	if err != nil {
		return err
	}
	if len(data) > MaxFile {
		return format.ErrLimit
	}
	again, err := rewrite(data)
	if err != nil {
		return err
	}
	if !bytes.Equal(again, data) {
		return unsupported("metadata update is not stable")
	}
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

var be = binary.BigEndian
var le = binary.LittleEndian

func pngText(data []byte, c Changes) ([]byte, error) {
	if len(data) < 8 {
		return nil, invalid("short PNG")
	}
	out := bytes.NewBuffer(make([]byte, 0, len(data)+8192))
	out.Write(data[:8])
	data = data[8:]
	for len(data) >= 12 {
		size := int64(be.Uint32(data))
		if size > int64(len(data)-12) {
			return nil, invalid("short PNG chunk")
		}
		chunk := data[:size+12]
		data = data[size+12:]
		switch string(chunk[4:8]) {
		case "tEXt", "zTXt", "iTXt":
			key, rest, ok := bytes.Cut(chunk[8:8+size], []byte{0})
			if !ok || len(key) > 79 {
				return nil, invalid("invalid PNG text keyword")
			}
			localized := string(chunk[4:8]) == "iTXt" && (len(rest) < 4 || rest[2] != 0 || rest[3] != 0)
			if _, replace := c[strings.ToLower(string(key))]; replace && !localized {
				continue
			}
		case "IEND":
			for _, k := range Fields("PNG") {
				if c[k] == "" {
					continue
				}
				body := []byte("iTXt" + strings.ToUpper(k[:1]) + k[1:] + "\x00\x00\x00\x00\x00" + c[k])
				length := len(body) - 4
				if length < 0 || length > 65535 {
					return nil, format.ErrLimit
				}
				out.Write(be.AppendUint32(nil, uint32(length)))
				out.Write(body)
				out.Write(be.AppendUint32(nil, crc32.ChecksumIEEE(body)))
			}
			out.Write(chunk)
			out.Write(data)
			return out.Bytes(), nil
		}
		out.Write(chunk)
	}
	return nil, invalid("missing IEND")
}

func zipComment(data []byte, value string) ([]byte, error) {
	// Locate the end record by its declared comment length. Ambiguity
	// would allow a comment to masquerade as another central directory.
	offset := -1
	for i := max(0, len(data)-65535-22); i <= len(data)-22; i++ {
		if string(data[i:i+4]) == "PK\x05\x06" && int(le.Uint16(data[i+20:])) == len(data)-i-22 {
			if offset >= 0 {
				return nil, invalid("ambiguous ZIP end record")
			}
			offset = i
		}
	}
	if offset < 0 {
		return nil, invalid("missing ZIP end record")
	}
	length := len(value)
	if length > 65535 {
		return nil, format.ErrLimit
	}
	out := append([]byte(nil), data[:offset+20]...)
	out = le.AppendUint16(out, uint16(length))
	return append(out, value...), nil
}
