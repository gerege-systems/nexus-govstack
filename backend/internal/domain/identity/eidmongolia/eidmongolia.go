/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package eidmongolia is the single surface for everything e-ID:
 * authentication, the citizen's PKI dashboard, workspace representation and
 * qualified PDF signing.
 *
 * All of it is delegated to internal/platform/eid/rp and internal/platform/eid/sign
 * rather than reimplemented here. Those two carry the parts that are easy to
 * get subtly wrong and expensive to discover:
 *
 *   - Verification of the signature e-ID returns (chain, signing purpose,
 *     QUALIFIED level, the citizen, the key over this server's own digest)
 *     before a ceremony counts as completed.
 *   - PAdES-BASELINE-LT output — built here with e-ID's SDK around the
 *     certificate the citizen chose, with an RFC 3161 timestamp, revocation
 *     data and an eidmongolia.mn/verify page registered with e-ID.
 *   - Session ownership checks, so one citizen cannot poll or download
 *     another's ceremony.
 *   - An SSRF-hardened fetcher for the signature and stamp images, whose URLs
 *     come from the user and would otherwise reach loopback and private ranges.
 *
 * This package's own job is small and deliberately so: adapt the library to
 * this deployment (durable state in Postgres instead of Redis, configuration
 * from the environment) and present one type the app modules can hold.
 */
package eidmongolia

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"

	signuc "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/sign"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// Session states, as the shared usecase reports them. The browser polls for
// exactly these strings.
const (
	StateRunning   = "running"
	StateCompleted = "completed"
	StateFailed    = "failed"
	StateExpired   = "expired"
	StateRejected  = "rejected"
)

// Service is the whole e-ID surface.
type Service struct {
	db *pgxpool.Pool
	// build makes rp and sign for a relying party; current rebuilds them when
	// the stored credentials (or EID_RP_*) change. Nil for a service over
	// fixed clients, as tests build it.
	build    func(uuid, secret string) (coreeid.Client, signuc.Usecase, error)
	mu       sync.Mutex
	builtFor string
	rp       coreeid.Client // guarded by mu when build is set
	sign     signuc.Usecase // guarded by mu when build is set
	mock     bool

	displayText string
}

// InitResult is a started signing ceremony.
type InitResult = signuc.InitResult

// Completed is a finished ceremony's evidence.
type Completed = signuc.Completed

// DownloadResult is a finished, signed document.
type DownloadResult = signuc.DownloadResult

// New builds the service from the environment.
//
// The relying-party identity is shared with authentication — one registration
// carries both the authentication and the SIGNATURE permission — so signing
// adds only its own overrides:
//
//	EID_SIGN_MOCK_MODE       serve canned ceremonies instead of calling e-ID
//	                         (EID_MOCK_MODE turns this on too)
//	EID_SIGN_CERT_LEVEL      minimum certificate level, defaults to QUALIFIED
//	EID_SIGN_DISPLAY_TEXT    prompt shown above the PIN2 entry
func New(db *pgxpool.Pool) (*Service, error) {
	certLevel := firstNonEmpty(os.Getenv("EID_SIGN_CERT_LEVEL"), "QUALIFIED")
	transport := config.EIDTransport() // one connection pool for sign-in and signing
	// One switch for the whole mock rail: EID_MOCK_MODE (sign-in) mocks
	// signing and the workspace reads too, so a local run cannot have a
	// mocked sign-in whose next screen asks the real CA and answers 502.
	// EID_SIGN_MOCK_MODE alone still mocks only this service.
	mock := config.MockEnabled("EID_SIGN_MOCK_MODE") || config.MockEnabled("EID_MOCK_MODE")

	trust, trustErr := signTrustFromEnv()
	if err := requireSignTrust(trustErr, config.IsProduction(), !mock); err != nil {
		return nil, err
	}

	// Certificate level differs from authentication's on purpose. Sign-in
	// accepts ADVANCED because that is what most citizens hold and requiring
	// more would lock them out; a signature accepting ADVANCED would silently
	// produce something that is not a qualified electronic signature.
	build := func(uuid, secret string) (coreeid.Client, signuc.Usecase, error) {
		rp := coreeid.NewClient(
			config.EIDBaseURL(), uuid,
			config.EIDRPName(), secret,
			certLevel, coreeid.WithTransport(transport),
		)
		signer, err := signuc.NewUsecase(&stateStore{db: db}, signuc.Config{
			BaseURL:   firstNonEmpty(os.Getenv("EID_SIGN_BASE_URL"), config.EIDBaseURL()),
			RPUUID:    uuid,
			RPName:    config.EIDRPName(),
			APISecret: secret,
			Transport: transport,
			Trust:     trust,
		})
		if mock {
			// The reads are the rail's client. The PDF ceremonies are canned
			// in this service (mock.go); the signer is kept for the digest
			// ceremonies, which have no canned answer yet.
			return coreeid.Mock{}, signer, err
		}
		return rp, signer, err
	}
	uuid, secret := credentials.EIDRelyingParty()
	rp, signer, err := build(uuid, secret)
	if err != nil {
		return nil, err
	}

	return &Service{
		db:          db,
		build:       build,
		builtFor:    uuid + "\x00" + secret,
		rp:          rp,
		sign:        signer,
		mock:        mock,
		displayText: strings.TrimSpace(os.Getenv("EID_SIGN_DISPLAY_TEXT")),
	}, nil
}

// Enabled reports whether signing can reach a live relying party.
func (s *Service) Enabled() bool {
	uuid, secret := credentials.EIDRelyingParty()
	return s.mock || (uuid != "" && secret != "")
}

// current is the relying-party client and signer for the credentials held
// now, rebuilt when they change. A rebuild that fails is logged and the
// previous pair kept: the ceremony state lives in the database, not in them.
func (s *Service) current() (coreeid.Client, signuc.Usecase) {
	if s.build == nil {
		return s.rp, s.sign
	}
	uuid, secret := credentials.EIDRelyingParty()
	s.mu.Lock()
	defer s.mu.Unlock()
	if key := uuid + "\x00" + secret; key != s.builtFor {
		s.builtFor = key
		if rp, signer, err := s.build(uuid, secret); err != nil {
			slog.Error("eid signing: could not rebuild for the new relying-party credentials; keeping the previous ones", "error", err)
		} else {
			s.rp, s.sign = rp, signer
		}
	}
	return s.rp, s.sign
}

func (s *Service) signer() signuc.Usecase { _, signer := s.current(); return signer }

// Mock reports whether canned ceremonies are being served.
func (s *Service) Mock() bool { return s.mock }

// ─── Signing ─────────────────────────────────────────────────────────────────

// SignPDF starts a ceremony over a PDF and pushes the PIN2 prompt to the
// citizen's phone.
//
// onBehalfOfOrg is a workspace ETSI id (NTRMN-<register>) when the citizen
// signs in a company's name; e-ID checks the representation right against the
// registry when the ceremony starts. The signature is still made with the
// citizen's personal certificate — this is a delegation record, not a seal.
//
// signatureURL and stampURL overlay the citizen's saved signature image and
// the workspace's stamp onto the last page. They are user-supplied URLs and
// the library fetches them through an SSRF-hardened client.
func (s *Service) SignPDF(ctx context.Context, in SignRequest) (InitResult, error) {
	if s.mock {
		return s.mockStart(ctx, in)
	}
	return s.signer().Init(ctx, in.RegNo, in.FullName, in.FileName, in.PDF,
		in.OnBehalfOfOrg, in.SignatureURL, in.StampURL, signuc.PDFLook{Appearance: in.Appearance, VerifyPageFirst: in.VerifyPageFirst, CallbackURL: in.CallbackURL, AutoStamp: in.AutoStamp, Marks: in.Marks})
}

// SignRequest is one PDF signing ceremony.
type SignRequest struct {
	// RegNo owns the ceremony. Poll and Download are checked against it, so a
	// citizen cannot reach another's session by guessing an id.
	RegNo         string
	FullName      string
	FileName      string
	PDF           []byte
	OnBehalfOfOrg string
	SignatureURL  string
	StampURL      string
	// Appearance is where the signer placed the visible signature; nil is invisible.
	Appearance *pades.Appearance
	// VerifyPageFirst puts e-ID's verification page first.
	VerifyPageFirst bool
	// Marks are the signer's handwritten signature and stamp images, drawn on before signing.
	Marks []signuc.Mark
	// AutoStamp places the visible signature by the signer's turn (two columns at the foot).
	AutoStamp bool
	// CallbackURL asks for a Web2App link back to a phone's browser instead of a push.
	CallbackURL string
}

// SignDigest starts a ceremony over an arbitrary SHA-256 digest rather than a
// PDF — for approving a transaction, where the citizen confirms a display text
// and the signature covers a canonical hash of the payload. onBehalfOfOrg is
// as for SignPDF; empty is a personal signature.
func (s *Service) SignDigest(ctx context.Context, regNo, fullName, digestHex, displayText, docName, onBehalfOfOrg string) (InitResult, error) {
	if displayText == "" {
		displayText = s.displayText
	}
	return s.signer().InitDigest(ctx, regNo, fullName, digestHex, displayText, docName, onBehalfOfOrg)
}

// Completed is a finished ceremony's evidence: signer, time, certificate and
// the workspace e-ID confirmed, if any.
func (s *Service) Completed(ctx context.Context, ownerRegNo, sessionID string) (Completed, error) {
	return s.signer().Completed(ctx, ownerRegNo, sessionID)
}

// PollSign returns the ceremony's state: running, completed, failed, expired
// or rejected.
func (s *Service) PollSign(ctx context.Context, ownerRegNo, sessionID string) (string, error) {
	if s.mock {
		return s.mockPoll(ctx, sessionID)
	}
	return s.signer().Poll(ctx, ownerRegNo, sessionID)
}

// StampSigned returns the signed document for a completed ceremony, or
// signuc.ErrStampUnavailable while its timestamp or revocation data cannot be
// fetched, so a caller that keeps the result retries. Mock mode hands back
// the demo document.
func (s *Service) StampSigned(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error) {
	if s.mock {
		return s.mockDownload(ctx, sessionID)
	}
	return s.signer().Stamp(ctx, ownerRegNo, sessionID)
}

// DownloadSigned returns the PAdES-signed document; see StampSigned.
func (s *Service) DownloadSigned(ctx context.Context, ownerRegNo, sessionID string) (DownloadResult, error) {
	if s.mock {
		return s.mockDownload(ctx, sessionID)
	}
	return s.signer().Download(ctx, ownerRegNo, sessionID)
}

// VerifiedDigest returns the digest a completed ceremony actually signed,
// base64. It is how a caller confirms that what was approved is what it sent.
func (s *Service) VerifiedDigest(ctx context.Context, ownerRegNo, sessionID string) (string, error) {
	return s.signer().VerifiedDigest(ctx, ownerRegNo, sessionID)
}

// ─── Representation and PKI ──────────────────────────────────────────────────

// ─── Identifiers ─────────────────────────────────────────────────────────────

// ─── Helpers ─────────────────────────────────────────────────────────────────

// signTrustFromEnv is the trust store a finished signature is verified
// against — built exactly as sign-in builds its own (identity/eid
// verificationFromEnv): the embedded national chain, plus EID_ROOT_CA_PEM /
// _FILE for a staging CA, with EID_CITIZEN_ISSUER_SKIS replacing the
// citizen-issuer allowlist. Unlike sign-in there is no warn or off mode: a
// signature that does not verify is never a completed one. A store that
// cannot be built is returned as nil with the reason: outside production that
// fails every signature closed rather than passing them unchecked, and in
// production requireSignTrust refuses to start. Mock mode never reaches it.
func signTrustFromEnv() (*coreeid.TrustStore, error) {
	return config.EIDTrustStoreFromEnv("eid sign")
}

// requireSignTrust decides what a trust store that could not be built means.
// In production, with live signing configured, it is a refusal to start: every
// ceremony would fail verification, and a deployment that signs nothing should
// say so at boot rather than to each citizen after PIN2. Elsewhere — and with
// signing unconfigured or mocked — it is logged, and signatures fail closed.
func requireSignTrust(buildErr error, production, live bool) error {
	if buildErr == nil {
		return nil
	}
	if production && live {
		return fmt.Errorf("eid sign: the trust store a signature is verified against cannot be built: %w", buildErr)
	}
	slog.Error("eid sign: embedded trust store unusable; every signature will fail verification", "error", buildErr)
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// PollWindow is how long a status request may block waiting on e-ID. It sits
// under the API's write deadline: a request that outlasts it is closed with no
// response written, and the citizen gets the proxy's error page instead.
const PollWindow = 20 * time.Second
