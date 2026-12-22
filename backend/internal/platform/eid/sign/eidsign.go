/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package sign signs a PDF, or a bare digest, with a citizen's e-ID.
//
// This is the third and last piece to come home from open-gerege-core, after
// the e-ID relying-party client and the Gemini client. The reason is the same
// and applies most strongly here: a signature is a legal act, and the code that
// performs one should be in the repository of the team answerable for it rather
// than in a library released elsewhere on somebody else's schedule.
//
// The ceremony:
//
//  1. the citizen hands over a PDF; the server overlays their signature image
//     and their organisation's stamp — before anything is signed, so both are
//     part of it;
//  2. the citizen's phone is asked for the signing certificate, the document
//     is prepared around it, and the digest of what will be signed goes to
//     the same phone for PIN2 (pades.go). A bare digest skips the first two;
//  3. the citizen approves on the phone. That approval is the legal consent;
//  4. the server polls the session until it is terminal;
//  5. the signature e-ID returns is verified here — certificate chain, signing
//     purpose, level, the citizen, and the key's signature over this server's
//     own digest — before the ceremony counts as completed (eidrp.VerifySignedDigest);
//  6. on download, the signature is put into the document with a timestamp
//     and revocation data (PAdES-BASELINE-LT) and registered with e-ID, whose
//     public verification page the document's QR points to.
//
// Until October 2026 step 6 was e-ID's own /signature/stamp, with this
// server's Document-Signer as a stand-in when it failed. e-ID removed the
// endpoint, and the stand-in was never e-ID's signature; both are gone.
//
// Signing in an organisation's name (onBehalfOf, NTRMN-<register>) does not
// change whose key signs: it is still the citizen's PIN2 certificate. What it
// adds is e-ID checking the representation right when the session opens, and
// the confirmed organisation name being written into the signature's reason.
// It is a record of delegation, not a company seal.
package sign

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	eid "github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// What can go wrong, as errors a caller can match on.
//
// The library this replaced returned typed domain errors and the HTTP layer
// above recovered the meaning by searching the message text for "represent" and
// "not found". These sentinels are the same meanings said once: errors.Is is
// exact, and the wording is then free to change without changing a status code.
var (
	// ErrNotRepresentative is the citizen not being registered as able to act
	// for the organisation they asked to sign for — e-ID decides this, not us.
	ErrNotRepresentative = errors.New("eidsign: not authorised to represent this organisation")
	// ErrNoSigningCertificate: the citizen has no valid signing certificate on a phone.
	ErrNoSigningCertificate = errors.New("eidsign: no valid signing certificate on a phone")
	// ErrSessionNotFound is an unknown session, and also somebody else's: the
	// two are answered identically so that an id cannot be probed for existence.
	ErrSessionNotFound = errors.New("eidsign: signature session not found")
	// ErrNotCompleted is asking for the result of a ceremony still running.
	ErrNotCompleted = errors.New("eidsign: the signature is not finished")
	// ErrRefused is the citizen declining on their phone.
	ErrRefused = errors.New("eidsign: the citizen refused the signature")
	// ErrFailed is a ceremony that ended in neither approval nor refusal.
	ErrFailed = errors.New("eidsign: the signature failed")
	// ErrBadDocument is a PDF that is empty or larger than the limit.
	ErrBadDocument = errors.New("eidsign: the document must be between 1 byte and 10 MB")
	// ErrBadDigest is a document hash that is not 64 hex characters of SHA-256.
	ErrBadDigest = errors.New("eidsign: the document hash must be a 64-character SHA-256 hex string")
	// ErrNoRegNumber is a ceremony with nobody to sign it.
	ErrNoRegNumber = errors.New("eidsign: the signer's registration number is missing")
	// ErrStampUnavailable is the timestamp or the revocation data a signed
	// document needs being unavailable, for a ceremony whose signature has
	// verified. The signature is not lost — the state keeps it for
	// StampWindow — and asking again is the remedy.
	ErrStampUnavailable = errors.New("eidsign: the signed document could not be completed")
)

// cache is the session store: a string round trip, holding the document and its
// state between the three calls of a ceremony. Narrow on purpose — the platform
// passes its own implementation. ttl is how long the value is kept; this
// package chooses it, because only it knows whether a ceremony is still
// waiting on a phone or already holds a signature that must not be lost.
type cache interface {
	Set(ctx context.Context, key string, value any, ttl time.Duration) error
	Get(ctx context.Context, key string) (string, error)
}

// How long a ceremony's state is kept.
const (
	// runningStateTTL bounds abandonment, not the citizen: the state holds the
	// PDF being signed, so ceremonies nobody returns to are the only unbounded
	// growth. It is counted from the expiry e-ID gave the session (stateTTL):
	// e-ID's own TIMEOUT is what ends a real wait — an earlier version of the
	// authentication flow invented a two-minute deadline and cut people off
	// who were still reaching for their phone.
	runningStateTTL = 30 * time.Minute

	// StampWindow is how long a verified signature stays completable. The
	// citizen has already approved on their phone; a timestamp or revocation
	// outage must not turn that into an abandoned ceremony, so the prepared
	// document and the signature are kept this long and completing is asked
	// for again.
	StampWindow = 24 * time.Hour

	// signedStateTTL outlives StampWindow, so that a caller holding a
	// ceremony open for exactly StampWindow never finds the state gone first.
	signedStateTTL = StampWindow + time.Hour
)

// Config is the relying party as e-ID knows it.
type Config struct {
	BaseURL   string // the RP API as configured (EID_BASE_URL), paths appended as-is
	RPUUID    string
	RPName    string
	APISecret string // sent as Bearer; empty means the registry is off and none is needed
	// Transport reaches e-ID; nil means the default. The platform passes one
	// carrying its mutual-TLS certificate (config.EIDTransport).
	Transport http.RoundTripper

	// Trust is what a finished signature's certificate must chain to — the
	// same store sign-in verifies against. Nil verifies nothing, so every
	// signature fails: a ceremony is never completed on e-ID's word alone.
	Trust *eidrp.TrustStore
}

// Usecase is the ceremony.
type Usecase interface {
	// Init signs a PDF. An empty onBehalfOfOrg is a personal signature; an
	// NTRMN-<register> is one made in that organisation's name.
	// look is how the document is laid out: the visible signature, where the verification page goes.
	Init(ctx context.Context, regNo, fullName, filename string, pdf []byte, onBehalfOfOrg, signatureURL, stampURL string, look PDFLook) (InitResult, error)
	// InitDigest signs a bare SHA-256 digest, with no document at all.
	//
	// A payment app uses this: it hashes the canonical content of a transfer
	// and the citizen sees only displayText on their phone. The caller is
	// therefore responsible for displayText actually describing what is being
	// approved — it is the only thing the citizen reads before entering PIN2.
	// onBehalfOfOrg is as for Init.
	InitDigest(ctx context.Context, regNo, fullName, digestHex, displayText, docName, onBehalfOfOrg string) (InitResult, error)
	// Completed is what a finished ceremony established: who signed, when,
	// with which certificate, and in which organisation's name. ErrNotCompleted
	// until Poll has reported completed.
	Completed(ctx context.Context, ownerRegNo, sessionID string) (Completed, error)
	// VerifiedDigest returns the signed digest once the ceremony has completed.
	VerifiedDigest(ctx context.Context, ownerRegNo, sessionID string) (string, error)
	// Poll advances the session and reports its state.
	Poll(ctx context.Context, ownerRegNo, sessionID string) (string, error)
	// Download returns the signed PDF. It is Stamp, under the name callers
	// that only download have always used.
	Download(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error)
	// Stamp returns the signed PDF, completing it on the first call. When the
	// timestamp or revocation data is unavailable it answers
	// ErrStampUnavailable, and asking again later completes the same
	// signature.
	Stamp(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error)
}

type InitResult struct {
	SessionID        string `json:"session_id"`
	DocumentHash     string `json:"document_hash"`
	VerificationCode string `json:"verification_code"`
	Filename         string `json:"filename"`
	// DeviceLink is the Web2App link a phone's browser opens (PDFLook.CallbackURL).
	DeviceLink string `json:"device_link,omitempty"`
}

// Completed is a verified ceremony's evidence, as the state holds it.
type Completed struct {
	SignerName   string
	SignerSerial string
	// SignerCert is the certificate that verified, base64 DER.
	SignerCert string
	SignedAt   time.Time
	// OnBehalfOfOrg is the organisation ETSI id asked for, empty for a
	// personal signature; OnBehalfOfOrgName is the name e-ID confirmed.
	OnBehalfOfOrg     string
	OnBehalfOfOrgName string
}

type DownloadResult struct {
	PDF      []byte
	Filename string
	// VerifyURL is e-ID's page for the document (its QR), once e-ID has registered it.
	VerifyURL string
}

// PDFLook is how a signed document is laid out, as e-ID's demo offers it.
type PDFLook struct {
	// Appearance is where the signer placed the visible signature; nil is invisible.
	Appearance *pades.Appearance
	// VerifyPageFirst puts e-ID's verification (QR) page first instead of last.
	VerifyPageFirst bool
	// Marks are images the signer put on the pages — a handwritten signature,
	// a stamp — drawn into the document before it is signed, so the signature covers them.
	Marks []Mark
	// AutoStamp draws the visible signature where the signer's turn puts it
	// (autoStamp) instead of a place the signer chose; Appearance wins when set.
	AutoStamp bool
	// CallbackURL, for a phone's browser, asks for a Web2App link back to it
	// rather than a push (InitResult.DeviceLink).
	CallbackURL string
}

type usecase struct {
	cache cache
	cfg   Config
	// client reaches e-ID, which is configured and trusted.
	client *http.Client
	// rp is e-ID's SDK over the same relying party and transport, for the PDF
	// ceremony's certificate choice, PIN2 session and registration. rpErr is
	// why it could not be built (no secret, a bad base URL): held rather than
	// returned, because a digest ceremony does not need it.
	rp    *eid.Client
	rpErr error
	// prepare and completePAdES are the SDK's pades.Prepare and
	// pades.Complete; tests stand in for them (Complete needs e-ID's TSA).
	prepare       func([]byte, pades.PrepareOptions) (*pades.Prepared, error)
	completePAdES func(context.Context, []byte, []byte, pades.CompleteOptions) (*pades.Completed, error)
	// assetClient reaches URLs a *user* supplied for their signature and stamp
	// images. Separate, and hardened against SSRF, because that is the
	// difference between the two.
	assetClient *http.Client
	// later runs work the caller need not wait for (e-ID's registration);
	// tests run it at once.
	later func(func())
	// noPKIReadUntil is when to ask e-ID for certificates again after it refused (unix ns).
	noPKIReadUntil atomic.Int64
}

// NewUsecase builds the ceremony.
func NewUsecase(store cache, cfg Config) (Usecase, error) {
	rp, rpErr := eid.NewClient(eid.Config{
		BaseURL:     cfg.BaseURL,
		Credentials: eid.Credentials{RPUUID: cfg.RPUUID, RPName: cfg.RPName, APISecret: cfg.APISecret},
		HTTPClient:  &http.Client{Transport: cfg.Transport, CheckRedirect: noRedirect},
		// The SDK's Validator is not what a signature is checked with — that
		// is verifyResult, against cfg.Trust like sign-in — so this anchor
		// only satisfies the constructor.
		Trust: eid.TrustConfig{TrustAnchorsPEM: []string{eid.NationalRootCAPEM}},
	})
	return &usecase{
		cache:         store,
		cfg:           cfg,
		client:        &http.Client{Timeout: 15 * time.Second, Transport: cfg.Transport, CheckRedirect: noRedirect},
		rp:            rp,
		rpErr:         rpErr,
		prepare:       pades.Prepare,
		completePAdES: pades.Complete,
		assetClient:   newAssetFetchClient(15 * time.Second),
		later:         func(f func()) { async.Go("eidsign-register", f) },
	}, nil
}

// toEtsi turns a registration number into an ETSI semantic identifier.
func toEtsi(id string) string {
	value := strings.ToUpper(strings.TrimSpace(id))
	if strings.HasPrefix(value, "PNOMN-") || strings.HasPrefix(value, "NTRMN-") {
		return value
	}
	return "PNOMN-" + value
}

// Init hashes the document and opens the ceremony.
func (u *usecase) Init(ctx context.Context, regNo, fullName, filename string, pdfBytes []byte, onBehalfOfOrg, signatureURL, stampURL string, look PDFLook) (InitResult, error) {
	if len(pdfBytes) == 0 || len(pdfBytes) > maxPDFBytes {
		return InitResult{}, ErrBadDocument
	}
	if strings.TrimSpace(regNo) == "" {
		return InitResult{}, ErrNoRegNumber
	}
	onBehalfOfOrg = strings.ToUpper(strings.TrimSpace(onBehalfOfOrg))

	// The images go on before anything is signed, so that what the citizen
	// approves includes what they will see. Best effort: a failed overlay
	// leaves the document as it was rather than stopping the signature.
	pdfBytes = u.applyVisualAssets(ctx, pdfBytes, signatureURL, stampURL)
	if len(look.Marks) > 0 {
		marked, err := ApplyMarks(ctx, pdfBytes, look.Marks)
		if err != nil {
			return InitResult{}, err
		}
		pdfBytes = marked
	}
	// The overlays add bytes; what is prepared is this, so it must still fit.
	if len(pdfBytes) > maxPDFBytes {
		return InitResult{}, ErrBadDocument
	}
	sum := sha256.Sum256(pdfBytes)
	digestB64 := base64.StdEncoding.EncodeToString(sum[:])

	st := signState{
		RegNo: regNo, FullName: fullName, Filename: filename,
		PDFBase64:  base64.StdEncoding.EncodeToString(pdfBytes),
		DocHashB64: digestB64, State: "running",
		OnBehalfOfOrg: onBehalfOfOrg, Appearance: look.Appearance, VerifyPageFirst: look.VerifyPageFirst,
		CallbackURL: look.CallbackURL, AutoStamp: look.AutoStamp,
	}
	code, err := u.start(ctx, &st)
	if err != nil {
		return InitResult{}, err
	}

	sessionID := randID()
	if err := u.saveState(ctx, sessionID, st); err != nil {
		return InitResult{}, fmt.Errorf("eidsign: store the session: %w", err)
	}
	return InitResult{
		SessionID: sessionID, DocumentHash: digestB64,
		VerificationCode: code, Filename: filename, DeviceLink: st.DeviceLink,
	}, nil
}

// Poll asks e-ID how the ceremony is going and records what it says.
func (u *usecase) Poll(ctx context.Context, ownerRegNo, sessionID string) (string, error) {
	st, err := u.loadState(ctx, sessionID)
	if err != nil {
		return "", ErrSessionNotFound
	}
	// Whose ceremony this is. An unknown session and somebody else's answer the
	// same way, so an id cannot be probed.
	if st.RegNo != ownerRegNo {
		return "", ErrSessionNotFound
	}
	if st.State != "running" {
		return st.State, nil
	}

	res, err := u.pollV3(ctx, st.V3SessionID)
	if err != nil {
		// A failed poll is not a failed ceremony: e-ID is slow or a connection
		// dropped, and the citizen may be holding their phone right now. The
		// session stays running and the caller asks again.
		slog.WarnContext(ctx, "eidsign: could not reach e-ID to poll the ceremony", "error", err)
		return "running", nil //nolint:nilerr // a transient failure leaves the ceremony running
	}
	switch {
	case res.State == "COMPLETE" && res.EndResult == "OK" && st.Stage == stageCert:
		// The certificate is chosen; the document is prepared and PIN2 asked
		// for under the same session id.
		_, retry, aerr := u.askForPIN2(ctx, &st, res)
		if retry {
			slog.WarnContext(ctx, "eidsign: could not ask for PIN2 yet; the next poll tries again", "error", aerr)
			return "running", nil
		}
		if aerr != nil {
			// Two polls at once both see the choice answered; e-ID takes the
			// first PIN2 request and refuses the second (CERT_CHOICE_INVALID).
			// The loser must not fail the ceremony the winner has advanced.
			// ponytail: a narrow window remains before the winner's save; a
			// row lock if concurrent polls ever lose ceremonies.
			if cur, lerr := u.loadState(ctx, sessionID); lerr == nil && cur.Stage == stageSign {
				return "running", nil
			}
			slog.ErrorContext(ctx, "eidsign: the document could not be put to the citizen for PIN2; the ceremony is failed",
				"session_id", sessionID, "error", aerr)
			st.State = "failed"
			break
		}
		u.rememberSigner(ctx, st.RegNo, res)
		// Not kept is not asked: the next poll would push a second PIN2
		// prompt for a certificate choice e-ID has already used.
		if err := u.saveState(ctx, sessionID, st); err != nil {
			return "", fmt.Errorf("eidsign: record the PIN2 session: %w", err)
		}
		return "running", nil
	case res.State == "COMPLETE" && res.EndResult == "OK":
		// "OK" is a field anybody answering in e-ID's place can write. The
		// ceremony completes only if the signature it carries is the
		// citizen's signing key over the digest this server computed.
		crt, verr := u.verifyResult(st, res)
		if verr != nil {
			// The reason names no identifier (eidrp keeps its messages
			// free of them); the session id is this server's own.
			slog.ErrorContext(ctx, "eidsign: e-ID reported a signature that does not verify; the ceremony is failed",
				"session_id", sessionID, "reason", verr.Error())
			st.State = "failed"
			break
		}
		st.State = "completed"
		st.ExpiresAt = time.Time{}
		st.SignerName = strings.TrimSpace(crt.Subject.CommonName)
		st.SignerSerial = crt.Subject.SerialNumber
		st.Signature = res.Signature
		st.SignerCert = res.CertValue
		st.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		// The name e-ID confirmed, for the signature's reason. Not the client's.
		if res.OrgName != "" {
			st.OnBehalfOfOrgName = res.OrgName
		}
	// USER_REFUSED comes in per-interaction variants
	// (USER_REFUSED_DISPLAYTEXTANDPIN, _CONFIRMATIONMESSAGE, _VC_CHOICE); every
	// one of them is the citizen saying no.
	case res.State == "COMPLETE" && strings.HasPrefix(res.EndResult, "USER_REFUSED"):
		st.State = "rejected"
	case res.State == "COMPLETE" && res.EndResult == "TIMEOUT":
		st.State = "expired"
	case res.State == "COMPLETE":
		slog.WarnContext(ctx, "eidsign: the ceremony ended with neither approval nor refusal",
			"end_result", res.EndResult)
		st.State = "failed"
	default:
		return "running", nil
	}
	if err := u.saveState(ctx, sessionID, st); err != nil {
		// A completed signature that is not stored cannot be stamped: the
		// caller would move on to stamping a state that still says running.
		// Reporting the poll as failed leaves the ceremony running here and
		// the next poll verifies e-ID's answer again.
		if st.State == "completed" {
			return "", fmt.Errorf("eidsign: record the completed signature: %w", err)
		}
		slog.WarnContext(ctx, "eidsign: could not record the ceremony's outcome", "error", err)
	}
	return st.State, nil
}

// Completed reads a finished ceremony's evidence. Owner-checked like Poll.
func (u *usecase) Completed(ctx context.Context, ownerRegNo, sessionID string) (Completed, error) {
	st, err := u.loadState(ctx, sessionID)
	if err != nil || st.RegNo != ownerRegNo {
		return Completed{}, ErrSessionNotFound
	}
	if st.State != "completed" {
		return Completed{}, ErrNotCompleted
	}
	signedAt, _ := time.Parse(time.RFC3339, st.CompletedAt)
	return Completed{
		SignerName: st.SignerName, SignerSerial: st.SignerSerial, SignerCert: st.SignerCert,
		SignedAt: signedAt, OnBehalfOfOrg: st.OnBehalfOfOrg, OnBehalfOfOrgName: st.OnBehalfOfOrgName,
	}, nil
}

// Download returns the signed document; see Stamp.
func (u *usecase) Download(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error) {
	return u.Stamp(ctx, ownerRegNo, sessionID)
}
