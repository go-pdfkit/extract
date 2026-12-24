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
	// left. The size and the scaling are those of the text state (Tf and Tz),
	// which a Run does not carry (Run.Size is in points of the page): a caller
	// reads them from the stream it rewrites. When either is zero every Advance
	// is Tc and Tw at most, and no TJ number can stand for it.
	Advance float64
	// Guessed says that Advance is not known to be what the document states for
	// this code, so no text may be moved by it. It is set when a simple font
	// lists no width for the code (one of the standard 14 written without
	// /Widths, or a code outside them), and on every glyph of a composite font
	// whose Encoding is not the name Identity-H: there the codes need not be two
	// bytes, so Code may cut the string in the wrong places, a width is not
	// looked up by the right CID, and vertical writing does not advance
	// horizontally at all.
	//
	// False is not a proof. Three cases are not seen and leave Guessed unset on
	// a wrong Advance: a composite font whose /W is cut short (pdffont keeps
	// 16384 ranges and bounds the list entries it reads, and says nothing when
	// it stops); a font set by the /Font entry of an ExtGState through gs, which
	// this package does not follow (the run keeps the font and size of the last
	// Tf); and a font dictionary that is malformed (a bad /W entry, no
	// DescendantFonts, /Widths longer than LastChar says).
	Guessed bool
}

// glyphBytes is what one Glyph is charged at, on top of the bytes of its Text:
// two string words, two ints, a float64 and a bool.
const glyphBytes = 48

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
