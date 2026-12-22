/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own phone number, proven by a code sent to it by SMS.
 *
 * The number is registry.users.phone, the one contact field the profile
 * already had; phone_verified_at says it came back with a code (00193). One
 * verified number per person and one person per verified number: carriers
 * reissue numbers, so whoever proves it last holds it, and the previous
 * holder's number is left unverified.
 *
 * Counting a number's codes across accounts, and taking the number from its
 * previous holder, cross people — so this file runs on the platform path
 * (registry.phone_codes is grantless, like user_totp), always keyed by the
 * caller's own user id from their session.
 */

package profile

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/sms"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	phoneCodeTTL = 5 * time.Minute
	// Per hour: codes one person may ask for, and codes one number may be
	// sent across every account — the second stops somebody with many
	// accounts flooding a stranger's phone.
	phoneCodesPerUser   = 5
	phoneCodesPerNumber = 5
)

type pendingPhone struct {
	ID        string    `json:"id"`
	Phone     string    `json:"phone"`
	ExpiresAt time.Time `json:"expires_at"`
	// MockCode is the code itself, under CONTACT_MOCK_MODE only: nothing was sent.
	MockCode string `json:"mock_code,omitempty"`
}

// forgetPhoneCode removes a code whose SMS never left, so a failed send
// neither starts the resend wait nor counts against the hour's budget.
//
// Without the request's cancellation: a client that hung up mid-send is one of
// the ways a send fails. A row this cannot remove is logged and left — nobody
// was sent its code, so it can only count towards the limits until it ages out.
func (h *Handlers) forgetPhoneCode(ctx context.Context, id, userID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := h.db.Exec(ctx,
		`DELETE FROM registry.phone_codes WHERE id = $1 AND user_id = $2`, id, userID); err != nil {
		slog.Error("could not remove a phone code that was never sent", "user_id", userID, "error", err)
	}
}

// HandleGetPhone answers what the phone screen shows.
func (h *Handlers) HandleGetPhone(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	var phone string
	var verifiedAt *time.Time
	if err := h.db.QueryRow(ctx, `SELECT phone, phone_verified_at FROM registry.users WHERE id = $1`,
		claims.UserID).Scan(&phone, &verifiedAt); err != nil {
		slog.Error("could not read the caller's phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	var pending *pendingPhone
	var p pendingPhone
	switch err := h.db.QueryRow(ctx, `
		SELECT id::text, phone, expires_at FROM registry.phone_codes
		 WHERE user_id = $1 AND consumed_at IS NULL AND expires_at > NOW() AND attempts < $2
		 ORDER BY created_at DESC LIMIT 1`, claims.UserID, maxCodeAttempts).Scan(&p.ID, &p.Phone, &p.ExpiresAt); {
	case err == nil:
		pending = &p
	case !errors.Is(err, pgx.ErrNoRows):
		slog.Error("could not read the caller's pending phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not read the account")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"phone":       phone,
		"verified_at": verifiedAt,
		"pending":     pending,
		"can_send":    sms.Configured() || config.MockEnabled("CONTACT_MOCK_MODE"),
	})
}

// HandleStartPhone sends a code to the number the caller typed.
func (h *Handlers) HandleStartPhone(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Phone string `json:"phone"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.Error(w, http.StatusBadRequest, "could not read the request")
		return
	}
	phone, valid := sms.Normalize(body.Phone)
	if !valid {
		httpx.JSON(w, http.StatusBadRequest, map[string]string{
			"error": "a Mongolian mobile number has eight digits and starts with 6, 7, 8 or 9", "code": "phone_invalid"})
		return
	}
	// CONTACT_MOCK_MODE (never in production, config.MockEnabled): no SMS; the
	// code comes back in the answer, for a deployment with no gateway to test on.
	mock := config.MockEnabled("CONTACT_MOCK_MODE")
	if !mock && !sms.Configured() {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"error": "this deployment cannot send SMS", "code": "sms_unavailable"})
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	var current string
	var verifiedAt *time.Time
	if err := h.db.QueryRow(ctx, `SELECT phone, phone_verified_at FROM registry.users WHERE id = $1`,
		claims.UserID).Scan(&current, &verifiedAt); err != nil {
		slog.Error("could not read the caller's phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the verification")
		return
	}
	if verifiedAt != nil && current == phone {
		httpx.JSON(w, http.StatusConflict, map[string]string{"error": "this number is already verified for you", "code": "phone_verified"})
		return
	}

	var lastAt *time.Time
	var byUser, byNumber int
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE user_id = $1), COUNT(*) FILTER (WHERE phone = $2),
		       MAX(created_at) FILTER (WHERE user_id = $1)
		  FROM registry.phone_codes
		 WHERE created_at > NOW() - INTERVAL '1 hour' AND (user_id = $1 OR phone = $2)`,
		claims.UserID, phone).Scan(&byUser, &byNumber, &lastAt); err != nil {
		slog.Error("could not count the caller's codes", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the verification")
		return
	}
	if byUser >= phoneCodesPerUser || byNumber >= phoneCodesPerNumber || (lastAt != nil && time.Since(*lastAt) < codeResendAfter) {
		retry := int(time.Hour.Seconds())
		if byUser < phoneCodesPerUser && byNumber < phoneCodesPerNumber {
			retry = int((codeResendAfter - time.Since(*lastAt)).Seconds()) + 1
		}
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		httpx.JSON(w, http.StatusTooManyRequests, map[string]any{"error": "wait before asking for another code", "code": "rate_limited", "retry_after": retry})
		return
	}

	code, err := newCode()
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the verification")
		return
	}
	id := uuid.NewString()
	var expires time.Time
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not start the verification")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One code at a time: asking again retires the one before. Codes nobody
	// can use any more go too, so the table stays the size of the last week.
	if _, err := tx.Exec(ctx, `
		UPDATE registry.phone_codes SET consumed_at = NOW() WHERE user_id = $1 AND consumed_at IS NULL`, claims.UserID); err != nil {
		slog.Error("could not retire the caller's previous code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the verification")
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM registry.phone_codes WHERE expires_at < NOW() - INTERVAL '7 days'`); err != nil {
		slog.Warn("could not purge old phone codes", "error", err)
	}
	// The expiry is the database's clock plus the lifetime: confirming compares
	// it with the database's NOW(), not with this process's clock.
	if err := tx.QueryRow(ctx, `
		INSERT INTO registry.phone_codes (id, user_id, phone, code_hash, expires_at)
		VALUES ($1, $2, $3, $4, NOW() + $5::interval) RETURNING expires_at`,
		id, claims.UserID, phone, codeHash(id, code), phoneCodeTTL.String()).Scan(&expires); err != nil {
		slog.Error("could not record a phone code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the verification")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("could not record a phone code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not start the verification")
		return
	}
	// Sent after the commit, holding no connection: the gateway may take its
	// whole timeout twice over, and a transaction left open that long is ended
	// by idle_in_transaction_session_timeout — after the code has gone out,
	// with nothing recorded to confirm it against. Under 70 characters, one
	// Cyrillic (UCS-2) segment.
	if mock {
		audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "profile.phone_code_sent", "user",
			map[string]any{"phone": sms.Mask(phone), "mock": true})
		httpx.JSON(w, http.StatusOK, pendingPhone{ID: id, Phone: phone, ExpiresAt: expires, MockCode: code})
		return
	}
	message := fmt.Sprintf("%s код: %s. %d минут хүчинтэй. Хэнд ч бүү хэл.", config.BrandName(), code, int(phoneCodeTTL.Minutes()))
	if err := sms.Send(ctx, phone, message); err != nil {
		slog.Warn("could not send a phone code", "user_id", claims.UserID, "to", sms.Mask(phone), "error", err)
		// A code that did not leave is not one to wait for: its row goes. The
		// code before it stays retired — asking again is the way forward
		// whichever of the two the person was holding.
		h.forgetPhoneCode(ctx, id, claims.UserID)
		reason := "sms_failed"
		if errors.Is(err, sms.ErrRejected) {
			reason = "sms_rejected"
		}
		httpx.JSON(w, http.StatusBadGateway, map[string]string{"error": "the code could not be sent; try again", "code": reason})
		return
	}
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "profile.phone_code_sent", "user",
		map[string]any{"phone": sms.Mask(phone)})
	httpx.JSON(w, http.StatusOK, pendingPhone{ID: id, Phone: phone, ExpiresAt: expires})
}

// HandleConfirmPhone keeps the number once its code comes back.
func (h *Handlers) HandleConfirmPhone(w http.ResponseWriter, r *http.Request) {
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
	ctx := nexus.WithoutWorkspace(r.Context())

	// The attempt is spent before the code is compared, in one statement, so
	// two guesses arriving together cannot both find the last try.
	var phone, stored string
	var attempts int
	err := h.db.QueryRow(ctx, `
		UPDATE registry.phone_codes SET attempts = attempts + 1
		 WHERE id = $1 AND user_id = $2 AND consumed_at IS NULL AND expires_at > NOW() AND attempts < $3
		RETURNING phone, code_hash, attempts`, body.ID, claims.UserID, maxCodeAttempts).Scan(&phone, &stored, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusGone, map[string]string{"error": "that code is no longer valid; ask for a new one", "code": "code_spent"})
		return
	}
	if err != nil {
		slog.Error("could not check a phone code", "user_id", claims.UserID, "error", err)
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
		httpx.ServerError(w, r, err, "could not save the number")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE registry.phone_codes SET consumed_at = NOW() WHERE id = $1`, body.ID); err != nil {
		slog.Error("could not spend a phone code", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the number")
		return
	}
	// The number moves to whoever proved they hold it now.
	var released []string
	rows, err := tx.Query(ctx, `
		UPDATE registry.users SET phone_verified_at = NULL
		 WHERE phone = $1 AND id <> $2 AND phone_verified_at IS NOT NULL RETURNING id::text`, phone, claims.UserID)
	if err == nil {
		released, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		slog.Error("could not release a phone number", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the number")
		return
	}
	var verifiedAt time.Time
	if err := tx.QueryRow(ctx, `
		UPDATE registry.users SET phone = $2, phone_verified_at = NOW() WHERE id = $1 RETURNING phone_verified_at`,
		claims.UserID, phone).Scan(&verifiedAt); err != nil {
		slog.Error("could not save the caller's phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the number")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("could not save the caller's phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the number")
		return
	}
	details := map[string]any{"phone": sms.Mask(phone)}
	if len(released) > 0 {
		details["released_from"] = released
	}
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "profile.phone_verified", "user", details)
	httpx.JSON(w, http.StatusOK, map[string]any{"phone": phone, "verified_at": verifiedAt})
}

// HandleRemovePhone forgets the caller's number.
func (h *Handlers) HandleRemovePhone(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	if _, err := h.db.Exec(ctx, `UPDATE registry.users SET phone = '', phone_verified_at = NULL WHERE id = $1`, claims.UserID); err != nil {
		slog.Error("could not remove the caller's phone", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not remove the number")
		return
	}
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "profile.phone_removed", "user", nil)
	w.WriteHeader(http.StatusNoContent)
}
