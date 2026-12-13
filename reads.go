package extract

import (
	"errors"

	"github.com/go-pdfkit/reader"
)

// Every read of the document's structure the walk makes goes through the four
// methods below, and through nothing else: the reader refuses a load that
// passes its budget or its ceiling with an error, and an error dropped with a
// blank identifier is a refusal that reads as "there was nothing there" - a page
// that says nothing, with a nil error. errflow_r20_test.go is a tripwire for
// the common shapes (it does not prove no refusal is dropped; its doc comment
// lists what it does not hold), to be replaced by the fleet budgetgate rule.

// latch ends the walk with [ErrTooLarge] when err is the reader refusing a
// load (a budget, a ceiling, a nesting bound: every one wraps
// [reader.ErrOverBudget]) and says whether it did. Any other error is a
// malformed object, which is an absence for that one item and not an end of the
// page.
func (e *extractor) latch(err error) bool {
	if err == nil || !(errors.Is(err, reader.ErrOverBudget) || errors.Is(err, ErrTooLarge)) {
		return false
	}
	if e.err == nil {
		e.err = ErrTooLarge
	}
	return true
}

// resolve follows an indirect reference. It gives nil for a load that failed,
// which no To* accepts, and ends the walk when the failure is a refusal.
func (e *extractor) resolve(o reader.Object) reader.Object {
	out, err := e.doc.Resolve(o)
	if err != nil {
		e.latch(err)
		return nil
	}
	return out
}

// dict resolves an entry of a dictionary to a dictionary, as
// [reader.Document.GetDict] does, but with a refusal ending the walk.
func (e *extractor) dict(from reader.Dict, key reader.Name) (reader.Dict, bool) {
	return reader.ToDict(e.resolve(from.Get(key)))
}

// page is the page's dictionary, nil when it cannot be read.
func (e *extractor) page(i int) reader.Dict {
	p, err := e.doc.Page(i)
	e.latch(err)
	return p
}
