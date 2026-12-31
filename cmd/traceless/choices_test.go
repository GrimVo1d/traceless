package main

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"traceless/internal/format/office"
)

func TestPromptHidden(t *testing.T) {
	var output bytes.Buffer
	got, err := promptChoice(bufio.NewReader(strings.NewReader("\nmaybe\nno\n")), &output, "report.docx", "Delete hidden text?")
	if err != nil || got != office.Keep || strings.Count(output.String(), "[yes/no]") != 3 {
		t.Fatalf("prompt = %v, %v, %q", got, err, output.String())
	}
}

func TestReviewChoicesCLI(t *testing.T) {
	src, err := os.ReadFile("../../internal/format/office/testdata/review.docx")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "review.docx")
	if err := os.WriteFile(path, src, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ suffix, comments, revisions, hidden string }{
		{"partial", "keep", "accept", "delete"},
		{"clean", "delete", "accept", "delete"},
	} {
		flags := []string{"-comments", tt.comments, "-revisions", tt.revisions, "-hidden", tt.hidden}
		if code := run(append(append([]string{"strip"}, flags...), path)); code != exitOK {
			t.Fatalf("strip %s: %d", tt.suffix, code)
		}
		dst := filepath.Join(dir, "review."+tt.suffix+".docx")
		if code := run(append(append([]string{"verify"}, flags...), dst)); code != exitOK {
			t.Fatalf("verify %s: %d", tt.suffix, code)
		}
	}
}

func TestPresentationChoicesCLI(t *testing.T) {
	src, e := os.ReadFile("../../internal/format/office/testdata/office-review.pptx")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "review.pptx")
	if e = os.WriteFile(path, src, 0600); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ choice, suffix string }{{"keep", "partial"}, {"delete", "clean"}} {
		flags := []string{"-notes", tc.choice, "-hidden", tc.choice, "-comments", tc.choice}
		if code := run(append(append([]string{"strip"}, flags...), path)); code != exitOK {
			t.Fatalf("strip %s: %d", tc.choice, code)
		}
		dst := filepath.Join(dir, "review."+tc.suffix+".pptx")
		if code := run(append(append([]string{"verify"}, flags...), dst)); code != exitOK {
			t.Fatalf("verify %s: %d", tc.choice, code)
		}
	}
}

func TestWorkbookChoicesCLI(t *testing.T) {
	src, err := os.ReadFile("../../internal/format/office/testdata/advanced.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "test.xlsx")
	if err = os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ choice, suffix string }{{"delete", "clean"}, {"keep", "partial"}} {
		flags := []string{"-links", tc.choice, "-comments", tc.choice, "-hidden", tc.choice}
		if run(append(append([]string{"strip"}, flags...), path)) != exitOK {
			t.Fatal(tc)
		}
		dst := filepath.Join(dir, "test."+tc.suffix+".xlsx")
		if run(append(append([]string{"verify"}, flags...), dst)) != exitOK {
			t.Fatal(tc)
		}
	}
}
