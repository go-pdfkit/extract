package extract

// Security-review round 5: the page's content is inflated up to the walk's byte
// budget and no further. The reader's own ceiling for one page is a gibibyte, so
// a page of flate that inflates to 64 MiB was held whole before the budget
// looked at it.

import (
	"bytes"
	"compress/zlib"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func TestAPageThatInflatesPastTheBudgetIsNotInflated(t *testing.T) {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(bytes.Repeat([]byte(" "), 64<<20))
	zw.Close()

	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	page := w.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(200), reader.Integer(200)},
		"Contents": w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: z.Bytes()}),
	})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := w.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	d, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	loweredBytes(t, 1<<20)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = Runs(d, 1)
	runtime.ReadMemStats(&after)
	// The reader stops inflating at the limit and says so; its error is what comes
	// back (it carries no sentinel to map to ErrTooLarge), with no partial page.
	if err == nil || errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "exceeds 1048577 bytes") {
		t.Fatalf("err = %v, want the reader's limit error", err)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Errorf("%d bytes allocated for a page limited to 1 MiB", got)
	}
}
