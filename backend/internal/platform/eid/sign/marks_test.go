package sign

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	pdfcpumodel "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// onePagePDF is an empty A4 page.
const onePagePDF = "%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n" +
	"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"

// threePagePDF is three empty A4 pages.
const threePagePDF = "%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R 4 0 R 5 0 R]/Count 3>>endobj\n" +
	"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]>>endobj\n4 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]>>endobj\n" +
	"5 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The signer's signature and stamp go onto the page as images before it is
// signed; one that cannot — not an image, a page the document has not — stops it.
func TestASignersMarksAreDrawnOntoTheirPage(t *testing.T) {
	ctx := context.Background()
	out, err := ApplyMarks(ctx, []byte(onePagePDF), []Mark{
		{Page: 1, X: 36, Y: 120, Width: 160, Image: pngOf(t, 320, 100)},
		{Page: 1, X: 400, Y: 120, Width: 90, Image: pngOf(t, 200, 200)},
	})
	if err != nil {
		t.Fatalf("marks: %v", err)
	}
	if !bytes.Contains(out, []byte("/Image")) {
		t.Error("no image was drawn into the document")
	}
	for _, bad := range []Mark{{Page: 2, Width: 10, Image: pngOf(t, 4, 4)}, {Page: 1, Width: 10, Image: []byte("not an image")}} {
		if _, err := ApplyMarks(ctx, []byte(onePagePDF), []Mark{bad}); !errors.Is(err, ErrBadMark) {
			t.Errorf("mark on page %d answered %v, want ErrBadMark", bad.Page, err)
		}
	}
}

// The production container's file system is read-only: pdfcpu must never try
// to create its configuration directory, or every signature with a mark panics.
func TestPdfcpuNeverWritesAConfigDirectory(t *testing.T) {
	if pdfcpumodel.ConfigPath != "disable" {
		t.Fatalf("pdfcpu config path is %q, want disable", pdfcpumodel.ConfigPath)
	}
}

// A contract stamped on every page: one mark, drawn on each of them.
func TestAMarkForEveryPageIsOnEveryPage(t *testing.T) {
	ctx := context.Background()
	img := pngOf(t, 200, 200)
	one, err := ApplyMarks(ctx, []byte(threePagePDF), []Mark{{Page: 2, X: 400, Y: 40, Width: 90, Image: img}})
	if err != nil {
		t.Fatal(err)
	}
	all, err := ApplyMarks(ctx, []byte(threePagePDF), []Mark{{AllPages: true, X: 400, Y: 40, Width: 90, Image: img}})
	if err != nil {
		t.Fatal(err)
	}
	// A page that carries the mark names its image; the empty pages name none.
	marked := func(doc []byte) (pages []int) {
		t.Helper()
		ctx, err := api.ReadContext(context.Background(), bytes.NewReader(doc), pdfcpumodel.NewDefaultConfiguration())
		if err != nil {
			t.Fatal(err)
		}
		if err := ctx.EnsurePageCount(); err != nil {
			t.Fatal(err)
		}
		for n := 1; n <= ctx.PageCount; n++ {
			d, _, _, err := ctx.PageDict(context.Background(), n, true)
			if err != nil {
				t.Fatal(err)
			}
			res, _ := ctx.DereferenceDict(d["Resources"])
			if xo, _ := ctx.DereferenceDict(res["XObject"]); len(xo) > 0 {
				pages = append(pages, n)
			}
		}
		return pages
	}
	if got := marked(one); len(got) != 1 || got[0] != 2 {
		t.Errorf("a mark for page 2 is on pages %v", got)
	}
	if got := marked(all); len(got) != 3 {
		t.Errorf("a mark for every page is on pages %v", got)
	}
}

// A document already signed takes no image: drawing one rewrote the file under
// the earlier signature, and e-ID refused it (PDF_PRIOR_SIGNATURE_INVALID).
func TestASignedDocumentTakesNoMarks(t *testing.T) {
	signed := []byte(onePagePDF + "4 0 obj<</Type/Sig/ByteRange [0 10 20 30]>>endobj\n")
	if _, err := ApplyMarks(context.Background(), signed, []Mark{{Page: 1, Width: 90, Image: pngOf(t, 4, 4)}}); !errors.Is(err, ErrMarksOnSigned) {
		t.Fatalf("marks on a signed document answered %v, want ErrMarksOnSigned", err)
	}
	if out, err := ApplyMarks(context.Background(), signed, nil); err != nil || !bytes.Equal(out, signed) {
		t.Errorf("no marks changed a signed document: %v", err)
	}
}
