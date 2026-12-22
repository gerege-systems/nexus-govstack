/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	maxLoginBody       = 8 << 10
	maxLoginFailures   = 5
	loginLockoutWindow = 15 * time.Minute
)

var dummyPasswordHash = func() string {
	hash, err := HashPassword("constant-time-missing-user-placeholder")
	if err != nil {
		panic(err)
	}
	return hash
}()

func (h *Handlers) HandleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	// Login is a username or an e-mail address — the two cannot be confused,
	// a username carries no "@" (migration 00122). Email is the field's older
	// name and still accepted.
	var req struct {
		Login    string `json:"login"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	err := json.NewDecoder(r.Body).Decode(&req)
	if req.Email == "" {
		req.Email = req.Login
	}
	if err != nil || req.Email == "" || req.Password == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid login credentials")
		return
	}

	// The account, and nothing about where it works.
	//
	// This used to be one statement joining memberships, which picked the
	// oldest one and read is_admin from it. That was wrong from the day
	// migration 00085 landed: the join is inner, so an account belonging to no
	// workspace matched no row and the answer was "invalid email or
	// password" — for the exact people 00085 exists to let in. The e-ID and
	// federated paths never had the bug, because they ask LandingWorkspaceFor
	// instead of joining; this one carried its own copy of the question and so
	// missed the change to the answer.
	//
	// Which workspace this session opens in is asked below, once the password
	// is known to be right, and by the one function that knows the rule.
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	var userID, passwordHash, name, storedEmail string
	var lockedUntil pgtype.Timestamptz
	err = h.db.QueryRow(r.Context(),
		`SELECT u.id, u.password_hash, u.name, u.email, u.locked_until
		   FROM registry.users u
		  WHERE lower(u.email) = $1 OR u.username = $1`, req.Email).Scan(&userID, &passwordHash, &name, &storedEmail, &lockedUntil)

	if errors.Is(err, pgx.ErrNoRows) {
		passwordHash = dummyPasswordHash
	} else if err != nil {
		httpx.ServerError(w, r, err, "login service unavailable")
		return
	}
	passwordOK := CheckPasswordHash(req.Password, passwordHash)
	// A password that verified is not yet a password somebody chose. e-ID
	// accounts opened before 2026-09-13 carry a hash of a value anybody holding
	// EID_RP_SECRET can compute (accounts/eid_password.go), and presenting it is signing
	// in as a citizen without e-ID. It is answered exactly like a wrong password
	// — the same 401, the same failure count — and the hash is rotated so the
	// value stops verifying at all.
	if passwordOK && userID != "" {
		legacy, err := h.legacy.RefuseLegacyEIDPassword(r.Context(), userID, storedEmail, req.Password)
		if err != nil {
			slog.Error("could not check for a legacy e-ID password", "user_id", userID, "error", err)
			httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
			return
		}
		if legacy {
			passwordOK = false
			slog.Warn("refused a derived e-ID password at sign-in", "user_id", userID)
			// Its own event beside auth.login_failed: somebody presenting this
			// value computed it, which means EID_RP_SECRET is in hands it should
			// not be — the thing an auditor has to be able to find.
			audit.Record(r.Context(), audit.NoWorkspace, audit.Anonymous, "auth.legacy_eid_password_refused", "user",
				map[string]any{"user_id": userID})
			if _, err := h.legacy.RetireLegacyEIDPassword(r.Context(), userID, passwordHash); err != nil {
				slog.Error("could not retire a legacy e-ID password", "user_id", userID, "error", err)
			}
		}
	}
	locked := lockedUntil.Valid && lockedUntil.Time.After(time.Now())
	if !passwordOK || locked {
		if userID != "" && !locked {
			h.recordLoginFailure(r.Context(), userID)
		}
		// What was typed is not written down. The login field is where a
		// password lands when somebody types into the wrong box, and a hash of
		// it would be a hash of a password sitting in a table everybody with
		// audit access reads. An attempt against an account is recorded by the
		// account's id; one that matched nobody carries nothing identifying.
		details := map[string]any{}
		if userID != "" {
			details["user_id"] = userID
		}
		audit.Record(r.Context(), audit.NoWorkspace, audit.Anonymous, "auth.login_failed", "user", details)
		telemetry.RecordLogin(telemetry.LoginPassword, false)
		httpx.Error(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	h.rehashIfStale(r.Context(), userID, passwordHash, req.Password)

	// A right password is half a sign-in for somebody who enrolled a second
	// factor. The failure counter is deliberately left as it is until the
	// second half: reset here, it would let whoever holds the password clear
	// it between every few guessed codes.
	enrolled, err := SecondFactorEnrolled(r.Context(), h.db, userID)
	if err != nil {
		slog.Error("could not read whether the account has a second factor", "user_id", userID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
		return
	}
	if enrolled {
		challenge, expiresAt, err := openLoginChallenge(r.Context(), h.db, userID)
		if err != nil {
			slog.Error("could not open a second-factor challenge", "user_id", userID, "error", err)
			httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
			return
		}
		audit.Record(r.Context(), audit.NoWorkspace, audit.Anonymous, "auth.second_factor_required", "user",
			map[string]any{"user_id": userID})
		httpx.JSON(w, http.StatusOK, map[string]any{
			"second_factor_required": true,
			"challenge":              challenge,
			"expires_at":             expiresAt,
			"methods":                []string{"totp", "recovery_code"},
		})
		return
	}
	h.finishPasswordLogin(w, r, userID, name, req.Email)
}

// finishPasswordLogin is the half of a password sign-in after every proof it
// asks for has been given: the failure counter cleared, then finishSignIn.
func (h *Handlers) finishPasswordLogin(w http.ResponseWriter, r *http.Request, userID, name, login string) {
	// password_set_at as well: a password that just verified is one somebody
	// knows. Migration 00122 could only guess which existing accounts had one
	// (an admin, a password session still on file, a redeemed grant), and an
	// account it guessed wrong about would otherwise be offered the "first
	// password" path — which since then needs a fresh e-ID sign-in, not the
	// password this person actually signs in with (profile/password.go).
	if _, err := h.db.Exec(r.Context(),
		`UPDATE registry.users SET failed_login_attempts=0, locked_until=NULL,
		        password_set_at = COALESCE(password_set_at, NOW())
		  WHERE id=$1`, userID); err != nil {
		// Not a reason to refuse a correct password, but a counter that is
		// never reset is an account that locks itself on the next typo.
		slog.Error("could not reset the login failure counter", "user_id", userID, "error", err)
	}

	h.finishSignIn(w, r, userID, name, login, "password", telemetry.LoginPassword)
}

// finishSignIn opens the session for somebody whose sign-in is complete: the
// workspace chosen, the session issued, the cookie set, the answer written.
// method is what the session records as its auth_method.
func (h *Handlers) finishSignIn(w http.ResponseWriter, r *http.Request, userID, name, login, method, metric string) {
	var isAdmin bool
	// Where this session opens: the oldest workspace they belong to, or a
	// workspace of their own. Asked after the password rather than with it, so
	// a wrong password cannot make a workspace as a side effect of being typed.
	workspaceID, err := h.LandingWorkspaceFor(r.Context(), userID)
	if err != nil {
		slog.Error("could not open a workspace for a signed-in account", "user_id", userID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
		return
	}
	// Administrator of the workspace being opened, which is a question about
	// that workspace and not about the account. In a personal workspace the
	// answer is no: nobody administers a space with one person in it.
	//
	// Guarded against an empty id even though LandingWorkspaceFor no longer returns
	// one. An empty string is not a uuid, and Postgres refuses the whole
	// statement rather than the row — which reached production as a 500 on the
	// sign-in of everybody who belonged to no workspace, for the day the
	// workspace was allowed to be absent. The guard costs a comparison and
	// makes the failure impossible rather than unlikely.
	if workspaceID != "" {
		if err := h.db.QueryRow(r.Context(),
			`SELECT EXISTS (
			     SELECT 1 FROM workspace.members m
			    WHERE m.user_id = $1::uuid AND m.workspace_id = $2::uuid
			      AND `+HoldsAdminSQL+`)`,
			userID, workspaceID).Scan(&isAdmin); err != nil {
			slog.Error("could not read the signed-in account's roles", "user_id", userID, "error", err)
			httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
			return
		}
	}

	token, expiresAt, err := h.IssueSession(r, userID, workspaceID, method)
	if err != nil {
		ReportSessionFailure(w, err)
		return
	}
	SetSessionCookie(w, token, expiresAt)

	audit.Record(r.Context(), workspaceID, userID, "auth.login_success", "user", map[string]any{"email": login, "method": method})
	telemetry.RecordLogin(metric, true)

	httpx.JSON(w, http.StatusOK, map[string]any{
		"expires_at": expiresAt,
		"user": map[string]any{
			"id":           userID,
			"workspace_id": workspaceID,
			"name":         name,
			"email":        login,
			"is_admin":     isAdmin,
		},
	})
}

// loginFailureStatement counts one failed sign-in and locks the account once
// the count reaches maxLoginFailures.
//
// A lockout that has run its course starts the count again. Adding to a counter
// that stopped at maxLoginFailures meant the threshold was still met by the
// next single failure: after one lockout, every subsequent mistyped password
// re-locked the account for another full window, and anybody who knew the
// address could hold it shut with one request every loginLockoutWindow. The
// lapsed lock is cleared in the same statement — the CASE has no ELSE, so a
// count below the threshold writes NULL — rather than left to assert a lockout
// that has expired.
//
// Callers must not use it on an account that is currently locked; HandleLogin
// checks that before calling, so a live lockout is never extended by attempts
// made during it.
const loginFailureStatement = `
	UPDATE registry.users u SET
	   failed_login_attempts = next.count,
	   locked_until = CASE WHEN next.count >= $2 THEN NOW() + $3::interval END
	  FROM (
	      SELECT CASE WHEN locked_until IS NOT NULL AND locked_until <= NOW()
	                  THEN 1 ELSE failed_login_attempts + 1 END AS count
	        FROM registry.users WHERE id = $1
	  ) AS next
	 WHERE u.id = $1`

// recordLoginFailure applies loginFailureStatement. A failure to record one is
// logged rather than surfaced: the caller is already answering 401, and turning
// a bookkeeping error into a 500 would tell whoever is guessing that this
// address exists.
func (h *Handlers) recordLoginFailure(ctx context.Context, userID string) {
	if _, err := h.db.Exec(ctx, loginFailureStatement,
		userID, maxLoginFailures, loginLockoutWindow.String()); err != nil {
		slog.Error("failed to record a login failure", "user_id", userID, "error", err)
	}
}

// rehashIfStale replaces a hash that has just verified with one this build
// would write today.
//
// The plaintext is in hand exactly once — in the request that just proved it —
// so this is the only moment an account's stored hash can be upgraded without
// asking anybody to choose a new password. Best effort on purpose: a failed
// write leaves the old hash, which still verifies, and must not turn a
// successful sign-in into an error.
func (h *Handlers) rehashIfStale(ctx context.Context, userID, storedHash, password string) {
	if userID == "" || !security.NeedsRehash(storedHash) {
		return
	}
	fresh, err := HashPassword(password)
	if err != nil {
		slog.Error("could not rehash a password", "user_id", userID, "error", err)
		return
	}
	if _, err := h.db.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2 WHERE id = $1 AND password_hash = $3`,
		userID, fresh, storedHash); err != nil {
		slog.Error("could not store a rehashed password", "user_id", userID, "error", err)
	}
}

// GuessesSpent answers whether the account is locked by failed guesses
// (a password, or a code from its second factor) right now.
func GuessesSpent(ctx context.Context, db nexus.DB, userID string) (bool, error) {
	var locked bool
	err := db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT COALESCE(locked_until > NOW(), false) FROM registry.users WHERE id = $1`, userID).Scan(&locked)
	return locked, err
}

// RecordWrongCode counts a wrong second-factor code given from a signed-in
// session (switching the factor off, new recovery codes) as a failed sign-in:
// a stolen session guessing codes locks the account as a guessed password
// would, instead of guessing for ever under the per-address budget.
func RecordWrongCode(ctx context.Context, db nexus.DB, userID string) {
	if _, err := db.Exec(nexus.WithoutWorkspace(ctx), loginFailureStatement,
		userID, maxLoginFailures, loginLockoutWindow.String()); err != nil {
		slog.Error("failed to record a wrong code", "user_id", userID, "error", err)
	}
}
