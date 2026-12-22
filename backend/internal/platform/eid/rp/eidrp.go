/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package rp is this platform's relying-party client for e-ID Mongolia.
//
// It replaces open-gerege-core/pkg/eid, which this repository used until the
// person block changed. Two reasons, and the second is the one that matters:
//
//   - The library is released from another repository on its own schedule. When
//     e-ID added `geID` to the person block, the number was dropped a layer
//     below this platform and there was nothing to do here but wait. A sign-in
//     that this platform depends on should not be a version bump away.
//   - Only four calls of that library's surface were ever used — two initiates,
//     the poll, and the organisations a citizen represents. The rest (signers,
//     the PKI panel, representation writes) is somebody else's product, carried
//     along and compiled in.
//
// The wire protocol is e-ID Mongolia v3 (Smart-ID compatible, ACSP_V2) and is
// unchanged. What is here is the same protocol, read into this platform's own
// types, in a file the team that depends on it can edit:
//
//	POST {base}/authentication/device-link/anonymous            QR sign-in
//	POST {base}/authentication/notification/etsi/PNOMN-{civil}  push sign-in
//	GET  {base}/session/{id}?timeoutMs=25000                    long-poll
//	GET  {base}/organization/representations/etsi/{userEtsi}  the citizen's organisations
//
// Authorization is `Bearer <rp secret>` and the relying party names itself in
// the body. A COMPLETE response says only that the session ended; the terminal
// result is in `result.endResult`, which this maps onto the four states below.
package rp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// ErrInitiateRejected is e-ID answering an initiate with a 4xx — an unknown
// registration number, a malformed one, or a relying party without the right.
// Separated from a 5xx so a caller can report the citizen's mistake as theirs
// rather than as this platform's.
var ErrInitiateRejected = errors.New("eid: initiate rejected")

// The session states this platform works in. e-ID reports RUNNING or COMPLETE
// and puts the real outcome in endResult; the terminal failures are mapped onto
// EXPIRED and REFUSED here so that everything above this package sees four
// states rather than a state and a result.
const (
	StateComplete = "COMPLETE"
	StateExpired  = "EXPIRED"
	StateRefused  = "REFUSED"
	StateRunning  = "RUNNING"
)

const (
	defaultBase   = "https://rp.eidmongolia.mn"
	defaultRPName = "gerege-nexus"
	// defaultCertLevel is the *lowest* certificate this platform will accept.
	// Asking for QUALIFIED turns away citizens whose sign-in certificate is
	// ADVANCED — which is most of them — and the failure they see is "could not
	// reach the server" rather than anything about certificates.
	defaultCertLevel = "ADVANCED"
	maxRespBytes     = 256 << 10
	// httpTimeout outlasts the longest poll e-ID holds open (25s).
	httpTimeout = 30 * time.Second
)

// Identity is the citizen as e-ID vouches for them.
//
// The three names are three different things and e-ID is deliberate about
// saying so, because Mongolian usage and the certificate disagree:
//
//	FirstName  — нэр,         the person's own name
//	LastName   — эцгийн нэр,   the patronymic, and the only one in the certificate
//	FamilyName — ургийн овог,  the clan name, which the certificate does not carry
//
// A caller that treats LastName as a family name is wrong in a way that reads
// correctly in English and is visibly wrong to anybody Mongolian.
type Identity struct {
	CivilID    string
	NationalID string
	FirstName  string
	LastName   string
	FamilyName string
	// The Latin transliterations, in the ICAO upper-case form the passport
	// uses. There is no Latin family name: it is not in the certificate.
	FirstNameEn string
	LastNameEn  string
	// BirthDate is a date and nothing more: `YYYY-MM-DD`, no clock and no zone.
	// The certificate carries neither this nor Gender, which is why the person
	// block exists at all.
	BirthDate string
	// Gender is "M", "F" or "X".
	Gender string
	// Nationality is the citizenship as ISO 3166-1 alpha-3 ("MNG"), upper case; empty while e-ID
	// does not send it (registry.countries names it, migration 00206).
	Nationality string
	// GeID is the citizen's number in the Gerege register (core.gerege.mn's
	// `users.id`). Absent for a citizen the register has not been matched to,
	// which is ordinary: a relying party must not require it.
	GeID           int64
	KYCLevel       string
	DocumentNumber string
	// Certificate is the citizen's certificate as parsed from the session, when
	// it was there and could be read. A signature record anchors on it: a
	// session id says an approval happened, a certificate says whose key gave it.
	Certificate *Certificate
	// Verified says the approval was checked cryptographically (verify.go):
	// chain to a trusted CA, level, and the key's signature over this
	// platform's own challenge. False under VerifyOff, or under VerifyWarn when
	// the check failed and was only logged.
	Verified bool
	// UserChallenge is the device's challenge from the signature block — the
	// value a same-device return's userChallengeVerifier must hash to
	// (UserChallengeMatches). Covered by the signature when Verified.
	UserChallenge string
}

// Certificate is the public half of the citizen's e-ID certificate.
type Certificate struct {
	Serial    string
	NotBefore time.Time
	NotAfter  time.Time
	Issuer    string
	KeyType   string
}

// StartResult is what an initiate returns.
type StartResult struct {
	SessionID        string
	VerificationCode string
	ExpiresAt        string
	// DeviceLinkURL is what the QR code encodes and DeviceLink what a page or
	// app on the citizen's own phone opens. Both are the one device link
	// (SameDeviceLink); two fields because the QR one predates the other and
	// clients read it by that name. Empty for a push, which the CA delivers.
	DeviceLinkURL string
	DeviceLink    string
	// QRRefresh says the QR code is a v3 device link that must be redrawn every
	// second from QRLink; DeviceLinkURL is then only its first frame.
	QRRefresh bool
}

// SessionResult is one poll. Identity is filled only on COMPLETE.
type SessionResult struct {
	State    string
	Identity *Identity
}

// Representation is one organisation a citizen may act for.
type Representation struct {
	OrgEtsi     string
	OrgRegister string
	OrgName     string
	OrgNameEn   string
	Role        string // a code ("ceo") when Source is REGISTRY; free text when MANUAL
	RoleLabel   string // "Гүйцэтгэх захирал"
	RightType   string // ADMIN | MANAGER
	Source      string // REGISTRY | MANUAL
	ValidFrom   *time.Time
	ValidTo     *time.Time // nil = open-ended
}

// Client is what this platform asks of e-ID. Six calls, which is what it uses:
// an interface rather than a struct so a test can answer them without a server.
type Client interface {
	// QRInitiate starts a device-link sign-in. An empty callbackURL means
	// cross-device (a desktop showing a QR code); a callback means same-device,
	// where the e-ID app returns the browser afterwards.
	QRInitiate(ctx context.Context, displayText, callbackURL, nonce string) (*StartResult, error)
	// Initiate starts a sign-in by registration number: e-ID pushes the request
	// to the device that number is enrolled on.
	Initiate(ctx context.Context, nationalID, displayText, callbackURL string) (*StartResult, error)
	// Session long-polls one session for up to timeoutMs.
	Session(ctx context.Context, sessionID string, timeoutMs int) (*SessionResult, error)
	// Representations lists the organisations this citizen may act for.
	Representations(ctx context.Context, userEtsi string) ([]Representation, error)
	// UserPKI reads one of the citizen's own records from the CA's PKI_READ
	// surface (gerege-ca docs/EID_PERSON_PKI.md): summary, certificates,
	// devices, activity, children or representations. The body and status pass
	// through untouched — the screen shows what the CA said, and a 403 there
	// means this relying party was not granted PKI_READ, which is an answer
	// the operator needs to see verbatim rather than a translation of it.
	UserPKI(ctx context.Context, resource, userEtsi, rawQuery string) (json.RawMessage, int, error)
	// QRLink draws the QR device link of a session this platform started as a
	// v3 device link, for this second (devicelink.go). ErrNoDeviceLink when
	// the session has no v3 link to draw — legacy, a push, unknown, or aged out.
	QRLink(ctx context.Context, sessionID string) (string, error)
}

// ErrNoDeviceLink is a session without a v3 QR link to draw.
var ErrNoDeviceLink = errors.New("eid: no v3 device link for this session")

// SecretSealer encrypts the session secret before it reaches the pending
// store (security.Sealer: AES-256-GCM under INTEGRATION_ENCRYPTION_KEY).
type SecretSealer interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(ciphertext []byte) ([]byte, error)
}

type client struct {
	base      string
	rpUUID    string
	rpName    string
	secret    string
	certLevel string
	http      *http.Client

	// Response verification (verify.go). mode decides what a failure means;
	// v is nil under VerifyOff.
	mode VerifyMode
	v    *verifier
	// store keeps what was sent per session id so the signature can be checked
	// against it at poll time. In memory unless WithPendingStore says
	// otherwise: the platform passes a database-backed one, so a restart or a
	// second instance does not lose the record of a sign-in that is still on
	// somebody's phone.
	store PendingStore
	// linkMode is which device link a QR session is handed out with; sealer
	// keeps the sessionSecret the v3 link is keyed with unreadable at rest.
	// Without a sealer the secret is not kept, and v3 cannot be issued.
	linkMode DeviceLinkMode
	sealer   SecretSealer
}

// NewClient builds the client. Empty base, name and certificate level take the
// defaults above; the UUID and secret are the relying-party credentials e-ID
// issued, and the secret travels in the Authorization header and never in a log.
// Without options the client verifies nothing (VerifyOff) — the production
// wiring passes WithVerification.
func NewClient(base, rpUUID, rpName, secret, certLevel string, opts ...Option) Client {
	if base = strings.TrimRight(strings.TrimSpace(base), "/"); base == "" {
		base = defaultBase
	}
	if rpName = strings.TrimSpace(rpName); rpName == "" {
		rpName = defaultRPName
	}
	if certLevel = strings.TrimSpace(certLevel); certLevel == "" {
		certLevel = defaultCertLevel
	}
	c := &client{
		base: base, rpUUID: rpUUID, rpName: rpName, secret: secret, certLevel: certLevel,
		http: &http.Client{Timeout: httpTimeout, CheckRedirect: noRedirect},
		mode: VerifyOff, store: newMemoryPending(), linkMode: DeviceLinkLegacy,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}
