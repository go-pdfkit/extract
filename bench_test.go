package extract

import (
	"context"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// BenchmarkRuns reads a page of 100 lines, each a TJ of four strings: what a
// page costs without glyphs.
func BenchmarkRuns(b *testing.B) {
	d := benchPage()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Runs(d, 1); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRunsWithGlyphs reads the same page asking for its glyphs.
func BenchmarkRunsWithGlyphs(b *testing.B) {
	d := benchPage()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := RunsWith(context.Background(), d, 1, Options{Glyphs: true}); err != nil {
			b.Fatal(err)
		}
	}
}

func benchPage() *reader.Document {
	line := "[(The quick brown ) -20 (fox jumps over ) 10 (the lazy ) -15 (dog.)] TJ T* "
	return pageWith(&testing.T{}, "BT /F1 10 Tf 12 TL 10 190 Td "+strings.Repeat(line, 100)+"ET", nil)
}
