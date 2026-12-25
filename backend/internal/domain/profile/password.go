/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own password, on the workspace plane.
 *
 * The current password is asked for because a session left open is otherwise a session
 * somebody else can lock the owner out of, and nobody else's password is
 * changeable here at all. Twelve characters at least.
 *
 * Every OTHER session the caller holds is revoked once the new password is
 * saved — a password change is exactly the moment somebody who does not know
 * it stops being able to act as this person, on whatever device they were
 * already signed in on. The one making this request is kept: the caller just
 * proved they know the new password, and signing them out mid-request would
 * be a worse experience than the already-existing "sign out everywhere"
 * button gives on purpose. The OAuth2 tokens issued for this person go with
 * the other sessions (auth.SessionStore.RevokeOthersForUser).
 *
 * An account's FIRST password has no current one to ask for, and is asked a
 * fresh e-ID sign-in instead — see HandleChangePassword.
 */

package profile

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// MinPasswordLength is what this plane holds an account's own password to.
const MinPasswordLength = 12

// FirstPasswordSignInWindow is how recent the sign-in behind a session must be
// for it to set an account's first password. Long enough to sign in and find
// the profile screen; short enough that a session found on a machine left
// open is not one.
const FirstPasswordSignInWindow = 10 * time.Minute

// FreshSignInRequiredCode is what the profile screen keys on to say "sign in
// again with e-ID", in the reader's language, instead of the English error.
const FreshSignInRequiredCode = "fresh_sign_in_required"

// firstPasswordSignInMethods are the sign-ins that prove who somebody is well
// enough to give their account a first password: the ways such an account is
// opened and entered at all (auth_method, as auth.IssueSession records it).
// Not "password" — an account that signed in with one has one, and login marks
// it so — and not "staff-pin", which proves a device and a short PIN.
var firstPasswordSignInMethods = []string{"eid", "eid-app", "bind-eid", "sso", auth.MethodSSOWithEID, "google", "apple", "facebook", "x", "github", "passkey"}

// HandleChangePassword changes the caller's own password, and only the
// caller's own.
func (h *Handlers) HandleChangePassword(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	if len(body.Next) < MinPasswordLength {
		httpx.Error(w, http.StatusBadRequest, fmt.Sprintf("the password must be at least %d characters", MinPasswordLength))
		return
	}

	ctx := r.Context()
	var hash string
	var passwordSet bool
	// Through registry.own_password (00134): the workspace role no longer holds
	// SELECT on password_hash, so a colleague's hash is not one query away, and
	// the function hands out only the caller's own.
	if err := h.db.QueryRow(ctx,
		`SELECT password_hash, password_set FROM registry.own_password($1::uuid)`, claims.UserID).
		Scan(&hash, &passwordSet); err != nil {
		// A missing GRANT on the function or an unbound session lands here;
		// the generic answer is right for the screen, the reason belongs in
		// the log.
		slog.Error("could not read the caller's own password row", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	// An account e-ID or an SSO provider opened has a hash nobody was ever told
	// — see workspace/auth/handlers.go's provisioning comment — and
	// password_set_at (migration 00122) is how the two are told apart: without
	// it this is the first password the person has had, and there is no
	// current one to ask for. With it, the current one is asked for, because a
	// session left open is otherwise a session somebody else can lock the
	// owner out of.
	//
	// No current password is not the same as no proof, though. The first
	// password was set on the strength of the session alone, so a stolen
	// cookie could give the account a password (and a username) the thief
	// chose, and the revocation below then signed the real owner out on every
	// device — a takeover completed by the feature meant to end one. The proof
	// asked for instead is the sign-in itself: the session must have been
	// opened by e-ID (or another provider that authenticates the person) within
	// the last FirstPasswordSignInWindow. A stale session gets a stable code
	// the screen turns into "sign in again with e-ID".
	if !passwordSet {
		if h.sessions == nil {
			slog.ErrorContext(r.Context(), "profile: no session store is configured")
			httpx.Error(w, http.StatusInternalServerError, "could not save the password")
			return
		}
		fresh, err := h.sessions.SignedInRecently(ctx, auth.TokenFromRequest(r),
			FirstPasswordSignInWindow, firstPasswordSignInMethods)
		if err != nil {
			slog.Error("could not check how recently the caller signed in", "user_id", claims.UserID, "error", err)
			httpx.Error(w, http.StatusInternalServerError, "could not save the password")
			return
		}
		if !fresh {
			httpx.JSON(w, http.StatusForbidden, map[string]string{
				"error": "setting a first password needs a fresh e-ID sign-in",
				"code":  FreshSignInRequiredCode,
			})
			return
		}
	} else {
		if body.Current == body.Next {
			httpx.Error(w, http.StatusBadRequest, "the new password is the one it already was")
			return
		}
		if !security.CheckPasswordHash(body.Current, hash) {
			httpx.Error(w, http.StatusUnauthorized, "that is not the current password")
			return
		}
	}

	fresh, err := security.HashPassword(body.Next)
	if err != nil {
		httpx.ServerError(w, r, err, "could not save the password")
		return
	}
	action := "profile.password_changed"
	if !passwordSet {
		action = "profile.password_set"
	}
	// On the platform path, the way the phone's verified write is: since 00209
	// the workspace role updates only the columns a person edits as text (name,
	// phone, locale, timezone, username, email), so a bound session cannot
	// set its own hash or clear its own lockout without the check above.
	// claims.UserID is the session's, never the body's. The password and its
	// audit row in one transaction, the row last: a credential change nobody
	// can trace does not happen.
	platform := nexus.WithoutWorkspace(ctx)
	tx, err := h.db.Begin(platform)
	if err != nil {
		httpx.ServerError(w, r, err, "could not save the password")
		return
	}
	defer func() { _ = tx.Rollback(platform) }()
	if _, err := tx.Exec(platform,
		`UPDATE registry.users SET password_hash = $2, password_set_at = NOW(), failed_login_attempts = 0, locked_until = NULL
		  WHERE id = $1`, claims.UserID, fresh); err != nil {
		httpx.ServerError(w, r, err, "could not save the password")
		return
	}
	if err := audit.RecordTx(platform, tx, claims.WorkspaceID, claims.UserID, action, "user", nil); err != nil {
		httpx.ServerError(w, r, err, "could not save the password")
		return
	}
	if err := tx.Commit(platform); err != nil {
		httpx.ServerError(w, r, err, "could not save the password")
		return
	}

	// Best-effort: the password is already saved, and a hiccup here must not
	// tell the caller their new password did not take. It is logged because it
	// is the one place left where somebody else's session outlives a password
	// meant to end it.
	if h.sessions != nil {
		if _, err := h.sessions.RevokeOthersForUser(ctx, claims.UserID, auth.HashSessionToken(auth.TokenFromRequest(r))); err != nil {
			slog.Error("could not revoke other sessions after a password change", "user_id", claims.UserID, "error", err)
		}
	}

	httpx.JSON(w, http.StatusOK, map[string]string{"status": "changed"})
}
