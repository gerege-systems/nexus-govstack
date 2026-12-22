/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The first administrator's setup code (admin/setup.go has the page).
 *
 * Here rather than in admin because two sides ask: the setup page's claim, and
 * the e-ID sign-in that precedes it, which may open the first account even in
 * private mode (WithFirstAdministrator) and lives in identity, which must not
 * import admin.
 *
 * The code is derived from config.SetupSecret, so every replica and every
 * restart prints the same one and nothing has to be stored. Without that secret
 * (outside production) it is drawn at random once per process.
 */
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
)

// SetupHeader carries the setup code on the setup page's e-ID poll.
const SetupHeader = "X-Nexus-Setup"

// setupCodeLen is 24 base32 characters: 120 bits, beyond guessing.
const setupCodeLen = 24

var (
	randomSetupCode     string
	randomSetupCodeOnce sync.Once
)

// SetupCode is the code the setup page asks for.
func SetupCode() string {
	secret := config.SetupSecret()
	if secret == "" {
		randomSetupCodeOnce.Do(func() {
			b := make([]byte, 16)
			_, _ = rand.Read(b)
			randomSetupCode = encodeSetupCode(b)
		})
		return randomSetupCode
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("nexus first administrator setup v1"))
	return encodeSetupCode(mac.Sum(nil))
}

func encodeSetupCode(b []byte) string {
	s := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	return s[:setupCodeLen]
}

// SetupCodeMatches compares in constant time; case and surrounding space do
// not matter, since the code is copied out of a log by hand.
func SetupCodeMatches(given string) bool {
	given = strings.ToLower(strings.TrimSpace(given))
	return given != "" && subtle.ConstantTimeCompare([]byte(given), []byte(SetupCode())) == 1
}

// SetupAdmits reports whether code is the setup code while the deployment has
// no administrator yet: then the sign-in carrying it may open an account.
func SetupAdmits(ctx context.Context, db *pgxpool.Pool, code string) bool {
	if db == nil || !SetupCodeMatches(code) {
		return false
	}
	var found bool
	err := db.QueryRow(dbguard.OnPlatformPath(ctx),
		`SELECT EXISTS (SELECT 1 FROM registry.users WHERE is_admin AND active)`).Scan(&found)
	return err == nil && !found
}
