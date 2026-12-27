package extract

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/go-pdfkit/pdffont"
	"github.com/go-pdfkit/reader"
)

// maxFormDepth is how deeply one form may draw another before a page is taken
// to be drawing itself.
const maxFormDepth = 12

// maxSaveDepth is how many q operators may be open at once in one content
// stream: the renderer's own ceiling (render.maxSaveDepth), for the same reason.
// The saved states are about 700 bytes each, and 4 million of them (a 17 KB
// file) took 2.8 GiB. Annex C of ISO 32000 gives a figure this package did not
// open; 256 is above any nesting a producer writes (a few tens at most).
const maxSaveDepth = 256

// An extractor walks a content stream keeping just enough state to say where
// each piece of text was drawn.
type extractor struct {
	doc  *reader.Document
	runs []Run
	// pending is what the decode in flight has produced so far, reserved
	// against the walk's budget before its keeper has charged it.
	pending int64
	fonts   map[int]*pdffont.Font
	// directFonts caches the fonts written into the resources, by the identity
	// of their dictionary.
	directFonts map[uintptr]*pdffont.Font
	// tm is where the next glyph goes and tlm where the line began; both
	// belong to the page rather than to the graphics state.
	tm, tlm matrix
	images  []Image
	// wantPictures says whether anybody is going to read Image.Data. When
	// nobody is, the filters are left undone.
	wantPictures bool
	// wantGlyphs says whether the runs are to carry their glyphs, and part is
	// which string of the operator being walked is being shown.
	wantGlyphs bool
	part       int
	// op is where the operation being walked sits in the stream being walked,
	// and depth how many forms deep that stream is. Both are set at the top of
	// every iteration of the walk, which is also what restores them: a form
	// drawn by a Do runs the walk again with its own stream and its own depth,
	// and the next operation of the outer stream sets them back.
	op    Span
	depth int
	// ctx bounds the walk and is nil when nothing does; err is why the walk
	// stopped early, which is ctx's error, and ticks counts operations since
	// ctx was last asked.
	ctx   context.Context
	err   error
	ticks int
	// ops counts every operation walked, in every stream and every time a form
	// is drawn, since a form that draws itself is walked once per draw.
	ops int
	// bytes is what the walk holds now, against maxBytes.
	bytes int64
}

// maxOperations and maxRuns bound what one page may ask for, however long it is
// given (a deadline limits time, not what is held while it runs: a form that
// draws itself eight times, twelve deep, makes runs faster than any clock can
// stop it). They are variables so that a test can lower them; no caller can.
//
// The largest real page measured, one arXiv figure, holds 4 579 973 operations,
// and the limits sit an order of magnitude above it.
var (
	maxOperations = 1 << 25
	maxRuns       = 1 << 21
)

// maxBytes is the byte budget of one walk: what the walk may hold at once, in
// the page's decoded content, the forms being walked, the runs and images kept,
// and the fonts read. The counts above bound how many things a page asks for;
// they are far too loose to bound what those things weigh (a stream of Tj
// operators held 14, 21, 72 and 121 MB after 250 ms, 500 ms, 1 s and 2 s), and
// a deadline bounds time, not memory. This bounds memory whatever the time.
//
// 256 MiB sits above the largest real page measured (one arXiv figure: 84.8 MB
// of content stream and 4 579 973 operations) with room for what the walk keeps
// of it. A form's decoded content is held only while the form is walked, and is
// given back after. It is a variable so that a test can lower it; no caller can.
var maxBytes int64 = 256 << 20

// What the walk charges for things whose size it cannot read off a slice: the
// struct a run or an image is, and the tables a font read from a dictionary
// holds beyond its embedded program.
const (
	runBytes   = 160 // a Run is 144 bytes on 64 bits; the spare room of the slice holding it is not all counted
	imageBytes = 256 // an Image is about 200 bytes with its matrix and name
	fontBytes  = 4 << 10
)

// ErrTooLarge is returned, by [Runs], [Text], [Images] and their Context forms
// alike, for a page whose walk asks for more operations, more text runs or more
// bytes than the limits allow. No partial result comes with it.
var ErrTooLarge = errors.New("extract: the page asks for more operations, text runs or bytes than the limit allows")

// charge adds n bytes to what the walk holds, and ends the walk with
// ErrTooLarge when that is past the budget. It reports whether the walk goes on.
func (e *extractor) charge(n int64) bool {
	if e.err != nil {
		return false
	}
	if e.bytes += n; e.bytes > maxBytes {
		e.err = ErrTooLarge
		return false
	}
	return true
}

// chargeDecode is the reader's charge hook for every stream the walk decodes,
// including those decoded inside pdffont, which no call site here can see. It
// refuses a growth that does not fit in what the walk has left, and ends the
// walk with ErrTooLarge. It reserves: what the decode in flight has produced so
// far is summed in e.pending (cleared when that decode is over and its keeper
// has charged what it kept), so a stream that is decoded in many small steps
// cannot hold up to the whole budget on top of what the walk already holds.
func (e *extractor) chargeDecode(n int64) error {
	if e.err != nil {
		return ErrTooLarge
	}
	if e.pending += n; e.pending > maxBytes-e.bytes {
		e.err = ErrTooLarge
		return ErrTooLarge
	}
	return nil
}

// release gives back what a form held once it has been walked.
func (e *extractor) release(n int64) { e.bytes -= n }

// ctxCheckEvery is how many operations pass between looks at the context.
// Asking is a lock and an atomic read, dear beside a Tj but cheap beside the
// font loading and decoding an operation can start, so it is also asked
// whenever a font is loaded and a form entered (see stopped).
const ctxCheckEvery = 16

// stopped says whether the walk has been told to stop, and remembers why.
// Once true it stays true, so every loop up the stack unwinds without asking
// again.
func (e *extractor) stopped() bool {
	if e.err == nil && e.ctx != nil {
		e.err = e.ctx.Err()
	}
	return e.err != nil
}

// run walks a content stream.
func (e *extractor) run(content []byte, resources reader.Dict, g state, depth int) {
	if depth > maxFormDepth || e.stopped() {
		return
	}
	// The operations are taken one at a time rather than all at once. The
	// walk only ever goes forwards, so nothing needs the list; keeping it
	// costs a struct and a slice header for every operator on the page, and
	// pages are not always small. One arXiv figure holds a single page of
	// 84.8 MB of content stream and 4 579 973 operations: holding them cost
	// 2 166 MB where reading them one by one costs 935 MB.
	//
	// The scanner is the document's: its trial decodes of the inline images that
	// carry no /L are charged to the walk's budget and to the delivery ceiling.
	// The unbound constructor decoded them under a default of its own, off both.
	scan := e.doc.ContentScanner(content)
	var stack []state
	ignored := 0 // q operators past maxSaveDepth, whose Q is ignored too
	for {
		e.pending = 0
		op, more := scan.Next()
		if !more || e.err != nil {
			break
		}
		if e.ops++; e.ops > maxOperations {
			e.err = ErrTooLarge
			return
		}
		if e.ctx != nil {
			if e.ticks++; e.ticks >= ctxCheckEvery || op.Operator == "Tf" || op.Operator == "Do" {
				e.ticks = 0
				if e.stopped() {
					return
				}
			}
		}
		n := numbers(op.Operands)
		e.op, e.depth = Span{From: op.Start, To: op.End}, depth
		switch op.Operator {
		case "q":
			// A q past the ceiling is ignored, and so is the Q that closes it, so
			// the pairs after it still match (the same rule as the renderer).
			if len(stack) >= maxSaveDepth {
				ignored++
			} else {
				stack = append(stack, g)
			}
		case "Q":
			if ignored > 0 {
				ignored--
			} else if len(stack) > 0 {
				g = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case "cm":
			if len(n) >= 6 {
				g.ctm = matrix{n[0], n[1], n[2], n[3], n[4], n[5]}.mul(g.ctm)
			}
		case "BT":
			e.tm, e.tlm = identity, identity
		case "ET":
			e.tm, e.tlm = identity, identity
		case "Tf":
			e.setFont(&g, op.Operands, n, resources)
		case "Tc":
			if len(n) >= 1 {
				g.text.charSpace = n[0]
			}
		case "Tw":
			if len(n) >= 1 {
				g.text.wordSpace = n[0]
			}
		case "Tz":
			if len(n) >= 1 {
				g.text.scale = n[0] / 100
			}
		case "TL":
			if len(n) >= 1 {
				g.text.leading = n[0]
			}
		case "Ts":
			if len(n) >= 1 {
				g.text.rise = n[0]
			}
		case "Tr":
			if len(n) >= 1 {
				g.text.mode = int(n[0])
			}
		case "Td":
			if len(n) >= 2 {
				e.tlm = matrix{1, 0, 0, 1, n[0], n[1]}.mul(e.tlm)
				e.tm = e.tlm
			}
		case "TD":
			if len(n) >= 2 {
				g.text.leading = -n[1]
				e.tlm = matrix{1, 0, 0, 1, n[0], n[1]}.mul(e.tlm)
				e.tm = e.tlm
			}
		case "Tm":
			if len(n) >= 6 {
				e.tlm = matrix{n[0], n[1], n[2], n[3], n[4], n[5]}
				e.tm = e.tlm
			}
		case "T*":
			e.nextLine(&g)
		case "Tj":
			e.showOperands(&g, op.Operands)
		case "'":
			e.nextLine(&g)
			e.showOperands(&g, op.Operands)
		case "\"":
			if len(n) >= 2 {
				g.text.wordSpace, g.text.charSpace = n[0], n[1]
			}
			e.nextLine(&g)
			e.showOperands(&g, op.Operands)
		case "TJ":
			e.showArray(&g, op.Operands)
		case "Do":
			e.doXObject(&g, op.Operands, resources, depth)
		case "BI":
			e.inlineImage(&g, op.Image)
		}
	}
	// A scan the budget or the ceiling refused ended early: the page is not read,
	// and must not be reported as one that says less.
	e.latch(scan.Err())
}

// setFont reads the font a Tf operator names.
func (e *extractor) setFont(g *state, operands []reader.Object, n []float64, resources reader.Dict) {
	if len(operands) < 2 {
		return
	}
	name, ok := reader.ToName(operands[0])
	if !ok {
		return
	}
	if len(n) >= 1 {
		g.text.size = n[len(n)-1]
	}
	g.text.fontName = string(name)
	g.text.font = e.font(name, resources)
}

// font reads a font out of the page's resources, remembering the ones already
// read so that a page setting the same font a thousand times reads it once.
func (e *extractor) font(name reader.Name, resources reader.Dict) *pdffont.Font {
	fonts, ok := e.dict(resources, "Font")
	if !ok {
		return nil
	}
	if ref, ok := fonts.Get(name).(reader.Ref); ok {
		if f, seen := e.fonts[ref.Num]; seen {
			return f
		}
		dict, ok := e.dict(fonts, name)
		if !ok {
			return nil
		}
		f := e.readFont(dict)
		e.fonts[ref.Num] = f
		return f
	}
	dict, ok := e.dict(fonts, name)
	if !ok {
		return nil
	}
	// A font written in place has no object number to cache it by, and was read
	// again at every Tf, each read decoding its streams with no time check. The
	// dictionary is a map the resources hold, so its identity is the key.
	key := reflect.ValueOf(dict).Pointer()
	if f, seen := e.directFonts[key]; seen {
		return f
	}
	f := e.readFont(dict)
	if e.directFonts == nil {
		e.directFonts = map[uintptr]*pdffont.Font{}
	}
	e.directFonts[key] = f
	return f
}

// readFont reads a font and its program, and charges what it holds. A font
// named by reference is read once and charged once; one written into the
// resources is read at every Tf, and charged at every one.
func (e *extractor) readFont(dict reader.Dict) *pdffont.Font {
	e.pending = 0
	f := pdffont.Read(e.doc, dict)
	prog := attachProgram(f)
	e.pending = 0
	// A stream the delivery ceiling refused never reaches the walk's hook, and
	// pdffont keeps the refusal: the font read without its map would answer, and
	// answer wrongly.
	e.latch(f.Err())
	if e.err != nil {
		return nil
	}
	e.charge(fontBytes + f.HeldBytes() + prog)
	return f
}

// nextLine moves down by the leading, which is what T* and the quote
// operators do.
func (e *extractor) nextLine(g *state) {
	e.tlm = matrix{1, 0, 0, 1, 0, -g.text.leading}.mul(e.tlm)
	e.tm = e.tlm
}

// showOperands shows the string a Tj-like operator carries.
func (e *extractor) showOperands(g *state, operands []reader.Object) {
	for _, o := range operands {
		if s, ok := reader.ToString(o); ok {
			e.part = 0
			e.show(g, s)
			return
		}
	}
}

// showArray shows the pieces a TJ operator carries, moving the pen by the
// numbers between them.
func (e *extractor) showArray(g *state, operands []reader.Object) {
	part := 0
	for _, o := range operands {
		arr, ok := reader.ToArray(o)
		if !ok {
			continue
		}
		for _, item := range arr {
			if s, ok := reader.ToString(item); ok {
				e.part = part
				part++
				e.show(g, s)
				continue
			}
			if v, ok := reader.ToFloat(item); ok {
				e.advance(g, -v/1000*g.text.size*g.text.scale)
			}
		}
	}
}

// show reads one string as text and records where it was drawn.
func (e *extractor) show(g *state, s []byte) {
	f := g.text.font
	if f == nil || len(s) == 0 {
		return
	}
	start := e.tm.mul(g.ctm)
	x, y := start.apply(0, g.text.rise)
	var text strings.Builder
	unreadable := false
	width := 0.0
	codes := f.Codes(s)
	// The glyphs are charged before they are made: a string is as long as its
	// writer likes, and each of its codes weighs many times its own bytes.
	var glyphs []Glyph
	if e.wantGlyphs {
		if !e.charge(glyphBytes * int64(len(codes))) {
			return
		}
		glyphs = make([]Glyph, len(codes))
	}
	size := 1
	identity := false
	if f.Kind() == pdffont.Composite {
		size = 2
		if glyphs != nil {
			name, _ := reader.ToName(e.resolve(f.Dict().Get("Encoding")))
			identity = name == "Identity-H"
		}
	}
	for i, code := range codes {
		said := ""
		if t, ok := f.Text(code); ok {
			said = pdffont.TrimText(t)
			text.WriteString(said)
		} else {
			unreadable = true
		}
		adv := (f.Width(code)*g.text.size + g.text.charSpace) * g.text.scale
		if f.Kind() != pdffont.Composite && code == ' ' {
			adv += g.text.wordSpace * g.text.scale
		}
		width += adv
		if glyphs != nil {
			if !e.charge(int64(len(said))) {
				return
			}
			guessed := !identity
			if size == 1 {
				guessed = !f.HasWidth(code)
			}
			glyphs[i] = Glyph{Text: said, Code: Span{From: i * size, To: (i + 1) * size}, Advance: adv, Guessed: guessed}
		}
	}
	e.advance(g, width)
	if text.Len() == 0 && !unreadable {
		e.release(glyphBytes * int64(len(glyphs))) // no run, so nothing keeps them
		return
	}
	// How far a length in text space reaches on the page: the text matrix and
	// the page's transform together, which is the same matrix the run's own
	// position came through.
	//
	// Only the page's transform used to be counted here, and the text matrix
	// was left out. A document is free to put the whole of its scale there —
	// "/F1 1 Tf" and then a text matrix of ten is how TeX writes every PDF it
	// has ever produced — and such a document reported its text as one point
	// tall with letters half a point wide, while saying quite correctly where
	// on the page each run began.
	//
	// Those are the two numbers a word break is decided by. A gap measured in
	// points was being weighed against a space width ten times too small, so
	// every ordinary kern between two letters looked like a space: "Original
	// Domain" came back as "Or ig inal D omain". Across four thousand arXiv
	// figures, 57% of the words a reader got back were one or two letters
	// long. Nothing failed, and nothing was slow; the text was simply no
	// longer text.
	scale := start.scale()
	if len(e.runs) >= maxRuns {
		e.err = ErrTooLarge
		return
	}
	if !e.charge(runBytes + int64(text.Len())) {
		return
	}
	part := 0
	if e.wantGlyphs {
		part = e.part
	}
	// What a word gap is measured against: the font's own space, or a third of
	// the size where it states none, which puts the break at a tenth of the
	// size, where poppler puts it. Not f.Width(' '): code 32 of a composite
	// font is whatever glyph carries that number, and the width of a code that
	// lists none is a default, a whole em as often as not, which no gap between
	// two words comes near (go-pdfkit/extract#28).
	space := 1.0 / 3
	if w, ok := f.SpaceWidth(); ok {
		space = w
	}
	e.runs = append(e.runs, Run{
		Glyphs:     glyphs,
		Part:       part,
		Text:       text.String(),
		X:          x,
		Y:          y,
		Width:      width * scale,
		Size:       g.text.size * scale,
		Font:       g.text.fontName,
		Space:      space * g.text.size * g.text.scale * scale,
		Invisible:  g.text.mode == 3,
		Unreadable: unreadable,
		Op:         e.op,
		InForm:     e.depth > 0,
		turned:     width < 0 && start.a < 0,
		mirrored:   g.text.size*g.text.scale < 0,

		columnSpace: f.Width(' ') * g.text.size * g.text.scale * scale,
	})
}

// advance moves the pen along the line by a distance in text space.
func (e *extractor) advance(g *state, by float64) {
	e.tm = matrix{1, 0, 0, 1, by, 0}.mul(e.tm)
}
