/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// fakePAdES stands in for pades.Prepare and pades.Complete: the real Complete
// asks e-ID's TSA and the certificates' OCSP responders.
type fakePAdES struct {
	opts      pades.PrepareOptions
	tsaDown   bool
	completes int
}

var fakeDTBS = sha256.Sum256([]byte("signed attributes"))

func (f *fakePAdES) install(u *usecase) {
	u.prepare = func(doc []byte, o pades.PrepareOptions) (*pades.Prepared, error) {
		if !bytes.HasPrefix(doc, []byte("%PDF-")) {
			return nil, &pades.Error{Code: pades.CodePDFInvalid, Message: "not a PDF"}
		}
		f.opts = o
		return &pades.Prepared{DTBS: fakeDTBS[:], State: []byte("prepared:" + string(doc))}, nil
	}
	u.completePAdES = func(_ context.Context, state, sig []byte, _ pades.CompleteOptions) (*pades.Completed, error) {
		f.completes++
		if f.tsaDown {
			return nil, &pades.Error{Code: pades.CodeTSAUnavailable, Message: "tsa down"}
		}
		if !bytes.HasPrefix(state, []byte("prepared:")) || len(sig) == 0 {
			return nil, &pades.Error{Code: pades.CodeStateInvalid, Message: "bad state"}
		}
		return &pades.Completed{
			PDF: []byte("%PDF-signed"), DocID: "0b6f0c2e-6a43-4b8e-9d2a-3f1c5e7a9b10", CMS: []byte{0x30},
			RevIndex: 1, HasPage: true, PageSHA256: "p", FileName: f.opts.FileName, InSHA256: "i", SigRevSHA256: "s", OutSHA256: "o",
		}, nil
	}
}

func newPDFCeremony(t *testing.T) (*signingCA, *usecase, *memoryCache, *fakePAdES) {
	t.Helper()
	ca := newSigningCA(t)
	u, store := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	// These ceremonies run the fallback, the certificate choice on the phone;
	// TestAPDFIsSignedWithOnePromptWhenEIDListsTheCertificate runs the direct one.
	ca.certsForbidden = true
	f := &fakePAdES{}
	f.install(u)
	return ca, u, store, f
}

// As e-ID's portal and demo do: the SIGN certificate is read on the server, so
// the phone is asked once — PIN2, over the document prepared around that
// certificate and with the stamp where the signer placed it.
func TestAPDFIsSignedWithOnePromptWhenEIDListsTheCertificate(t *testing.T) {
	ca, u, _, f := newPDFCeremony(t)
	ca.certsForbidden = false
	ctx := context.Background()
	at := &pades.Appearance{Page: 1, X: 50, Y: 60, Width: 180, Height: 60, Exact: true}
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{Appearance: at})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if ca.certChoices != 0 || ca.signStarts != 1 || started.VerificationCode != "4722" {
		t.Fatalf("init asked %d choices, %d signatures, code %q; want PIN2 at once", ca.certChoices, ca.signStarts, started.VerificationCode)
	}
	if !strings.HasSuffix(ca.signPath, "/signature/notification/document/PNOMN-100000000017-MOCK-Q") {
		t.Errorf("PIN2 was asked at %q, not of the SIGN certificate's device", ca.signPath)
	}
	if !bytes.Equal(f.opts.SignerCert, ca.leaf.Raw) || f.opts.Appearance == nil || *f.opts.Appearance != *at {
		t.Errorf("prepared with %+v", f.opts)
	}
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "completed" {
		t.Fatalf("poll after PIN2 = %q, %v; want completed", state, err)
	}
}

// The whole PDF ceremony is one session to the caller: running through the
// certificate choice and PIN2, then completed, then a signed document.
func TestAPDFIsSignedThroughTheCertificateChoiceAndPIN2(t *testing.T) {
	ca, u, store, f := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if ca.certChoices != 1 || ca.signStarts != 0 || started.VerificationCode != "1111" {
		t.Fatalf("init asked %d choices, %d signatures, code %q", ca.certChoices, ca.signStarts, started.VerificationCode)
	}

	// The choice is answered: still running, PIN2 now asked of that device.
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "running" {
		t.Fatalf("poll after the choice = %q, %v; want running", state, err)
	}
	if !strings.HasSuffix(ca.signPath, "/signature/notification/linked/PNOMN-100000000017-MOCK-Q") {
		t.Errorf("PIN2 was asked at %q, not of the device that chose", ca.signPath)
	}
	if ca.sent["linkedSessionID"] != "cert-1" {
		t.Errorf("linkedSessionID = %v", ca.sent["linkedSessionID"])
	}
	if !bytes.Equal(f.opts.SignerCert, ca.leaf.Raw) || !f.opts.VerifyPage || f.opts.FileName != "гэрээ.pdf" {
		t.Errorf("prepared with %+v", f.opts)
	}
	st, _ := u.loadState(ctx, started.SessionID)
	if st.PDFBase64 != "" || len(st.Prepared) == 0 {
		t.Errorf("the document is held twice or not at all: pdf %d, prepared %d", len(st.PDFBase64), len(st.Prepared))
	}

	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "completed" {
		t.Fatalf("poll after PIN2 = %q, %v; want completed", state, err)
	}
	if got := store.ttl(statePrefix + started.SessionID); got < StampWindow {
		t.Errorf("a signed ceremony is kept %v, shorter than the window %v", got, StampWindow)
	}
	digest, err := u.VerifiedDigest(ctx, "ТТ90010111", started.SessionID)
	if sum := sha256.Sum256([]byte("%PDF-1.7 гэрээ")); err != nil || digest != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Errorf("VerifiedDigest = %q, %v; want the document's own hash", digest, err)
	}

	got, err := u.Download(ctx, "ТТ90010111", started.SessionID)
	if err != nil || string(got.PDF) != "%PDF-signed" || got.Filename != "гэрээ-signed.pdf" {
		t.Fatalf("download = %q, %q, %v", got.PDF, got.Filename, err)
	}
	if ca.registered != 1 {
		t.Errorf("registered with e-ID %d times, want 1", ca.registered)
	}
	// The same document every time, completed once.
	if again, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); err != nil || !bytes.Equal(again.PDF, got.PDF) || f.completes != 1 {
		t.Errorf("a second download = %q, %v after %d completions", again.PDF, err, f.completes)
	}
	if _, err := u.Stamp(ctx, "АА00112233", started.SessionID); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("another citizen's download answered %v", err)
	}
}

// A signature from a certificate other than the one chosen is not the one the
// document was prepared for, whatever e-ID says.
func TestASignatureFromAnotherCertificateFailsTheDocument(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if state, _ := u.Poll(ctx, "ТТ90010111", started.SessionID); state != "running" {
		t.Fatalf("poll after the choice = %q", state)
	}
	// The citizen's other phone: a valid certificate of theirs, its own key.
	other, key := ca.newLeaf()
	ca.mu.Lock()
	ca.key = key
	ca.answer = func(a map[string]any) {
		a["cert"].(map[string]any)["value"] = base64.StdEncoding.EncodeToString(other.Raw)
	}
	ca.mu.Unlock()
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "failed" {
		t.Fatalf("poll = %q, %v; want failed", state, err)
	}
}

// A timestamp outage keeps a verified signature: ErrStampUnavailable, then the
// same signature is completed once the TSA is back, with no new PIN2.
func TestATimestampOutageKeepsTheSignatureForARetry(t *testing.T) {
	ca, u, _, f := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	for range 2 {
		_, _ = u.Poll(ctx, "ТТ90010111", started.SessionID)
	}
	f.tsaDown = true
	if got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); !errors.Is(err, ErrStampUnavailable) || len(got.PDF) != 0 {
		t.Fatalf("stamp during the outage = %d bytes, %v; want ErrStampUnavailable", len(got.PDF), err)
	}
	f.tsaDown = false
	if got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); err != nil || string(got.PDF) != "%PDF-signed" {
		t.Fatalf("stamp after the outage = %q, %v", got.PDF, err)
	}
	if ca.signStarts != 1 {
		t.Errorf("PIN2 was asked %d times", ca.signStarts)
	}
}

// The first stamp attempt runs in a goroutine no HTTP recoverer covers. A panic
// in pades.Complete there has to come back as an error — and not as
// ErrStampUnavailable, or the same state would be run into the same panic on
// every retry until the stamp window ends.
func TestAPanicWhileCompletingIsAnErrorAndNotAnOutage(t *testing.T) {
	_, u, _, f := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	for range 2 {
		_, _ = u.Poll(ctx, "ТТ90010111", started.SessionID)
	}
	u.completePAdES = func(context.Context, []byte, []byte, pades.CompleteOptions) (*pades.Completed, error) {
		panic("malformed xref")
	}
	got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID)
	if err == nil || len(got.PDF) != 0 {
		t.Fatalf("stamp over a panicking library = %d bytes, %v; want an error", len(got.PDF), err)
	}
	if errors.Is(err, ErrStampUnavailable) {
		t.Fatalf("a panic was reported as an outage to retry: %v", err)
	}
	// It is named all the way up, which is what lets the caller count such
	// attempts instead of closing the ceremony on the first.
	if !errors.Is(err, ErrPDFPanicked) {
		t.Fatalf("a panic was not reported as ErrPDFPanicked: %v", err)
	}
	// Nothing was kept from the attempt: the signature is still there to complete.
	f.install(u)
	if got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); err != nil || string(got.PDF) != "%PDF-signed" {
		t.Fatalf("stamp with the library working again = %q, %v", got.PDF, err)
	}
}

// Running out of the caller's time while completing is what a slow timestamp
// or revocation service looks like: the signature is kept for a retry, as it
// was when pades.Complete reported the deadline itself.
func TestRunningOutOfTimeWhileCompletingKeepsTheSignatureForARetry(t *testing.T) {
	_, u, _, _ := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	for range 2 {
		_, _ = u.Poll(ctx, "ТТ90010111", started.SessionID)
	}
	// The first attempt hangs, as on a service that never answers; it is still
	// running, abandoned, while the second one completes.
	release := make(chan struct{})
	defer close(release)
	var attempts atomic.Int32
	working := u.completePAdES
	u.completePAdES = func(ctx context.Context, state, sig []byte, o pades.CompleteOptions) (*pades.Completed, error) {
		if attempts.Add(1) == 1 {
			<-release
			return nil, errors.New("abandoned")
		}
		return working(ctx, state, sig, o)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	got, err := u.Stamp(short, "ТТ90010111", started.SessionID)
	if !errors.Is(err, ErrStampUnavailable) || len(got.PDF) != 0 {
		t.Fatalf("stamp past its deadline = %d bytes, %v; want ErrStampUnavailable", len(got.PDF), err)
	}
	// Still told apart from an outage a service reported: the caller limits how
	// many attempts it lets end this way.
	if !errors.Is(err, ErrPDFTooSlow) {
		t.Fatalf("running out of time is no longer named ErrPDFTooSlow: %v", err)
	}
	if got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); err != nil || string(got.PDF) != "%PDF-signed" {
		t.Fatalf("stamp on the next attempt = %q, %v", got.PDF, err)
	}
}

// e-ID refusing the registration does not withhold a valid document; the next
// download registers it.
func TestARefusedRegistrationIsAskedAgain(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	for range 2 {
		_, _ = u.Poll(ctx, "ТТ90010111", started.SessionID)
	}
	ca.registerDown = true
	if got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID); err != nil || string(got.PDF) != "%PDF-signed" {
		t.Fatalf("stamp with registration down = %q, %v", got.PDF, err)
	}
	ca.registerDown = false
	_, _ = u.Stamp(ctx, "ТТ90010111", started.SessionID)
	_, _ = u.Stamp(ctx, "ТТ90010111", started.SessionID)
	if ca.registered != 2 {
		t.Errorf("registration asked %d times, want 2 (refused, then accepted once)", ca.registered)
	}
}

// In an organisation's name the role e-ID computed goes into the signature
// unchanged, and onBehalfOf rides on the PIN2 session.
func TestAnWorkspacesRoleIsCarriedIntoTheSignature(t *testing.T) {
	ca, u, _, f := newPDFCeremony(t)
	role := "Захирал, Тест ХХК (NTRMN-1234567)"
	ca.reps = []map[string]any{{"orgEtsi": "NTRMN-1234567", "claimedRole": role}}
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "ntrmn-1234567", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "running" {
		t.Fatalf("poll = %q, %v", state, err)
	}
	if f.opts.ClaimedRole != role || ca.sent["onBehalfOf"] != "NTRMN-1234567" {
		t.Errorf("claimedRole %q, onBehalfOf %v", f.opts.ClaimedRole, ca.sent["onBehalfOf"])
	}
}

// A document the profile cannot prepare fails the ceremony rather than
// asking the citizen for a PIN2 that could sign nothing.
func TestADocumentThatCannotBePreparedFailsBeforePIN2(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "x.pdf", []byte("not a pdf"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "failed" {
		t.Fatalf("poll = %q, %v; want failed", state, err)
	}
	if ca.signStarts != 0 {
		t.Errorf("PIN2 was asked for a document that could not be prepared")
	}
}

// A waiting ceremony is kept for as long as e-ID said its session lives, not
// a window chosen here.
func TestAWaitingCeremonyIsKeptUntilEIDGivesUp(t *testing.T) {
	far := time.Now().Add(72 * time.Hour)
	if got := stateTTL(signState{State: "running", ExpiresAt: far}); got < 72*time.Hour {
		t.Errorf("a session e-ID keeps for three days is kept %v", got)
	}
	if got := stateTTL(signState{State: "running"}); got != runningStateTTL {
		t.Errorf("with no expiry from e-ID a waiting ceremony is kept %v, want %v", got, runningStateTTL)
	}
}

// A digest ceremony has no document to complete.
func TestADigestCeremonyHasNoDocument(t *testing.T) {
	ca := newSigningCA(t)
	u, _ := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	started := startDigest(t, u)
	if _, err := u.Poll(context.Background(), "ТТ90010111", started.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Download(context.Background(), "ТТ90010111", started.SessionID); err == nil || errors.Is(err, ErrStampUnavailable) {
		t.Fatalf("download of a digest ceremony answered %v, want a final refusal", err)
	}
}

// In a phone's browser there is no push: the answer carries the Web2App link
// the browser opens, made for the return page it was given.
func TestAPhonesBrowserGetsAWeb2AppLinkInsteadOfAPush(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ca.certsForbidden = false
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "",
		PDFLook{CallbackURL: "https://nexus.test/auth/eid/callback?flow=pdfsign"})
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if !strings.HasSuffix(ca.signPath, "/signature/device-link/document/PNOMN-100000000017-MOCK-Q") {
		t.Errorf("PIN2 was asked at %q, not as a device link", ca.signPath)
	}
	if !strings.HasPrefix(started.DeviceLink, "https://ca.test/dl") || started.VerificationCode != "4722" {
		t.Errorf("link %q, code %q", started.DeviceLink, started.VerificationCode)
	}
	if ca.sent["initialCallbackUrl"] != "https://nexus.test/auth/eid/callback?flow=pdfsign" {
		t.Errorf("the return page sent was %v", ca.sent["initialCallbackUrl"])
	}
}

// Signers take the foot of the last page in turn: left, right, then a row up.
func TestEachSignersStampHasItsOwnPlace(t *testing.T) {
	const a4 = 595.0
	for turn, want := range [][2]float64{{36, 36}, {a4 - 36 - 220, 36}, {36, 36 + 72}, {a4 - 36 - 220, 36 + 72}} {
		got := stampAt(turn, 3, a4)
		if got.X != want[0] || got.Y != want[1] || got.Page != 3 || !got.Exact {
			t.Errorf("signer %d at %+v, want x %v y %v", turn+1, got, want[0], want[1])
		}
	}
	if autoStamp([]byte("not a pdf")) != nil {
		t.Error("an unreadable document got a stamp")
	}
}

// Without PKI_READ the phone chooses the certificate once; the next document
// goes to PIN2 at once, on the certificate and device it chose.
func TestTheChosenCertificateIsRememberedForTheNextDocument(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ctx := context.Background()
	first, err := u.Init(ctx, "ТТ90010111", "Иргэн", "нэг.pdf", []byte("%PDF-1.7 нэг"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Poll(ctx, "ТТ90010111", first.SessionID); err != nil {
		t.Fatal(err)
	}
	second, err := u.Init(ctx, "ТТ90010111", "Иргэн", "хоёр.pdf", []byte("%PDF-1.7 хоёр"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatalf("the second document: %v", err)
	}
	if ca.certChoices != 1 || ca.signStarts != 2 || second.VerificationCode != "4722" {
		t.Errorf("%d choices, %d PIN2 prompts, code %q; want the second straight to PIN2", ca.certChoices, ca.signStarts, second.VerificationCode)
	}
	if !strings.HasSuffix(ca.signPath, "/signature/notification/document/PNOMN-100000000017-MOCK-Q") {
		t.Errorf("the second PIN2 went to %q, not the remembered device", ca.signPath)
	}
	// Somebody else is asked to choose their own.
	if _, err := u.Init(ctx, "АА00112233", "Өөр", "гурав.pdf", []byte("%PDF-1.7 гурав"), "", "", "", PDFLook{}); err != nil || ca.certChoices != 2 {
		t.Errorf("another citizen: %d choices, %v", ca.certChoices, err)
	}
}

// The verify link comes with the document, from its own id — not after e-ID's
// registration, which runs on its own.
func TestTheVerifyLinkComesWithTheDocument(t *testing.T) {
	ca, u, _, _ := newPDFCeremony(t)
	ca.certsForbidden = false
	ctx := context.Background()
	started, err := u.Init(ctx, "ТТ90010111", "Иргэн", "гэрээ.pdf", []byte("%PDF-1.7 гэрээ"), "", "", "", PDFLook{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil {
		t.Fatal(err)
	}
	ca.registerDown = true // e-ID's registration is down: the link does not depend on it
	got, err := u.Stamp(ctx, "ТТ90010111", started.SessionID)
	if err != nil || got.VerifyURL != "https://ca.eidmongolia.mn/verify/0b6f0c2e-6a43-4b8e-9d2a-3f1c5e7a9b10" {
		t.Fatalf("verify link %q, %v", got.VerifyURL, err)
	}
}
