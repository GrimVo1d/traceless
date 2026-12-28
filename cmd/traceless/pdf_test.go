package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPDFCleanup(t *testing.T) {
	ctx := t.Context()
	data, err := os.ReadFile("../../internal/format/pdf/testdata/metadata.pdf")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "report.pdf")
	dst := filepath.Join(dir, "report.clean.pdf")
	if err = os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if runStrip(ctx, []string{"--rasterize", "--inplace", src}) == exitOK {
		t.Fatal("allowed destructive rendering")
	}
	if runVerify(ctx, []string{src}) == exitOK {
		t.Fatal("verified original")
	}
	if runStrip(ctx, []string{src}) != exitOK || runVerify(ctx, []string{dst}) != exitOK {
		t.Fatal("cleanup failed")
	}
	if runStrip(ctx, []string{src}) == exitOK {
		t.Fatal("overwrote existing output")
	}
	original, err := os.ReadFile(src)
	if err != nil || !bytes.Equal(original, data) {
		t.Fatal("changed input", err)
	}
}
