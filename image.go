package extract

import (
	"errors"

	"github.com/go-pdfkit/reader"
)

// An Image is a picture the page places, and where it puts it.
//
// What comes back is the picture as the file holds it — the bytes and the
// dictionary describing them — rather than pixels. A JPEG comes out as a JPEG,
// which is what anyone pulling pictures out of a document wants: re-encoding
// it would lose something for nothing. Turning the other kinds into pixels
// means reading their colour space, which is the renderer's work rather than
// this package's.
type Image struct {
	// Name is what the page's resources call it, or empty for one written
	// into the content stream.
	Name string
	// Width and Height are the picture's own, in samples.
	Width, Height int
	// X and Y are where its bottom left corner lands on the page, and
	// DrawnWidth and DrawnHeight how large it is drawn, in points. A picture
	// turned or skewed by the page still reports the box it covers.
	X, Y                    float64
	DrawnWidth, DrawnHeight float64
	// Matrix is the transform in force where the picture was drawn, as
	// a b c d e f: it maps the unit square the picture occupies onto the page,
	// so (0,0) is its bottom left corner and (1,1) its top right.
	//
	// ⛔ THE BOX ABOVE CANNOT TELL A TURNED PICTURE FROM A STRAIGHT ONE, and
	// some callers must. A redaction has to destroy the pixels under a region
	// (ISO 32000-1, 12.5.6.23) and therefore has to map that region into the
	// picture's own samples; with only the box it covers, a picture at an angle
	// would have more of it destroyed than was asked for, which is its own
	// betrayal. b and c are zero for an upright picture, so this is also how a
	// caller says "I can only handle the straight ones" and refuses the rest by
	// name rather than guessing.
	Matrix [6]float64
	// Filter is the last filter still on the data: DCTDecode for a JPEG that
	// comes out as one, JPXDecode for a JPEG 2000, and empty for data this
	// has unfiltered into plain samples.
	Filter reader.Name
	// Data is the picture's bytes, with every filter this understands undone.
	Data []byte
	// Dict is the image's own dictionary, which says how to read the data:
	// its colour space, how many bits a sample takes, and whether it is a
	// mask.
	Dict reader.Dict
	// Inline reports a picture written into the content stream rather than
	// held as a resource of its own.
	Inline bool
}

// Images is every picture the page places, in the order it places them. The
// same picture placed twice comes back twice, since where it lands is part of
// what is being asked for.
func Images(d *reader.Document, page int) ([]Image, error) {
	e, err := walk(d, page, true)
	if err != nil {
		return nil, err
	}
	return e.images, nil
}

// doXObject handles the Do operator: a form is walked into, and a picture is
// noted where it lands.
func (e *extractor) doXObject(g *state, operands []reader.Object, resources reader.Dict, depth int) {
	if len(operands) == 0 {
		return
	}
	name, ok := reader.ToName(operands[0])
	if !ok {
		return
	}
	xobjects, ok := e.doc.GetDict(resources, "XObject")
	if !ok {
		return
	}
	stream, ok := reader.ToStream(resolve(e.doc, xobjects.Get(name)))
	if !ok {
		return
	}
	switch sub, _ := reader.ToName(resolve(e.doc, stream.Dict.Get("Subtype"))); sub {
	case "Form":
		e.doForm(g, stream, resources, depth)
	case "Image":
		e.noteImage(g, string(name), stream, stream.Dict, stream.Raw, false)
	}
}

// decode undoes a stream's filters, strictly (a chain that cannot be finished
// gives nothing), inflating no further than the budget has left. The reader's
// own ceiling is a gibibyte, and a stream decoded at it and charged afterwards
// is held in full before the budget looks at it. A stream that passes what is
// left ends the walk with ErrTooLarge, as the charge of one that was held would
// have; any other failure is the caller's to treat as it always has.
//
// A stream of the document (s not nil) is decoded through the document, so that
// the reader's delivery ceiling charges every delivery of it: a form drawn
// thirty-two times is delivered thirty-two times, and each is on the account,
// where the walk's own charge is given back after each. An inline image's data
// is part of the content already delivered, and has no stream (s is nil).
func (e *extractor) decode(s *reader.Stream, dict reader.Dict, raw []byte) (data []byte, filter reader.Name, ok bool) {
	// One byte more than is left, so that a stream of exactly what is left
	// passes and one byte over it is seen. charge keeps e.bytes within
	// maxBytes, so this is at least one.
	limit := maxBytes - e.bytes + 1
	if s == nil {
		// An inline image has no object of its own; it is decoded through the
		// document all the same, so that its filters are charged to the walk
		// and to the delivery ceiling.
		s = &reader.Stream{Dict: dict, Raw: raw}
	}
	e.pending = 0
	dec := e.doc.DecodeStreamRecoveringLimit(s, limit)
	e.pending = 0
	if dec.Recovered {
		if errors.Is(dec.Cause, reader.ErrOverBudget) {
			e.err = ErrTooLarge
		}
		return nil, "", false
	}
	return dec.Data, dec.Image, true
}

// doForm walks into a form, which is a piece of a page held apart and drawn
// where the page says.
func (e *extractor) doForm(g *state, stream *reader.Stream, resources reader.Dict, depth int) {
	data, img, ok := e.decode(stream, stream.Dict, stream.Raw)
	if !ok || img != "" {
		return
	}
	// The form's content is held while it is walked, and only then.
	held := int64(len(data))
	if !e.charge(held) {
		return
	}
	defer e.release(held)
	inner := *g
	if m := floatArray(e.doc, stream.Dict.Get("Matrix")); len(m) >= 6 {
		inner.ctm = matrix{m[0], m[1], m[2], m[3], m[4], m[5]}.mul(g.ctm)
	}
	own, ok := e.doc.GetDict(stream.Dict, "Resources")
	if !ok {
		own = resources
	}
	e.run(data, own, inner, depth+1)
}

// inlineImage notes a picture written into the content stream.
func (e *extractor) inlineImage(g *state, im *reader.InlineImage) {
	if im == nil {
		return
	}
	e.noteImage(g, "", nil, im.Expanded(), im.Raw, true)
}

// noteImage works out where a picture lands and records it. A picture occupies
// the unit square of the transform in force, so its corners are where that
// square's are.
func (e *extractor) noteImage(g *state, name string, s *reader.Stream, dict reader.Dict, raw []byte, inline bool) {
	minX, minY, maxX, maxY := unitSquareBox(g.ctm)
	img := Image{
		Name:        name,
		Width:       int(intOf(resolve(e.doc, dict.Get("Width")), 0)),
		Height:      int(intOf(resolve(e.doc, dict.Get("Height")), 0)),
		X:           minX,
		Y:           minY,
		DrawnWidth:  maxX - minX,
		DrawnHeight: maxY - minY,
		Matrix:      [6]float64{g.ctm.a, g.ctm.b, g.ctm.c, g.ctm.d, g.ctm.e, g.ctm.f},
		Dict:        dict,
		Inline:      inline,
	}
	// A caller after the text is not after the pixels, and undoing a
	// picture's filters to hand it nothing is the most expensive thing a page
	// can be made to do.
	if e.wantPictures {
		if data, filter, ok := e.decode(s, dict, raw); ok {
			img.Data, img.Filter = data, filter
			// Only decoded data is new memory; the raw bytes belong to the document.
			if !e.charge(int64(len(data))) {
				return
			}
		} else {
			// A picture the budget refused ended the walk, and the charge for
			// its record below is then refused too.
			img.Data = raw
		}
	}
	if !e.charge(imageBytes) {
		return
	}
	e.images = append(e.images, img)
}

// unitSquareBox is the box the unit square covers once the transform has had
// its way with it.
func unitSquareBox(m matrix) (minX, minY, maxX, maxY float64) {
	first := true
	for _, c := range [][2]float64{{0, 0}, {1, 0}, {1, 1}, {0, 1}} {
		x, y := m.apply(c[0], c[1])
		if first {
			minX, minY, maxX, maxY = x, y, x, y
			first = false
			continue
		}
		minX, maxX = smaller(minX, x), larger(maxX, x)
		minY, maxY = smaller(minY, y), larger(maxY, y)
	}
	return minX, minY, maxX, maxY
}

func smaller(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func larger(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// intOf reads a whole number, or gives a default.
func intOf(o reader.Object, def int64) int64 {
	if v, ok := reader.ToInt(o); ok {
		return v
	}
	return def
}

// floatArray reads an array of numbers, or nothing.
func floatArray(d *reader.Document, o reader.Object) []float64 {
	arr, ok := reader.ToArray(resolve(d, o))
	if !ok {
		return nil
	}
	out := make([]float64, 0, len(arr))
	for _, e := range arr {
		v, ok := reader.ToFloat(resolve(d, e))
		if !ok {
			return nil
		}
		out = append(out, v)
	}
	return out
}
