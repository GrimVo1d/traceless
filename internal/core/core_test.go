package core

import (
	stdzip "archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"traceless/internal/format"
	"traceless/internal/format/png"
)

const fixture = "../format/png/testdata/metadata.png"

// copyFixture copies the fixture into dir and returns its path.
func copyFixture(t *testing.T, dir string, perm os.FileMode) string {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
	return path
}

// assertOnly fails unless dir holds exactly the named entries.
func assertOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != len(names) {
		t.Fatalf("directory holds %v, want %v", got, names)
	}
	for i := range names {
		if got[i] != names[i] {
			t.Fatalf("directory holds %v, want %v", got, names)
		}
	}
}

func TestStripFile(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.png")
	if _, err := StripFile(context.Background(), format.DefaultLimits, fixture, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyFile(context.Background(), format.DefaultLimits, dst); err != nil {
		t.Errorf("VerifyFile: %v", err)
	}
	if _, err := VerifyFile(context.Background(), format.DefaultLimits, fixture); !errors.Is(err, format.ErrMetadataRemains) {
		t.Errorf("VerifyFile(context.Background(), format.DefaultLimits, fixture) = %v, want ErrMetadataRemains", err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("new file mode %v, want 0600", info.Mode().Perm())
	}
	assertOnly(t, dir, "clean.png")
}

// Archive entries are cleaned with core's own handlers, and the depth limit
// covers archives inside archives.
func TestStripArchive(t *testing.T) {
	const archive = "../format/zip/testdata/metadata.zip"
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.zip")
	h, err := StripFile(context.Background(), format.DefaultLimits, archive, dst)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name() != "ZIP" {
		t.Errorf("handler %s, want ZIP", h.Name())
	}
	if _, fields, err := InspectFile(context.Background(), format.DefaultLimits, dst); err != nil || len(fields) != 0 {
		t.Errorf("InspectFile = %v, %v; want no fields", fields, err)
	}
	_, fields, err := InspectFile(context.Background(), format.DefaultLimits, archive)
	if err != nil {
		t.Fatal(err)
	}
	var nested bool
	for _, f := range fields {
		nested = nested || strings.HasPrefix(f.Name, "photo.png: ")
	}
	if !nested {
		t.Errorf("InspectFile reports nothing from inside photo.png: %v", fields)
	}

	l := format.DefaultLimits
	l.Depth = 0 // the archive itself, but not the images in it
	if _, err := StripFile(context.Background(), l, archive, filepath.Join(dir, "out.zip")); !errors.Is(err, format.ErrLimit) {
		t.Errorf("StripFile with depth 0 = %v, want ErrLimit", err)
	}
	assertOnly(t, dir, "clean.zip")
}

func TestDOCXWithManifestLast(t *testing.T) {
	src, err := stdzip.OpenReader("../format/office/testdata/metadata.docx")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "input")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := stdzip.NewWriter(f)
	for i := range src.File {
		if err := z.Copy(src.File[(i+1)%len(src.File)]); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, limits := context.Background(), format.DefaultLimits
	h, fields, err := InspectFile(ctx, limits, path)
	if err != nil || h.Name() != "DOCX" || len(fields) == 0 {
		t.Fatalf("inspect: %v, %v, %v", h, fields, err)
	}
	if _, err := VerifyFile(ctx, limits, path); !errors.Is(err, format.ErrMetadataRemains) {
		t.Fatalf("verify: %v", err)
	}
	dst := filepath.Join(dir, "output")
	if _, err := StripFile(ctx, limits, path, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../format/office/testdata/clean.docx")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("archive order changed the stripped document")
	}
}

func TestStripSimpleDOCX(t *testing.T) {
	const fixture = "../format/office/testdata/metadata.docx"
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.docx")
	h, err := StripFile(context.Background(), format.DefaultLimits, fixture, dst)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name() != "DOCX" {
		t.Errorf("detected %s, want DOCX", h.Name())
	}
	if _, err := VerifyFile(context.Background(), format.DefaultLimits, dst); err != nil {
		t.Errorf("VerifyFile stripped DOCX: %v", err)
	}
	if _, err := VerifyFile(context.Background(), format.DefaultLimits, fixture); !errors.Is(err, format.ErrMetadataRemains) {
		t.Errorf("VerifyFile metadata DOCX = %v, want ErrMetadataRemains", err)
	}
	assertOnly(t, dir, "clean.docx")
}

func TestStripFileNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.png")
	if err := os.WriteFile(dst, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := StripFile(context.Background(), format.DefaultLimits, fixture, dst); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("StripFile = %v, want ErrExist", err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "keep me" {
		t.Error("existing file was changed")
	}
	assertOnly(t, dir, "clean.png")
}

func TestStripInPlace(t *testing.T) {
	dir := t.TempDir()
	path := copyFixture(t, dir, 0o640)
	if _, err := StripInPlace(context.Background(), format.DefaultLimits, path); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyFile(context.Background(), format.DefaultLimits, path); err != nil {
		t.Errorf("VerifyFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", info.Mode().Perm())
	}
	assertOnly(t, dir, "photo.png")
}

func TestStripInPlaceRefusesHardLinks(t *testing.T) {
	dir := t.TempDir()
	path := copyFixture(t, dir, 0o644)
	if err := os.Link(path, filepath.Join(dir, "other.png")); err != nil {
		t.Skip("hard links not supported:", err)
	}
	if _, err := StripInPlace(context.Background(), format.DefaultLimits, path); !errors.Is(err, ErrHardLinked) {
		t.Errorf("StripInPlace = %v, want ErrHardLinked", err)
	}
}

func TestPublishWithoutHardLinks(t *testing.T) {
	link = func(string, string) error { return errors.ErrUnsupported }
	t.Cleanup(func() { link = os.Link })
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.png")
	if _, err := StripFile(context.Background(), format.DefaultLimits, fixture, dst); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("unexpected publication result: %v", err)
	}
	assertOnly(t, dir)
}

func TestConcurrentDestinationPreserved(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "clean.png")
	link = func(src, path string) error {
		if err := os.WriteFile(path, []byte("other writer"), 0600); err != nil {
			t.Fatal(err)
		}
		return os.Link(src, path)
	}
	t.Cleanup(func() { link = os.Link })
	if _, err := StripFile(context.Background(), format.DefaultLimits, fixture, dst); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("publish: %v", err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "other writer" {
		t.Fatalf("destination: %q %v", got, err)
	}
	assertOnly(t, dir, "clean.png")
}

// A failed strip must leave neither the destination nor temporary files.
func TestStripFileFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "broken.png")
	if err := os.WriteFile(src, []byte("\x89PNG\r\n\x1a\ntruncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := StripFile(context.Background(), format.DefaultLimits, src, filepath.Join(dir, "out.png")); !errors.Is(err, format.ErrMalformed) {
		t.Fatalf("StripFile = %v, want ErrMalformed", err)
	}
	assertOnly(t, dir, "broken.png")
}

// Strip and the check of its output spend one budget, and the output counts
// against it.
func TestStripFileBudget(t *testing.T) {
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	// The least work Strip alone needs; the check needs as much again.
	work := int64(1)
	for ; work < 1<<20; work++ {
		err := (png.Handler{}).Strip(format.NewBudget(context.Background(), format.Limits{Memory: 64 << 20, Decompressed: 1 << 30, Work: work}), bytes.NewReader(data), io.Discard)
		if err == nil {
			break
		}
		if !errors.Is(err, format.ErrLimit) {
			t.Fatal(err)
		}
	}
	for name, l := range map[string]format.Limits{
		"work":   {Memory: 64 << 20, Decompressed: 1 << 30, Work: work, Output: 1 << 30},
		"output": {Memory: 64 << 20, Decompressed: 1 << 30, Work: 1 << 30, Output: 100},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := StripFile(context.Background(), l, fixture, filepath.Join(dir, "out.png")); !errors.Is(err, format.ErrLimit) {
				t.Fatalf("StripFile = %v, want ErrLimit", err)
			}
			assertOnly(t, dir)
		})
	}
}

func TestStripFileCancelled(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := StripFile(ctx, format.DefaultLimits, fixture, filepath.Join(dir, "out.png")); !errors.Is(err, context.Canceled) {
		t.Fatalf("StripFile = %v, want context.Canceled", err)
	}
	assertOnly(t, dir)
}

func TestUnknownFormatFailsClosed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(src, []byte("author: Jane Doe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := StripFile(context.Background(), format.DefaultLimits, src, filepath.Join(dir, "out.txt")); !errors.Is(err, format.ErrUnknownFormat) {
		t.Errorf("StripFile = %v, want ErrUnknownFormat", err)
	}
	if _, _, err := InspectFile(context.Background(), format.DefaultLimits, src); !errors.Is(err, format.ErrUnknownFormat) {
		t.Errorf("InspectFile = %v, want ErrUnknownFormat", err)
	}
}

func TestRefusesNonRegularFiles(t *testing.T) {
	if _, _, err := InspectFile(context.Background(), format.DefaultLimits, t.TempDir()); err == nil {
		t.Error("InspectFile accepted a directory")
	}
}

func TestDecisionRefusesReplacedInput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "document.docx")
	copyToSource := func(name string) {
		data, err := os.ReadFile("../format/office/testdata/" + name + ".docx")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	copyToSource("metadata")
	ctx, limits := context.Background(), format.DefaultLimits
	var options FileOptions
	if _, _, err := options.InspectForDecision(ctx, limits, src); err != nil {
		t.Fatal(err)
	}
	copyToSource("clean")
	if _, err := options.StripFile(ctx, limits, src, filepath.Join(dir, "out.docx")); !errors.Is(err, errInputChanged) {
		t.Fatalf("strip after replacement: %v", err)
	}
	if _, err := options.VerifyFile(ctx, limits, src); !errors.Is(err, errInputChanged) {
		t.Fatalf("verify after replacement: %v", err)
	}
	assertOnly(t, dir, "document.docx")
}

func TestInspectPresentation(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "slides.bin")
	data, err := os.ReadFile("../format/office/testdata/metadata.pptx")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	h, fields, err := InspectFile(t.Context(), format.DefaultLimits, input)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name() != "PPTX" {
		t.Fatal(h.Name())
	}
	for _, want := range []format.Field{
		{Name: "Core property: creator", Value: "Fixture Author"},
		{Name: "Core property: title", Value: "Project sample"},
		{Name: "Custom property: Team", Value: "Test Group"},
		{Name: "Notes slide part", Value: "/ppt/notesSlides/notesSlide1.xml"},
	} {
		if !slices.Contains(fields, want) {
			t.Errorf("missing %v", want)
		}
	}
	output := filepath.Join(dir, "clean.pptx")
	if _, err := StripFile(t.Context(), format.DefaultLimits, input, output); !errors.Is(err, format.ErrUnsupported) {
		t.Fatalf("strip: %v", err)
	}
	if _, err := os.Stat(output); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("output: %v", err)
	}
	if _, err := VerifyFile(t.Context(), format.DefaultLimits, input); !errors.Is(err, format.ErrUnsupported) {
		t.Fatalf("verify: %v", err)
	}
}

func TestNestedOffice(t *testing.T) {
	for _, name := range []string{"office-deck.pptx", "word-report.docx", "writer-text.docx", "review.docx"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "input.zip"), filepath.Join(dir, "out.zip")
			data, err := os.ReadFile("../format/office/testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			archive := stdzip.NewWriter(&buf)
			entry, err := archive.Create("no-extension")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = entry.Write(data); err != nil {
				t.Fatal(err)
			}
			if err = archive.Close(); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(src, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, l := context.Background(), format.DefaultLimits
			if _, fields, e := InspectFile(ctx, l, src); e != nil || len(fields) == 0 {
				t.Fatalf("inspect: %v %v", fields, e)
			}
			_, err = StripFile(ctx, l, src, dst)
			if name == "review.docx" {
				if !errors.Is(err, format.ErrUnsupported) {
					t.Fatalf("missing choice accepted: %v", err)
				}
				assertOnly(t, dir, "input.zip")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = VerifyFile(ctx, l, dst); err != nil {
				t.Fatal(err)
			}
			_, fields, e := InspectFile(ctx, l, dst)
			var want []format.Field
			if name == "office-deck.pptx" {
				want = []format.Field{{Name: "no-extension: External hyperlink", Value: "https://example.org/"}}
			}
			if e != nil || !slices.Equal(fields, want) {
				t.Fatalf("clean: %v %v", fields, e)
			}
		})
	}
}

func TestNestedProbeReleasesBudget(t *testing.T) {
	limits := format.DefaultLimits
	limits.Memory = 1024
	b := format.NewBudget(t.Context(), limits)
	data, err := os.ReadFile("../format/office/testdata/writer-text.docx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = (nestedArchive{}).Inspect(b, bytes.NewReader(data)); !errors.Is(err, format.ErrLimit) || b.Held() != 0 {
		t.Fatalf("probe returned %v with %d bytes held", err, b.Held())
	}
}
