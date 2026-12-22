/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

func (h *Handlers) HandleLogout(w http.ResponseWriter, r *http.Request) {
	// Logout previously only cleared the cookie; the token stayed valid
	// forever for anyone who had captured it.
	if token := TokenFromRequest(r); token != "" {
		if err := h.sessions.Revoke(r.Context(), token); err != nil {
			slog.Error("failed to revoke session", "error", err)
		}
	}

	// On a deployment that federates, ending the session here is half the job.
	// The provider still holds one, and a person who pressed "sign out" and can
	// be signed straight back in by clicking "sign in" has not signed out in
	// any sense they would recognise. So the answer carries where to go to
	// finish it, and the browser is sent there; the provider ends its own
	// session and returns them to this deployment's post-logout address.
	//
	// Read before the cookie is cleared, and cleared after: the hint is spent
	// here and is of no use to the next session.
	endSession := ""
	if h.endSession != nil {
		endSession = h.endSession(w, r)
	}

	ClearSessionCookie(w)
	httpx.JSON(w, http.StatusOK, map[string]string{
		"status": "logged_out",
		// Empty unless this deployment federates and its provider offers
		// RP-initiated logout. A client that finds it empty is already done.
		"end_session_url": endSession,
	})
}

// HandleLogoutEverywhere ends every session the caller holds.
//
// Logging out ends the session in front of you. This is for the one you left
// somewhere else — a machine in an office you have left, a desktop client on a
// laptop that was taken — and it is the only thing on the platform that answers
// that, short of an administrator disabling the account.
//
// It is inside the authenticated group, so the caller is proving they hold one
// of the sessions they are ending. The cookie here is cleared too: the session
// it names is among those just revoked.
func (h *Handlers) HandleLogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}

	revoked, err := h.sessions.RevokeAllForUser(r.Context(), claims.UserID)
	if err != nil {
		slog.Error("failed to revoke every session", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "failed to end the other sessions")
		return
	}

	ClearSessionCookie(w)
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "auth.logout_everywhere", "session",
		map[string]any{"revoked": revoked})
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "logged_out_everywhere", "revoked": revoked})
}

// IssueSession creates a persisted session bound to the caller's IP and agent.
// IssueSession is the one funnel every way of signing in passes through —
// password, e-ID, Google, a federated provider, a staff PIN — which is why
// the suspension check lives here rather than in each of them. A workspace
// an administrator has suspended cannot be signed in to by any route, including
// one added next year by somebody who never read this file.
func (h *Handlers) IssueSession(r *http.Request, userID, workspaceID, method string) (string, time.Time, error) {
	if !settings.Bool(settings.Launched) {
		return "", time.Time{}, ErrNotLaunched
	}
	if suspended, reason := h.WorkspaceSuspended(r.Context(), workspaceID); suspended {
		if reason != "" {
			return "", time.Time{}, fmt.Errorf("%w: %s", ErrWorkspaceSuspended, reason)
		}
		return "", time.Time{}, ErrWorkspaceSuspended
	}
	return h.sessions.Create(r.Context(), userID, workspaceID, method,
		r.UserAgent(), security.ClientIP(r))
}

// ReportSessionFailure answers a sign-in that could not produce a session.
//
// A suspended workspace is the caller's to know about — they will otherwise
// try the same password all afternoon — and everything else is ours. 403
// rather than 401 for the same reason Middleware uses it: signing in again
// is not the remedy.
func ReportSessionFailure(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrWorkspaceSuspended) || errors.Is(err, ErrNotLaunched) || errors.Is(err, ErrAccountInactive) {
		httpx.Error(w, http.StatusForbidden, err.Error())
		return
	}
	slog.Error("could not establish a session", "error", err)
	httpx.Error(w, http.StatusInternalServerError, "failed to establish session")
}

// SignInError carries a reason that is meant for the person signing in. Account
// linking also fails for reasons that are ours alone — a missing key, a broken
// query, a rejected hash — and those are logged, never rendered: the citizen
// once saw "bcrypt: password length exceeds 72 bytes" in the e-ID card.
type SignInError struct{ msg string }

func (e SignInError) Error() string { return e.msg }

// NewSignInError carries a reason that is meant for the person signing in. The
// field stays unexported so that the only way to make one is to decide that the
// sentence is theirs to read.
func NewSignInError(msg string) SignInError { return SignInError{msg: msg} }

// ReportSignInFailure answers with the reason when it is the caller's to act
// on, and with a stable message otherwise.
func ReportSignInFailure(w http.ResponseWriter, err error) {
	var visible SignInError
	if errors.As(err, &visible) {
		// Coded so a client can tell a refusal it must show (a private
		// platform, a full workspace) from the other 403s of a sign-in —
		// the e-ID return page used to read this one as "finished in another
		// tab" and leave the person on a spinner.
		httpx.ErrorCode(w, http.StatusForbidden, "SIGN_IN_REFUSED", visible.Error())
		return
	}
	slog.Error("failed to link verified national identity", "error", err)
	httpx.ErrorCode(w, http.StatusInternalServerError, "EID_ACCOUNT_LINK_FAILED",
		"Баталгаажсан e-ID хэрэглэгчийг "+config.BrandName()+" бүртгэлтэй холбож чадсангүй")
}
