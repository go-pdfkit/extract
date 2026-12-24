package extract

import (
	"context"

	"github.com/go-pdfkit/reader"
)

// Options asks [RunsWith] for more than [Runs] gives.
type Options struct {
	// Glyphs fills [Run.Glyphs] and [Run.Part].
	Glyphs bool
}

// A Glyph is one code of a run: what it says, which bytes of the string wrote
// it, and how far it moved the pen.
type Glyph struct {
	// Text is what the code says, and empty when nothing says what it is.
	// Joined in order, the Text of a run's glyphs is the run's Text.
	Text string
	// Code is where the code sits in the DECODED string operand that
	// [Run.Part] names: one byte for a simple font, two for a composite one.
	// It does not index the content stream, where the same string may be
	// written with escapes or in hexadecimal. A composite string of odd length
	// ends in a byte that is no code, and no glyph covers it.
	Code Span
	// Advance is how far the pen moved for this code, in TEXT space, not in
	// the page's points as [Run.Width] is: the font's width times the text
	// size, plus the character spacing (Tc) and, for a space in a simple font,
	// the word spacing (Tw), all times the horizontal scaling (Tz). A TJ array
	// moves the pen by -n/1000*size*scaling for a number n (ISO 32000-1
	// 9.4.3), so n = -Advance*1000/(size*scaling) leaves the gap this code
	// left.
	Advance float64
}

// glyphBytes is what one Glyph is charged at, on top of the bytes of its Text:
// two string words, two ints and a float64.
const glyphBytes = 40

// RunsWith is [RunsContext] with options. With the zero Options it returns
// what RunsContext returns. The glyphs are charged against the same budget as
// the runs, so a page RunsContext reads can be refused with [ErrTooLarge] when
// its glyphs are asked for too.
func RunsWith(ctx context.Context, d *reader.Document, page int, o Options) ([]Run, error) {
	e, err := walkWith(ctx, d, page, false, o)
	if err != nil {
		return nil, err
	}
	return e.runs, nil
}
