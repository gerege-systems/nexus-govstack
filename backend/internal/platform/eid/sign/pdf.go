/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // decode a JPEG mark
	_ "image/png"  // decode a PNG mark
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	pdfcpumodel "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	pdfcputypes "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// applyVisualAssets overlays the organisation's stamp and the citizen's
// signature on the last page, bottom right, stamp to the left of the signature.
func (u *usecase) applyVisualAssets(ctx context.Context, pdfBytes []byte, signatureURL, stampURL string) []byte {
	out := pdfBytes
	if image := u.fetchAssetImage(ctx, stampURL); image != nil {
		if stamped, err := overlayImageLastPage(ctx, out, image, "scale:0.20, pos:br, off:-170 30, rot:0"); err == nil {
			out = stamped
		} else {
			slog.WarnContext(ctx, "eidsign: could not overlay the stamp; continuing without it", "error", err)
		}
	}
	if image := u.fetchAssetImage(ctx, signatureURL); image != nil {
		if signed, err := overlayImageLastPage(ctx, out, image, "scale:0.15, pos:br, off:-30 30, rot:0"); err == nil {
			out = signed
		} else {
			slog.WarnContext(ctx, "eidsign: could not overlay the signature; continuing without it", "error", err)
		}
	}
	return out
}

// fetchAssetImage downloads one user-supplied image. Anything that goes wrong
// answers nil: this is decoration on a document that is about to be signed, and
// none of it is worth failing the signature over.
func (u *usecase) fetchAssetImage(ctx context.Context, imageURL string) []byte {
	imageURL = strings.TrimSpace(imageURL)
	if imageURL == "" {
		return nil
	}
	// HTTPS only: file://, http:// and the rest are refused before the client
	// with its SSRF guard is even asked.
	if parsed, err := url.Parse(imageURL); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		slog.WarnContext(ctx, "eidsign: refusing an image URL that is not https")
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, http.NoBody)
	if err != nil {
		return nil
	}
	resp, err := u.assetClient.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return nil
	}
	image, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil || len(image) == 0 {
		return nil
	}
	return image
}

// overlayImageLastPage stamps an image onto the last page only.
func overlayImageLastPage(ctx context.Context, pdfBytes, imageBytes []byte, description string) ([]byte, error) {
	conf := pdfcpumodel.NewDefaultConfiguration()
	pages, err := api.PageCount(ctx, bytes.NewReader(pdfBytes), conf)
	if err != nil || pages < 1 {
		return nil, fmt.Errorf("eidsign: count the pages: %w", err)
	}
	watermark, err := api.ImageWatermarkForReader(ctx, bytes.NewReader(imageBytes), description, true, false, pdfcputypes.POINTS)
	if err != nil {
		return nil, fmt.Errorf("eidsign: build the overlay: %w", err)
	}
	var out bytes.Buffer
	if err := api.AddWatermarks(ctx, bytes.NewReader(pdfBytes), &out, []string{strconv.Itoa(pages)}, watermark, conf); err != nil {
		return nil, fmt.Errorf("eidsign: apply the overlay: %w", err)
	}
	return out.Bytes(), nil
}

// signedName is the file name a signed copy is offered under.
func signedName(filename string) string {
	return strings.TrimSuffix(filename, ".pdf") + "-signed.pdf"
}

// pdfWorkTimeout is how long one parse-and-prepare may take. A 10 MB document
// prepares in well under a second; anything past this is the input, not the load.
const pdfWorkTimeout = 30 * time.Second

// ErrPDFTooSlow is a document the signer gave up on.
var ErrPDFTooSlow = errors.New("eidsign: the document took too long to process")

// ErrPDFPanicked is work the PDF library panicked in. The value the panic
// carried follows it in the error and its stack is in the log. It is named so
// that a caller can tell it from a state that is gone: the same input usually
// panics again, but one panic is not proof of that.
var ErrPDFPanicked = errors.New("eidsign: the document could not be processed")

// boundedPDFWork runs work with a deadline and turns a panic into an error.
//
// The work cannot be cancelled — the PDF library never looks at a context — so a
// timeout abandons the goroutine rather than stopping it; it finishes or panics
// on its own, into a buffered channel nobody reads. That leaks at most one
// goroutine per abandoned request for as long as the parser takes, which is the
// price of answering the request. The recover matters more than the deadline: a
// panic in a goroutine is not caught by the HTTP server's recoverer and takes
// the whole process down.
func boundedPDFWork[T any](ctx context.Context, timeout time.Duration, work func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		out T
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				// The stack is logged here because nothing else will have it:
				// this goroutine is outside the HTTP recoverer, and the error
				// handed back carries the panic's value alone. Frames only —
				// the value stays in the error, and no part of the document
				// is written.
				slog.ErrorContext(ctx, "eidsign: the PDF library panicked", "stack", string(debug.Stack()))
				done <- result{err: fmt.Errorf("%w: %v", ErrPDFPanicked, recovered)}
			}
		}()
		out, err := work()
		done <- result{out: out, err: err}
	}()

	var zero T
	select {
	case res := <-done:
		return res.out, res.err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return zero, ErrPDFTooSlow
		}
		return zero, ctx.Err()
	}
}

// pdfcpu keeps a configuration directory under $HOME and creates it on first
// use; the production container's file system is read-only, so that panicked
// every signature with a mark. Its built-in defaults are all this needs.
func init() { pdfcpumodel.ConfigPath = "disable" }

// Mark is one image the signer placed: PNG or JPEG, at Page (1-based) with its
// lower-left corner X, Y points from the page's lower-left, Width points wide
// (the height follows the image).
type Mark struct {
	// AllPages repeats the mark on every page at the same place — a contract
	// initialled or stamped on each page; Page is then ignored.
	AllPages bool
	Page     int
	X, Y     float64
	Width    float64
	Image    []byte
}

// ErrBadMark is a mark that cannot go on the document: not an image, or off its pages.
var ErrBadMark = errors.New("eidsign: a signature or stamp image cannot be placed on the document")

// ErrMarksOnSigned is a mark asked for on a document that is already signed.
// Drawing it would rewrite the document under the earlier signature (pdfcpu
// writes the whole file anew, so its ByteRange no longer points at its
// /Contents), and even appended as an update a change to the page's content
// after a signature is what validators report as tampering. Only another e-ID
// signature may be added to a signed document.
var ErrMarksOnSigned = errors.New("eidsign: a signature or stamp image cannot be drawn on a document that is already signed")

// ApplyMarks draws every mark onto its page, exactly where the signer put it.
// Unlike the decoration above a failure here fails the start: the signer saw
// these on the page and is about to sign what they saw.
func ApplyMarks(ctx context.Context, pdfBytes []byte, marks []Mark) ([]byte, error) {
	if len(marks) > 0 && signatureDict.Match(pdfBytes) {
		return nil, ErrMarksOnSigned
	}
	conf := pdfcpumodel.NewDefaultConfiguration()
	pages, err := api.PageCount(ctx, bytes.NewReader(pdfBytes), conf)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadMark, err)
	}
	out := pdfBytes
	for _, m := range marks {
		img, _, err := image.DecodeConfig(bytes.NewReader(m.Image))
		if err != nil || img.Width < 1 || (!m.AllPages && (m.Page < 1 || m.Page > pages)) || m.Width <= 0 {
			return nil, ErrBadMark
		}
		// abs: the scale is of the image itself (a pixel a point), so this makes it Width points wide.
		desc := fmt.Sprintf("pos:bl, off:%.2f %.2f, scale:%.4f abs, rot:0", m.X, m.Y, m.Width/float64(img.Width))
		wm, err := api.ImageWatermarkForReader(ctx, bytes.NewReader(m.Image), desc, true, false, pdfcputypes.POINTS)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBadMark, err)
		}
		var buf bytes.Buffer
		on := []string{strconv.Itoa(m.Page)}
		if m.AllPages {
			on = nil // pdfcpu: no selection is every page
		}
		if err := api.AddWatermarks(ctx, bytes.NewReader(out), &buf, on, wm, conf); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBadMark, err)
		}
		out = buf.Bytes()
	}
	return out, nil
}
