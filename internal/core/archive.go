package core

import (
	"bufio"
	"bytes"
	"errors"
	"io"

	"traceless/internal/format"
	"traceless/internal/format/office"
	"traceless/internal/format/zip"
)

// nestedArchive dispatches ZIP entries by content. Unlike a top-level file,
// an entry is a stream. Only ambiguous archives need a seekable copy for
// the central-directory probe. The parent owns the depth and inflate limits.
type nestedArchive struct{ zip.Handler }

func (nestedArchive) Inspect(b *format.Budget, r io.Reader) (fields []format.Field, err error) {
	err = withArchive(b, r, func(h format.Handler, in io.Reader) error {
		_, fields, err = inspectStream(b, h, in)
		return err
	})
	return fields, err
}

func (nestedArchive) Strip(b *format.Budget, r io.Reader, w io.Writer) error {
	return withArchive(b, r, func(h format.Handler, in io.Reader) error {
		_, err := stripStream(b, h, in, w)
		return err
	})
}

func (nestedArchive) Verify(b *format.Budget, r io.Reader) error {
	return withArchive(b, r, func(h format.Handler, in io.Reader) error {
		_, err := verifyStream(b, h, in)
		return err
	})
}

func withArchive(b *format.Budget, r io.Reader, visit func(format.Handler, io.Reader) error) error {
	br := bufio.NewReader(r)
	header, err := br.Peek(format.SniffLen)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	doc := office.Handler{}
	if doc.Match(header) {
		return visit(doc, br)
	}
	data := format.NewBuffer(b)
	defer data.Release()
	if _, err := io.Copy(data, br); err != nil {
		return err
	}
	src := bytes.NewReader(data.Bytes())
	br.Reset(src)
	h, err := detectFile(b, br, src, src.Size())
	if err != nil {
		return err
	}
	return visit(h, br)
}
