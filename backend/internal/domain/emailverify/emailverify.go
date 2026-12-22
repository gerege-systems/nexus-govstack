/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package emailverify proves that somebody controls an email address, for every
 * app module in the binary, through the hosted verification service.
 */

package emailverify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/mailrail"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Why this is platform furniture rather than an app module, and why it sends
// nothing itself.
//
// Contacts wants an address proven before it trusts it, Documents wants it
// before a signing link leaves for an outsider, and Gov Services wants it
// before it answers a citizen at one. That is one capability, so it lives in
// the platform and every module reaches it the same way.
//
// The mail itself is somebody else's problem on purpose. Delivering mail that
// arrives is not a matter of holding an SMTP password: it is SPF, DKIM, DMARC,
// reverse DNS and a sending reputation, maintained continuously.
// verify.gecloud.mn runs that, so this platform holds no mailbox credential,
// composes no message and owns no sender address. It asks for a six-digit code
// to be mailed, and checks the code the person types back on this platform.
//
// What stays here is what only this platform can know: which module asked, for
// whom, why, and whether the person came back.

const (
	// DefaultProviderURL is the hosted service's verification API
	// (POST /send, POST /check). Overridable so a deployment can point at its
	// own instance.
	DefaultProviderURL = "https://verify.gecloud.mn/v1/verify"

	// AdminURL is where the keys are administered — deliberately not here.
	// A key belongs to the sending service, not to this database.
	AdminURL = "https://verify.gecloud.mn"

	// CodeTTL is how long a mailed code is taken here when the service does not
	// say. It is not authoritative — the service decides — but a local row has
	// to stop being reported as outstanding at some point, and this is when.
	CodeTTL = 10 * time.Minute

	// MaxCodeAttempts bounds guessing: six digits typed into a public page are
	// a million tries away, so each verification takes five and is spent.
	MaxCodeAttempts = 5

	// WorkspaceHourlyLimit caps what one workspace can ask for in an hour.
	//
	// The whole platform now sends under one key, so a loop in one module
	// spends an allowance every other module shares. This is the local guard in
	// front of that: it is not the provider's limit, it is ours.
	WorkspaceHourlyLimit = 500

	// ResendInterval is the pause enforced per recipient. The provider allows
	// five sends an hour to one address; asking again a second later is a
	// mail-bombing tool either way, so the pause is here rather than only
	// there — a 429 we can avoid provoking is one we do not have to explain.
	ResendInterval = 60 * time.Second

	// Retention is how long the record of a verification is kept. It is an
	// audit trail of who was asked to prove what, not a mailing list.
	Retention = 90 * 24 * time.Hour

	// upstreamTimeout bounds the call to the provider. It is a request a person
	// is waiting on, and a hung socket must not become a hung page.
	upstreamTimeout = 10 * time.Second
)

// The shape of a request and its answer is in internal/platform/mail, so a
// caller outside this plane can ask for the same thing: one struct described
// twice is two structs the first time somebody edits one.
type (
	Status       = mailrail.Status
	Verification = mailrail.Verification
	Request      = mailrail.Request
)

const (
	StatusPending  = mailrail.StatusPending
	StatusVerified = mailrail.StatusVerified
	StatusExpired  = mailrail.StatusExpired
)

var (
	// ErrNotConfigured means no key was supplied, so nothing can be sent. It is
	// an operator's problem, not the caller's, and is reported as such.
	ErrNotConfigured = errors.New("email.verify_api_key is not set, so verification mail cannot be requested")

	// ErrUnauthorizedKey is the provider refusing our key: wrong, revoked, or
	// disabled at verify.gecloud.mn. Nothing a caller did.
	ErrUnauthorizedKey = errors.New("the verification service rejected this platform's API key")

	// ErrUpstream is a failure at the provider — it could not send, or it could
	// not be reached. Retryable, unlike everything else here.
	ErrUpstream = errors.New("the verification service could not send the message")

	// ErrCodeSpent covers a verification that is already confirmed, has
	// expired, has used up its attempts, or never existed. One answer for all
	// four, so somebody guessing learns nothing about which.
	ErrCodeSpent = errors.New("this code is no longer valid; ask for a new one")

	// ErrWrongCode is a code the service did not accept. The attempt is spent.
	ErrWrongCode = errors.New("that code is not right")
)

// InvalidError is a caller mistake worth quoting back: a malformed address, a
// destination that is not allowed. It maps to 400.
type InvalidError struct{ msg string }

func (e *InvalidError) Error() string { return e.msg }

func invalid(format string, args ...any) error {
	return &InvalidError{msg: fmt.Sprintf(format, args...)}
}

// RateLimitedError carries how long the caller should wait, so the handler can
// answer 429 with a Retry-After somebody can actually obey.
type RateLimitedError struct {
	RetryAfter time.Duration
	msg        string
}

func (e *RateLimitedError) Error() string { return e.msg }

// Service is the whole capability: a client of the hosted service plus this
// platform's own record of what it asked for.
type Service struct {
	store *store
	http  *http.Client
}

// NewService builds the service over a database pool.
func NewService(db *pgxpool.Pool) *Service {
	return &Service{
		store: &store{db: db},
		http:  &http.Client{Timeout: upstreamTimeout},
	}
}

// ProviderURL is the hosted service's base address.
func ProviderURL() string {
	if custom := strings.TrimRight(strings.TrimSpace(os.Getenv("EMAIL_VERIFY_BASE_URL")), "/"); custom != "" {
		return custom
	}
	return DefaultProviderURL
}

// apiKey is the platform's credential with the provider. It is read at call
// time rather than captured at construction so that rotating it is a restart of
// nothing, and it is never returned to any caller.
func apiKey() string { return credentials.Get(credentials.EmailVerifyAPIKey) }

// Configured reports whether this deployment can ask for mail at all.
// Configured reports whether a key was supplied. The answer is the mail
// rail's configuration rather than this package's, so it is read from there.
func Configured() bool { return mailrail.Configured() }

// Send asks the provider to mail a code and records what was asked.
//
// This is the entry point for app modules: a module takes *Service in its
// constructor and calls this with its own app id as the source, then asks the
// person for the code and hands it to Check.
//
//	v, err := m.emailVerify.Send(ctx, workspaceID, emailverify.Request{
//	    Email:   contact.Email,
//	    Source:  m.ID(),
//	    Purpose: "contact_invite",
//	})
func (s *Service) Send(ctx context.Context, workspaceID string, req Request) (*Verification, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, invalid("a workspace is required")
	}
	if !Configured() {
		return nil, ErrNotConfigured
	}
	address, err := NormalizeEmail(req.Email)
	if err != nil {
		return nil, err
	}
	if err := s.checkQuota(ctx, workspaceID, address); err != nil {
		return nil, err
	}

	// token_hash is unique and required; with no link to follow it is just a
	// random placeholder now (00140).
	ref, err := randomRef()
	if err != nil {
		return nil, err
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "platform"
	}

	// The row is written before the provider is called so the quota counts a
	// send that is in flight. A request the provider refuses is withdrawn
	// below rather than left behind as a verification nobody was asked for.
	verification, err := s.store.insertVerification(ctx, newVerification{
		WorkspaceID: workspaceID,
		Source:      truncate(source, 128),
		Purpose:     truncate(strings.TrimSpace(req.Purpose), 64),
		Email:       address,
		RefHash:     hashSecret(ref),
		RequestedIP: truncate(req.ClientIP, 64),
		Lifetime:    CodeTTL,
	})
	if err != nil {
		return nil, err
	}

	sent, err := s.requestSend(ctx, address)
	if err != nil {
		if delErr := s.store.deleteVerification(ctx, verification.ID); delErr != nil {
			slog.Error("emailverify: could not withdraw a request the provider refused",
				"id", verification.ID, "error", delErr)
		}
		return nil, err
	}
	expiresAt := verification.ExpiresAt
	if !sent.expiresAt.IsZero() {
		expiresAt = sent.expiresAt
	}
	if updated, updErr := s.store.recordSent(ctx, verification.ID, sent.requestID, expiresAt); updErr == nil {
		verification = updated
	} else {
		// Without the request id the code can never be checked; withdraw it.
		slog.Error("emailverify: could not record the provider's request id", "id", verification.ID, "error", updErr)
		_ = s.store.deleteVerification(ctx, verification.ID)
		return nil, updErr
	}
	return verification, nil
}

// providerAnswer is what the service answers /send and /check with. Only the
// fields used are named; the rest of the body is ignored.
type providerAnswer struct {
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expires_at"`
	Error     string `json:"error"`
	Message   string `json:"message"`
}

type sent struct {
	requestID string
	expiresAt time.Time
}

// requestSend asks for a code for one address.
func (s *Service) requestSend(ctx context.Context, address string) (sent, error) {
	return telemetry.ObserveExternalValue(ctx, telemetry.SystemEmailVerify, "send",
		func(ctx context.Context) (sent, error) { return s.doRequestSend(ctx, address) })
}

func (s *Service) doRequestSend(ctx context.Context, address string) (sent, error) {
	status, answer, body, err := s.call(ctx, "/send", map[string]string{"to": address, "channel": "email"})
	if err != nil {
		return sent{}, err
	}
	if err := providerError(status, answer, body); err != nil {
		return sent{}, err
	}
	if answer.RequestID == "" {
		slog.Error("emailverify: the service accepted a send but returned no request id", "body", firstLine("", body))
		return sent{}, ErrUpstream
	}
	out := sent{requestID: answer.RequestID}
	if answer.ExpiresAt != "" {
		if t, perr := time.Parse(time.RFC3339, answer.ExpiresAt); perr == nil {
			out.expiresAt = t
		}
	}
	return out, nil
}

// call POSTs one JSON body to the service with this platform's key.
func (s *Service) call(ctx context.Context, path string, payload any) (int, providerAnswer, []byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, providerAnswer{}, nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ProviderURL()+path, bytes.NewReader(encoded))
	if err != nil {
		return 0, providerAnswer{}, nil, err
	}
	httpReq.Header.Set("X-API-Key", apiKey())
	httpReq.Header.Set("Content-Type", "application/json")

	res, err := s.http.Do(httpReq)
	if err != nil {
		slog.Error("emailverify: the verification service could not be reached", "error", err)
		return 0, providerAnswer{}, nil, ErrUpstream
	}
	defer func() { _ = res.Body.Close() }()
	// Bounded: the body is a small JSON object, and an unbounded read here
	// would make somebody else's server able to exhaust this one's memory.
	body, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
	var answer providerAnswer
	_ = json.Unmarshal(body, &answer)
	if res.StatusCode == http.StatusTooManyRequests {
		return res.StatusCode, answer, body, &RateLimitedError{
			RetryAfter: retryAfterHeader(res, time.Hour),
			msg:        "the verification service is rate limiting this address",
		}
	}
	return res.StatusCode, answer, body, nil
}

// providerError turns the service's status codes into this package's errors:
// 2xx is fine, 400 is the caller's, 401/403 the key's, anything else upstream.
func providerError(status int, answer providerAnswer, body []byte) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return invalid("the verification service refused the request: %s", firstLine(answer.Error+answer.Message, body))
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrUnauthorizedKey
	default:
		slog.Error("emailverify: the verification service failed", "status", status, "body", firstLine(answer.Error, body))
		return ErrUpstream
	}
}

// Check confirms a verification with the code the person typed, exactly once.
//
// Each call spends one of MaxCodeAttempts before the service is asked, in one
// conditional UPDATE, so neither guessing nor two submissions at once can get
// past the cap. An approved code marks the row VERIFIED.
func (s *Service) Check(ctx context.Context, verificationID, code string) (*Verification, error) {
	code = strings.TrimSpace(code)
	if !codePattern.MatchString(code) {
		return nil, ErrWrongCode
	}
	if !uuidPattern.MatchString(verificationID) {
		return nil, ErrCodeSpent
	}
	requestID, err := s.store.takeAttempt(ctx, verificationID, MaxCodeAttempts)
	if err != nil {
		return nil, err
	}
	answer, err := telemetry.ObserveExternalValue(ctx, telemetry.SystemEmailVerify, "check",
		func(ctx context.Context) (providerAnswer, error) {
			status, answer, body, err := s.call(ctx, "/check", map[string]string{"request_id": requestID, "code": code})
			if err != nil {
				return answer, err
			}
			if status == http.StatusBadRequest || status == http.StatusUnprocessableEntity {
				// A wrong or expired code is the person's, not ours.
				return providerAnswer{Status: "rejected"}, nil
			}
			return answer, providerError(status, answer, body)
		})
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(answer.Status, "approved") {
		return nil, ErrWrongCode
	}
	return s.store.markVerified(ctx, verificationID)
}

var (
	codePattern = regexp.MustCompile(`^[0-9]{4,8}$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// WorkspaceOf names the workspace a verification belongs to, so a screen can
// refuse another workspace's before any attempt is spent. Unknown or
// malformed ids answer ErrCodeSpent, like a spent code.
func (s *Service) WorkspaceOf(ctx context.Context, verificationID string) (string, error) {
	if !uuidPattern.MatchString(verificationID) {
		return "", ErrCodeSpent
	}
	return s.store.workspaceOf(ctx, verificationID)
}

// Health asks the provider whether it is up, with this platform's key.
func (s *Service) Health(ctx context.Context) error {
	return telemetry.ObserveExternal(ctx, telemetry.SystemEmailVerify, "health",
		func(ctx context.Context) error { return s.health(ctx) })
}

func (s *Service) health(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ProviderURL()+"/health", nil)
	if err != nil {
		return err
	}
	httpReq.Header.Set("X-API-Key", apiKey())
	res, err := s.http.Do(httpReq)
	if err != nil {
		return ErrUpstream
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: health check answered %d", ErrUpstream, res.StatusCode)
	}
	return nil
}

// checkQuota is the local guard in front of a shared key.
func (s *Service) checkQuota(ctx context.Context, workspaceID, address string) error {
	since := time.Now().Add(-time.Hour)

	used, oldest, err := s.store.countWorkspaceSends(ctx, workspaceID, since)
	if err != nil {
		return err
	}
	if used >= WorkspaceHourlyLimit {
		return &RateLimitedError{
			RetryAfter: retryAfter(oldest),
			msg:        fmt.Sprintf("this workspace may request %d verifications per hour", WorkspaceHourlyLimit),
		}
	}

	last, err := s.store.lastSendTo(ctx, workspaceID, address)
	if err != nil {
		return err
	}
	if last != nil {
		if wait := ResendInterval - time.Since(*last); wait > 0 {
			// The timestamp came from the database's clock and the comparison
			// is against this process's. A database a second ahead would
			// otherwise produce a wait longer than the interval itself.
			if wait > ResendInterval {
				wait = ResendInterval
			}
			return &RateLimitedError{
				RetryAfter: wait,
				msg:        "a verification was just sent to this address",
			}
		}
	}
	return nil
}

// StartHousekeeping ages out links nobody followed and drops history past the
// retention window. Both run until ctx is cancelled at shutdown.
//
// Without a webhook, a link that was confirmed but whose return never reached
// us is indistinguishable from one nobody opened. Both end up EXPIRED here,
// which is the honest reading: this platform did not see it happen.
func (s *Service) StartHousekeeping(ctx context.Context) {
	async.Every(ctx, "email-verification-housekeeping", 15*time.Minute, func(ctx context.Context) error {
		s.sweep(ctx)
		return nil
	}, async.RunFirst())
}

func (s *Service) sweep(ctx context.Context) {
	sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if expired, err := s.store.expirePending(sweepCtx); err != nil {
		slog.Warn("emailverify: could not expire stale verifications", "error", err)
	} else if expired > 0 {
		slog.Info("emailverify: expired verification links", "count", expired)
	}
	if purged, err := s.store.purgeOlderThan(sweepCtx, time.Now().Add(-Retention)); err != nil {
		slog.Warn("emailverify: could not purge verification history", "error", err)
	} else if purged > 0 {
		slog.Info("emailverify: purged verification history", "count", purged)
	}
}

// NormalizeEmail accepts one plain address and returns it lowercased — see
// mailrail.PlainAddress, which a person's own address change shares.
func NormalizeEmail(raw string) (string, error) {
	address, err := mailrail.PlainAddress(raw)
	if err != nil {
		return "", invalid("%s", err.Error())
	}
	return address, nil
}

func retryAfter(oldest *time.Time) time.Duration {
	if oldest == nil {
		return time.Minute
	}
	wait := time.Until(oldest.Add(time.Hour))
	if wait < time.Minute {
		return time.Minute
	}
	// The timestamp is the database's, the comparison is this process's; a skew
	// between them must not turn into a wait longer than the window.
	if wait > time.Hour {
		return time.Hour
	}
	return wait
}

// retryAfterHeader reads the provider's own Retry-After when it sent one, so a
// caller is told the real wait rather than our guess at it.
func retryAfterHeader(res *http.Response, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(res.Header.Get("Retry-After"))
	if raw == "" {
		return fallback
	}
	if seconds, err := time.ParseDuration(raw + "s"); err == nil && seconds > 0 {
		return seconds
	}
	if when, err := http.ParseTime(raw); err == nil {
		if wait := time.Until(when); wait > 0 {
			return wait
		}
	}
	return fallback
}

// firstLine keeps a provider's message out of a browser when it is not a short,
// recognisable code — a stack trace or an HTML error page is for the log.
func firstLine(code string, body []byte) string {
	if code != "" {
		return code
	}
	text := strings.TrimSpace(string(body))
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		text = text[:index]
	}
	return truncate(text, 200)
}

// randomRef mints the single-use reference carried in the return address.
func randomRef() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("emailverify: could not read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// hashSecret is what the database stores for the reference. SHA-256 rather than
// bcrypt on purpose: it is a full-entropy random string, not a password, so
// there is nothing for a work factor to defend against.
func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	// Back up to the start of the rune the cut landed inside; Purpose is prose
	// a caller writes, and Cyrillic cut mid-rune is stored as mojibake.
	for max > 0 && !utf8.RuneStart(value[max]) {
		max--
	}
	return value[:max]
}
