package extract

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"testing"

	"github.com/go-pdfkit/reader"
)

func r20Deflate(b []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

// r20ObjStmFontFile: one page saying (Hello) in /F1, where /F1 (object 100) is
// held in an object stream that decodes to `decoded` bytes.
func r20ObjStmFontFile(decoded int) []byte { return r20ObjStmFile(decoded, false) }

// r20ObjStmFile is the same with, when resources is true, object 100 being
// the page's whole /Resources dictionary instead of the font.
func r20ObjStmFile(decoded int, resources bool) []byte {
	var body bytes.Buffer
	body.WriteString("%PDF-1.5\n")
	offs := map[int]int{}
	obj := func(n int, s string) {
		offs[n] = body.Len()
		fmt.Fprintf(&body, "%d 0 obj\n%s\nendobj\n", n, s)
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	res := "<< /Font << /F1 100 0 R >> >>"
	if resources {
		res = "100 0 R"
	}
	obj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources "+res+" >>")
	content := "BT /F1 12 Tf 10 100 Td (Hello) Tj ET"
	obj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	payload := bytes.Repeat([]byte{' '}, decoded)
	head := "100 0 "
	copy(payload, head)
	member := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"
	if resources {
		member = "<< /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >>"
	}
	copy(payload[len(head):], member)
	data := r20Deflate(r20Deflate(payload))
	offs[1000] = body.Len()
	fmt.Fprintf(&body, "1000 0 obj\n<< /Type /ObjStm /N 1 /First %d /Filter [/FlateDecode /FlateDecode] /Length %d >>\nstream\n", len(head), len(data))
	body.Write(data)
	body.WriteString("\nendstream\nendobj\n")
	const size, xrefNum = 1002, 1001
	xrefOff := body.Len()
	offs[xrefNum] = xrefOff
	var w bytes.Buffer
	row := func(f1, f2, f3 int) {
		w.Write([]byte{byte(f1), byte(f2 >> 24), byte(f2 >> 16), byte(f2 >> 8), byte(f2), byte(f3 >> 8), byte(f3)})
	}
	for n := 0; n < size; n++ {
		if n == 100 {
			row(2, 1000, 0)
		} else if off, ok := offs[n]; ok {
			row(1, off, 0)
		} else {
			row(0, 0, 65535)
		}
	}
	xd := r20Deflate(w.Bytes())
	fmt.Fprintf(&body, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n", xrefNum, size, len(xd))
	body.Write(xd)
	body.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&body, "startxref\n%d\n%%%%EOF\n", xrefOff)
	return body.Bytes()
}

// A font whose load the reader refuses is not a page that says nothing: the
// walk ends with ErrTooLarge, and a font that loads is read as before.
func TestARefusedFontLoadEndsTheWalkWithErrTooLarge(t *testing.T) {
	for _, decoded := range []int{1 << 10, 12 << 20} {
		file := r20ObjStmFontFile(decoded)
		d, err := reader.Open(file)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		text, err := Text(d, 1)
		_, gerr := d.Get(reader.Ref{Num: 100})
		if decoded > 1<<20 {
			if gerr == nil {
				t.Fatalf("objstm of %d B: the reader no longer refuses the font, the test proves nothing", decoded)
			}
			if !errors.Is(err, ErrTooLarge) {
				t.Errorf("objstm of %d B: reader refused the font (%v), Text = %q, %v; want ErrTooLarge", decoded, gerr, text, err)
			}
		} else if err != nil || text != "Hello" {
			t.Errorf("objstm of %d B: Text = %q, %v; want Hello, nil", decoded, text, err)
		}
	}
	// The caller's own stricter limit, the same way.
	file := r20ObjStmFontFile(256 << 10)
	d, err := reader.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	d.SetDecodeBudget(reader.DecodeBudget{Limit: 64 << 10})
	text, err := Text(d, 1)
	_, gerr := d.Get(reader.Ref{Num: 100})
	if gerr == nil {
		t.Fatal("the caller's Limit no longer refuses the font, the test proves nothing")
	}
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("caller Limit: reader refused the font (%v), Text = %q, %v; want ErrTooLarge", gerr, text, err)
	}
}

// The page's /Resources held where the reader refuses to load it ends the walk
// with ErrTooLarge too, not a page with no fonts.
func TestARefusedResourcesLoadEndsTheWalkWithErrTooLarge(t *testing.T) {
	for _, decoded := range []int{1 << 10, 12 << 20} {
		d, err := reader.Open(r20ObjStmFile(decoded, true))
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		_, err = Text(d, 1)
		_, gerr := d.Get(reader.Ref{Num: 100})
		if (decoded > 1<<20) != (gerr != nil) {
			t.Fatalf("objstm of %d B: the reader answered %v, the test proves nothing", decoded, gerr)
		}
		if got := errors.Is(err, ErrTooLarge); got != (gerr != nil) {
			t.Errorf("objstm of %d B: Text err = %v, reader refusal = %v", decoded, err, gerr)
		}
	}
}

// A refused /Resources ends the walk before the content is run: nothing is
// gathered, so no run drawn without its fonts comes back beside the error.
func TestARefusedResourcesLoadRunsNoContent(t *testing.T) {
	d, err := reader.Open(r20ObjStmFile(12<<20, true))
	if err != nil {
		t.Fatal(err)
	}
	e, err := walkContext(nil, d, 1, false)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if len(e.runs) != 0 {
		t.Errorf("%d runs gathered after the resources were refused", len(e.runs))
	}
}

// With no CropBox the visible area is the MediaBox, wherever its corner is.
func TestThePageBoxFallsBackToTheMediaBox(t *testing.T) {
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	page := reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox":  reader.Array{reader.Integer(10), reader.Integer(20), reader.Integer(210), reader.Integer(220)},
		"Contents":  w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: []byte("BT /F1 10 Tf 30 100 Td (a) Tj ET")}),
		"Resources": reader.Dict{"Font": reader.Dict{"F1": w.Add(simpleFont(w))}},
	}
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"),
		"Kids": reader.Array{w.Add(page)}, "Count": reader.Integer(1)})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	d, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := Runs(d, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("%d runs, %v", len(runs), err)
	}
	if runs[0].X != 20 || runs[0].Y != 80 {
		t.Errorf("run at (%v, %v), want (20, 80)", runs[0].X, runs[0].Y)
	}
}

// A caller's stricter Limit is not the document's account: the widths of a
// CIDFont are read in full under it, and the run is as wide as without it.
func TestACallerLimitAloneKeepsEveryWidthThroughExtract(t *testing.T) {
	build := func() *reader.Document {
		return pageWith(t, "BT /F2 10 Tf 10 100 Td <00050005000500050005> Tj ET", func(w *reader.Writer, res reader.Dict) {
			list := make(reader.Array, 2000)
			for i := range list {
				list[i] = reader.Integer(250)
			}
			kid := reader.Dict{"Subtype": reader.Name("CIDFontType2"), "DW": reader.Integer(1000),
				"W": reader.Array{reader.Integer(0), list}}
			res["Font"].(reader.Dict)["F2"] = w.Add(reader.Dict{"Subtype": reader.Name("Type0"),
				"Encoding": reader.Name("Identity-H"), "DescendantFonts": reader.Array{w.Add(kid)}})
		})
	}
	d := build()
	runs, err := Runs(d, 1)
	if err != nil || len(runs) == 0 {
		t.Fatalf("control: %v, %d runs", err, len(runs))
	}
	want := runs[0].Width
	d = build()
	d.SetDecodeBudget(reader.DecodeBudget{Limit: 64 << 10})
	runs, err = Runs(d, 1)
	if len(runs) == 0 {
		t.Fatalf("limited: %v, no runs", err)
	}
	if err != nil || runs[0].Width != want {
		t.Errorf("run width %v, err %v; want %v, nil", runs[0].Width, err, want)
	}
}
