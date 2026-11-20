package zip

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"

	"traceless/internal/format"
)

// fixedPart stands in for a package part with no file magic.
type fixedPart struct{}

func (fixedPart) Name() string      { return "package part" }
func (fixedPart) Match([]byte) bool { return false }
func (fixedPart) Inspect(_ *format.Budget, r io.Reader) ([]format.Field, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(b, []byte("<x/>")) {
		return nil, nil
	}
	return []format.Field{{Name: "Private attribute", Value: "secret"}}, nil
}
func (fixedPart) Strip(_ *format.Budget, r io.Reader, w io.Writer) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, []byte("<x secret/>")) && !bytes.Equal(b, []byte("<x/>")) {
		return format.ErrUnsupported
	}
	_, err = w.Write([]byte("<x/>"))
	return err
}
func (fixedPart) Verify(_ *format.Budget, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, []byte("<x/>")) {
		return format.ErrMetadataRemains
	}
	return nil
}

type testParts struct{ seen bool }

func (p *testParts) Resolve(name string, header []byte) (format.Handler, bool, error) {
	if name != "[Content_Types].xml" || !bytes.HasPrefix(header, []byte("<x")) {
		return nil, true, nil
	}
	p.seen = true
	return fixedPart{}, true, nil
}

func (p *testParts) Finish() error {
	if !p.seen {
		return format.ErrUnsupported
	}
	return nil
}
func (p *testParts) Close() {}

type rejectParts struct{}

func (rejectParts) Resolve(string, []byte) (format.Handler, bool, error) { return nil, true, nil }
func (rejectParts) Finish() error                                        { return nil }
func (rejectParts) Close()                                               {}

type unresolvedParts struct{}

func (unresolvedParts) Resolve(string, []byte) (format.Handler, bool, error) {
	return nil, false, nil
}
func (unresolvedParts) Finish() error { return nil }
func (unresolvedParts) Close()        {}

func TestResolvePackagePart(t *testing.T) {
	in := rawZIP("", rawEntry{name: "[Content_Types].xml", data: []byte("<x secret/>")})
	h := Handler{Parts: func(*format.Budget) PartPolicy { return &testParts{} }}
	if err := (Handler{}).Strip(budget(), bytes.NewReader(in), io.Discard); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("ordinary ZIP Strip = %v, want ErrUnsupported", err)
	}
	fields, err := h.Inspect(budget(), bytes.NewReader(in))
	if err != nil || len(fields) == 0 {
		t.Fatalf("Inspect = %v, %v", fields, err)
	}
	out := stripWith(t, h, in)
	if got := entries(t, out)["[Content_Types].xml"]; !bytes.Equal(got, []byte("<x/>")) {
		t.Errorf("clean part = %q", got)
	}
	if err := h.Verify(budget(), bytes.NewReader(in)); !errors.Is(err, format.ErrMetadataRemains) {
		t.Errorf("Verify of input = %v, want ErrMetadataRemains", err)
	}
	if err := h.Verify(budget(), bytes.NewReader(out)); err != nil {
		t.Errorf("Verify of output: %v", err)
	}
	if again := stripWith(t, h, out); !bytes.Equal(again, out) {
		t.Error("Strip is not idempotent")
	}
}

func TestResolveRefusesUnknownOrEmptyPart(t *testing.T) {
	h := Handler{Parts: func(*format.Budget) PartPolicy { return rejectParts{} }}
	for _, data := range [][]byte{nil, []byte("<Types/>")} {
		in := rawZIP("", rawEntry{name: "[Content_Types].xml", data: data})
		if err := h.Strip(budget(), bytes.NewReader(in), io.Discard); !errors.Is(err, format.ErrUnsupported) {
			t.Errorf("Strip with %d part bytes = %v, want ErrUnsupported", len(data), err)
		}
	}
}

func TestUnresolvedEmptyPartFailsClosed(t *testing.T) {
	in := rawZIP("", rawEntry{name: "unknown", data: nil})
	h := Handler{Parts: func(*format.Budget) PartPolicy { return unresolvedParts{} }}
	if err := h.Strip(budget(), bytes.NewReader(in), io.Discard); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("Strip = %v, want ErrUnsupported", err)
	}
	if err := h.Verify(budget(), bytes.NewReader(in)); err == nil {
		t.Error("Verify accepted an unresolved empty part")
	}
	fields, err := h.Inspect(budget(), bytes.NewReader(in))
	if err != nil || len(fields) == 0 {
		t.Errorf("Inspect = %v, %v, want an unknown-entry finding", fields, err)
	}
	if err := (Handler{}).Strip(budget(), bytes.NewReader(in), io.Discard); err != nil {
		t.Errorf("ordinary ZIP Strip no longer accepts empty files: %v", err)
	}
}

func TestPartPolicyRefusesDirectoryEntry(t *testing.T) {
	in := rawZIP("", rawEntry{name: "private-note/"})
	h := Handler{Parts: func(*format.Budget) PartPolicy { return unresolvedParts{} }}
	for _, run := range []func() error{
		func() error { _, err := h.Inspect(budget(), bytes.NewReader(in)); return err },
		func() error { return h.Strip(budget(), bytes.NewReader(in), io.Discard) },
		func() error { return h.Verify(budget(), bytes.NewReader(in)) },
	} {
		if err := run(); !errors.Is(err, format.ErrUnsupported) {
			t.Errorf("package directory = %v, want ErrUnsupported", err)
		}
	}
}

func TestPartPolicyFinish(t *testing.T) {
	in := rawZIP("")
	h := Handler{Parts: func(*format.Budget) PartPolicy { return &testParts{} }}
	if err := h.Strip(budget(), bytes.NewReader(in), io.Discard); !errors.Is(err, format.ErrUnsupported) {
		t.Errorf("Strip without required part = %v, want ErrUnsupported", err)
	}
}

type latePartPolicy struct{ sawLast bool }

func (p *latePartPolicy) Resolve(name string, _ []byte) (format.Handler, bool, error) {
	if name == "last.xml" {
		p.sawLast = true
	}
	return fixedPart{}, true, nil
}

func (p *latePartPolicy) Finish() error {
	if !p.sawLast {
		return format.ErrMalformed
	}
	return nil
}
func (*latePartPolicy) Close() {}

func TestPartPolicyInspectsAfterReportFills(t *testing.T) {
	entries := make([]rawEntry, format.MaxFields+1)
	for i := range entries {
		entries[i] = rawEntry{name: fmt.Sprintf("part%03d.xml", i), data: []byte("<x secret/>")}
	}
	entries[len(entries)-1].name = "last.xml"
	p := &latePartPolicy{}
	h := Handler{Parts: func(*format.Budget) PartPolicy { return p }}
	fields, err := h.Inspect(budget(), bytes.NewReader(rawZIP("", entries...)))
	if err != nil {
		t.Fatal(err)
	}
	if !p.sawLast || len(fields) != format.MaxFields+1 {
		t.Errorf("late part inspected = %t, fields = %d", p.sawLast, len(fields))
	}
}
