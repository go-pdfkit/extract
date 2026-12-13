package extract

import (
	"bytes"
	"compress/zlib"
	"runtime"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func savestackPage(t *testing.T, content []byte) *reader.Document {
	t.Helper()
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(content)
	_ = zw.Close()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	page := w.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(200), reader.Integer(200)},
		"Contents": w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: z.Bytes()}),
	})
	w.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	out, err := w.Finish(reader.Dict{"Root": w.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})})
	if err != nil {
		t.Fatal(err)
	}
	d, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func savestackAlloc(t *testing.T, content []byte) uint64 {
	t.Helper()
	d := savestackPage(t, content)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, _ = Text(d, 1)
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A million unmatched q operators cost what a million no-ops cost: the stack of
// saved states has a ceiling (it was 2.8 GiB for 4 million, from 17 KB).
func TestR16RSaveStackIsNotBounded(t *testing.T) {
	const n = 1 << 20
	plain := savestackAlloc(t, bytes.Repeat([]byte("n "), n))
	saved := savestackAlloc(t, bytes.Repeat([]byte("q "), n))
	t.Logf("%d no-ops: %d bytes; %d q: %d bytes", n, plain, n, saved)
	if saved > plain+(8<<20) {
		t.Errorf("%d unmatched q allocated %d MiB against %d MiB for %d no-ops", n, saved>>20, plain>>20, n)
	}
}

// A q past the ceiling is ignored with the Q that closes it, so the pairs that
// follow still match.
func TestSaveStackPastTheCeilingKeepsPairsMatched(t *testing.T) {
	var c bytes.Buffer
	for i := 0; i < maxSaveDepth+50; i++ {
		c.WriteString("q ")
	}
	for i := 0; i < maxSaveDepth+50; i++ {
		c.WriteString("Q ")
	}
	c.WriteString("Q Q") // unmatched: must not underflow
	if _, err := Text(savestackPage(t, c.Bytes()), 1); err != nil {
		t.Fatal(err)
	}
}

// The Q that closes an ignored q is ignored too: a translation made at the
// ceiling is still in force after the extra pairs close, where a Q that popped
// would have thrown it away.
func TestAnIgnoredQDoesNotPopTheStateBelowIt(t *testing.T) {
	var c strings.Builder
	c.WriteString(strings.Repeat("q ", maxSaveDepth))
	c.WriteString("1 0 0 1 100 0 cm ")
	c.WriteString(strings.Repeat("q ", 44))
	c.WriteString(strings.Repeat("Q ", 44))
	c.WriteString("BT /F1 10 Tf 0 100 Td (A) Tj ET")
	runs, err := Runs(pageWith(t, c.String(), nil), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].X != 100 {
		t.Errorf("runs = %+v, want one run at x=100", runs)
	}
}
