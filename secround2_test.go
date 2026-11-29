package extract

// Security round 2: a deadline limits how long a page is walked, not what the
// walk holds while it runs. The ceilings are lowered here, and every assertion
// is on the refusal, never on a clock.

import (
	"context"
	"errors"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func lowered(t *testing.T, ops, runs int) {
	t.Helper()
	o, r := maxOperations, maxRuns
	maxOperations, maxRuns = ops, runs
	t.Cleanup(func() { maxOperations, maxRuns = o, r })
}

// A form that draws itself eight times and shows one string would make 8^12
// runs; the ceiling refuses it long before, whatever the context says.
func TestFormFanOutIsRefusedByTheRunCeiling(t *testing.T) {
	prev := debug.SetMemoryLimit(1 << 30)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })
	lowered(t, 1<<25, 1000)
	form := "BT /F1 12 Tf (" + strings.Repeat("a", 64) + ") Tj ET" + strings.Repeat(" /Fm1 Do", 8)
	d := pageWith(t, "/Fm1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Fm1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"BBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: []byte(form)})}
	})
	if runs, err := Runs(d, 1); !errors.Is(err, ErrTooLarge) || runs != nil {
		t.Errorf("Runs: %d runs, %v", len(runs), err)
	}
	if text, err := Text(d, 1); !errors.Is(err, ErrTooLarge) || text != "" {
		t.Errorf("Text: %q, %v", text, err)
	}
	if _, err := RunsContext(context.Background(), d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("RunsContext: %v", err)
	}
	if _, err := TextContext(context.Background(), d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("TextContext: %v", err)
	}
	if _, err := Images(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Images: %v", err)
	}
}

func TestOperationCeilingRefusesALongPage(t *testing.T) {
	lowered(t, 50, 1<<21)
	d := pageWith(t, strings.Repeat("q Q ", 100), nil)
	if _, err := Runs(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Runs: %v", err)
	}
	// Without a context the walk is bounded all the same.
	if _, err := walkContext(nil, d, 1, false); !errors.Is(err, ErrTooLarge) { //nolint:staticcheck // nil is documented
		t.Errorf("walkContext(nil): %v", err)
	}
}

func TestAPageUnderTheCeilingsIsRead(t *testing.T) {
	lowered(t, 50, 5)
	d := pageWith(t, "BT /F1 12 Tf (hello) Tj ET", nil)
	text, err := Text(d, 1)
	if err != nil || !strings.Contains(text, "hello") {
		t.Fatalf("%q %v", text, err)
	}
}

// The ceilings are exact: a page of exactly the limit is read, one more is not.
func TestCeilingsAreExact(t *testing.T) {
	lowered(t, 10, 3)
	if _, err := Runs(pageWith(t, strings.Repeat("q Q ", 5), nil), 1); err != nil {
		t.Errorf("10 operations at a limit of 10: %v", err)
	}
	if _, err := Runs(pageWith(t, strings.Repeat("q Q ", 5)+"q", nil), 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("11 operations at a limit of 10: %v", err)
	}
	three := "BT /F1 12 Tf (a) Tj (b) Tj (c) Tj"
	if runs, err := Runs(pageWith(t, three, nil), 1); err != nil || len(runs) != 3 {
		t.Errorf("3 runs at a limit of 3: %d %v", len(runs), err)
	}
	if _, err := Runs(pageWith(t, three+" (d) Tj", nil), 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("4 runs at a limit of 3: %v", err)
	}
}
