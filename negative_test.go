package extract

import (
	"testing"

	"github.com/go-pdfkit/reader"
)

// A negative size is how some producers write text under a matrix turned half
// way round: the two cancel and the page reads upright. Sizes, spaces and
// widths come out negative, and no threshold may follow them below zero.
func TestTextAtANegativeSize(t *testing.T) {
	for name, c := range map[string]struct{ content, want string }{
		// The wants are what pdftotext prints for the same operators.
		"touching":        {"BT /S2 -10 Tf -1 0 0 -1 20 100 Tm (a) Tj -5 0 Td (b) Tj ET", "ab"},
		"a word gap":      {"BT /S2 -10 Tf -1 0 0 -1 20 100 Tm (ab) Tj -12.5 0 Td (ab) Tj ET", "ab ab"},
		"runs end to end": {"BT /S2 -10 Tf -1 0 0 -1 20 100 Tm (ab) Tj -10 0 Td (ab) Tj ET", "abab"},
		// A negative size under an upright matrix turns the text upside down and
		// the pen moves left. Like any text turned that way it reads left to
		// right on the page here (pdftotext follows the pen instead), but it is
		// not broken apart.
		"mirrored":             {"BT /S2 -10 Tf 100 100 Td (a) Tj -5 0 Td (b) Tj ET", "ba"},
		"mirrored, uneven":     {"BT /S2 -10 Tf 100 100 Td (abab) Tj -20 0 Td (a) Tj ET", "aabab"},
		"a negative Tz":        {"BT /S2 10 Tf -100 Tz -1 0 0 1 20 100 Tm (a) Tj -5 0 Td (b) Tj ET", "ab"},
		"lines a little apart": {"BT /S2 -10 Tf -1 0 0 -1 20 100 Tm (a) Tj -5 2 Td (b) Tj ET", "ab"},
	} {
		got, err := Text(pageWith(t, c.content, spaceFonts), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A width can also be negative because the font gives a glyph a negative
// advance. Nothing is mirrored then: the glyph is still drawn to the right of
// where the pen stood, so the space before it is measured up to there.
func TestASpaceBeforeAGlyphThatStepsBack(t *testing.T) {
	const content = "BT /S9 10 Tf 20 100 Td (a) Tj 8.4 0 Td (b) Tj ET"
	got, err := Text(pageWith(t, content, steppingBack), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got != "a b" {
		t.Errorf("%q, want %q", got, "a b")
	}
}

// steppingBack adds a font whose "b" moves the pen back by a quarter of an em.
func steppingBack(w *reader.Writer, res reader.Dict) {
	res["Font"].(reader.Dict)["S9"] = w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"),
		"BaseFont": reader.Name("Helvetica"), "Encoding": reader.Name("WinAnsiEncoding"),
		"FirstChar": reader.Integer(97), "LastChar": reader.Integer(98),
		"Widths": reader.Array{reader.Integer(500), reader.Integer(-250)}})
}

// A glyph that steps back is measured the same way on mirrored text: each of
// these pages is seen from behind, and reads as it would from the front.
func TestAGlyphThatStepsBackInMirroredText(t *testing.T) {
	for _, c := range []struct{ name, content, want string }{
		{"negative size, turned back by the matrix", "BT /S9 -10 Tf -1 0 0 1 20 100 Tm (a) Tj -8.4 0 Td (b) Tj -3 0 Td (a) Tj ET", "a b a"},
		{"negative Tz, turned back by the matrix", "BT /S9 10 Tf -100 Tz -1 0 0 1 20 100 Tm (a) Tj -8.4 0 Td (b) Tj -3 0 Td (a) Tj ET", "a b a"},
		{"negative size", "BT /S9 -10 Tf 100 100 Td (a) Tj -8.4 0 Td (b) Tj ET", "b a"},
	} {
		got, err := Text(pageWith(t, c.content, steppingBack), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A negative advance for code 32 is no column threshold, as before mirrored
// text was measured; a mirrored run's advance is one.
func TestTheColumnThresholdOfANegativeSpace(t *testing.T) {
	for _, c := range []struct {
		name string
		run  Run
		want float64
	}{
		{"a font whose space steps back", Run{Size: 10, columnSpace: -5}, 2.5},
		{"mirrored", Run{Size: -10, columnSpace: -5, mirrored: true}, 5},
		{"mirrored, a space that steps back", Run{Size: -10, columnSpace: 5, mirrored: true}, 2.5},
	} {
		if got := minGap([]Run{c.run}, 1); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The column threshold has the same sign to lose: below zero it fell back to
// two points, and every word gap became a column.
func TestColumnsAtANegativeSize(t *testing.T) {
	row := func(y, step string) string {
		return "BT /S2 -10 Tf -1 0 0 -1 20 " + y + " Tm (ab) Tj " + step + " 0 Td (ab) Tj ET\n"
	}
	words := pageWith(t, row("150", "-12.5")+row("130", "-12.5"), spaceFonts)
	if tables, err := Tables(words, 1); err != nil || len(tables) != 0 {
		t.Errorf("word gaps: %+v, %v", tables, err)
	}
	// Rows six sizes apart are not one table.
	apart := pageWith(t, row("150", "-60")+row("90", "-60"), spaceFonts)
	if tables, err := Tables(apart, 1); err != nil || len(tables) != 0 {
		t.Errorf("rows far apart: %+v, %v", tables, err)
	}
	// The line under them is drawn across the boundary, so it is not a row.
	columns := pageWith(t, row("150", "-60")+row("130", "-60")+
		"BT /S2 -10 Tf -1 0 0 -1 20 110 Tm (abababababababab) Tj ET", spaceFonts)
	tables, err := Tables(columns, 1)
	if err != nil || len(tables) != 1 {
		t.Fatalf("columns: %+v, %v", tables, err)
	}
	// From the first glyph to the last, one size above the upper baseline.
	if got := tables[0]; got.X != 20 || got.Width != 70 || got.Y != 130 || got.Height != 30 {
		t.Errorf("box = %v %v %v %v", got.X, got.Y, got.Width, got.Height)
	}
}
