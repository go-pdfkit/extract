package extract

import (
	"bytes"
	"compress/zlib"
	"errors"
	"testing"

	"github.com/go-pdfkit/reader"
)

func flatePicturePage(t *testing.T, size int) *reader.Document {
	t.Helper()
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(make([]byte, size))
	_ = zw.Close()
	return pageWith(t, "/Im1 Do", func(w *reader.Writer, res reader.Dict) {
		res["XObject"] = reader.Dict{"Im1": w.Add(&reader.Stream{Dict: reader.Dict{
			"Type": reader.Name("XObject"), "Subtype": reader.Name("Image"),
			"Width": reader.Integer(1), "Height": reader.Integer(1),
			"Filter": reader.Name("FlateDecode"),
		}, Raw: z.Bytes()})}
	})
}

// ⛔ THE CALLER'S OWN LIMIT HOLDS. A walk binds the document to its own account
// for the time it runs, and it used to REPLACE the budget the caller had set:
// a document that refused any filter past one byte decoded a 4 KiB picture
// all the same, so the caller's per-filter bound was a bound for every
// consumer but this one.
func TestAWalkKeepsTheStricterLimitTheCallerSet(t *testing.T) {
	d := flatePicturePage(t, 4096)
	d.SetDecodeBudget(reader.DecodeBudget{Limit: 16})
	if _, err := Images(d, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a picture past the caller's limit of 16 bytes: err=%v", err)
	}
	if got := d.DecodeBudget(); got.Limit != 16 {
		t.Fatalf("the walk left the document's limit at %d", got.Limit)
	}
	// A caller's limit above what the walk allows is the walk's.
	d = flatePicturePage(t, 4096)
	d.SetDecodeBudget(reader.DecodeBudget{Limit: 1 << 40})
	if imgs, err := Images(d, 1); err != nil || len(imgs) != 1 {
		t.Fatalf("a picture under both limits: %d images, err=%v", len(imgs), err)
	}
}
