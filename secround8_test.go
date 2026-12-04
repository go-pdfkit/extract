package extract

// Security round 8: the reader's decode budget is installed on the document for
// the walk, so a stream decoded inside pdffont (a ToUnicode map) is bounded by
// the walk's account, and a composite font's program is charged.

import (
	"bytes"
	"compress/zlib"
	"errors"
	"strings"
	"testing"

	"github.com/go-pdfkit/pdffont"
	"github.com/go-pdfkit/reader"
)

func TestTheChargeHookRefusesWhatDoesNotFit(t *testing.T) {
	loweredBytes(t, 100)
	e := &extractor{bytes: 40}
	if err := e.chargeDecode(60); err != nil {
		t.Fatalf("a growth that fits was refused: %v", err)
	}
	if err := e.chargeDecode(61); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a growth past the room: %v", err)
	}
	if !errors.Is(e.err, ErrTooLarge) {
		t.Fatal("the walk did not end")
	}
	if err := e.chargeDecode(1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a walk already over took a growth: %v", err)
	}
}

func TestAFontReadAfterTheWalkEndedIsNotKept(t *testing.T) {
	e := &extractor{err: ErrTooLarge}
	if f := e.readFont(reader.Dict{"Subtype": reader.Name("Type1")}); f != nil {
		t.Fatalf("a font was read after the walk ended: %v", f)
	}
}

// A ToUnicode map is decoded inside pdffont. With the budget on the document, a
// map that does not fit ends the walk; without it nothing here would see it.
func TestAToUnicodeMapIsChargedToTheWalk(t *testing.T) {
	var packed bytes.Buffer
	zw := zlib.NewWriter(&packed)
	zw.Write(bytes.Repeat([]byte(" "), 1<<20))
	zw.Close()
	cmap := packed.Bytes()
	content := "/F2 12 Tf" + strings.Repeat(" ", 2<<20)
	build := func(t *testing.T) *reader.Document {
		return pageWith(t, content, func(w *reader.Writer, res reader.Dict) {
			f := simpleFont(w)
			f["ToUnicode"] = w.Add(&reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: cmap})
			res["Font"] = reader.Dict{"F2": w.Add(f)}
		})
	}
	// The page's own content holds all but 30 000 bytes of the account when the
	// font is read, and the map inflates in 32 KiB steps: the first step does
	// not fit, and the hook ends the walk.
	loweredBytes(t, int64(len(content))+30_000)
	if _, err := Runs(build(t), 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a ToUnicode map over the budget: %v", err)
	}
	loweredBytes(t, int64(len(content))+8<<20)
	if _, err := Runs(build(t), 1); err != nil {
		t.Errorf("the same map with room: %v", err)
	}
}

// A composite font's program is held, and charged, though it is never parsed.
func TestACompositeFontProgramIsCharged(t *testing.T) {
	d := pageWith(t, "/F2 12 Tf", func(w *reader.Writer, res reader.Dict) {
		file := w.Add(&reader.Stream{Dict: reader.Dict{}, Raw: make([]byte, 50_000)})
		desc := w.Add(reader.Dict{"Type": reader.Name("FontDescriptor"), "FontName": reader.Name("X"),
			"Flags": reader.Integer(4), "FontFile2": file})
		cid := w.Add(reader.Dict{"Type": reader.Name("Font"), "Subtype": reader.Name("CIDFontType2"),
			"BaseFont": reader.Name("X"), "FontDescriptor": desc})
		res["Font"] = reader.Dict{"F2": w.Add(reader.Dict{"Type": reader.Name("Font"),
			"Subtype": reader.Name("Type0"), "BaseFont": reader.Name("X"),
			"Encoding": reader.Name("Identity-H"), "DescendantFonts": reader.Array{cid}})}
	})
	p, _ := d.Page(1)
	res, _ := d.GetDict(p, "Resources")
	fonts, _ := d.GetDict(res, "Font")
	dict, _ := d.GetDict(fonts, "F2")
	f := pdffont.Read(d, dict)
	if f.Kind() != pdffont.Composite {
		t.Skipf("kind %v", f.Kind())
	}
	if got := attachProgram(f); got < 50_000 {
		t.Fatalf("a composite program was charged %d bytes, want its 50000", got)
	}
}
