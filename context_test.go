package extract

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

// expiring is a context that runs out after a number of questions rather than
// a number of seconds, so that a test of "stops promptly" counts how much work
// was done after the deadline and does not depend on the machine's speed.
type expiring struct {
	context.Context
	left, asked int
}

func (c *expiring) Err() error {
	c.asked++
	if c.left--; c.left < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestTextContextAgreesWithTextWhenNothingStopsIt(t *testing.T) {
	d := pageWith(t, "BT /F1 12 Tf 20 100 Td (Hello) Tj ET", nil)
	want, err := Text(d, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := TextContext(context.Background(), d, 1)
	if err != nil || got != want {
		t.Fatalf("TextContext = %q, %v; Text = %q", got, err, want)
	}
	runs, err := RunsContext(context.Background(), d, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("RunsContext = %d runs, %v", len(runs), err)
	}
}

func TestTextContextRefusesACancelledContext(t *testing.T) {
	d := pageWith(t, "BT /F1 12 Tf 20 100 Td (Hello) Tj ET", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	text, err := TextContext(ctx, d, 1)
	if !errors.Is(err, context.Canceled) || text != "" {
		t.Fatalf("TextContext on a cancelled context = %q, %v", text, err)
	}
}

// onceExpired answers with an error on exactly one question and nil on every
// other, which is what tells a walk that remembers it was stopped from one
// that only reacts to the question it is asked.
type onceExpired struct {
	context.Context
	at, asked int
}

func (c *onceExpired) Err() error {
	c.asked++
	if c.asked == c.at {
		return context.Canceled
	}
	return nil
}

func TestAWalkThatWasStoppedStaysStopped(t *testing.T) {
	content := "BT /F1 12 Tf 20 100 Td " + strings.Repeat("(a) Tj ", 100000) + "ET"
	d := pageWith(t, content, nil)
	ctx := &onceExpired{Context: context.Background(), at: 3}
	if _, err := TextContext(ctx, d, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if ctx.asked > 8 {
		t.Errorf("the context was asked %d times: the walk went on after it was stopped", ctx.asked)
	}
}

func TestAFormThatWasStoppedStopsThePageThatDrewIt(t *testing.T) {
	// The context gives out on the question asked on entering the form; the
	// page that drew it has a hundred thousand operations still to go, and the
	// next time it looks it must see that it was stopped, not ask again and
	// be told all is well.
	content := "q /Fm1 Do Q BT " + strings.Repeat("(a) Tj ", 100000) + "ET"
	d := pageWith(t, content, func(w *reader.Writer, res reader.Dict) {
		form := w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
			"BBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(100), reader.Integer(100)},
		}, Raw: []byte("BT (b) Tj ET")})
		res["XObject"] = reader.Dict{"Fm1": form}
	})
	// Questions: the walk's first, the page's entry, the Do, the form's entry.
	ctx := &onceExpired{Context: context.Background(), at: 4}
	if _, err := TextContext(ctx, d, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if ctx.asked != 4 {
		t.Errorf("the context was asked %d times, want 4: the page went on after its form was stopped", ctx.asked)
	}
}

func TestTextContextRefusesBeforeDecodingAnything(t *testing.T) {
	// Page 99 does not exist: reading it is an error of its own, so the error
	// that comes back says which came first, the question or the work.
	d := pageWith(t, "BT /F1 12 Tf 20 100 Td (Hello) Tj ET", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TextContext(ctx, d, 99); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the context's", err)
	}
}

func TestTextContextAcceptsNoContext(t *testing.T) {
	d := pageWith(t, "BT /F1 12 Tf 20 100 Td (Hello) Tj ET", nil)
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("a nil context, documented to mean no bound, panicked: %v", r)
		}
	}()
	//lint:ignore SA1012 a nil context is documented to mean no bound
	text, err := TextContext(nil, d, 1) //nolint:staticcheck
	if err != nil || text != "Hello" {
		t.Fatalf("TextContext(nil) = %q, %v", text, err)
	}
}

func TestTextContextStopsWithinAFewOperationsOfItsDeadline(t *testing.T) {
	// A hundred thousand Tj on one page: the unbounded walk reads them all.
	content := "BT /F1 12 Tf 20 100 Td " + strings.Repeat("(a) Tj ", 100000) + "ET"
	d := pageWith(t, content, nil)

	ctx := &expiring{Context: context.Background(), left: 3}
	text, err := TextContext(ctx, d, 1)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a page read past its deadline came back with %q, %v", text, err)
	}
	if text != "" {
		t.Errorf("an unfinished page must not hand back the part it read: %q", text)
	}
	// Three answers before the deadline, the one that says so, and the check
	// at the end of the walk; the 100 000 operations are not each asked about.
	if ctx.asked > 8 {
		t.Errorf("the context was asked %d times: the walk went on after it was told to stop", ctx.asked)
	}
}
