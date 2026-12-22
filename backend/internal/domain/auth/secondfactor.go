/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

// A second factor for password sign-in: a TOTP code, or one of the account's
// single-use recovery codes when the phone is gone.
//
// Only the password path asks for it. e-ID and a passkey are each already
// a proof of the person rather than of something they typed, and an embedding
// host has vouched for whoever it sends; asking those for a code as well would
// be friction that buys nothing.
//
// Between the right password and the code is a challenge (migration 00137):
// five minutes, five attempts, spent once, keyed by the digest of a token the
// client holds. A wrong code counts against the same failure counter a wrong
// password does, and the right password does not reset it until the code is
// right too — otherwise holding the password would be a way to clear the
// counter between every few guesses.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/totp"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	loginChallengeTTL      = 5 * time.Minute
	maxChallengeAttempts   = 5
	RecoveryCodeCount      = 10
	SecondFactorInvalid    = "second_factor_invalid"
	LoginChallengeExpired  = "login_challenge_expired"
	recoveryCodeGroupWidth = 4
)

// SecondFactorEnrolled reports whether an account has a confirmed TOTP.
func SecondFactorEnrolled(ctx context.Context, db *pgxpool.Pool, userID string) (bool, error) {
	var enrolled bool
	err := db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT EXISTS (SELECT 1 FROM registry.user_totp
		                 WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL)`, userID).Scan(&enrolled)
	return enrolled, err
}

// VerifySecondFactor checks a TOTP code or a recovery code against the
// account's confirmed second factor and spends it: a TOTP step is accepted
// once, a recovery code once ever. Six digits is a TOTP code; anything else is
// read as a recovery code.
func VerifySecondFactor(ctx context.Context, db *pgxpool.Pool, userID, code string) (bool, error) {
	ctx = nexus.WithoutWorkspace(ctx)
	code = strings.TrimSpace(code)
	if code == "" {
		return false, nil
	}
	if isTOTPCode(code) {
		var stored string
		var lastStep int64
		err := db.QueryRow(ctx,
			`SELECT secret, last_step FROM registry.user_totp
			  WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL`, userID).Scan(&stored, &lastStep)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		secret, _, err := totp.Open(stored)
		if err != nil {
			return false, err
		}
		step, ok := totp.Verify(secret, code, time.Now())
		if !ok || step <= lastStep {
			return false, nil
		}
		// The conditional update is the replay defence under concurrency: two
		// requests with the same code both pass the check above, and only one
		// of them moves last_step.
		tag, err := db.Exec(ctx,
			`UPDATE registry.user_totp SET last_step = $2
			  WHERE user_id = $1::uuid AND last_step < $2`, userID, step)
		if err != nil {
			return false, err
		}
		return tag.RowsAffected() == 1, nil
	}
	tag, err := db.Exec(ctx,
		`UPDATE registry.user_recovery_codes SET used_at = NOW()
		  WHERE user_id = $1::uuid AND code_hash = $2 AND used_at IS NULL`,
		userID, HashRecoveryCode(code))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func isTOTPCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// NewRecoveryCodes returns RecoveryCodeCount fresh codes, each 80 random bits
// written as four groups of four base32 characters. They are shown once; only
// HashRecoveryCode of each is stored.
func NewRecoveryCodes() ([]string, error) {
	codes := make([]string, RecoveryCodeCount)
	for i := range codes {
		raw := make([]byte, 10)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("generate a recovery code: %w", err)
		}
		plain := base32.StdEncoding.EncodeToString(raw) // 16 characters, no padding
		groups := make([]string, 0, len(plain)/recoveryCodeGroupWidth)
		for j := 0; j < len(plain); j += recoveryCodeGroupWidth {
			groups = append(groups, plain[j:j+recoveryCodeGroupWidth])
		}
		codes[i] = strings.Join(groups, "-")
	}
	return codes, nil
}

// HashRecoveryCode is what registry.user_recovery_codes stores. Case, dashes
// and spaces are not part of the code, so a code read aloud or retyped in
// lower case still matches. SHA-256 rather than a slow hash: the code is 80
// random bits, not something a person chose.
func HashRecoveryCode(code string) string {
	normalised := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	sum := sha256.Sum256([]byte(normalised))
	return hex.EncodeToString(sum[:])
}

// openLoginChallenge records that a password was right and returns the token
// that finishes the sign-in with a second factor.
func openLoginChallenge(ctx context.Context, db *pgxpool.Pool, userID string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(raw)
	// The expiry is the database's clock plus the challenge's lifetime — the
	// clock HandleLoginSecondFactor compares it with — and the caller is told
	// the instant the row holds.
	var expiresAt time.Time
	if err := db.QueryRow(nexus.WithoutWorkspace(ctx),
		`INSERT INTO registry.login_challenges (token_hash, user_id, expires_at)
		 VALUES ($1, $2::uuid, NOW() + $3::interval)
		 RETURNING expires_at`, secrethash.Hex(token), userID, loginChallengeTTL.String()).Scan(&expiresAt); err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}

// HandleLoginSecondFactor finishes a password sign-in that HandleLogin
// answered with a challenge.
func (h *Handlers) HandleLoginSecondFactor(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	var req struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Challenge == "" || req.Code == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid second-factor request")
		return
	}
	ctx := nexus.WithoutWorkspace(r.Context())
	digest := secrethash.Hex(req.Challenge)

	// Every attempt is counted before it is judged, in the same statement that
	// finds the challenge, so parallel guesses cannot share one attempt.
	var userID, name, email string
	var locked bool
	err := h.db.QueryRow(ctx,
		`WITH c AS (
		    UPDATE registry.login_challenges SET attempts = attempts + 1
		     WHERE token_hash = $1 AND consumed_at IS NULL
		       AND expires_at > NOW() AND attempts < $2
		 RETURNING user_id)
		 SELECT u.id::text, u.name, u.email, COALESCE(u.locked_until > NOW(), FALSE)
		   FROM c JOIN registry.users u ON u.id = c.user_id`,
		digest, maxChallengeAttempts).Scan(&userID, &name, &email, &locked)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && locked) {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "the sign-in has expired; enter the password again",
			"code":  LoginChallengeExpired,
		})
		return
	}
	if err != nil {
		slog.Error("could not read a second-factor challenge", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
		return
	}

	ok, err := VerifySecondFactor(ctx, h.db, userID, req.Code)
	if err != nil {
		slog.Error("could not check a second factor", "user_id", userID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "login service unavailable")
		return
	}
	if !ok {
		h.recordLoginFailure(ctx, userID)
		audit.Record(ctx, audit.NoWorkspace, audit.Anonymous, "auth.second_factor_failed", "user",
			map[string]any{"user_id": userID})
		telemetry.RecordLogin(telemetry.LoginPassword, false)
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "that code is not right",
			"code":  SecondFactorInvalid,
		})
		return
	}

	// Spent once, after the code: a challenge whose code was right cannot be
	// finished a second time by whoever else saw the token.
	tag, err := h.db.Exec(ctx,
		`UPDATE registry.login_challenges SET consumed_at = NOW()
		  WHERE token_hash = $1 AND consumed_at IS NULL`, digest)
	if err != nil || tag.RowsAffected() != 1 {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{
			"error": "the sign-in has expired; enter the password again",
			"code":  LoginChallengeExpired,
		})
		return
	}
	h.finishPasswordLogin(w, r, userID, name, email)
}

// SweepLoginChallenges drops challenges nobody finished. An expired one cannot
// be redeemed; this only keeps the table from growing.
func SweepLoginChallenges(ctx context.Context, db *pgxpool.Pool) {
	if _, err := db.Exec(nexus.WithoutWorkspace(ctx),
		`DELETE FROM registry.login_challenges WHERE expires_at < NOW()`); err != nil {
		slog.Warn("could not sweep expired login challenges", "error", err)
	}
}
