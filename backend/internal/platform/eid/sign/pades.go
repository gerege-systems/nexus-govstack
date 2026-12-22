/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	eid "github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// The PDF ceremony: client-side PAdES.
//
// e-ID no longer puts a signature into a document — its /signature/stamp
// answers 404 on every host — so the document is built here, with e-ID's own
// SDK (eid-mongolia-sdk-go/pades, its README §7), and e-ID signs only a
// 32-byte digest:
//
//  1. Init: the citizen's phone is asked which signing certificate to use
//     (certificate choice — a tap, no PIN);
//  2. Poll, once that is answered: the document is prepared around that
//     certificate, and the digest of its signed attributes (DTBS) is pushed
//     to the same device for PIN2;
//  3. Poll, once PIN2 is entered: the signature is verified exactly as a
//     digest ceremony's is (verifyResult), against the DTBS this server
//     computed, and must come from the certificate that was chosen;
//  4. Stamp: the signature goes into the document with a timestamp and
//     revocation data (PAdES-BASELINE-LT), and e-ID registers it so that the
//     QR on the document's verification page resolves.
//
// To the caller it is one session: Poll answers running through both of the
// phone's steps, and the session id never changes.

// start opens a PDF ceremony as e-ID's own portal and demo do: the citizen's
// SIGN certificate is read here (PKI_READ), the document prepared around it
// and PIN2 asked at once — one prompt on the phone. A relying party e-ID does
// not let read certificates falls back to asking the phone which certificate
// to use (startCertChoice), a tap before PIN2.
func (u *usecase) start(ctx context.Context, st *signState) (string, error) {
	if u.rpErr != nil {
		return "", fmt.Errorf("eidsign: the e-ID client is not configured: %w", u.rpErr)
	}
	if err := u.readRole(ctx, st); err != nil {
		return "", err
	}
	// e-ID's refusal to list certificates is remembered for an hour: asking again
	// on every signature only adds a round trip that answers 403.
	var certs *eid.PersonCertificates
	var err error
	if time.Now().UnixNano() < u.noPKIReadUntil.Load() {
		err = &eid.ForbiddenError{}
	} else {
		certs, err = u.rp.Person.Certificates(ctx, toEtsi(st.RegNo))
	}
	var forbidden *eid.ForbiddenError
	if errors.As(err, &forbidden) {
		u.noPKIReadUntil.Store(time.Now().Add(time.Hour).UnixNano())
		// No PKI_READ: the certificate this citizen's phone chose last time, if
		// it still signs; asking the phone again otherwise.
		if known, ok := u.knownSigner(ctx, st.RegNo); ok {
			code, _, kerr := u.askForPIN2(ctx, st, known)
			if kerr == nil {
				return code, nil
			}
			slog.WarnContext(ctx, "eidsign: the remembered signing certificate did not sign; asking the phone to choose", "error", kerr)
			st.Stage, st.V3SessionID = "", ""
		}
		slog.WarnContext(ctx, "eidsign: e-ID does not let this relying party read certificates; asking the phone to choose")
		return u.startCertChoice(ctx, st)
	}
	if err != nil {
		return "", fmt.Errorf("eidsign: read the signing certificate: %w", err)
	}
	cert := pickSignCert(certs.Certificates)
	if cert == nil {
		return "", ErrNoSigningCertificate
	}
	code, _, err := u.askForPIN2(ctx, st, v3PollResult{CertValue: cert.CertValue, DocumentNumber: cert.DocumentNumber})
	return code, err
}

// signerPrefix keys the certificate a citizen's phone chose, remembered so the
// next document is put to PIN2 at once when e-ID lists no certificates (no PKI_READ).
const signerPrefix = "pdfsigner:"

// knownSigner is the certificate and device remembered for regNo, while the certificate is valid.
func (u *usecase) knownSigner(ctx context.Context, regNo string) (v3PollResult, bool) {
	raw, err := u.cache.Get(ctx, signerPrefix+regNo)
	var known v3PollResult
	if err != nil || raw == "" || json.Unmarshal([]byte(raw), &known) != nil || known.CertValue == "" || known.DocumentNumber == "" {
		return v3PollResult{}, false
	}
	return known, true
}

// rememberSigner keeps the certificate a citizen's phone chose until it expires (a year at most).
func (u *usecase) rememberSigner(ctx context.Context, regNo string, chosen v3PollResult) {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(chosen.CertValue))
	if err != nil {
		return
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		return
	}
	ttl := min(time.Until(crt.NotAfter), 365*24*time.Hour)
	if ttl <= 0 {
		return
	}
	raw, _ := json.Marshal(v3PollResult{CertValue: chosen.CertValue, DocumentNumber: chosen.DocumentNumber})
	if err := u.cache.Set(ctx, signerPrefix+regNo, string(raw), ttl); err != nil {
		slog.WarnContext(ctx, "eidsign: could not remember the signing certificate", "error", err)
	}
}

// pickSignCert is the certificate a phone signs with: SIGN, VALID, on the
// phone (MOBILE), the newest when there are several.
func pickSignCert(certs []eid.PersonCertificate) *eid.PersonCertificate {
	var best *eid.PersonCertificate
	for i := range certs {
		c := &certs[i]
		if !strings.EqualFold(c.Type, "SIGN") || !strings.EqualFold(c.Status, "VALID") ||
			!strings.EqualFold(c.KeyMedium, "MOBILE") || c.CertValue == "" || c.DocumentNumber == "" {
			continue
		}
		if best == nil || c.NotBefore.After(best.NotBefore) {
			best = c
		}
	}
	return best
}

// readRole reads, for a signature in an organisation's name, the role e-ID
// will write into it — before the phone is asked anything, so a citizen who
// cannot represent the organisation is told so without a prompt.
func (u *usecase) readRole(ctx context.Context, st *signState) error {
	if st.OnBehalfOfOrg == "" || st.ClaimedRole != "" {
		return nil
	}
	reps, err := u.rp.Organization.GetRepresentations(ctx, toEtsi(st.RegNo))
	if err != nil {
		return fmt.Errorf("eidsign: read the representations: %w", err)
	}
	for _, rep := range reps.Representations {
		if strings.EqualFold(strings.TrimSpace(rep.OrgEtsi), st.OnBehalfOfOrg) {
			st.ClaimedRole = rep.ClaimedRole
			return nil
		}
	}
	return ErrNotRepresentative
}

// startCertChoice opens a PDF ceremony with the certificate choice on the
// phone (the fallback of start).
func (u *usecase) startCertChoice(ctx context.Context, st *signState) (string, error) {
	if err := u.readRole(ctx, st); err != nil {
		return "", err
	}
	etsi := toEtsi(st.RegNo)
	cc, err := u.rp.Sign.CertificateChoiceByEtsi(ctx, etsi, &eid.CertChoiceOptions{CertificateLevel: signCertLevel})
	if err != nil {
		return "", fmt.Errorf("eidsign: start the certificate choice: %w", err)
	}
	st.Stage, st.V3SessionID, st.ExpiresAt = stageCert, cc.SessionID, cc.ExpiresAt
	return cc.VC, nil
}

// askForPIN2 takes the certificate the citizen chose, prepares the document
// around it and pushes the DTBS to that same device.
//
// An error that retrying can mend (e-ID unreachable, busy) is reported as
// such, and leaves st as it was: the choice stays answered at e-ID, so the
// next poll prepares again.
func (u *usecase) askForPIN2(ctx context.Context, st *signState, res v3PollResult) (vc string, retry bool, err error) {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.CertValue))
	if err != nil {
		return "", false, fmt.Errorf("eidsign: the chosen certificate is not base64: %w", err)
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		return "", false, fmt.Errorf("eidsign: the chosen certificate does not parse: %w", err)
	}
	if res.DocumentNumber == "" {
		return "", false, errors.New("eidsign: the certificate choice names no device")
	}
	pdfBytes, err := base64.StdEncoding.DecodeString(st.PDFBase64)
	if err != nil {
		return "", false, fmt.Errorf("eidsign: decode the stored document: %w", err)
	}
	fileName := clampFileName(st.Filename)
	if fileName == "" {
		fileName = "document.pdf"
	}
	// The certificate here is not trusted yet, and need not be: it is only
	// built into what is signed. The signature that comes back is verified
	// against it and the trust store before anything counts (verifyResult).
	// The parse runs bounded: the document is the citizen's upload.
	if st.Appearance == nil && st.AutoStamp {
		st.Appearance = autoStamp(pdfBytes)
	}
	prepared, err := boundedPDFWork(ctx, pdfWorkTimeout, func() (*pades.Prepared, error) {
		return u.prepare(pdfBytes, pades.PrepareOptions{
			SignerCert: crt.Raw, VerifyPage: true, FileName: fileName, ClaimedRole: st.ClaimedRole,
			Appearance: st.Appearance, Lang: "mn", VerifyPagePosition: verifyPagePosition(st.VerifyPageFirst),
		})
	})
	if err != nil {
		return "", false, fmt.Errorf("eidsign: prepare the document (%s): %w", pades.ErrorCode(err), err)
	}
	signer := &eid.Signer{
		DocumentNumber: res.DocumentNumber, Certificate: crt,
		CertificateDERB64: base64.StdEncoding.EncodeToString(crt.Raw), CertChoiceSessionID: st.V3SessionID,
	}
	dtbs := base64.StdEncoding.EncodeToString(prepared.DTBS)
	interactions := []eid.Interaction{{Type: "displayTextAndPIN", DisplayText60: clampDisplayText(pdfDisplayText + fileName)}}
	opts := &eid.SignOptions{CertificateLevel: signCertLevel, OnBehalfOf: st.OnBehalfOfOrg, FileName: fileName}
	var s *eid.NotificationSession
	if st.CallbackURL != "" && st.V3SessionID == "" {
		// A phone's browser (Web2App): no push — the browser opens e-ID's app
		// itself with this link, and the app returns it to CallbackURL.
		opts.CallbackURL = st.CallbackURL
		var dl *eid.DeviceLinkSession
		if dl, err = u.rp.Sign.DeviceLinkForSigner(ctx, signer, dtbs, interactions, opts); err == nil {
			st.DeviceLink, err = eid.BuildDeviceLink(dl.LinkInput(eid.LinkWeb2App, "mon"))
			s = &eid.NotificationSession{SessionID: dl.SessionID, VC: dl.VC, ExpiresAt: dl.ExpiresAt}
		}
	} else {
		s, err = u.rp.Sign.DigestForSigner(ctx, signer, dtbs, interactions, opts)
	}
	if err != nil {
		var forbidden *eid.ForbiddenError
		if st.OnBehalfOfOrg != "" && errors.As(err, &forbidden) {
			return "", false, fmt.Errorf("%w: %w", ErrNotRepresentative, err)
		}
		return "", transient(err), fmt.Errorf("eidsign: ask for PIN2: %w", err)
	}
	st.Stage, st.V3SessionID, st.ExpiresAt = stageSign, s.SessionID, s.ExpiresAt
	st.DTBSB64, st.SignerCert = dtbs, signer.CertificateDERB64
	st.Prepared, st.PDFBase64 = prepared.State, ""
	return s.VC, false, nil
}

// The stamp a signer's turn puts at the foot of the last page: two columns,
// the first signer on the left, the second on the right, the third on a row
// above the first, and so on — at the demo's height, 36 pt from the bottom.
const (
	stampWidth, stampHeight, stampMargin, stampGap = 220.0, 64.0, 36.0, 8.0
)

var signatureDict = regexp.MustCompile(`/ByteRange\s*\[`)

// autoStamp places the stamp for the next signer of doc; nil (an invisible
// signature) when the page cannot be read.
func autoStamp(doc []byte) *pades.Appearance {
	s, err := pades.SuggestPlacement(doc, pades.Appearance{Width: stampWidth, Height: stampHeight})
	if err != nil || s.PageWidth < 2*stampWidth+2*stampMargin {
		return nil
	}
	// ponytail: counts /ByteRange entries, the signatures a PDF carries; an
	// unsigned dictionary left by an editor would count too — read the AcroForm if that ever shows.
	return stampAt(len(signatureDict.FindAllIndex(doc, -1)), s.Page, s.PageWidth)
}

// stampAt is the place of the signer whose turn it is (0 = the first) on a page pageWidth wide.
func stampAt(turn, page int, pageWidth float64) *pades.Appearance {
	x := stampMargin
	if turn%2 == 1 {
		x = pageWidth - stampMargin - stampWidth
	}
	return &pades.Appearance{
		Page: page, X: x, Y: stampMargin + float64(turn/2)*(stampHeight+stampGap),
		Width: stampWidth, Height: stampHeight, Exact: true,
	}
}

// pdfDisplayText is what the phone shows above PIN2 for a document, the file's
// name after it (clamped to 60), as e-ID's demo words it.
const pdfDisplayText = "Баримтад гарын үсэг зурах: "

func verifyPagePosition(first bool) string {
	if first {
		return pades.VerifyPageFirst
	}
	return pades.VerifyPageLast
}

// transient is an e-ID error that asking again can mend.
func transient(err error) bool {
	var network *eid.NetworkError
	var api *eid.APIError
	return errors.As(err, &network) || (errors.As(err, &api) && api.Retryable())
}

// Stamp returns the signed document, building it on the first call.
//
// pades.Complete fetches a timestamp and the certificates' revocation data;
// either being unavailable is ErrStampUnavailable, and the prepared state is
// kept so that the next call completes the same signature without asking the
// citizen again. Once built the document is kept, so every later call hands
// back the same bytes.
func (u *usecase) Stamp(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error) {
	st, err := u.loadState(ctx, sessionID)
	if err != nil || st.RegNo != ownerRegNo {
		return DownloadResult{}, ErrSessionNotFound
	}
	if st.State != "completed" {
		return DownloadResult{}, ErrNotCompleted
	}
	if st.Stage != stageSign {
		// A digest ceremony, or one completed before this flow (e-ID signed
		// the bare document hash, which no PAdES signature can carry).
		return DownloadResult{}, errors.New("eidsign: this ceremony signed no document that can be completed")
	}
	if st.SignedPDFBase64 == "" {
		if err := u.complete(ctx, sessionID, &st); err != nil {
			return DownloadResult{}, err
		}
	}
	// e-ID's registration only feeds its /verify page; the document is complete
	// without it, so the signer does not wait on it: it runs on its own, and a
	// refusal is asked again the next time the document is asked for.
	// ponytail: retried only on the next download; a retry queue if callers stop asking twice.
	if len(st.Registration) > 0 {
		pending, bg := st, context.WithoutCancel(ctx)
		u.later(func() {
			ctx, cancel := context.WithTimeout(bg, 30*time.Second)
			defer cancel()
			u.register(ctx, sessionID, &pending)
		})
	}
	signed, err := base64.StdEncoding.DecodeString(st.SignedPDFBase64)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("eidsign: decode the signed document: %w", err)
	}
	return DownloadResult{PDF: signed, Filename: signedName(st.Filename), VerifyURL: st.VerifyURL}, nil
}

// completeWorkTimeout is the backstop for one pades.Complete. Unlike Prepare it
// waits on the timestamp and revocation services, and its callers bring the
// deadline that matters (the signing stamp's 25 s); this only ends an attempt
// whose caller brought none.
const completeWorkTimeout = time.Minute

// complete builds the PAdES-BASELINE-LT document and keeps it in st.
//
// A panic in the PDF library comes back as ErrPDFPanicked — not
// ErrStampUnavailable, so a caller that retries does not run the same state
// into the same panic until StampWindow ends: it can count those attempts and
// close the ceremony after a few (signing.stampPanicAttempts).
func (u *usecase) complete(ctx context.Context, sessionID string, st *signState) error {
	var sig struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(st.Signature, &sig); err != nil {
		return fmt.Errorf("eidsign: the stored signature does not parse: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig.Value))
	if err != nil {
		return fmt.Errorf("eidsign: the stored signature is not base64: %w", err)
	}
	started := time.Now()
	// Bounded like Prepare, and for the recover above all: the first stamp
	// attempt and the retry sweep run outside any HTTP recoverer, where a panic
	// in the PDF library would take the process down. Only the library call is
	// inside, so an attempt that is given up on never writes st.
	done, err := boundedPDFWork(ctx, completeWorkTimeout, func() (*pades.Completed, error) {
		return u.completePAdES(ctx, st.Prepared, raw, pades.CompleteOptions{HTTPClient: timedClient})
	})
	slog.InfoContext(ctx, "eidsign: completed the signed document", "session_id", sessionID,
		"took_ms", time.Since(started).Milliseconds(), "ok", err == nil)
	if err != nil {
		if errors.Is(err, ErrPDFTooSlow) {
			// Out of time is what a slow timestamp or revocation service looks
			// like from here (Complete itself reports it as one of the two
			// codes below). The prepared state is kept; asking again completes.
			// ErrPDFTooSlow stays in the chain: it is also what a library that
			// never returns looks like, each such attempt may leave a goroutine
			// behind (boundedPDFWork), and a caller that retries for the whole
			// StampWindow has to be able to stop (signing.stampTimeoutAttempts).
			return fmt.Errorf("%w: %w", ErrStampUnavailable, err)
		}
		switch pades.ErrorCode(err) {
		case pades.CodeTSAUnavailable, pades.CodeLTVUnavailable:
			return fmt.Errorf("%w: %w", ErrStampUnavailable, err)
		}
		return fmt.Errorf("eidsign: complete the signed document (%s): %w", pades.ErrorCode(err), err)
	}
	reg, err := pades.Registration(done, pades.RegistrationOptions{
		Medium: eid.PDFMediumPhone, SessionID: st.V3SessionID, OnBehalfOf: st.OnBehalfOfOrg,
	})
	if err == nil {
		st.Registration, err = json.Marshal(reg)
	}
	if err != nil {
		// The document is a complete signature without it; only e-ID's
		// /verify page will not know it.
		slog.ErrorContext(ctx, "eidsign: the signed document cannot be registered with e-ID",
			"session_id", sessionID, "error", err)
	}
	st.SignedPDFBase64, st.Prepared = base64.StdEncoding.EncodeToString(done.PDF), nil
	// The QR on the document's own verification page points here; registration
	// (in the background) is what makes e-ID answer for it.
	if done.DocID != "" {
		st.VerifyURL = eidVerifyPage + done.DocID
	}
	// Kept before it is handed out: a second Complete would carry another
	// timestamp, and one ceremony has one document. With time of its own: the
	// timestamp and revocation fetches may have used the caller's up, and a
	// finished signature must not be lost to the clock (a 3 MB document was).
	// Five seconds: with the stamp's 25 the attempt still ends inside the 30 s
	// before another may claim it (signing stampRetryBase).
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := u.saveState(saveCtx, sessionID, *st); err != nil {
		return fmt.Errorf("eidsign: keep the signed document: %w", err)
	}
	return nil
}

// register records the signature with e-ID. A failure is logged and kept for
// the next call: the document is valid without it.
func (u *usecase) register(ctx context.Context, sessionID string, st *signState) {
	var reg eid.PDFSignatureRegistration
	if err := json.Unmarshal(st.Registration, &reg); err != nil {
		slog.ErrorContext(ctx, "eidsign: the stored e-ID registration does not parse", "session_id", sessionID, "error", err)
		return
	}
	done, err := u.rp.PDF.RegisterSignature(ctx, reg)
	if err != nil {
		slog.ErrorContext(ctx, "eidsign: e-ID did not register the signed document; asked again on the next download",
			"session_id", sessionID, "error", err)
		return
	}
	st.Registration, st.VerifyURL = nil, done.VerifyURL
	if err := u.saveState(ctx, sessionID, *st); err != nil {
		slog.WarnContext(ctx, "eidsign: could not record the e-ID registration", "session_id", sessionID, "error", err)
	}
}

// eidVerifyPage is where the QR on a signed document's verification page
// points (the SDK's pageVerifyURL), the document's id after it.
const eidVerifyPage = "https://ca.eidmongolia.mn/verify/"

// timedClient is pades' client for the timestamp and revocation fetches. It
// logs every fetch with how long it took, gives each four seconds (they answer
// in a tenth of one), and fails at once on a host that has just timed out.
//
// A responder named in a certificate can be dead: ocsp.esign.gov.mn, the old
// national CA's, never answers, and pades waited ten seconds for it twice per
// signature before falling back to the CRL — twenty seconds the signer sat
// through. The fallback is the same; it now comes at once.
//
// Its transport is deliberately the plain one, not the platform's guarded one
// (netguard), and it honours the environment's proxy. These addresses are not
// a tenant's to choose: the timestamp service is the operator's configuration
// and the revocation addresses come out of the national CA's certificates. A
// deployment that runs beside that CA may resolve them to private addresses,
// and refusing those would end every signature as stamp_unavailable. Guarding
// this client needs an operator allow-list of these hosts first, and a check
// of how the deployment resolves each of them. Redirects are not followed.
var timedClient = &http.Client{
	Timeout:       4 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport:     &timedTransport{next: http.DefaultTransport, dead: map[string]time.Time{}},
}

// neverAsk are revocation responders named in certificates that do not exist:
// ocsp.esign.gov.mn (the old national CA's OCSP) never answers. pades falls back
// to the CRL, served by e-ID's mirror, so these are not asked at all.
var neverAsk = map[string]bool{"ocsp.esign.gov.mn": true}

// deadFor is how long a host that timed out is skipped.
const deadFor = 10 * time.Minute

// errHostDown is a fetch not made: its host timed out a moment ago.
var errHostDown = errors.New("eidsign: the host did not answer a moment ago; not asked again yet")

type timedTransport struct {
	next http.RoundTripper
	mu   sync.Mutex
	dead map[string]time.Time
}

func (t *timedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Host
	if neverAsk[r.URL.Hostname()] {
		return nil, errHostDown
	}
	t.mu.Lock()
	until, down := t.dead[host]
	t.mu.Unlock()
	if down && time.Now().Before(until) {
		slog.DebugContext(r.Context(), "eidsign: pades fetch skipped, host down", "host", host)
		return nil, errHostDown
	}
	started := time.Now()
	resp, err := t.next.RoundTrip(r)
	took := time.Since(started)
	// Out of time, however the cancellation was worded (the client's own
	// timeout surfaces as "request canceled").
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || isTimeout(err) || took >= 3*time.Second) {
		t.mu.Lock()
		t.dead[host] = time.Now().Add(deadFor)
		t.mu.Unlock()
	}
	level, status := slog.LevelDebug, 0
	if resp != nil {
		status = resp.StatusCode
	}
	if err != nil || status >= 400 || took > time.Second {
		level = slog.LevelWarn
	}
	slog.Log(r.Context(), level, "eidsign: pades fetch", "host", host, "path", r.URL.Path,
		"status", status, "took_ms", took.Milliseconds(), "error", err)
	return resp, err
}

// isTimeout is a network error that ran out of time.
func isTimeout(err error) bool {
	var ne interface{ Timeout() bool }
	return errors.As(err, &ne) && ne.Timeout()
}
