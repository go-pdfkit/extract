package extract

// Security round 7: a form's content and a picture's samples were inflated at
// the reader's own ceiling (a gibibyte) and charged to the walk's budget
// afterwards, so the budget was judged on bytes already held. They are inflated
// to what the budget has left, and a stream that passes it is refused while it
// inflates.

import (
	"bytes"
	"compress/zlib"
	"errors"
	"runtime"
	"testing"

	"github.com/go-pdfkit/reader"
)

// bomb is n spaces stored deflated: a few hundred kilobytes that inflate to n.
func bomb(n int) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(bytes.Repeat([]byte(" "), n))
	_ = zw.Close()
	return z.Bytes()
}

// allocated is what fn made the runtime allocate, counted and not timed.
func allocated(fn func()) uint64 {
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	fn()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

func TestAFormThatInflatesPastTheBudgetIsNotInflated(t *testing.T) {
	z := bomb(96 << 20)
	d := pageWith(t, "/Fm1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"Filter": reader.Name("FlateDecode"),
			"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: z})}
	})
	loweredBytes(t, 1<<20)
	var err error
	got := allocated(func() { _, err = Runs(d, 1) })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("a form that inflates to 96 MiB under a 1 MiB budget: err = %v, want ErrTooLarge", err)
	}
	if got > 16<<20 {
		t.Errorf("%d bytes allocated for a form limited to 1 MiB", got)
	}
}

func TestAPictureThatInflatesPastTheBudgetIsNotInflated(t *testing.T) {
	z := bomb(96 << 20)
	d := pageWith(t, "/Im1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Im1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Filter": reader.Name("FlateDecode"),
			"Width":  reader.Integer(1), "Height": reader.Integer(1),
		}, Raw: z})}
	})
	loweredBytes(t, 1<<20)
	var err error
	got := allocated(func() { _, err = Images(d, 1) })
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("a picture that inflates to 96 MiB under a 1 MiB budget: err = %v, want ErrTooLarge", err)
	}
	if got > 16<<20 {
		t.Errorf("%d bytes allocated for a picture limited to 1 MiB", got)
	}
}

// What the budget has left is the limit, not what it started with: a form
// walked inside a form is judged against what the outer one left.
func TestTheDecodeLimitIsWhatTheBudgetHasLeft(t *testing.T) {
	z := bomb(3 << 20)
	d := pageWith(t, "/Fm1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"Filter": reader.Name("FlateDecode"),
			"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: z})}
	})
	// 3 MiB of spaces is a form of 3 MiB: it fits a budget of 3 MiB plus the
	// page's own 7 bytes, and not one byte less.
	loweredBytes(t, 7+3<<20)
	if _, err := Runs(d, 1); err != nil {
		t.Errorf("a form of exactly the budget: %v", err)
	}
	loweredBytes(t, 7+3<<20-1)
	if _, err := Runs(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a form one byte over the budget: %v", err)
	}
}

// A form whose filter chain is damaged is still skipped, as it always was: only
// the budget's refusal is an error.
func TestADamagedFormIsSkippedNotRefused(t *testing.T) {
	d := pageWith(t, "/Fm1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"Filter": reader.Name("NoSuchDecode"),
			"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: []byte("q Q")})}
	})
	if _, err := Runs(d, 1); err != nil {
		t.Errorf("a form with an unknown filter: %v", err)
	}
}

// A form that is a picture (a JPEG, say) is not content to walk, even when its
// bytes read like content.
func TestAFormThatIsAPictureIsNotWalked(t *testing.T) {
	d := pageWith(t, "/Fm1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"Filter": reader.Name("DCTDecode"),
			"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: []byte("BT /F1 12 Tf 20 100 Td (x) Tj ET")})}
	})
	runs, err := Runs(d, 1)
	if err != nil || len(runs) != 0 {
		t.Errorf("a form held as a JPEG gave %d runs, err %v", len(runs), err)
	}
}

// The picture that went past the budget is not handed back on the way out.
func TestARefusedPictureIsNotReturned(t *testing.T) {
	d := pageWith(t, "/Im1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Im1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Filter": reader.Name("FlateDecode"),
			"Width":  reader.Integer(1), "Height": reader.Integer(1),
		}, Raw: bomb(8 << 20)})}
	})
	loweredBytes(t, 1<<20)
	imgs, err := Images(d, 1)
	if !errors.Is(err, ErrTooLarge) || len(imgs) != 0 {
		t.Errorf("a refused picture: %d returned, err %v", len(imgs), err)
	}
}
