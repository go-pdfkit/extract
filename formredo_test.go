package extract

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"

	"github.com/go-pdfkit/reader"
)

func r17Flate(b []byte) []byte {
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
	_, _ = zw.Write(b)
	_ = zw.Close()
	return z.Bytes()
}

func r17FormFile(t *testing.T, formBytes, draws int) *reader.Document {
	t.Helper()
	w := reader.NewWriter("1.7")
	pagesRef := w.Reserve()
	f := w.Add(&reader.Stream{Dict: reader.Dict{
		"Type": reader.Name("XObject"), "Subtype": reader.Name("Form"),
		"BBox":   reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(1), reader.Integer(1)},
		"Filter": reader.Name("FlateDecode"),
	}, Raw: r17Flate(bytes.Repeat([]byte(" "), formBytes))})
	page := w.Add(reader.Dict{
		"Type": reader.Name("Page"), "Parent": pagesRef,
		"MediaBox":  reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(200), reader.Integer(200)},
		"Resources": reader.Dict{"XObject": reader.Dict{"F": f}},
		"Contents":  w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: r17Flate([]byte(strings.Repeat("/F Do ", draws)))}),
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

// A form drawn again is delivered again: every Do is on the reader's delivery
// account, though the walk gives the form's bytes back after each. A file of a
// few KB must not make the walk decode a form a thousand times.
func TestR17FormDecodedAgainAtEveryDoIsCharged(t *testing.T) {
	const form = 2 << 20
	d := r17FormFile(t, form, 1)
	if _, err := Text(d, 1); err != nil {
		t.Fatalf("one draw: %v", err)
	}
	d = r17FormFile(t, form, 64) // 128 MiB delivered by a file of a few KB
	_, err := Text(d, 1)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("64 draws of a 2 MiB form: err = %v, want ErrTooLarge", err)
	}
	// Each walk opens its own scope, so the refusal is the walk's, not a leftover.
	if _, err := Text(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("the refused document read again: err = %v", err)
	}
}
