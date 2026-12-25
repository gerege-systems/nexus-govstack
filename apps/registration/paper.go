package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"image"
	_ "image/jpeg" // what a camera makes
	_ "image/png"  // and a screen
	"net/http"
	"strconv"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/oned"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// Noto Sans has the Mongolian letters. The licence is beside it.
var (
	//go:embed fonts/NotoSans-Regular.ttf
	fontRegular []byte
	//go:embed fonts/NotoSans-Bold.ttf
	fontBold []byte
)

// paper is a template being filled in. picture reads an image by its id.
type paper struct {
	pdf     *fpdf.Fpdf
	s       *Service
	sc      scope
	lang    string
	picture func(id string) (kind string, body []byte, err error)
	width   float64
}

var sizes = map[string]fpdf.SizeType{"": {Wd: 210, Ht: 297}, "A4": {Wd: 210, Ht: 297}, "A5": {Wd: 148, Ht: 210}, "card": {Wd: 85.6, Ht: 54}}

// print makes the PDF of a template.
func (t *Template) print(p paper) ([]byte, error) {
	size, orientation := sizes[t.Size], "P"
	if t.Landscape && t.Size != "card" {
		size.Wd, size.Ht = size.Ht, size.Wd
	}
	f := fpdf.NewCustom(&fpdf.InitType{OrientationStr: orientation, UnitStr: "mm", Size: size})
	f.SetMargins(0, 0, 0)
	f.SetCellMargin(0)
	f.SetAutoPageBreak(false, 0)
	f.AddUTF8FontFromBytes("Noto", "", fontRegular)
	f.AddUTF8FontFromBytes("Noto", "B", fontBold)
	f.SetTitle(printable(t.Name.in(p.lang)), true)
	f.SetCreator("Gerege Nexus Registration", true)
	f.SetLang(p.lang)
	f.AddPage()
	p.pdf, p.width = f, size.Wd
	if err := p.items(t.Items, 0, 0); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := f.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (p *paper) items(all []*Item, x, y float64) error {
	for _, i := range all {
		if !i.When.holds(p.s, p.sc) {
			continue
		}
		if err := p.item(i, x+i.X, y+i.Y); err != nil {
			return err
		}
	}
	return nil
}

func (p *paper) item(i *Item, x, y float64) error {
	f := p.pdf
	r, g, b := rgb(i.Color)
	f.SetTextColor(r, g, b)
	f.SetDrawColor(r, g, b)
	f.SetFillColor(r, g, b)
	f.SetLineWidth(0.3)
	text := filled(i.Text.in(p.lang), p.sc, nil)
	switch i.Type {
	case "group":
		return p.items(i.Items, x, y)
	case "line":
		f.Line(x, y, x+i.W, y+i.H)
	case "box":
		f.Rect(x, y, i.W, i.H, "D")
	case "text":
		size, width, style := i.Size, i.W, ""
		if size == 0 {
			size = 11
		}
		if width == 0 {
			width = max(p.width-x, 10)
		}
		if i.Bold {
			style = "B"
		}
		f.SetFont("Noto", style, size)
		f.SetXY(x, y)
		f.MultiCell(width, size*0.3528*1.4, printable(text), "", map[string]string{"center": "C", "right": "R"}[i.Align]+"T", false)
	case "image":
		kind, body, err := p.picture(i.Image)
		if err != nil {
			return err
		}
		options := fpdf.ImageOptions{ImageType: map[string]string{"image/png": "PNG", "image/jpeg": "JPG"}[kind]}
		f.RegisterImageOptionsReader(i.Image, options, bytes.NewReader(body))
		f.ImageOptions(i.Image, x, y, i.W, i.H, false, options, 0, "")
	case "qr":
		if text == "" {
			return nil
		}
		return p.qr(text, x, y, max(i.W, i.H, 15))
	}
	return f.Error()
}

// printable has a sign in place of what the letters of a PDF do not go up to,
// such as an emoji. With it nothing would be printed.
func printable(text string) string {
	return strings.Map(func(c rune) rune {
		if c > 0xFFFF {
			return '\uFFFD'
		}
		return c
	}, text)
}

func rgb(c string) (r, g, b int) {
	n, err := strconv.ParseInt(strings.TrimPrefix(c, "#"), 16, 32)
	if err != nil {
		return 0, 0, 0
	}
	return int(n >> 16 & 255), int(n >> 8 & 255), int(n & 255)
}

// qr draws a QR code (ISO/IEC 18004) as squares, sharp at any size.
func (p *paper) qr(text string, x, y, side float64) error {
	code, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 0, 0, map[gozxing.EncodeHintType]any{
		gozxing.EncodeHintType_CHARACTER_SET: "UTF-8", gozxing.EncodeHintType_MARGIN: 0, gozxing.EncodeHintType_ERROR_CORRECTION: "M"})
	if err != nil {
		return conflict("QR_CODE", "a QR code of the template cannot hold its text, which is of "+strconv.Itoa(len(text))+" bytes")
	}
	one := side / float64(code.GetWidth())
	for row := range code.GetHeight() {
		// Neighbours are one bar, so that no line shows between them.
		for from := 0; from < code.GetWidth(); from++ {
			to := from
			for to < code.GetWidth() && code.Get(to, row) {
				to++
			}
			if to > from {
				p.pdf.Rect(x+float64(from)*one, y+float64(row)*one, float64(to-from)*one, one, "F")
				from = to
			}
		}
	}
	return p.pdf.Error()
}

// The camera of a telephone makes twelve million pixels. Larger ones the page
// makes smaller. Reading one takes seconds and up to 200 MB, so only a few are
// read at once.
const (
	maxPixels   = 13_000_000
	scansAtOnce = 2
	scanWait    = 20 * time.Second
)

// scan reads a QR code or a bar code from a picture that a camera took.
func (g *registration) scan(r request) (any, error) {
	var in struct {
		Image string `json:"image"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(in.Image)
	if err != nil {
		return nil, invalid("image is a picture in base64")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width*config.Height > maxPixels {
		return nil, invalid("image is a PNG or JPEG picture of at most 13 megapixels")
	}
	select {
	case g.scans <- struct{}{}:
		defer func() { <-g.scans }()
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(scanWait):
		return nil, problem{Status: http.StatusServiceUnavailable, Code: "BUSY", Message: "too many pictures are being read now; try again shortly"}
	}
	picture, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, invalid("the picture is damaged")
	}
	hard := map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true}
	readers := []gozxing.Reader{qrcode.NewQRCodeReader(), oned.NewCode128Reader(), oned.NewCode39Reader(), oned.NewMultiFormatUPCEANReader(nil)}
	for _, reader := range readers {
		bits, err := gozxing.NewBinaryBitmapFromImage(picture)
		if err != nil {
			return nil, invalid("the picture is too small")
		}
		if found, err := reader.Decode(bits, hard); err == nil {
			return map[string]any{"text": limited(strings.ToValidUTF8(found.GetText(), ""))}, nil
		}
	}
	return nil, problem{Status: http.StatusUnprocessableEntity, Code: "NO_CODE", Message: "no code was found in the picture"}
}

// certificate is what a template can say of the result that it is.
func (g *registration) certificate(number, code string, res *Result) map[string]any {
	out := map[string]any{"number": number, "code": code, "url": g.address() + "/verify/" + code, "date": today().Format(dateLayout)}
	if until := res.until(); until != nil {
		out["validUntil"] = until.Format(dateLayout)
	}
	return out
}

func (r *Result) until() *time.Time {
	if r.Months == 0 {
		return nil
	}
	return new(today().AddDate(0, r.Months, 0))
}

// paper fills in a template for an application.
func (g *registration) paper(ctx context.Context, db querier, s *Service, t *Template, sc scope, lang string) ([]byte, error) {
	return t.print(paper{s: s, sc: sc, lang: lang, picture: func(id string) (kind string, body []byte, err error) {
		err = db.QueryRow(ctx, `SELECT type, body FROM pictures WHERE id::text = $1`, id).Scan(&kind, &body)
		if none(err) {
			err = conflict("NO_PICTURE", "the template has a picture that is not there")
		}
		return kind, body, err
	}})
}
