/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package profile

// The caller's own second factor: enrol a TOTP, confirm it with a first code
// (which is when the recovery codes are handed out, once), and switch it off
// again with a code. What it guards is password sign-in — see
// auth/secondfactor.go.
//
// Enrolling needs a recent sign-in, like setting a first password does: a
// stolen session that could enrol its own authenticator would lock the owner
// out of their password sign-in. Switching it off needs a current code, which
// is the factor itself, so a session alone cannot remove it.
//
// The tables are grantless (migration 00137), so every query here runs on the
// platform path and is keyed by the caller's own user id from their session.

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/totp"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
)

// TwoFactorSignInWindow is how recent the sign-in behind a session must be to
// enrol a second factor.
const TwoFactorSignInWindow = 10 * time.Minute

// HandleTwoFactorStatus answers whether the caller has a second factor.
func (h *Handlers) HandleTwoFactorStatus(w http.ResponseWriter, r *http.Request) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	var enabled bool
	var remaining int
	if err := h.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM registry.user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL),
		        (SELECT count(*) FROM registry.user_recovery_codes WHERE user_id = $1::uuid AND used_at IS NULL)`,
		claims.UserID).Scan(&enabled, &remaining); err != nil {
		slog.Error("could not read the caller's second factor", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": enabled, "recovery_codes_remaining": remaining})
}

// HandleTwoFactorSetup starts an enrolment: a new secret, unconfirmed until
// the first code from it arrives. Starting again replaces an unconfirmed one.
func (h *Handlers) HandleTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.signedInRecently(w, r, claims.UserID) {
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	account := claims.Email
	if account == "" {
		account = claims.UserID
	}
	secret, uri, err := totp.NewSecret(config.BrandName(), account)
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the setup")
		return
	}
	sealed, err := totp.Seal(secret)
	if err != nil {
		slog.Error("could not seal a TOTP secret", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the setup")
		return
	}
	// A confirmed factor is left alone: replacing it is switching it off and
	// enrolling again, and switching off takes a code.
	tag, err := h.db.Exec(ctx,
		`INSERT INTO registry.user_totp (user_id, secret) VALUES ($1::uuid, $2)
		 ON CONFLICT (user_id) DO UPDATE SET secret = EXCLUDED.secret, created_at = NOW(), last_step = 0
		  WHERE registry.user_totp.confirmed_at IS NULL`, claims.UserID, sealed)
	if err != nil {
		slog.Error("could not store a TOTP enrolment", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the setup")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.JSON(w, http.StatusConflict, map[string]string{
			"error": "a second factor is already on", "code": "second_factor_enabled",
		})
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"secret": secret, "otpauth_uri": uri})
}

// HandleTwoFactorConfirm turns an enrolment on with its first code and hands
// out the recovery codes — the only time they are ever shown.
func (h *Handlers) HandleTwoFactorConfirm(w http.ResponseWriter, r *http.Request) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !h.signedInRecently(w, r, claims.UserID) {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	var stored string
	err = h.db.QueryRow(ctx,
		`SELECT secret FROM registry.user_totp WHERE user_id = $1::uuid AND confirmed_at IS NULL`,
		claims.UserID).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusConflict, map[string]string{
			"error": "there is no setup to confirm", "code": "second_factor_not_started",
		})
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the setup")
		return
	}
	secret, _, err := totp.Open(stored)
	if err != nil {
		slog.Error("could not open a TOTP secret", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the setup")
		return
	}
	step, ok := totp.Verify(secret, body.Code, time.Now())
	if !ok {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "that code is not right", "code": auth.SecondFactorInvalid,
		})
		return
	}
	codes, err := auth.NewRecoveryCodes()
	if err != nil {
		httpx.ServerError(w, r, err, "could not finish the setup")
		return
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not finish the setup")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx,
		`UPDATE registry.user_totp SET confirmed_at = NOW(), last_step = $2
		  WHERE user_id = $1::uuid AND confirmed_at IS NULL AND secret = $3`, claims.UserID, step, stored)
	if err != nil || tag.RowsAffected() != 1 {
		httpx.JSON(w, http.StatusConflict, map[string]string{
			"error": "the setup changed; start again", "code": "second_factor_not_started",
		})
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM registry.user_recovery_codes WHERE user_id = $1::uuid`, claims.UserID); err != nil {
		httpx.ServerError(w, r, err, "could not finish the setup")
		return
	}
	for _, code := range codes {
		if _, err := tx.Exec(ctx,
			`INSERT INTO registry.user_recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`,
			claims.UserID, auth.HashRecoveryCode(code)); err != nil {
			httpx.ServerError(w, r, err, "could not finish the setup")
			return
		}
	}
	// Last before the commit: a second factor nobody can trace is not switched on.
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "profile.second_factor_enabled", "user", nil); err != nil {
		httpx.ServerError(w, r, err, "could not finish the setup")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not finish the setup")
		return
	}

	// Every other session was opened with the password alone.
	if h.sessions != nil {
		if _, err := h.sessions.RevokeOthersForUser(r.Context(), claims.UserID,
			auth.HashSessionToken(auth.TokenFromRequest(r))); err != nil {
			slog.Error("could not revoke other sessions after enabling a second factor", "user_id", claims.UserID, "error", err)
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": true, "recovery_codes": codes})
}

// HandleTwoFactorDisable switches the second factor off. It takes a current
// TOTP code or a recovery code: the session alone is not enough.
func (h *Handlers) HandleTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	if locked, err := auth.GuessesSpent(r.Context(), h.db, claims.UserID); err != nil {
		httpx.ServerError(w, r, err, "could not read the account")
		return
	} else if locked {
		httpx.JSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "too many wrong codes; try again later", "code": "too_many_attempts",
		})
		return
	}
	ok, err := auth.VerifySecondFactor(r.Context(), h.db, claims.UserID, body.Code)
	if err != nil {
		slog.Error("could not check a second factor", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	if !ok {
		auth.RecordWrongCode(r.Context(), h.db, claims.UserID)
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "that code is not right", "code": auth.SecondFactorInvalid,
		})
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	// The factor and its audit row in one transaction, the row last.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not switch it off")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`WITH t AS (DELETE FROM registry.user_totp WHERE user_id = $1::uuid)
		 DELETE FROM registry.user_recovery_codes WHERE user_id = $1::uuid`, claims.UserID); err != nil {
		httpx.ServerError(w, r, err, "could not switch it off")
		return
	}
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "profile.second_factor_disabled", "user", nil); err != nil {
		httpx.ServerError(w, r, err, "could not switch it off")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not switch it off")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": false})
}

// HandleRecoveryCodesRegenerate replaces every recovery code with
// auth.RecoveryCodeCount new ones and shows them, once.
//
// Guarded as switching the factor off is: a current TOTP code or a recovery
// code, spent by auth.VerifySecondFactor. A fresh sign-in would not do — the
// codes are the factor's own fallback, and whoever can mint a new set without
// the factor holds a way past it; and a password would leave out every account
// e-ID opened. A recovery code is accepted so that somebody down to their last
// ones can renew them; it is spent either way, and the old set goes with it.
func (h *Handlers) HandleRecoveryCodesRegenerate(w http.ResponseWriter, r *http.Request) {
	claims, err := auth.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	enrolled, err := auth.SecondFactorEnrolled(r.Context(), h.db, claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the account")
		return
	}
	if !enrolled {
		httpx.JSON(w, http.StatusConflict, map[string]string{
			"error": "there is no second factor to renew the codes of", "code": "second_factor_not_enabled",
		})
		return
	}
	if locked, err := auth.GuessesSpent(r.Context(), h.db, claims.UserID); err != nil {
		httpx.ServerError(w, r, err, "could not read the account")
		return
	} else if locked {
		httpx.JSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "too many wrong codes; try again later", "code": "too_many_attempts",
		})
		return
	}
	ok, err := auth.VerifySecondFactor(r.Context(), h.db, claims.UserID, body.Code)
	if err != nil {
		slog.Error("could not check a second factor", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	if !ok {
		auth.RecordWrongCode(r.Context(), h.db, claims.UserID)
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "that code is not right", "code": auth.SecondFactorInvalid,
		})
		return
	}
	codes, err := auth.NewRecoveryCodes()
	if err != nil {
		httpx.ServerError(w, r, err, "could not renew the codes")
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	// The old set out, the new in, and the audit row last, in one transaction.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not renew the codes")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM registry.user_recovery_codes WHERE user_id = $1::uuid`, claims.UserID); err != nil {
		httpx.ServerError(w, r, err, "could not renew the codes")
		return
	}
	for _, code := range codes {
		if _, err := tx.Exec(ctx,
			`INSERT INTO registry.user_recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`,
			claims.UserID, auth.HashRecoveryCode(code)); err != nil {
			httpx.ServerError(w, r, err, "could not renew the codes")
			return
		}
	}
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "profile.recovery_codes_regenerated", "user", nil); err != nil {
		httpx.ServerError(w, r, err, "could not renew the codes")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not renew the codes")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

// signedInRecently answers 403 fresh_sign_in_required unless the caller's
// session was opened within TwoFactorSignInWindow.
func (h *Handlers) signedInRecently(w http.ResponseWriter, r *http.Request, userID string) bool {
	if !h.signedInWithin(w, r, userID, TwoFactorSignInWindow, "setting up a second factor needs a fresh sign-in") {
		return false
	}
	return MayAddFactor(w, r, h.sessions, userID)
}

// SecondFactorRequiredCode refuses adding a way in from a session signed in
// without one, when the account already has one (auth.SessionStore.MayAddFactor).
const SecondFactorRequiredCode = "second_factor_required"

// MayAddFactor answers for auth.SessionStore.MayAddFactor and refuses the
// request (403 second_factor_required) when the answer is no.
func MayAddFactor(w http.ResponseWriter, r *http.Request, sessions *auth.SessionStore, userID string) bool {
	ok, err := sessions.MayAddFactor(r.Context(), auth.TokenFromRequest(r), userID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not check the session")
		return false
	}
	if !ok {
		httpx.JSON(w, http.StatusForbidden, map[string]string{
			"error": "adding a way in needs a sign-in with one you already have", "code": SecondFactorRequiredCode,
		})
		return false
	}
	return true
}
