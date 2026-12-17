package core

import (
	"bufio"
	"bytes"
	"os"
	"testing"

	"traceless/internal/format"
)

// BenchmarkCleanup includes format detection and verification, without
// filesystem latency. Each iteration gets the same limits as a CLI run.
func BenchmarkCleanup(b *testing.B) {
	for _, fixturePath := range []string{
		"png/testdata/metadata.png", "jpeg/testdata/metadata.jpg", "zip/testdata/metadata.zip",
		"office/testdata/word-report.docx", "office/testdata/writer-mixed.docx", "office/testdata/office-deck.pptx",
	} {
		b.Run(fixturePath, func(b *testing.B) {
			input, err := os.ReadFile("../format/" + fixturePath)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(input)))
			for b.Loop() {
				budget := format.NewBudget(b.Context(), format.DefaultLimits)
				source := bytes.NewReader(input)
				reader := bufio.NewReader(source)
				h, err := detectFile(budget, reader, source, source.Size())
				if err != nil {
					b.Fatal(err)
				}
				var output bytes.Buffer
				h, err = stripStream(budget, h, reader, budget.Writer(&output))
				if err != nil {
					b.Fatal(err)
				}
				if err = h.Verify(budget, &output); err != nil {
					b.Fatal(err)
				}
				if budget.Held() != 0 {
					b.Fatalf("unreleased memory: %d", budget.Held())
				}
			}
		})
	}
}
