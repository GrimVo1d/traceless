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
	"io/fs"
	"os"
	"path/filepath"

	"traceless/internal/format"
	"traceless/internal/format/jpeg"
	"traceless/internal/format/office"
	"traceless/internal/format/png"
	"traceless/internal/format/zip"
)

// handlers lists every supported format, tried in order during detection.
// Archives clean their entries with the same list, so it is set in init.
var handlers []format.Handler

func init() {
	handlers = []format.Handler{
		png.Handler{},
		jpeg.Handler{},
		office.Handler{},
		zip.Handler{Formats: func() []format.Handler { return handlers }},
	}
}

func detectFile(b *format.Budget, br *bufio.Reader, file *os.File, size int64) (format.Handler, error) {
	h, err := format.Detect(br, handlers)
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
	if _, ok := h.(office.Handler); ok {
		return office.InspectOffice(b, br)
	}
	fields, err := h.Inspect(b, br)
	return h, fields, err
}

// FileOptions applies explicit cleanup choices to a single top-level document.
type FileOptions struct {
	DOCX        office.Handler
	fingerprint []byte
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
	if doc, ok := h.(office.Handler); ok {
		h, err = doc.VerifyOffice(b, br)
	} else {
		err = h.Verify(b, br)
	}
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
	return o.stripFile(ctx, l, src, dst, false)
}

// StripInPlace replaces the input after verifying it under the same choices.
func (o FileOptions) StripInPlace(ctx context.Context, l format.Limits, path string) (format.Handler, error) {
	return o.stripFile(ctx, l, path, path, true)
}

func (o FileOptions) stripFile(ctx context.Context, l format.Limits, src, dst string, inPlace bool) (format.Handler, error) {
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
	if doc, ok := h.(office.Handler); ok {
		h, err = doc.StripOffice(b, br, bw)
	} else {
		err = h.Strip(b, br, bw)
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
	if err := h.Verify(b, bufio.NewReader(ctxReader{ctx, tmp})); err != nil {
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
		if o.fingerprint != nil {
			current, err := os.Lstat(dst)
			if err != nil {
				return h, err
			}
			if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
				return h, errInputChanged
			}
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return h, err
		}
		keepTmp = true
		return h, nil
	}
	renamed, err := publish(tmp.Name(), dst)
	if renamed {
		keepTmp = true
	}
	return h, err
}

// link is os.Link, replaced in tests.
var link = os.Link

// publish moves tmp to dst without ever replacing an existing dst. A hard
// link fails atomically if dst exists; the caller then removes tmp.
// Filesystems without hard links (FAT, exFAT) fall back to check-then-rename,
// which can lose a race, and report renamed so tmp is left alone.
func publish(tmp, dst string) (renamed bool, err error) {
	err = link(tmp, dst)
	if errors.Is(err, fs.ErrExist) {
		return false, fmt.Errorf("%s: %w", dst, fs.ErrExist)
	}
	if err == nil {
		return false, nil
	}
	if _, statErr := os.Lstat(dst); statErr == nil {
		return false, fmt.Errorf("%s: %w", dst, fs.ErrExist)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, err
	}
	return true, nil
}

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
