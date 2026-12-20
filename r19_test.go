package extract

import (
	"bytes"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
	"github.com/go-pdfkit/reader/budgetcheck"
)

func r19TotalAlloc() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.TotalAlloc
}

// r19InlinePage is a page of n filtered inline images with no /L, each
// inflating to inflated bytes, followed by one line of text.
func r19InlinePage(t *testing.T, n, inflated int) (*reader.Document, int) {
	t.Helper()
	data := r17Flate(r17Flate(make([]byte, inflated)))
	var c bytes.Buffer
	for range n {
		c.WriteString("BI /F [/Fl /Fl] ID ")
		c.Write(data)
		c.WriteString(" EI\n")
	}
	c.WriteString("BT /F1 12 Tf (tail) Tj ET")
	d := pageWith(t, c.String(), nil)
	return d, c.Len()
}

// The content scanner of a walk is the document's: the reader's trial decode
// of every filtered inline image with no /L is charged to the walk and to the
// delivery ceiling, even in a walk that does not want the pictures.
func TestR19InlineImageTrialDecodeIsCharged(t *testing.T) {
	const n, inflated = 16, 60 << 20
	d, content := r19InlinePage(t, n, inflated)
	runtime.GC()
	before := r19TotalAlloc()
	e, err := walkContext(nil, d, 1, false) //nolint:staticcheck // nil is documented
	spent := r19TotalAlloc() - before
	if spent > uint64(maxBytes) {
		t.Errorf("%d MiB decoded for %d bytes of content, walk charged %d bytes, err=%v", spent>>20, content, e.bytes, err)
	}
}

// The trial decodes see the walk's budget too, not only the ceiling.
func TestR19InlineImageTrialDecodeSeesTheWalkBudget(t *testing.T) {
	const n, inflated = 4, 60 << 20
	d, _ := r19InlinePage(t, n, inflated)
	loweredBytes(t, 1<<20)
	runtime.GC()
	before := r19TotalAlloc()
	_, err := Text(d, 1)
	spent := r19TotalAlloc() - before
	if spent > 8<<20 {
		t.Errorf("budget 1 MiB, %d MiB decoded, err=%v", spent>>20, err)
	}
}

// A scan the scanner refused is an error, never a page cut short.
func TestR19ScannerOverBudgetIsReported(t *testing.T) {
	d, _ := r19InlinePage(t, 1, 80<<20)
	text, err := Text(d, 1)
	if err == nil && !strings.Contains(text, "tail") {
		t.Errorf("the scanner refused an inline image over its budget; Text returned success without the text after it")
	}
}

// With the pictures wanted, an inline image is decoded through the document,
// so the delivery ceiling sees it.
func TestR19InlineImagesAreHeldByTheDeliveryCeiling(t *testing.T) {
	const n, inflated = 4, 60 << 20
	d, content := r19InlinePage(t, n, inflated)
	imgs, err := Images(d, 1)
	var held int
	for _, im := range imgs {
		held += len(im.Data)
	}
	ceiling := 32*(content+64<<10) + 8<<20
	if held > ceiling {
		t.Errorf("%d MiB held past a delivery ceiling of %d MiB, err=%v", held>>20, ceiling>>20, err)
	}
}

// An inline image that declares its /L is not trial-decoded by the scanner, so
// the decode of the walk itself is the only one, and it must see the ceiling.
func TestR19InlineImageWithLengthIsHeldByTheDeliveryCeiling(t *testing.T) {
	const n, inflated = 4, 60 << 20
	data := r17Flate(r17Flate(make([]byte, inflated)))
	var c bytes.Buffer
	for range n {
		c.WriteString("BI /F [/Fl /Fl] /L " + strconv.Itoa(len(data)) + " ID ")
		c.Write(data)
		c.WriteString(" EI\n")
	}
	d := pageWith(t, c.String(), nil)
	imgs, err := Images(d, 1)
	var held int
	for _, im := range imgs {
		held += len(im.Data)
	}
	ceiling := 32*(c.Len()+64<<10) + 8<<20
	if held > ceiling {
		t.Errorf("%d MiB held past a delivery ceiling of %d MiB, err=%v", held>>20, ceiling>>20, err)
	}
}

// A ToUnicode the ceiling refused is an error: the font read without its map
// would answer, and answer wrongly.
func TestR19FontRefusedByTheCeilingIsAnError(t *testing.T) {
	cmap := "1 beginbfchar <41> <005A> endbfchar" + strings.Repeat(" ", 512<<10)
	page := func(draws int) *reader.Document {
		return pageWith(t, strings.Repeat("/Fm1 Do ", draws)+"BT /F2 12 Tf (A) Tj ET", func(w *reader.Writer, res reader.Dict) {
			f := simpleFont(w)
			f["ToUnicode"] = w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: r17Flate([]byte(cmap))})
			res["Font"].(reader.Dict)["F2"] = w.Add(f)
			res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
				"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
				"Filter": reader.Name("FlateDecode"),
				"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
			}, Raw: r17Flate(bytes.Repeat([]byte(" "), 1<<20))})}
		})
	}
	control, err := Text(page(0), 1)
	if err != nil || !strings.Contains(control, "Z") {
		t.Fatalf("control: %q %v", control, err)
	}
	for _, draws := range []int{7, 8} {
		got, err := Text(page(draws), 1)
		if err == nil && !strings.Contains(got, "Z") {
			t.Errorf("%d draws: the font's ToUnicode was refused, Text returned %q as success", draws, strings.TrimSpace(got))
		}
	}
}

// No walk of this package decodes through the reader's package-level
// functions: they are charged to nothing. Every decode goes through a Document
// method, which is charged to the document's delivery ceiling.
func TestNoPackageLevelDecodeIsCalled(t *testing.T) {
	// Every package of the module, subpackages included, and every identifier
	// that resolves to one of those functions: a call, a function value, an
	// aliased or dot import.
	uses, checked, err := budgetcheck.Check(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uses {
		t.Errorf("%s: use the Document method, charged to the ceiling", u)
	}
	if checked < 5 {
		t.Fatalf("only %d sources checked", checked)
	}
}
