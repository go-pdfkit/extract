package extract

import (
	"math"
	"testing"

	"github.com/go-pdfkit/reader"
)

// spaceFonts adds the fonts the word-break tests write with.
//
//	S1  a simple font whose space is 278
//	S2  a simple font whose widths begin past the space
//	S3  a simple font whose space has no width
//	C1  a composite font with a space, code 3, of 278
//	C2  a composite font with a /ToUnicode map and no space in it
//	C3  a composite font with no /ToUnicode map
//
// Every composite font has a /DW of a whole em, which is what a code with no
// width in /W advances by.
func spaceFonts(w *reader.Writer, res reader.Dict) {
	fontsOf := res["Font"].(reader.Dict)
	simple := func(first int, widths ...reader.Object) reader.Object {
		return w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type1"),
			"BaseFont": reader.Name("Helvetica"), "Encoding": reader.Name("WinAnsiEncoding"),
			"FirstChar": reader.Integer(first), "LastChar": reader.Integer(first + len(widths) - 1),
			"Widths": reader.Array(widths)})
	}
	composite := func(cmap string, widths reader.Array) reader.Object {
		kid := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("CIDFontType2"),
			"DW": reader.Integer(1000), "W": widths})
		d := reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("Type0"),
			"Encoding": reader.Name("Identity-H"), "DescendantFonts": reader.Array{kid}}
		if cmap != "" {
			d["ToUnicode"] = w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte(cmap)})
		}
		return w.Add(d)
	}
	half := reader.Array{reader.Integer(1), reader.Array{
		reader.Integer(500), reader.Integer(500), reader.Integer(278)}}
	fontsOf["S1"] = simple(32, reader.Integer(278))
	fontsOf["S2"] = simple(97, reader.Integer(500), reader.Integer(500))
	fontsOf["S3"] = simple(32, reader.Integer(0))
	fontsOf["C1"] = composite("beginbfchar <0001> <0061> <0002> <0062> <0003> <0020> endbfchar", half)
	fontsOf["C2"] = composite("beginbfchar <0001> <0061> <0002> <0062> endbfchar", half)
	fontsOf["C3"] = composite("", half)
}

// A space is as wide as the font says its space is, and a third of the size
// where the font says nothing, never the width it gives a code it does not list.
func TestHowWideASpaceIs(t *testing.T) {
	for _, c := range []struct {
		font, show string
		want       float64
	}{
		{"S1", "(a)", 2.78},
		{"S2", "(a)", 10.0 / 3},
		{"S3", "(a)", 10.0 / 3},
		{"C1", "<0001>", 2.78},
		{"C2", "<0001>", 10.0 / 3},
		{"C3", "<0001>", 10.0 / 3},
		// Tz narrows the space with everything else, stated or assumed.
		{"S1", "50 Tz (a)", 1.39},
		{"C2", "50 Tz <0001>", 5.0 / 3},
	} {
		// Turned on its side, a space is the same length along the line.
		d := pageWith(t, "BT /"+c.font+" 10 Tf 0 1 -1 0 100 20 Tm "+c.show+" Tj ET", spaceFonts)
		runs, err := Runs(d, 1)
		if err != nil || len(runs) != 1 {
			t.Fatalf("%s: %d runs, %v", c.font, len(runs), err)
		}
		if math.Abs(runs[0].Space-c.want) > 1e-9 {
			t.Errorf("%s: Space = %v, want %v", c.font, runs[0].Space, c.want)
		}
	}
}

// Columns are still counted in the advance of code 32: a word gap of a quarter
// of the size, over and over down a list, is not a table.
func TestWordGapsAreNotColumns(t *testing.T) {
	d := pageWith(t, "BT /C2 10 Tf 20 150 Td <0001> Tj 12 0 Td <0002> Tj ET\n"+
		"BT /C2 10 Tf 20 130 Td <0001> Tj 12 0 Td <0002> Tj ET", spaceFonts)
	if tables, err := Tables(d, 1); err != nil || len(tables) != 0 {
		t.Errorf("%+v, %v", tables, err)
	}
}

// A producer that positions every word itself leaves no space in the file, only
// a gap, and the gap is a quarter of the size or so (go-pdfkit/extract#28).
func TestWordsPositionedOneByOne(t *testing.T) {
	for name, c := range map[string]struct{ content, want string }{
		// "ab" is 10 wide at size 10, so the next word starts 2.5 past it.
		"composite, no space in the map": {"BT /C2 10 Tf 20 100 Td <00010002> Tj 12.5 0 Td <00010002> Tj ET", "ab ab"},
		"simple, widths past the space":  {"BT /S2 10 Tf 20 100 Td (ab) Tj 11 0 Td (ab) Tj ET", "ab ab"},
		// Inside a word nothing is a space: a kern, and tracking through Tc.
		"kerned":       {"BT /C2 10 Tf 20 100 Td [<0001> -50 <0002>] TJ ET", "ab"},
		"kerned apart": {"BT /C2 10 Tf 20 100 Td <0001> Tj 5.5 0 Td <0002> Tj ET", "ab"},
		"tracked":      {"BT /C2 10 Tf 0.5 Tc 20 100 Td <0001> Tj <0002> Tj ET", "ab"},
	} {
		got, err := Text(pageWith(t, c.content, spaceFonts), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: the page says %q, want %q", name, got, c.want)
		}
	}
}
