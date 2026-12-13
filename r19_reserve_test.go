package extract

import (
	"context"
	"errors"
	"testing"
)

// ⛔ A decode in flight RESERVES: the steps it has taken are summed, so a
// stream decoded in many small steps cannot hold the whole budget on top of
// what the walk already holds (the peak used to approach twice the limit).
func TestTheChargeHookSumsTheStepsOfOneDecode(t *testing.T) {
	loweredBytes(t, 100)
	e := &extractor{bytes: 40}
	for i := range 2 {
		if err := e.chargeDecode(30); err != nil {
			t.Fatalf("step %d, which fits with the one before it, was refused: %v", i, err)
		}
	}
	if err := e.chargeDecode(1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a step past what is left, counting the steps before it: %v", err)
	}
	if !errors.Is(e.err, ErrTooLarge) {
		t.Fatal("the walk did not end")
	}
}

// A walk that has already ended, for whatever reason, takes no further step of
// a decode in flight, however small.
func TestAnEndedWalkTakesNoFurtherDecodeStep(t *testing.T) {
	loweredBytes(t, 100)
	e := &extractor{err: context.Canceled}
	if err := e.chargeDecode(1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a step of a decode in an ended walk: %v", err)
	}
	if e.pending != 0 {
		t.Fatalf("the ended walk reserved %d bytes", e.pending)
	}
}
