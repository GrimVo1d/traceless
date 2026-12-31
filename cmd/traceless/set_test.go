package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"traceless/internal/core"
	"traceless/internal/format"
)

func TestSetFormats(t *testing.T) {
	for _, tc := range []struct{ file, key, field string }{
		{"png/testdata/metadata.png", "author", "iTXt Author"},
		{"jpeg/testdata/metadata.jpg", "author", "IPTC By-line"},
		{"office/testdata/metadata.xlsx", "author", "Core property: creator"},
		{"office/testdata/metadata.docx", "author", "Core property: creator"},
		{"office/testdata/clean.docx", "author", "Core property: creator"},
		{"office/testdata/office-deck.pptx", "author", "Core property: creator"},
		{"pdf/testdata/metadata.pdf", "author", "Author"},
		{"zip/testdata/metadata.zip", "comment", "Archive comment"},
	} {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			src := filepath.Join("../../internal/format", tc.file)
			original, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
			const val = "Ёж & Test"
			ctx := context.Background()
			set := func(args ...string) int { return runSet(ctx, args, strings.NewReader("")) }
			if set("-o", first, "--"+tc.key, val, src) != exitOK {
				t.Fatal("set failed")
			}
			if set("-o", first, "--"+tc.key, "Other", src) == exitOK {
				t.Fatal("overwrote existing output")
			}
			check := func(path string, present bool) {
				_, fields, err := core.InspectFile(ctx, format.DefaultLimits, path)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, f := range fields {
					if f.Name == tc.field {
						found = true
						if f.Value != val {
							t.Error(f)
						}
					}
				}
				if found != present {
					t.Errorf("presence of %s: %v", tc.field, found)
				}
			}
			check(first, true)
			if set("-o", second, "--clear-empty", "--"+tc.key+"=", first) != exitOK {
				t.Fatal("clear failed")
			}
			check(second, false)
			current, err := os.ReadFile(src)
			if err != nil || !bytes.Equal(original, current) {
				t.Fatal("source changed")
			}
		})
	}
}

func TestSetPrompt(t *testing.T) {
	src := "../../internal/format/pdf/testdata/metadata.pdf"
	for _, clear := range []bool{true, false} {
		dst := filepath.Join(t.TempDir(), "out")
		args := []string{"-o", dst, src}
		if clear {
			args = append([]string{"--clear-empty"}, args...)
		}
		ctx := context.Background()
		if runSet(ctx, args, strings.NewReader("\nNew title\n\n\n")) != exitOK {
			t.Fatal("set")
		}
		_, fields, err := core.InspectFile(ctx, format.DefaultLimits, dst)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, f := range fields {
			m[f.Name] = f.Value
		}
		if m["Title"] != "New title" || m["Producer"] != "Test" || (m["Author"] == "Example Author") == clear {
			t.Fatal(m)
		}
	}
}
