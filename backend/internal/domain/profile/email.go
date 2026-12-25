/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own e-mail address, changed from their profile.
 *
 * The address is the login and where a reset code goes, so it is not a text
 * field: the new one is proven before it is kept. The person types it, this
 * platform mails a six-digit code there through the deployment's own relay
 * (the one reports and notifications go out on), and the address becomes the
 * account's when the code comes back — on the session that asked, within
 * codeTTL, in at most maxCodeAttempts tries.
 *
 * An account opened by e-ID or an SSO provider has an address this platform
 * invented for it (identity.invalid, or the Gerege number at gemail.com). That
 * is the address this replaces; the profile shows it as "no address yet".
 *
 * What it guards, and why:
 *
 *   - A fresh sign-in, as for a first password or a second factor: a session
 *     left open must not be able to move the account's recovery address to
 *     somebody else's mailbox.
 *   - Every other session is signed out once the address changes, and the old
 *     address — when it was a real one — is told.
 *   - Whether an address belongs to another account is not asked before the
 *     code is sent. The workspace role sees only the caller and their colleagues
 *     (00102), and an answer would tell anybody whose address is registered
 *     here. users_email_lower_key answers it when the address is kept.
 */

package profile

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/mailrail"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/pgerr"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

const (
	// emailChangePurpose marks the rows this file writes in
	// workspace.email_verifications.
	emailChangePurpose = "email_change"
	// codeTTL is how long a mailed code is good for.
	codeTTL = 10 * time.Minute
	// maxCodeAttempts bounds guessing: a million codes, five tries.
	maxCodeAttempts = 5
	// codeResendAfter is the pause between two codes for one person.
	codeResendAfter = time.Minute
	// codesPerHour caps the codes one person may ask for in an hour.
	codesPerHour = 5
	// EmailSignInWindow is how recent the sign-in behind a session must be
	// for it to change the address — the window a first password and a second
	// factor are held to.
	EmailSignInWindow = 10 * time.Minute
)

// Mailer sends one HTML message (mail.go). The host builds it from the
// deployment's deliverer (the Gerege API Gateway); nil means there is none.
type Mailer func(ctx context.Context, to, subject, body string) error

// UseMailer gives these handlers the relay, asked again on every send: it is a
// credential an administrator can set without a restart.
func (h *Handlers) UseMailer(relay func() Mailer) { h.mail = relay }

func (h *Handlers) mailer() Mailer {
	if h.mail == nil {
		return nil
	}
	return h.mail()
}

// geIDAddress is the address an e-ID account is opened under once its Gerege
// number is known (accounts.GeIDEmail).
var geIDAddress = regexp.MustCompile(`^[0-9]+@gemail\.com$`)

// inventedAddress reports whether email is one this platform made up for an
// account that never had one: an identity.invalid address (e-ID before the
// Gerege number, or an SSO provider that gave none), or the Gerege number's own
// gemail.com address. gemail.com is a real domain, so only the account's own
// number there counts.
func inventedAddress(email string, geID *int64) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if strings.HasSuffix(email, ".invalid") {
		return true
	}
	return geID != nil && email == fmt.Sprintf("%d@gemail.com", *geID)
}

// refusedTarget reports whether an address may not be chosen: one of the
// invented shapes. A <number>@gemail.com address taken here would be the one a
// citizen's e-ID account is opened under, and their first sign-in would fail.
func refusedTarget(email string) bool {
	return strings.HasSuffix(email, ".invalid") || geIDAddress.MatchString(email)
}

// codeHash is what the row keeps of a code: SHA-256 over the row's id and the
// code. The id makes it unique (token_hash is), and the code is worth nothing
// without the session that asked for it, so no key is needed to keep it.
func codeHash(id, code string) string { return secrethash.Hex(id + ":" + code) }

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// emailAccount is what this file reads of the caller's own row.
type emailAccount struct {
	email string
	geID  *int64
}

func (h *Handlers) emailAccount(ctx context.Context, userID string) (emailAccount, error) {
	var a emailAccount
	err := h.db.QueryRow(ctx, `SELECT email, ge_id FROM registry.users WHERE id = $1`, userID).Scan(&a.email, &a.geID)
	return a, err
}

// isAddressVerified reports whether a code has ever come back from email.
func (h *Handlers) isAddressVerified(ctx context.Context, email string) (bool, error) {
	var verified bool
	err := h.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM workspace.email_verifications
		                WHERE lower(email) = lower($1) AND status = 'VERIFIED')`, email).Scan(&verified)
	return verified, err
}

// ssoVouched reports whether a provider the caller signs in with vouched for
// this address (identity/sso_accounts.go claimsOf): Google's word is as good as
// a code that came back.
func (h *Handlers) ssoVouched(ctx context.Context, userID, email string) bool {
	var vouched bool
	if err := h.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM registry.user_sso_identities
		                WHERE user_id = $1::uuid AND lower(email) = lower($2) AND claims->>'email_verified' = 'true')`,
		userID, email).Scan(&vouched); err != nil {
		slog.Warn("could not read whether a provider vouched for the caller's address", "user_id", userID, "error", err)
		return false
	}
	return vouched
}

// addressVerified is isAddressVerified that answers "verified" when it cannot
// tell, so a failed read refuses a needless code rather than sending one.
func (h *Handlers) addressVerified(ctx context.Context, email string) bool {
	verified, err := h.isAddressVerified(ctx, email)
	return err != nil || verified
}

// linkedByAddress reports whether e-ID finds this account only by its invented
// eid+…@identity.invalid address: no Gerege number yet. Changing that address
// would leave the citizen's next e-ID sign-in opening a second account. An
// account an SSO provider opened (sso+…) is found by its subject, and proving an
// address here is how its owner gets one when the provider verifies none.
func (a emailAccount) linkedByAddress() bool {
	email := strings.ToLower(a.email)
	return a.geID == nil && strings.HasPrefix(email, "eid+") && strings.HasSuffix(email, "@identity.invalid")
}

type pendingEmailChange struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	ExpiresAt time.Time `json:"expires_at"`
	// MockCode is the code itself, under CONTACT_MOCK_MODE only: nothing was mailed.
	MockCode string `json:"mock_code,omitempty"`
}

// HandleGetEmail answers what the profile's address row shows.
func (h *Handlers) HandleGetEmail(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	account, err := h.emailAccount(ctx, claims.UserID)
	if err != nil {
		slog.Error("could not read the caller's address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	verified, err := h.isAddressVerified(ctx, account.email)
	if err != nil {
		slog.Error("could not read whether the caller's address is verified", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	verified = verified || h.ssoVouched(ctx, claims.UserID, account.email)
	var pending *pendingEmailChange
	var p pendingEmailChange
	switch err := h.db.QueryRow(ctx, `
		SELECT id::text, email, expires_at FROM workspace.email_verifications
		 WHERE user_id = $1 AND purpose = $2 AND status = 'PENDING' AND expires_at > NOW() AND attempts < $3
		 ORDER BY created_at DESC LIMIT 1`, claims.UserID, emailChangePurpose, maxCodeAttempts).
		Scan(&p.ID, &p.Email, &p.ExpiresAt); {
	case err == nil:
		pending = &p
	case !errors.Is(err, pgx.ErrNoRows):
		slog.Error("could not read the caller's pending address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	invented := inventedAddress(account.email, account.geID)
	shown := account.email
	if invented {
		shown = ""
	}
	// Why the change is not offered, in the codes the start would answer.
	blocked := ""
	switch {
	case account.linkedByAddress():
		blocked = "eid_address_link"
	case h.mailer() == nil && !config.MockEnabled("CONTACT_MOCK_MODE"):
		blocked = "mail_unavailable"
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"email":      shown,
		"invented":   invented,
		"verified":   verified && !invented,
		"pending":    pending,
		"can_change": blocked == "",
		"blocked":    blocked,
	})
}

// HandleStartEmailChange mails a code to the address the caller wants.
func (h *Handlers) HandleStartEmailChange(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	email, err := mailrail.PlainAddress(body.Email)
	if err != nil || refusedTarget(email) {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "that is not an address a code can be sent to", "code": "email_invalid"})
		return
	}
	send := h.mailer()
	// CONTACT_MOCK_MODE (never in production, config.MockEnabled): no letter;
	// the code comes back in the answer.
	mock := config.MockEnabled("CONTACT_MOCK_MODE")
	if mock {
		send = func(context.Context, string, string, string) error { return nil }
	}
	if send == nil {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"error": "this deployment cannot send e-mail", "code": "mail_unavailable"})
		return
	}
	if claims.WorkspaceID == "" {
		// The row is the workspace's (workspace_id, under its RLS); a session in
		// none has nowhere to keep it.
		httpx.JSON(w, http.StatusConflict, map[string]string{"error": "open a workspace first", "code": "workspace_required"})
		return
	}
	ctx := r.Context()
	account, err := h.emailAccount(ctx, claims.UserID)
	if err != nil {
		slog.Error("could not read the caller's address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the change")
		return
	}
	// The address the account already has is asked again only to prove it.
	same := strings.EqualFold(account.email, email)
	if same && (inventedAddress(account.email, account.geID) || h.addressVerified(ctx, email)) {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{"error": "that is the address the account already has", "code": "email_unchanged"})
		return
	}
	if !same && account.linkedByAddress() {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "sign in with e-ID once more before changing this address", "code": "eid_address_link",
		})
		return
	}
	if !h.signedInWithin(w, r, claims.UserID, EmailSignInWindow, "changing the e-mail address needs a fresh sign-in") {
		return
	}

	var lastAt *time.Time
	var lastHour int
	if err := h.db.QueryRow(ctx, `
		SELECT max(created_at), count(*) FILTER (WHERE created_at > NOW() - INTERVAL '1 hour')
		  FROM workspace.email_verifications WHERE user_id = $1 AND purpose = $2`,
		claims.UserID, emailChangePurpose).Scan(&lastAt, &lastHour); err != nil {
		slog.Error("could not count the caller's codes", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the change")
		return
	}
	if lastHour >= codesPerHour || (lastAt != nil && time.Since(*lastAt) < codeResendAfter) {
		retry := int(codeResendAfter.Seconds())
		if lastHour >= codesPerHour {
			retry = int(time.Hour.Seconds())
		} else if lastAt != nil {
			retry = int((codeResendAfter - time.Since(*lastAt)).Seconds()) + 1
		}
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		httpx.JSON(w, http.StatusTooManyRequests, map[string]any{"error": "wait before asking for another code", "code": "rate_limited", "retry_after": retry})
		return
	}

	code, err := newCode()
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the change")
		return
	}
	id := uuid.NewString()
	var expires time.Time
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the change")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One code at a time: asking again retires the one before.
	if _, err := tx.Exec(ctx, `
		UPDATE workspace.email_verifications SET status = 'EXPIRED'
		 WHERE user_id = $1 AND purpose = $2 AND status = 'PENDING'`, claims.UserID, emailChangePurpose); err != nil {
		slog.Error("could not retire the caller's previous code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the change")
		return
	}
	// The expiry is the database's clock plus the lifetime: confirming compares
	// it with the database's NOW(), not with this process's clock.
	if err := tx.QueryRow(ctx, `
		INSERT INTO workspace.email_verifications
		       (id, workspace_id, user_id, source, purpose, email, token_hash, redirect_url, requested_ip, expires_at)
		VALUES ($1, $2, $3, 'portal', $4, $5, $6, '', $7, NOW() + $8::interval) RETURNING expires_at`,
		id, claims.WorkspaceID, claims.UserID, emailChangePurpose, email, codeHash(id, code),
		security.ClientIP(r), codeTTL.String()).Scan(&expires); err != nil {
		slog.Error("could not record an address change", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the change")
		return
	}
	// Sent before the row is committed: a code that did not leave is not one
	// to wait for, and the person may ask again at once.
	brand := config.BrandName()
	if err := send(ctx, email, brand+": и-мэйл баталгаажуулах код / e-mail verification code",
		codeLetter(brand, email, code, int(codeTTL.Minutes()))); err != nil {
		slog.Error("could not mail an address change code", "user_id", claims.UserID, "error", err)
		httpx.JSON(w, http.StatusBadGateway, map[string]string{"error": "the code could not be sent; try again", "code": "mail_failed"})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("could not record an address change", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the change")
		return
	}
	audit.Record(ctx, claims.WorkspaceID, claims.UserID, "profile.email_change_requested", "user",
		map[string]any{"email": email})
	pending := pendingEmailChange{ID: id, Email: email, ExpiresAt: expires}
	if mock {
		pending.MockCode = code
	}
	httpx.JSON(w, http.StatusOK, pending)
}

// HandleConfirmEmailChange keeps the address once its code comes back.
func (h *Handlers) HandleConfirmEmailChange(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil || uuid.Validate(body.ID) != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	code := strings.TrimSpace(body.Code)
	ctx := r.Context()
	spent := func() {
		httpx.JSON(w, http.StatusGone, map[string]string{"error": "that code is no longer valid; ask for a new one", "code": "code_spent"})
	}

	// The attempt is spent before the code is compared, in one statement, so
	// two guesses arriving together cannot both find the last try.
	var email, stored string
	var attempts int
	err := h.db.QueryRow(ctx, `
		UPDATE workspace.email_verifications SET attempts = attempts + 1
		 WHERE id = $1 AND user_id = $2 AND purpose = $3 AND status = 'PENDING'
		   AND expires_at > NOW() AND attempts < $4
		RETURNING email, token_hash, attempts`,
		body.ID, claims.UserID, emailChangePurpose, maxCodeAttempts).Scan(&email, &stored, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		spent()
		return
	}
	if err != nil {
		slog.Error("could not check an address change code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not check the code")
		return
	}
	if subtle.ConstantTimeCompare([]byte(codeHash(body.ID, code)), []byte(stored)) != 1 {
		httpx.JSON(w, http.StatusBadRequest, map[string]any{
			"error": "that code is not right", "code": "code_wrong", "attempts_left": maxCodeAttempts - attempts,
		})
		return
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not save the address")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var old string
	var geID *int64
	if err := tx.QueryRow(ctx, `SELECT email, ge_id FROM registry.users WHERE id = $1 FOR UPDATE`, claims.UserID).
		Scan(&old, &geID); err != nil {
		slog.Error("could not read the caller's address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the address")
		return
	}
	if (emailAccount{email: old, geID: geID}).linkedByAddress() {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "sign in with e-ID once more before changing this address", "code": "eid_address_link",
		})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE registry.users SET email = $2 WHERE id = $1`, claims.UserID, email); err != nil {
		if pgerr.IsUniqueViolation(err) {
			_ = tx.Rollback(ctx)
			// Settled: this address cannot be this account's, so the code is
			// retired rather than left to be tried again.
			if _, err := h.db.Exec(ctx, `UPDATE workspace.email_verifications SET status = 'EXPIRED' WHERE id = $1`, body.ID); err != nil {
				slog.Warn("could not retire an address change code", "user_id", claims.UserID, "error", err)
			}
			httpx.JSON(w, http.StatusConflict, map[string]string{"error": "that address belongs to another account", "code": "email_taken"})
			return
		}
		slog.Error("could not save the caller's address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the address")
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE workspace.email_verifications SET status = 'VERIFIED', verified_at = NOW() WHERE id = $1`, body.ID); err != nil {
		slog.Error("could not mark an address verified", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the address")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("could not save the caller's address", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the address")
		return
	}

	if strings.EqualFold(old, email) {
		// The address was only proven, not changed: nobody to sign out or tell.
		audit.Record(ctx, claims.WorkspaceID, claims.UserID, "profile.email_verified", "user",
			map[string]any{"email": email})
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "verified", "email": email})
		return
	}
	// Best-effort from here, like a password change: the address is kept.
	if h.sessions != nil {
		if _, err := h.sessions.RevokeOthersForUser(ctx, claims.UserID, auth.HashSessionToken(auth.TokenFromRequest(r))); err != nil {
			slog.Error("could not revoke other sessions after an address change", "user_id", claims.UserID, "error", err)
		}
	}
	audit.Record(ctx, claims.WorkspaceID, claims.UserID, "profile.email_changed", "user",
		map[string]any{"email": email})
	if send := h.mailer(); send != nil && !inventedAddress(old, geID) {
		brand := config.BrandName()
		if err := send(ctx, old, brand+": и-мэйл хаяг солигдлоо / e-mail address changed",
			changedLetter(brand, email)); err != nil {
			slog.Warn("could not tell the old address of a change", "user_id", claims.UserID, "error", err)
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "changed", "email": email})
}

// signedInWithin is signedInRecently with this file's window and words.
func (h *Handlers) signedInWithin(w http.ResponseWriter, r *http.Request, userID string, within time.Duration, refusal string) bool {
	if h.sessions == nil {
		slog.ErrorContext(r.Context(), "profile: no session store is configured")
		httpx.Error(w, http.StatusInternalServerError, "could not check the session")
		return false
	}
	fresh, err := h.sessions.SignedInRecently(r.Context(), auth.TokenFromRequest(r), within, auth.StrongSignInMethods)
	if err != nil {
		slog.Error("could not check how recently the caller signed in", "user_id", userID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not check the session")
		return false
	}
	if !fresh {
		httpx.JSON(w, http.StatusForbidden, map[string]string{"error": refusal, "code": FreshSignInRequiredCode})
		return false
	}
	return true
}
