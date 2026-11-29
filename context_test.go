package extract

import (
	"context"
	"errors"
	"strings"
	"testing"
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
