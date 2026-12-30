// Package core is the entry point every frontend (CLI, HTTP API, WASM UI)
// uses. It picks the handler for an input and wraps stripping with
// verification.
package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"traceless/internal/format"
	"traceless/internal/format/bmff"
	"traceless/internal/format/edit"
	"traceless/internal/format/jpeg"
	"traceless/internal/format/office"
	"traceless/internal/format/pdf"
	"traceless/internal/format/png"
	"traceless/internal/format/zip"
)

func archiveHandler() zip.Handler {
	return zip.Handler{Formats: func() []format.Handler {
		return []format.Handler{png.Handler{}, jpeg.Handler{}, nestedArchive{}}
	}}
}

func detectFile(b *format.Budget, br *bufio.Reader, file io.ReaderAt, size int64) (format.Handler, error) {
	h, err := format.Detect(br, []format.Handler{png.Handler{}, jpeg.Handler{}, pdf.Handler{}, bmff.Handler("HEIC"), bmff.Handler("MP4"), bmff.Handler("MOV"), office.Handler{}, archiveHandler()})
	if _, generic := h.(zip.Handler); err != nil || !generic {
		return h, err
	}
	ok, err := zip.HasOPCManifest(b, file, size)
	if err != nil {
		return nil, err
	}
	if ok {
		return office.Handler{}, nil
	}
	return h, nil
}

// ErrHardLinked means an in-place strip was refused because other hard links
// to the file would keep pointing at the original data.
var ErrHardLinked = errors.New("file has other hard links that would keep the original data")

// InspectFile detects the format of the file at path and lists its metadata.
// Every function here spends at most l, and returns an error wrapping
// format.ErrLimit if the file needs more. The CLI passes format.DefaultLimits.
func InspectFile(ctx context.Context, l format.Limits, path string) (format.Handler, []format.Field, error) {
	return inspectFile(ctx, l, path, nil)
}

// InspectForDecision binds subsequent cleanup choices to the bytes inspected.
func (o *FileOptions) InspectForDecision(ctx context.Context, l format.Limits, path string) (format.Handler, []format.Field, error) {
	digest := sha256.New()
	h, fields, err := inspectFile(ctx, l, path, digest)
	if err == nil {
		o.fingerprint = digest.Sum(nil)
	}
	return h, fields, err
}

func inspectFile(ctx context.Context, l format.Limits, path string, digest io.Writer) (format.Handler, []format.Field, error) {
	f, info, err := openRegular(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	var source io.Reader = ctxReader{ctx, f}
	if digest != nil {
		source = io.TeeReader(source, digest)
	}
	br := bufio.NewReader(source)
	b := format.NewBudget(ctx, l)
	h, err := detectFile(b, br, f, info.Size())
	if err != nil {
		return nil, nil, err
	}
	return inspectStream(b, h, br)
}

func inspectStream(b *format.Budget, h format.Handler, r io.Reader) (format.Handler, []format.Field, error) {
	if _, ok := h.(office.Handler); ok {
		return office.InspectOffice(b, r)
	}
	fields, err := h.Inspect(b, r)
	return h, fields, err
}

func stripStream(b *format.Budget, h format.Handler, r io.Reader, w io.Writer) (format.Handler, error) {
	if doc, ok := h.(office.Handler); ok {
		return doc.StripOffice(b, r, w)
	}
	return h, h.Strip(b, r, w)
}

func verifyStream(b *format.Budget, h format.Handler, r io.Reader) (format.Handler, error) {
	if doc, ok := h.(office.Handler); ok {
		return doc.VerifyOffice(b, r)
	}
	return h, h.Verify(b, r)
}

// FileOptions applies explicit cleanup choices to a single top-level document.
type FileOptions struct {
	DOCX            office.Handler
	RenderPDF       pdf.Render
	SubstituteFonts bool
	fingerprint     []byte
}

var errInputChanged = errors.New("input changed after inspection")

func (o FileOptions) reader(source io.Reader) (*bufio.Reader, func() error) {
	if o.fingerprint == nil {
		return bufio.NewReader(source), func() error { return nil }
	}
	digest := sha256.New()
	return bufio.NewReader(io.TeeReader(source, digest)), func() error {
		if !bytes.Equal(digest.Sum(nil), o.fingerprint) {
			return errInputChanged
		}
		return nil
	}
}

func (o FileOptions) handler(h format.Handler) format.Handler {
	if _, ok := h.(office.Handler); ok {
		return o.DOCX
	}
	return h
}

// VerifyFile checks that the file at path contains no metadata.
func VerifyFile(ctx context.Context, l format.Limits, path string) (format.Handler, error) {
	return (FileOptions{}).VerifyFile(ctx, l, path)
}

// VerifyFile checks the file under the supplied cleanup choices.
func (o FileOptions) VerifyFile(ctx context.Context, l format.Limits, path string) (format.Handler, error) {
	f, info, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	br, check := o.reader(ctxReader{ctx, f})
	b := format.NewBudget(ctx, l)
	h, err := detectFile(b, br, f, info.Size())
	if err != nil {
		return nil, err
	}
	h = o.handler(h)
	h, err = verifyStream(b, h, br)
	if err != nil {
		return h, err
	}
	return h, check()
}

// StripFile writes a copy of src without metadata to a new file dst, created
// with mode 0600. It never overwrites an existing dst.
//
// Output goes to a temporary file next to dst, is verified, and only then
// moved into place, so dst never holds partial or unverified output.
// Canceling ctx stops the strip and removes the temporary file.
func StripFile(ctx context.Context, l format.Limits, src, dst string) (format.Handler, error) {
	return (FileOptions{}).StripFile(ctx, l, src, dst)
}

// StripInPlace replaces path with a copy without metadata, the same way
// StripFile writes a new file. The file keeps its permission bits and must
// have no other hard links, which would keep the original data reachable.
func StripInPlace(ctx context.Context, l format.Limits, path string) (format.Handler, error) {
	return (FileOptions{}).StripInPlace(ctx, l, path)
}

// StripFile creates and verifies a copy under the supplied cleanup choices.
func (o FileOptions) StripFile(ctx context.Context, l format.Limits, src, dst string) (format.Handler, error) {
	return o.writeFile(ctx, l, src, dst, false, nil)
}

// StripInPlace replaces the input after verifying it under the same choices.
func (o FileOptions) StripInPlace(ctx context.Context, l format.Limits, path string) (format.Handler, error) {
	return o.writeFile(ctx, l, path, path, true, nil)
}

// SetFile writes a new copy with the requested changes and preserves other metadata.
func (o FileOptions) SetFile(ctx context.Context, l format.Limits, src, dst string, changes edit.Changes) (format.Handler, error) {
	if len(changes) == 0 {
		return nil, errors.New("no metadata fields selected")
	}
	return o.writeFile(ctx, l, src, dst, false, changes)
}

func (o FileOptions) writeFile(ctx context.Context, l format.Limits, src, dst string, inPlace bool, changes edit.Changes) (format.Handler, error) {
	in, info, err := openRegular(src)
	if err != nil {
		return nil, err
	}
	defer in.Close()

	perm := os.FileMode(0o600)
	if inPlace {
		// Use the file we opened rather than looking the path up again.
		if linkCount(info) > 1 {
			return nil, fmt.Errorf("%s: %w", dst, ErrHardLinked)
		}
		perm = info.Mode().Perm()
	}

	br, check := o.reader(ctxReader{ctx, in})
	b := format.NewBudget(ctx, l)
	h, err := detectFile(b, br, in, info.Size())
	if err != nil {
		return nil, err
	}

	h = o.handler(h)
	if _, media := h.(bmff.Handler); media && inPlace {
		return h, fmt.Errorf("%w: media cleanup requires a separate copy", format.ErrUnsupported)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".traceless-*")
	if err != nil {
		return h, err
	}
	keepTmp := false
	defer func() {
		if !keepTmp {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()

	// Strip and the check of its output share one budget, so the limits
	// bound the whole call.
	bw := bufio.NewWriter(b.Writer(ctxWriter{ctx, tmp}))
	switch {
	case o.SubstituteFonts:
		if _, ok := h.(pdf.Handler); !ok || inPlace || changes != nil || o.RenderPDF != nil {
			return h, format.ErrUnsupported
		}
		err = (pdf.Handler{SubstituteFonts: true}).Strip(b, br, bw)
	case o.RenderPDF != nil:
		if _, ok := h.(pdf.Handler); !ok || inPlace || changes != nil {
			return h, fmt.Errorf("%w: rasterization requires a separate PDF copy", format.ErrUnsupported)
		}
		err = pdf.Rasterize(b, br, bw, o.RenderPDF)
	case changes == nil:
		h, err = stripStream(b, h, br, bw)
	default:
		if info.Size() > edit.MaxFile {
			return h, format.ErrLimit
		}
		source := format.NewBuffer(b)
		defer source.Release()
		if _, err = io.Copy(source, io.LimitReader(br, edit.MaxFile+1)); err != nil {
			return h, err
		}
		if source.Len() > edit.MaxFile {
			return h, format.ErrLimit
		}
		h, _, err = inspectStream(b, h, bytes.NewReader(source.Bytes()))
		if err == nil {
			err = edit.Apply(b, h.Name(), bytes.NewReader(source.Bytes()), bw, changes)
		}
	}
	if err != nil {
		return h, err
	}
	if err := check(); err != nil {
		return h, err
	}
	if err := bw.Flush(); err != nil {
		return h, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return h, err
	}
	result := bufio.NewReader(ctxReader{ctx, tmp})
	if changes == nil {
		err = h.Verify(b, result)
	} else {
		_, err = h.Inspect(b, result)
	}
	if err != nil {
		return h, fmt.Errorf("verifying output: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return h, err
	}
	if err := tmp.Sync(); err != nil {
		return h, err
	}
	if err := tmp.Close(); err != nil {
		return h, err
	}
	if err := ctx.Err(); err != nil {
		return h, err
	}

	if inPlace {
		current, err := os.Lstat(dst)
		if err != nil {
			return h, err
		}
		if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
			return h, errInputChanged
		}
		if linkCount(current) > 1 {
			return h, ErrHardLinked
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return h, err
		}
		keepTmp = true
		return h, nil
	}
	// A link creates the destination atomically or leaves it untouched.
	// A check followed by rename cannot provide this guarantee on volumes
	// without hard links. Refuse publication there and remove the temporary.
	if err := link(tmp.Name(), dst); err != nil {
		return h, fmt.Errorf("cannot publish without overwriting: %w", err)
	}
	return h, nil
}

// link is os.Link, replaced in tests.
var link = os.Link

// ctxReader fails reads once ctx is canceled.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr ctxReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// ctxWriter fails writes once ctx is canceled.
type ctxWriter struct {
	ctx context.Context
	w   io.Writer
}

func (cw ctxWriter) Write(p []byte) (int, error) {
	if err := cw.ctx.Err(); err != nil {
		return 0, err
	}
	return cw.w.Write(p)
}
