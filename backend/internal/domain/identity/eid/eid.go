/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package eid signs citizens in through e-ID Mongolia's relying-party protocol
 * (rp.eidmongolia.mn, v3): a QR or same-device link, or a push by national ID.
 */

package eid

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// PollWindow is how long the relying party holds a session poll open before it
// answers RUNNING. It is the longest a /auth/eid/poll request legitimately
// takes, so the API's write deadline has to outlast it — see cmd/api. When it
// did not, the connection was closed with no response written and the citizen
// got nginx's 502 page on every check that was not answered immediately.
const PollWindow = 25 * time.Second

// AuthMethod and EIDIdentity are kernel/eid's: the account side of the
// workspace (internal/domain/accounts) and the signing rails name the
// identity too, and naming it through this sign-in package made each of them
// depend on the rail that produced it.
type (
	AuthMethod  = kerneleid.AuthMethod
	EIDIdentity = kerneleid.EIDIdentity
)

const (
	AuthMethodPKISignature = kerneleid.AuthMethodPKISignature
	AuthMethodMobileOTP    = kerneleid.AuthMethodMobileOTP
	AuthMethodBankSSO      = kerneleid.AuthMethodBankSSO
	AuthMethodBiometric    = kerneleid.AuthMethodBiometric
)

type EIDService struct {
	mockMode bool
	// newRP builds the relying-party client for the credentials an administrator
	// (or EID_RP_UUID / EID_RP_SECRET) holds now; rp rebuilds it when they
	// change. Nil for a service over a fixed client (NewEIDServiceWith).
	newRP func(uuid, secret string) coreeid.Client
	// verifyRefused is production's EID_VERIFY_RESPONSE rule, asked once at
	// boot: a relying party named from /admin after boot must not get
	// the unverified sign-in the boot check would have refused.
	verifyRefused error
	rpMu          sync.Mutex
	rpFor         string
	// acceptUnverified is true when the deployment asked for less than
	// EID_VERIFY_RESPONSE=enforce: an approval whose signature could not be
	// checked is then still admitted (Admissible). Read from what was asked
	// for, not from what the client ended up running, so an enforce whose trust
	// store failed to load refuses rather than quietly admitting everything.
	acceptUnverified bool
	// deviceLinksV3 is EID_DEVICE_LINK_MODE=v3: a same-device link exists
	// only for a session started with a callback, so every flow that offers
	// one on a phone has to send one (SameDeviceReturns).
	deviceLinksV3 bool
	rpClient      coreeid.Client // guarded by rpMu when newRP is set
	mockMu        sync.Mutex
	mockSessions  map[string]mockSession
	// decoys are sessions handed out in place of a refused push (StartDecoy),
	// by id, with when each stops answering RUNNING. Guarded by mockMu.
	decoys map[string]time.Time
	// decoyStore, when set (KeepDecoysIn), keeps decoys for every replica.
	decoyStore coreeid.PendingStore
	// now is the mock ceremony's clock; nil is time.Now. Tests advance it
	// instead of sleeping through the simulated approval delay.
	now func() time.Time
}

func (s *EIDService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// StartResult is a started session as the client receives it. DeviceLinkURL is
// the QR payload, drawn for a phone to scan.
type StartResult struct {
	SessionID        string `json:"session_id"`
	DeviceLinkURL    string `json:"device_link_url,omitempty"`
	VerificationCode string `json:"verification_code"`
	ExpiresAt        string `json:"expires_at"`
	// DeviceLink is the https link a page or app on the citizen's own phone
	// opens to hand the session to the e-ID app: the static link in legacy
	// mode (eidrp.SameDeviceLink), the Web2App/App2App link in v3 — and then
	// only for a session started with a callback. Empty for a push.
	DeviceLink string `json:"device_link,omitempty"`
	// QRRefresh says DeviceLinkURL is the first frame of a v3 QR code, which
	// the screen redraws every second from the flow's QR endpoint.
	QRRefresh bool `json:"qr_refresh,omitempty"`
	// Mock says this is the mock rail outside production: the screen offers
	// «Dev нэвтрэх», which approves it (ApproveMock).
	Mock bool `json:"mock,omitempty"`
}

type PollResult struct {
	State    string       `json:"state"`
	Identity *EIDIdentity `json:"identity,omitempty"`
}

func NewEIDService(extra ...coreeid.Option) *EIDService {
	mock := config.MockEnabled("EID_MOCK_MODE")

	verification, acceptUnverified := verificationFromEnv()
	links, linkMode := deviceLinksFromEnv()
	verification = append(verification, links)
	opts := append(append(verification, coreeid.WithTransport(config.EIDTransport())), extra...)
	return &EIDService{
		acceptUnverified: acceptUnverified,
		deviceLinksV3:    linkMode == coreeid.DeviceLinkV3,
		mockMode:         mock,
		verifyRefused:    config.EIDVerificationAllowed(),
		newRP: func(uuid, secret string) coreeid.Client {
			if mock {
				return coreeid.Mock{}
			}
			return coreeid.NewClient(config.EIDBaseURL(), uuid,
				config.EIDRPName(), secret,
				valueOr(os.Getenv("EID_CERT_LEVEL"), "ADVANCED"), opts...)
		},
		mockSessions: make(map[string]mockSession),
	}
}

// rp is the relying-party client for the credentials held now. Rebuilt when
// they change; what a session in flight was sent lives in the pending store,
// not the client, so a rebuild loses nothing.
func (s *EIDService) rp() coreeid.Client {
	if s.newRP == nil {
		return s.rpClient
	}
	uuid, secret := credentials.EIDRelyingParty()
	s.rpMu.Lock()
	defer s.rpMu.Unlock()
	if s.rpClient == nil || s.rpFor != uuid+"\x00"+secret {
		s.rpClient, s.rpFor = s.newRP(uuid, secret), uuid+"\x00"+secret
	}
	return s.rpClient
}

// rpConfigured says the relying party is named, which is what the QR and push
// flows need; the secret is optional because a CA with its relying-party
// registry off refuses a secret it does not know and accepts none, and the
// client sends none when empty. In production a relying party is not
// configured while EID_VERIFY_RESPONSE would admit an unverified approval.
func (s *EIDService) rpConfigured() bool {
	if s.newRP == nil {
		return s.rpClient != nil
	}
	uuid, _ := credentials.EIDRelyingParty()
	return uuid != "" && s.verifyRefused == nil
}

// SameDeviceReturns says whether the flows other than the sign-in — a
// binding, a profile link — start their QR session with a
// callback when the screen is on a phone.
//
// Only under v3 links. A v3 same-device (Web2App/App2App) link is issued for
// a session with a callback and for no other, so without one those screens had
// a QR code on the phone that shows it and no button to open the app. Legacy
// links serve a phone without a callback, and those flows keep starting
// without one: nothing about them changes until the switch.
func (s *EIDService) SameDeviceReturns() bool {
	return s != nil && !s.mockMode && s.deviceLinksV3
}

// UseDeviceLinkMode records which device links the relying-party client was
// built with, for a service assembled by NewEIDServiceWith (tests).
func (s *EIDService) UseDeviceLinkMode(mode coreeid.DeviceLinkMode) *EIDService {
	s.deviceLinksV3 = mode == coreeid.DeviceLinkV3
	return s
}

// CallbackURL is this deployment's same-device return page,
// config.WebOrigin()/auth/eid/callback, with query added. It is the address a
// relying party registers with the CA (callback_hosts), so a screen served
// on another hostname returns through it too.
func CallbackURL(query url.Values) (string, error) {
	u, err := url.Parse(config.WebOrigin())
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && (config.IsProduction() || u.Scheme != "http")) {
		return "", errors.New("PUBLIC_ORIGIN is not a usable return address")
	}
	u.Path, u.RawQuery, u.Fragment = "/auth/eid/callback", query.Encode(), ""
	return u.String(), nil
}

// QRLink is the v3 QR code of a device-link session for this second
// (eidrp.Client.QRLink). coreeid.ErrNoDeviceLink for anything that has none:
// a legacy session, a push, a decoy, the mock.
func (s *EIDService) QRLink(ctx context.Context, sessionID string) (string, error) {
	if s.mockMode {
		return "", coreeid.ErrNoDeviceLink
	}
	return s.rp().QRLink(ctx, sessionID)
}

// NewEIDServiceWith builds a service over a relying-party client the caller
// supplies, with verification treated as mode says. For tests, and for wiring
// that does not read the environment; it never enters mock mode.
func NewEIDServiceWith(rp coreeid.Client, mode coreeid.VerifyMode) *EIDService {
	return &EIDService{
		acceptUnverified: mode != coreeid.VerifyEnforce,
		rpClient:         rp,
		mockSessions:     make(map[string]mockSession),
	}
}

// Admissible reports whether a completed session's identity may become a
// signed-in citizen, a linked e-ID or an operator session.
//
// VerifiedStatus says what happened: the certificate chained and its key signed
// what this platform sent. Until it was read from the verifier it was a
// constant true, so every check of it passed whatever the CA — or whoever
// answered in its place — returned. An unverified identity is admitted only on
// a deployment that asked for less than enforce, which production refuses to
// start with unless told to in so many words.
func (s *EIDService) Admissible(id *EIDIdentity) bool {
	if s == nil || id == nil {
		return false
	}
	return id.VerifiedStatus || s.acceptUnverified
}

// RP is the relying-party client this service signs people in through, for
// the screens that read the citizen's own PKI record from the same CA.
func (s *EIDService) RP() coreeid.Client { return s.rp() }

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// signInPrompt is what the citizen's phone shows for a plain sign-in.
func signInPrompt() string {
	return valueOr(os.Getenv("EID_DISPLAY_TEXT"), "Gerege Nexus-д нэвтрэх")
}

// StartDeviceLink starts the same QR/App2App contract used by Gerege Platform.
func (s *EIDService) StartDeviceLink(ctx context.Context, callbackURL string) (*StartResult, error) {
	return s.StartDeviceLinkNamed(ctx, signInPrompt(), callbackURL)
}

// StartDeviceLinkNamed is StartDeviceLink with the prompt chosen by the
// caller, for a QR code whose approval is not a sign-in.
//
// The QR code is drawn on a screen, and whoever scans it reads only the text
// the app shows before approving. A code that links an account or binds a
// provider identity, drawn with the sign-in prompt, asks the citizen to
// approve something other than what they are told — see StartSignature for
// the push-side of the same rule.
func (s *EIDService) StartDeviceLinkNamed(ctx context.Context, displayText, callbackURL string) (*StartResult, error) {
	displayText = strings.TrimSpace(displayText)
	if displayText == "" {
		return nil, errors.New("display text is required: the citizen has to see what they are approving")
	}
	return telemetry.ObserveExternalValue(ctx, telemetry.SystemEID, "start_device_link",
		func(ctx context.Context) (*StartResult, error) {
			return s.startDeviceLink(ctx, displayText, callbackURL)
		})
}

func (s *EIDService) startDeviceLink(ctx context.Context, displayText, callbackURL string) (*StartResult, error) {
	if s.mockMode {
		return s.startMock("", true), nil
	}
	started, err := s.rp().QRInitiate(ctx, displayText, callbackURL, "")
	if err != nil {
		return nil, err
	}
	return normalizeStart(started), nil
}

// StartByNationalID pushes an approval request to the citizen's e-ID app.
func (s *EIDService) StartByNationalID(ctx context.Context, nationalID, callbackURL string) (*StartResult, error) {
	return telemetry.ObserveExternalValue(ctx, telemetry.SystemEID, "start_by_national_id",
		func(ctx context.Context) (*StartResult, error) {
			// The same push as a signature, with the sign-in prompt.
			return s.startSignature(ctx, nationalID, signInPrompt(), callbackURL)
		})
}

// StartSignature pushes an approval request that names what is being signed, so
// the citizen reads the document on their own device rather than a generic
// sign-in prompt.
//
// e-ID has no separate document-signing endpoint: the approval a citizen gives
// with their own credentials *is* the signature, and the display text is the only
// thing that tells them what they are approving. Everything after this — session
// id, verification code, polling — is the sign-in flow's, which is why callers
// finish with Poll.
func (s *EIDService) StartSignature(ctx context.Context, nationalID, displayText, callbackURL string) (*StartResult, error) {
	return telemetry.ObserveExternalValue(ctx, telemetry.SystemEID, "start_signature",
		func(ctx context.Context) (*StartResult, error) {
			return s.startSignature(ctx, nationalID, displayText, callbackURL)
		})
}

func (s *EIDService) startSignature(ctx context.Context, nationalID, displayText, callbackURL string) (*StartResult, error) {
	nationalID = strings.ToUpper(strings.TrimSpace(nationalID))
	// A refusal, like e-ID's own for an unknown number: the caller answers a
	// typo with the decoy it answers an unenrolled number with, not a 502.
	if len(nationalID) < 8 {
		return nil, fmt.Errorf("%w: invalid registration number", coreeid.ErrInitiateRejected)
	}
	displayText = strings.TrimSpace(displayText)
	if displayText == "" {
		return nil, errors.New("display text is required: the citizen has to see what they are approving")
	}
	if s.mockMode {
		return s.startMock(nationalID, false), nil
	}
	started, err := s.rp().Initiate(ctx, nationalID, displayText, callbackURL)
	if err != nil {
		return nil, err
	}
	return normalizeStart(started), nil
}

// normalizeStart passes the relying party's own deadline through, and passes
// nothing through when it gives none.
//
// It used to invent "two minutes from now" in that case. The relying party
// keeps a push session alive far longer — measured at over nine minutes and
// still RUNNING — so the invented figure was not a deadline, it was a cutoff:
// a citizen who took longer than two minutes to unlock a phone, find the
// notification and enter a PIN had the browser abandon a session e-ID was
// still waiting on. The relying party's own EXPIRED state is what ends a wait.
func normalizeStart(started *coreeid.StartResult) *StartResult {
	return &StartResult{SessionID: started.SessionID, DeviceLinkURL: started.DeviceLinkURL, DeviceLink: started.DeviceLink, VerificationCode: started.VerificationCode, ExpiresAt: started.ExpiresAt, QRRefresh: started.QRRefresh}
}

// Poll long-polls the authoritative RP session and returns a normalized state.
//
// Its latency is mostly the citizen reaching for their phone rather than e-ID
// being slow, which is why the external histogram's buckets run out to two
// minutes: a p99 of ninety seconds on operation="poll" is a normal sign-in, not
// an incident.
func (s *EIDService) Poll(ctx context.Context, sessionID string) (*PollResult, error) {
	result, err := telemetry.ObserveExternalValue(ctx, telemetry.SystemEID, "poll",
		func(ctx context.Context) (*PollResult, error) { return s.poll(ctx, sessionID) })
	// All three poll routes answer a failure with the same fixed sentence, and
	// nothing wrote down why. What the log held was `status:502` and a request
	// id — e-ID's own reason for refusing the check was thrown away at the point
	// it was known, which left the 502s in production undiagnosable.
	// A cancelled context is the browser leaving, not e-ID failing.
	if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		slog.Warn("e-ID session poll failed", "error", err)
	}
	return result, err
}

func (s *EIDService) poll(ctx context.Context, sessionID string) (*PollResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	if result, ok := s.pollDecoy(ctx, sessionID); ok {
		return result, nil
	}
	if s.mockMode {
		return s.pollMock(ctx, sessionID), nil
	}
	session, err := s.rp().Session(ctx, sessionID, int(PollWindow/time.Millisecond))
	if err != nil {
		return nil, err
	}
	result := &PollResult{State: session.State}
	if session.State == coreeid.StateComplete && session.Identity != nil {
		id := session.Identity
		result.Identity = &EIDIdentity{
			CivilID: id.CivilID, RegNumber: id.NationalID,
			// Three names, three things: FirstName is the citizen's own name,
			// LastName the patronymic, FamilyName the clan name. e-ID says which
			// is which now, so this stops guessing.
			FirstName: id.FirstName, LastName: id.LastName, FamilyName: id.FamilyName,
			FirstNameEn: id.FirstNameEn, LastNameEn: id.LastNameEn,
			BirthDate: id.BirthDate, Gender: id.Gender, GeID: id.GeID, Nationality: id.Nationality,
			// What the verifier found, not a constant: a session that did not
			// verify (warn mode) or was never checked (off) says so.
			AuthMethod: AuthMethodPKISignature, VerifiedStatus: id.Verified, AuthenticatedAt: time.Now(),
			UserChallenge: id.UserChallenge,
		}
		resolveGeID(ctx, result.Identity)
		// The certificate is optional — a login does not stop when it cannot be
		// parsed — but when it is there it is what an e-signature record anchors on.
		if cert := id.Certificate; cert != nil {
			result.Identity.CertificateSerial = cert.Serial
			result.Identity.CertificateIssuer = cert.Issuer
		}
	}
	return result, nil
}

// Mode reports how this deployment reaches e-ID: live, mock or unconfigured,
// named rather than reduced to a bool, because "not live" hides which of the
// other two an operator has to fix.
func (s *EIDService) Mode() string {
	switch {
	case s.mockMode:
		return "mock"
	case s.rpConfigured():
		return "live"
	default:
		return "unconfigured"
	}
}

// Endpoint is where a sign-in is started.
func (s *EIDService) Endpoint() string { return config.EIDBaseURL() }

// QRReady reports whether a QR (device-link) session can be started at all:
// mock mode, or a named relying party.
func (s *EIDService) QRReady() bool { return s.mockMode || s.rpConfigured() }
