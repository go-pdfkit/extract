package extract

// Security round 5: the operation and run counts bound how many things a page
// asks for, not what they weigh, and a deadline bounds time, not memory. The
// byte budget bounds what the walk holds. Every assertion is on a refusal or on
// bytes the runtime counted, never on a clock.

import (
	"context"
	"errors"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func loweredBytes(t *testing.T, n int64) {
	t.Helper()
	old := maxBytes
	maxBytes = n
	t.Cleanup(func() { maxBytes = old })
}

func liveHeap() uint64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// simpleFontCost is what reading simpleFont charges: the entry plus what the
// font holds, its width runs included (pdffont counts them in HeldBytes). It is
// measured from a walk with room to spare, so the tests state their budgets
// against the real cost and not against a constant that the font may outgrow.
func simpleFontCost(t *testing.T) int64 {
	t.Helper()
	const content = "/F1 12 Tf"
	loweredBytes(t, 1<<30)
	e, err := walkContext(nil, pageWith(t, content, nil), 1, false) //nolint:staticcheck // nil is documented
	if err != nil {
		t.Fatal(err)
	}
	cost := e.bytes - int64(len(content))
	if cost < fontBytes {
		t.Fatalf("a font costs %d, less than its entry %d", cost, fontBytes)
	}
	return cost
}

// A stream of one operator, repeated, keeps what it shows. With the budget the
// live heap stays under it; without, the same stream holds several times that.
func TestByteBudgetBoundsLiveHeapOnARepeatingStream(t *testing.T) {
	prev := debug.SetMemoryLimit(1 << 30)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })
	const budget = 16 << 20
	page := "BT /F1 12 Tf " + strings.Repeat("(aaaaaaaa) Tj ", 600_000) + "ET"
	d := pageWith(t, page, nil)

	measure := func(limit int64) (uint64, error) {
		loweredBytes(t, limit)
		before := liveHeap()
		e, err := walkContext(nil, d, 1, false) //nolint:staticcheck // nil is documented
		after := liveHeap()
		runtime.KeepAlive(e)
		if after < before {
			return 0, err
		}
		return after - before, err
	}

	held, err := measure(budget)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a budget of %d bytes: %v", budget, err)
	}
	if held > budget {
		t.Fatalf("live heap %d bytes after the walk, over the budget of %d", held, budget)
	}
	// The control: the same stream, budget lifted, holds far more.
	free, err := measure(1 << 40)
	if err != nil {
		t.Fatal(err)
	}
	if free < 3*budget {
		t.Fatalf("control held only %d bytes: the stream does not exercise the budget", free)
	}
	t.Logf("live heap: %d MB with the budget, %d MB without", held>>20, free>>20)
}

func TestByteBudgetRefusesContentOverTheBudget(t *testing.T) {
	d := pageWith(t, strings.Repeat("q Q ", 1000), nil)
	loweredBytes(t, 3999)
	if _, err := Runs(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Runs: %v", err)
	}
	loweredBytes(t, 4000)
	if _, err := Runs(d, 1); err != nil {
		t.Errorf("content of exactly the budget: %v", err)
	}
}

func formPage(t *testing.T, body string, draws int) *reader.Document {
	t.Helper()
	return pageWith(t, strings.Repeat("/Fm1 Do ", draws), func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"BBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: []byte(body)})}
	})
}

// A form's content counts while it is walked and is given back after: eight
// draws of a form that fits once go through, one that cannot fit does not.
func TestByteBudgetChargesAFormOnlyWhileItIsWalked(t *testing.T) {
	form := strings.Repeat("q Q ", 500) // 2000 bytes
	d := formPage(t, form, 8)           // page content 64 bytes
	loweredBytes(t, 64+2000)
	if _, err := Runs(d, 1); err != nil {
		t.Errorf("eight draws of a form that fits once: %v", err)
	}
	loweredBytes(t, 64+1999)
	if _, err := Runs(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a form over the budget: %v", err)
	}
}

func imagePage(t *testing.T, size int) *reader.Document {
	t.Helper()
	return pageWith(t, "/Im1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Im1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Width": reader.Integer(1), "Height": reader.Integer(1),
		}, Raw: make([]byte, size)})}
	})
}

// A picture's decoded data counts when it is wanted, and only the entry for it
// when it is not.
func TestByteBudgetChargesDecodedPictures(t *testing.T) {
	d := imagePage(t, 100_000)
	loweredBytes(t, 50_000)
	if _, err := Images(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Images with 100 kB of picture and a budget of 50 kB: %v", err)
	}
	if _, err := Text(d, 1); err != nil {
		t.Errorf("Text leaves the picture undecoded: %v", err)
	}
	loweredBytes(t, 7+imageBytes-1)
	if _, err := Text(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("the entry for a picture is charged too: %v", err)
	}
	loweredBytes(t, 7+imageBytes+100_000)
	if imgs, err := Images(d, 1); err != nil || len(imgs) != 1 {
		t.Errorf("a picture that fits: %d %v", len(imgs), err)
	}
}

// A font written into the resources is read once per walk, like one named by
// reference, and charged once: it used to be read and charged at every Tf.
func TestByteBudgetChargesAnInlineFontOnce(t *testing.T) {
	const tfs = 100
	inline := func(t *testing.T) *reader.Document {
		return pageWith(t, strings.Repeat("/F2 12 Tf ", tfs), func(w *reader.Writer, res reader.Dict) {
			res["Font"] = reader.Dict{"F2": simpleFont(w)}
		})
	}
	content := int64(len(strings.Repeat("/F2 12 Tf ", tfs)))
	loweredBytes(t, content+fontBytes/2)
	if _, err := Runs(inline(t), 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one read of an inline font, not paid for: %v", err)
	}
	cost := simpleFontCost(t)
	loweredBytes(t, content+cost+100)
	if _, err := Runs(inline(t), 1); err != nil {
		t.Errorf("a hundred Tf of one inline font, charged once: %v", err)
	}
	loweredBytes(t, int64(len(strings.Repeat("/F1 12 Tf ", tfs)))+cost)
	if _, err := Runs(pageWith(t, strings.Repeat("/F1 12 Tf ", tfs), nil), 1); err != nil {
		t.Errorf("a hundred Tf of one referenced font: %v", err)
	}
}

// An embedded program is charged at its decoded size, whether or not it parses.
func TestByteBudgetChargesAnEmbeddedProgram(t *testing.T) {
	good := pageWith(t, "/F2 12 Tf", func(w *reader.Writer, res reader.Dict) {
		res["Font"].(reader.Dict)["F2"] = w.Add(embeddedFont(w, nil))
	})
	loweredBytes(t, 20_000)
	if _, err := Runs(good, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a program over the budget: %v", err)
	}
	bad := pageWith(t, "/F2 12 Tf", func(w *reader.Writer, res reader.Dict) {
		f := embeddedFont(w, nil)
		file := w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: make([]byte, 50_000)})
		f["FontDescriptor"] = w.Add(reader.Dict{
			"Type": reader.Name("FontDescriptor"), "FontName": reader.Name("X"),
			"Flags": reader.Integer(32), "FontFile2": file,
		})
		res["Font"].(reader.Dict)["F2"] = w.Add(f)
	})
	loweredBytes(t, 20_000)
	if _, err := Runs(bad, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a program that does not parse is still held: %v", err)
	}
}

// A TJ array shows several strings in one operation: once the budget is spent
// on the first of them the others add nothing and the walk ends.
func TestByteBudgetEndsAWalkMidOperation(t *testing.T) {
	content := "BT /F1 12 Tf [(a) (b) (c)] TJ ET"
	cost := simpleFontCost(t)
	loweredBytes(t, int64(len(content))+cost+runBytes+1) // room for one run
	d := pageWith(t, content, nil)
	e, err := walkContext(nil, d, 1, false) //nolint:staticcheck // nil is documented
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("%v", err)
	}
	if len(e.runs) != 1 {
		t.Fatalf("%d runs kept past the budget, want 1", len(e.runs))
	}
}

// Once a walk has ended, for whatever reason, nothing more is charged and
// nothing more is kept.
func TestChargeAfterTheWalkEndedKeepsNothing(t *testing.T) {
	e := &extractor{err: context.Canceled}
	if e.charge(1) || e.bytes != 0 {
		t.Fatalf("charged after the walk ended: bytes=%d", e.bytes)
	}
}
