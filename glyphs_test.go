package extract

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func glyphRuns(t *testing.T, d *reader.Document) []Run {
	t.Helper()
	runs, err := RunsWith(context.Background(), d, 1, Options{Glyphs: true})
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

// The advances carry the character spacing, the word spacing on a space, and
// the horizontal scaling; they are in text space, so a text matrix scales
// Width and leaves them alone.
func TestGlyphsOfASimpleFont(t *testing.T) {
	d := pageWith(t, "BT /F1 10 Tf 1 Tc 2 Tw 50 Tz 2 0 0 2 0 0 Tm "+
		"[(a b) -100 () <63>] TJ (d) Tj ET", nil)
	runs := glyphRuns(t, d)
	if len(runs) != 3 {
		t.Fatalf("%d runs", len(runs))
	}
	want := []Glyph{
		{Text: "a", Code: Span{0, 1}, Advance: 3},
		{Text: " ", Code: Span{1, 2}, Advance: 4},
		{Text: "b", Code: Span{2, 3}, Advance: 3},
	}
	if !reflect.DeepEqual(runs[0].Glyphs, want) {
		t.Errorf("glyphs = %+v", runs[0].Glyphs)
	}
	if math.Abs(runs[0].Width-20) > 1e-9 {
		t.Errorf("width = %v, want twice the advances", runs[0].Width)
	}
	// The empty string is a part that made no run, and Tj starts again at 0.
	if got := []int{runs[0].Part, runs[1].Part, runs[2].Part}; !reflect.DeepEqual(got, []int{0, 2, 0}) {
		t.Errorf("parts = %v", got)
	}
}

// With no options RunsWith is Runs, and with glyphs nothing else changes.
func TestGlyphsAreOptIn(t *testing.T) {
	d := pageWith(t, "BT /F1 10 Tf [(ab) -100 (cd)] TJ ET", nil)
	plain, err := Runs(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	none, err := RunsWith(context.Background(), d, 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plain, none) || plain[1].Glyphs != nil || plain[1].Part != 0 {
		t.Errorf("RunsWith{} = %+v, Runs = %+v", none, plain)
	}
	with := glyphRuns(t, d)
	for i := range with {
		with[i].Glyphs, with[i].Part = nil, 0
	}
	if !reflect.DeepEqual(plain, with) {
		t.Errorf("glyphs changed the runs: %+v, Runs = %+v", with, plain)
	}
}

// A composite font's codes are two bytes, an odd last byte is none, and a code
// nothing names has no text.
func TestGlyphsOfACompositeFont(t *testing.T) {
	d := pageWith(t, "BT /F2 10 Tf <000100020A> Tj ET", func(w *reader.Writer, res reader.Dict) {
		cid := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("CIDFontType2")})
		res["Font"].(reader.Dict)["F2"] = w.Add(reader.Dict{
			"Type": reader.Name("Font"), "Subtype": reader.Name("Type0"),
			"Encoding": reader.Name("Identity-H"), "DescendantFonts": reader.Array{cid}})
	})
	runs := glyphRuns(t, d)
	if len(runs) != 1 || !runs[0].Unreadable {
		t.Fatalf("runs = %+v", runs)
	}
	want := []Glyph{
		{Code: Span{0, 2}, Advance: 10},
		{Code: Span{2, 4}, Advance: 10},
	}
	if !reflect.DeepEqual(runs[0].Glyphs, want) {
		t.Errorf("glyphs = %+v", runs[0].Glyphs)
	}
}

// Only Identity-H, the name and not an indirect reference to some other one, is
// an encoding whose two-byte codes and horizontal advances are known.
func TestGlyphsOfAnotherCompositeEncodingAreGuessed(t *testing.T) {
	for _, tc := range []struct {
		encoding string
		guessed  bool
	}{{"Identity-H", false}, {"Identity-V", true}, {"90ms-RKSJ-H", true}} {
		d := pageWith(t, "BT /F2 10 Tf <00010002> Tj ET", func(w *reader.Writer, res reader.Dict) {
			cid := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("CIDFontType2")})
			res["Font"].(reader.Dict)["F2"] = w.Add(reader.Dict{
				"Type": reader.Name("Font"), "Subtype": reader.Name("Type0"),
				"Encoding": w.Add(reader.Name(tc.encoding)), "DescendantFonts": reader.Array{cid}})
		})
		for _, g := range glyphRuns(t, d)[0].Glyphs {
			if g.Guessed != tc.guessed {
				t.Errorf("%s: %+v", tc.encoding, g)
			}
		}
	}
}

// A simple font that lists no width for a code has its advance guessed.
func TestGlyphsWithoutAWidthAreGuessed(t *testing.T) {
	d := pageWith(t, "BT /F2 10 Tf (AB) Tj ET", func(w *reader.Writer, res reader.Dict) {
		f := simpleFont(w)
		f["FirstChar"], f["LastChar"] = reader.Integer('A'), reader.Integer('A')
		f["Widths"] = reader.Array{reader.Integer(700)}
		res["Font"].(reader.Dict)["F2"] = w.Add(f)
	})
	g := glyphRuns(t, d)[0].Glyphs
	if len(g) != 2 || g[0].Guessed || g[0].Advance != 7 || !g[1].Guessed {
		t.Errorf("glyphs = %+v", g)
	}
}

// A string that yields no run keeps no glyphs, so what they were charged is
// given back: drawn any number of times, it costs what it costs without them.
func TestGlyphsOfNoRunAreNotKeptOnTheBudget(t *testing.T) {
	d := pageWith(t, "BT /F2 10 Tf "+strings.Repeat("(AAAA) Tj ", 100)+"ET", func(w *reader.Writer, res reader.Dict) {
		f := simpleFont(w)
		f["ToUnicode"] = w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("beginbfchar <41> <0000> endbfchar")})
		res["Font"].(reader.Dict)["F2"] = w.Add(f)
	})
	loweredBytes(t, 1<<30)
	plain, err := walkContext(context.Background(), d, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	with, err := walkWith(context.Background(), d, 1, false, Options{Glyphs: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(with.runs) != 0 || with.bytes != plain.bytes {
		t.Errorf("%d runs, %d bytes with glyphs, %d without", len(with.runs), with.bytes, plain.bytes)
	}
}

// Glyphs weigh what they weigh against the walk's budget: a page Runs reads can
// be refused for its glyphs, before they are made or while their text is.
func TestGlyphsAreChargedToTheByteBudget(t *testing.T) {
	const n = 1000
	d := pageWith(t, "BT /F1 10 Tf ("+strings.Repeat("a", n)+") Tj ET", nil)
	loweredBytes(t, 1<<30)
	e, err := walkContext(context.Background(), d, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	plain := e.bytes
	e, err = walkWith(context.Background(), d, 1, false, Options{Glyphs: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := e.bytes-plain, int64(n*(glyphBytes+1)); got != want {
		t.Errorf("glyphs charged %d, want %d", got, want)
	}
	for _, budget := range []int64{plain + 100, plain - n + n*glyphBytes + n/2} {
		loweredBytes(t, budget)
		if _, err := Runs(d, 1); err != nil {
			t.Errorf("budget %d: Runs: %v", budget, err)
		}
		runs, err := RunsWith(context.Background(), d, 1, Options{Glyphs: true})
		if !errors.Is(err, ErrTooLarge) || runs != nil {
			t.Errorf("budget %d: RunsWith: %v, %d runs", budget, err, len(runs))
		}
	}
}

// Reading without glyphs allocates what it did before there were glyphs: 10 for
// this string, measured on v0.12.0 (the codes, the run's text, and what the
// font allocates for each of its 8 codes). Asking for glyphs adds one.
func TestGlyphsCostNothingUnlessAsked(t *testing.T) {
	d := pageWith(t, "BT /F1 10 Tf (a) Tj ET", nil)
	e, err := walkContext(context.Background(), d, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	g := &state{ctm: identity}
	g.text.size, g.text.scale = 10, 1
	for _, f := range e.fonts {
		g.text.font = f
	}
	s := []byte("secret!!")
	allocs := func(want bool) float64 {
		e.wantGlyphs = want
		return testing.AllocsPerRun(100, func() {
			e.runs, e.bytes = e.runs[:0], 0
			e.show(g, s)
		})
	}
	if got := allocs(false); got != 10 {
		t.Errorf("show allocates %v without glyphs, want 10", got)
	}
	if got := allocs(true); got != 11 {
		t.Errorf("show allocates %v with glyphs, want 11", got)
	}
}
