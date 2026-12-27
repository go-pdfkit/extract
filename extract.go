// Package extract reads a PDF page back: the text on it, with where each piece
// of it sits, and the images it places.
//
// A page does not hold text. It holds instructions for drawing glyphs, and the
// text is what those glyphs were meant to say — which the document says only
// if it was asked to. Where it does not, this says so rather than guessing:
// a run whose characters could not be worked out comes back marked, so that a
// caller can tell "this page says nothing" from "this page could not be read".
package extract

import (
	"context"
	"sort"
	"strings"

	"github.com/go-pdfkit/pdffont"
	"github.com/go-pdfkit/reader"
)

// A Run is a piece of text drawn in one go: one font, one size, one place.
type Run struct {
	// Text is what the run says.
	Text string
	// X and Y are where it starts, in the page's own coordinates — up from
	// the bottom left corner, in points.
	X, Y float64
	// Width is how far the pen moved drawing it, and Size how tall the text
	// is, both in points.
	Width, Size float64
	// Font is the name the page's resources give the font.
	Font string
	// Space is how wide a space would be here, which is what says whether a
	// gap between two runs is a word break or only kerning. It is the advance
	// the font states for its own space, and a third of the size where the font
	// states none.
	Space float64
	// Invisible reports text drawn in the mode that puts no ink on the page.
	// It is how a scanner puts what it read underneath the picture it read it
	// from, so it is text worth having — and worth knowing about.
	Invisible bool
	// Unreadable reports a run some of whose codes said nothing about which
	// characters they were: the font carried no map and named its glyphs
	// after numbers. What Text holds is then only the part that could be read.
	Unreadable bool
	// Op is where the operation that drew this run sits in the content stream
	// it was scanned from, so a caller can EDIT the page and not only read it:
	// a redaction has to cut the glyphs inside a region out of the stream, and
	// deciding which glyphs those are is what this package already does.
	//
	// ⛔ SEVERAL RUNS CAN SHARE ONE SPAN. A TJ array shows several strings with
	// a single operator, so a caller that wants to be rid of one of them must
	// REWRITE the span, not delete it — two runs with equal Op are two pieces
	// of one operation, and deleting the span would take the other away too.
	//
	// ⛔ AND THE SPAN IS INTO THE STREAM THAT DREW THE RUN, which is the page's
	// own content only when InForm is false. See InForm.
	Op Span
	// InForm reports a run drawn from inside a Form XObject rather than from
	// the page's own content stream.
	//
	// ⛔ ITS Op THEREFORE DOES NOT INDEX THE PAGE. Cutting the page's bytes at
	// those offsets would cut somewhere else entirely — and an XObject is
	// SHARED, so editing it to change one page changes every page that draws
	// it. A caller that edits a page must refuse such a run rather than guess,
	// which is the shape ops.Doc.RecolourText already has: it counts the text
	// it could not reach and says so.
	InForm bool

	// turned reports a matrix that turns the direction of text over: Width, the
	// pen's movement in text space, then points the other way on the page.
	turned bool
	// mirrored reports a negative size or horizontal scale, not both: the run
	// is drawn backwards from where it starts, in text space.
	mirrored bool
	// Glyphs is the run code by code, and Part which string of its operator
	// drew it, counting from 0 the strings of a TJ array, those that made no
	// run included. It is 0 for Tj, ' and ". Both are filled only by
	// [RunsWith] with [Options.Glyphs], and are nil and 0 otherwise.
	Glyphs []Glyph
	Part   int
	// columnSpace is the advance of code 32, space or not: what the gap between
	// two columns of a table is counted in. [minGap] was tuned on it, and on a
	// composite font it is often a whole em. Counting columns in Space instead
	// about doubled the tables found on the pages it changed (709 to 1383).
	columnSpace float64
}

// A Span is a byte range in a content stream: From is the first byte of an
// operation's first operand — or of the operator itself when it has none — and
// To is just past the operator, as [reader.Operation] reports them.
//
// The zero Span means "nowhere", which is what a run carries when nothing was
// scanned for it.
type Span struct {
	From, To int
}

// Empty says whether a span points at nothing.
func (s Span) Empty() bool { return s.To <= s.From }

// Text is everything the page says, in reading order, with the lines put back
// together.
func Text(d *reader.Document, page int) (string, error) {
	runs, err := Runs(d, page)
	if err != nil {
		return "", err
	}
	return Assemble(runs), nil
}

// TextContext is [Text] bounded by ctx: when ctx is cancelled or its deadline
// passes the walk of the page's content stops, within a few operations, and
// ctx's error comes back ([context.Canceled] or [context.DeadlineExceeded],
// for errors.Is) with no text. A page read from a file one did not write can
// be made to take as long as its writer likes, and Text has no way to say
// enough; this is it. A nil ctx is [context.Background].
func TextContext(ctx context.Context, d *reader.Document, page int) (string, error) {
	runs, err := RunsContext(ctx, d, page)
	if err != nil {
		return "", err
	}
	return Assemble(runs), nil
}

// Runs is every piece of text on the page, in the order it was drawn.
func Runs(d *reader.Document, page int) ([]Run, error) {
	return RunsContext(context.Background(), d, page)
}

// RunsContext is [Runs] bounded by ctx, as [TextContext] is [Text]'s.
func RunsContext(ctx context.Context, d *reader.Document, page int) ([]Run, error) {
	e, err := walkContext(ctx, d, page, false)
	if err != nil {
		return nil, err
	}
	return e.runs, nil
}

// walk reads a page's content stream once, keeping what it finds.
//
// A page whose content decoded only part of the way is read as far as it went:
// 263 streams in 212 of the 1 633 real forms in the corpus cannot be decoded
// cleanly, and half a page of text is worth more to somebody searching than
// none of it. A page that decoded no bytes at all is a different answer and
// stays an error — a conversion that silently produces an empty document from
// an unreadable page is worse than one that says it could not read it, and
// go-pdfkit/latex relies on being told.
//
// wantPictures says whether the caller is going to look at the pictures. A
// page's images have nothing to do with its text, and undoing their filters is
// the most expensive thing on the page: one arXiv figure holds 378 MB of image
// once decompressed, so asking that page what it *said* used to cost 1 094 MB
// and 1.3 seconds spent inflating pictures the answer throws away. Where they
// land is still noted either way, since that costs a matrix multiply; only the
// bytes are left alone.
func walk(d *reader.Document, page int, wantPictures bool) (*extractor, error) {
	return walkContext(context.Background(), d, page, wantPictures)
}

// walkContext is walk bounded by ctx, which may be nil. The context is looked
// at before the page's content is decoded and again after the walk, so a page
// that ran out of time is never reported as read: half a page of text would
// look, to the caller, like a page that says less.
func walkContext(ctx context.Context, d *reader.Document, page int, wantPictures bool) (*extractor, error) {
	return walkWith(ctx, d, page, wantPictures, Options{})
}

// walkWith is walkContext with [RunsWith]'s options.
func walkWith(ctx context.Context, d *reader.Document, page int, wantPictures bool, o Options) (*extractor, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// The reader's own ceiling is a gibibyte: the walk's budget is what it may
	// hold, so the content is inflated to one byte past it, and a page that
	// reaches that is refused by the charge below as ErrTooLarge, never held.
	d.BeginOperation() // the delivery ceiling bounds this walk, not the life of the document
	dec, err := d.PageContentDecodedLimit(page, maxBytes+1)
	if err != nil {
		return nil, err
	}
	if len(dec.Data) == 0 && dec.Cause != nil {
		return nil, dec.Cause
	}
	content := dec.Data
	e := &extractor{doc: d, fonts: map[int]*pdffont.Font{}, wantPictures: wantPictures, wantGlyphs: o.Glyphs, ctx: ctx}
	p := e.page(page)
	// A refusal met here has set e.err, which e.charge below answers by not
	// running the content: the end of this function then returns it.
	resources, _ := e.dict(p, "Resources")
	// Every stream decoded for this walk, inside pdffont too, goes through the
	// walk's account; the document's own budget is put back afterwards.
	prev := d.DecodeBudget()
	// The caller's own per-filter limit holds when it is the stricter one.
	walk := reader.DecodeBudget{Limit: maxBytes + 1, Charge: e.chargeDecode}
	if prev.Limit >= 1 && prev.Limit < walk.Limit {
		walk.Limit = prev.Limit
	}
	d.SetDecodeBudget(walk)
	defer d.SetDecodeBudget(prev)
	// The decoded content is held for the whole walk.
	if e.charge(int64(len(content))) {
		e.run(content, resources, e.initialState(p), 0)
	}
	if e.err != nil {
		// What was gathered comes back with the error, for a test to measure; the
		// exported functions drop it.
		return e, e.err
	}
	return e, nil
}

// Assemble puts runs back together as lines of text: everything on one
// baseline in the order it sits across the page, with a space wherever the
// gap between two pieces is wide enough to be one.
func Assemble(runs []Run) string {
	if len(runs) == 0 {
		return ""
	}
	lines := groupIntoLines(runs)
	var out strings.Builder
	for i, line := range lines {
		if i > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(joinLine(line))
	}
	return out.String()
}

// groupIntoLines gathers runs that sit on the same baseline, in the order they
// appear down the page.
func groupIntoLines(runs []Run) [][]Run {
	sorted := append([]Run{}, runs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sameLine(sorted[i], sorted[j]) {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})
	var lines [][]Run
	for _, r := range sorted {
		if n := len(lines); n > 0 && sameLine(lines[n-1][0], r) {
			lines[n-1] = append(lines[n-1], r)
			continue
		}
		lines = append(lines, []Run{r})
	}
	return lines
}

// across is where a run lies from left to right. X and Width do not say it
// alone: Width keeps the sign the pen moved with in text space.
func (r Run) across() (left, right float64) {
	if !r.mirrored {
		// Nothing was turned over: the run starts at X and Width is how far the
		// pen went, backwards where a font gives its glyphs a negative advance.
		// The glyphs are not behind X for that, so the ends are not swapped.
		return r.X, r.X + r.Width
	}
	// A mirrored run is the mirror image of that: it ends at X. The ends are
	// not sorted either, for the same advances.
	if r.turned {
		return r.X, r.X - r.Width
	}
	return r.X + r.Width, r.X
}

// tall is the size of a run as a length, which a negative Tf size still is.
func (r Run) tall() float64 { return max(r.Size, -r.Size) }

// sameLine reports whether two runs sit on the same baseline. A line is
// allowed to wobble by a fraction of its own height, which is what a
// superscript or a slightly different font does.
func sameLine(a, b Run) bool {
	tol := a.tall() * 0.3
	if tol <= 0 {
		tol = 1
	}
	d := a.Y - b.Y
	return d < tol && d > -tol
}

// joinLine writes one line out, putting a space wherever the gap between two
// pieces is wide enough to be one.
func joinLine(line []Run) string {
	var out strings.Builder
	for i, r := range line {
		if i > 0 {
			prev := line[i-1]
			left, _ := r.across()
			_, right := prev.across()
			gap := left - right
			if wantsSpace(prev, r, gap) {
				out.WriteByte(' ')
			}
		}
		out.WriteString(r.Text)
	}
	return strings.TrimRight(out.String(), " ")
}

// wantsSpace decides whether a gap between two pieces of a line is a word
// break. A space of its own is never doubled, and a gap of about a third of a
// space is where kerning ends and words begin.
func wantsSpace(prev, next Run, gap float64) bool {
	if strings.HasSuffix(prev.Text, " ") || strings.HasPrefix(next.Text, " ") {
		return false
	}
	// Space has the sign of the size and the horizontal scale; its length is
	// what a gap is compared with.
	space := max(prev.Space, -prev.Space)
	// A run from [Runs] has a Space unless its size, its horizontal scale or
	// the scale of the page and text matrix is zero; a caller's own run may
	// have none. A quarter of the size here, not the third a silent font gets,
	// so that such runs break as before.
	if space == 0 {
		space = prev.tall() * 0.25
	}
	return gap > space*0.3
}

// Lines gathers runs into the lines they were drawn on, down the page and then
// left to right within each line. A line is allowed to wobble by a fraction of
// its own height, which is what a superscript does.
//
// It is exported because the rule has to be the SAME rule: [Assemble] uses it
// to put a page's text back together, and anything that reads structure out of
// a page — where a paragraph ends, which line is a heading — has to agree with
// it line for line or the two disagree about what the page says.
func Lines(runs []Run) [][]Run { return groupIntoLines(runs) }

// Join puts one line's pieces back together, with a space wherever the gap
// between two of them is wide enough to be one and nothing where it is only
// kerning. It is [Assemble] for a single line, and exported for the same
// reason [Lines] is.
func Join(line []Run) string { return joinLine(line) }
