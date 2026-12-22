/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package totp is the time-based one-time password a person's second factor
// asks for.
//
// RFC 6238, SHA-1, six digits, thirty-second steps — what every authenticator
// application on a phone already does. What is stored per account (the sealed
// secret, the last step spent) belongs to each plane's own table; this package
// holds only the arithmetic and the seal, so the two planes cannot disagree on
// either.
package totp

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"

	"github.com/pquerna/otp"
	pqtotp "github.com/pquerna/otp/totp"
)

const (
	// Period is the length of one code, in seconds. Exported so a screen's
	// test can produce the code its second factor would.
	Period = 30
	// skew accepts the neighbouring step on either side, which covers a phone
	// whose clock is off by a few seconds. One step, not two: every step of
	// tolerance widens the window an intercepted code stays usable in.
	skew = 1
)

// NewSecret returns a fresh base32 secret and the otpauth:// URI that enrols
// it under issuer, for account.
//
// The URI is what a QR code encodes, and it carries the secret in the clear —
// so it is shown exactly once, at enrolment, and never stored anywhere but the
// account's own row.
func NewSecret(issuer, account string) (secret, uri string, err error) {
	// 20 bytes is the SHA-1 block size and what RFC 4226 §4 recommends.
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate a TOTP secret: %w", err)
	}
	secret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	return secret, otpauthURI(issuer, account, secret), nil
}

// otpauthURI renders the enrolment URI by hand rather than through
// otp.Key.URL(), so that the issuer and account label are escaped once, here,
// and an e-mail address containing a character the format cares about cannot
// produce a URI an authenticator reads as a different account.
func otpauthURI(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	query := url.Values{
		"secret": {secret},
		"issuer": {issuer},
		"period": {fmt.Sprint(Period)},
		"digits": {"6"},
	}
	// url.Values.Encode writes a space as `+`, which is legal in a query string
	// and which authenticator applications print literally: the phone showed
	// "Gerege+Nexus+Control+Plane". Percent-encoding is what they render as a
	// space. The replacement cannot corrupt anything, because Encode has
	// already written any literal `+` in the issuer as %2B.
	return "otpauth://totp/" + label + "?" + strings.ReplaceAll(query.Encode(), "+", "%20")
}

// Verify checks a code at a moment and returns the time step it was issued for.
//
// The step is the replay defence: a code stays valid for thirty seconds, which
// is thirty seconds in which somebody who watched it typed can type it again.
// The caller stores the step and refuses anything that is not strictly later,
// so a code works once.
func Verify(secret, code string, at time.Time) (step int64, ok bool) {
	code = strings.TrimSpace(code)
	if secret == "" || code == "" {
		return 0, false
	}
	// Which step the code actually belongs to has to be found by asking, since
	// the library answers only yes or no. The candidates are the accepted
	// window, oldest first, so a code that matches more than one step (which
	// cannot happen with a real secret, but must not become a way to replay a
	// code as a later step) is recorded as the earliest it could be.
	for offset := -int64(skew); offset <= int64(skew); offset++ {
		candidate := at.Add(time.Duration(offset) * Period * time.Second)
		valid, err := pqtotp.ValidateCustom(code, secret, candidate, pqtotp.ValidateOpts{
			Period:    Period,
			Skew:      0,
			Digits:    otp.DigitsSix,
			Algorithm: otp.AlgorithmSHA1,
		})
		if err == nil && valid {
			return candidate.Unix() / Period, true
		}
	}
	return 0, false
}

// The secret at rest.
//
// A database backup would otherwise be every account's second factor, in the
// clear: the password hashes beside it are slow to reverse, the base32 secret
// is not reversed at all — it is simply used. So the column holds the secret
// sealed with the platform's credential key (security.Seal,
// INTEGRATION_ENCRYPTION_KEY), marked with a prefix no base32 secret can
// contain.
//
// Without a key: production refuses to enrol, the way every other sealed
// credential refuses to be saved (security.ErrNoEncryptionKey) — a stored
// second factor in the clear is worse than an enrolment that did not happen.
// Development and tests store it as before, with a warning, so a laptop
// without the variable still works.
const SealedPrefix = "sealed:v1:"

// Seal is what goes into a secret column.
func Seal(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	if !security.EncryptionConfigured() {
		if config.IsProduction() {
			return "", fmt.Errorf("seal the TOTP secret: %w", security.ErrNoEncryptionKey)
		}
		slog.Warn("storing a TOTP secret unsealed (no encryption key; development only)",
			"env", security.EncryptionKeyEnv)
		return secret, nil
	}
	sealed, err := security.Seal([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("seal the TOTP secret: %w", err)
	}
	return SealedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Open reverses Seal. legacy is true for a row still holding the plaintext,
// which the caller may re-seal.
func Open(stored string) (secret string, legacy bool, err error) {
	if !strings.HasPrefix(stored, SealedPrefix) {
		return stored, stored != "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, SealedPrefix))
	if err != nil {
		return "", false, fmt.Errorf("decode the sealed TOTP secret: %w", err)
	}
	plain, err := security.Open(raw)
	if err != nil {
		return "", false, fmt.Errorf("open the sealed TOTP secret: %w", err)
	}
	return string(plain), false, nil
}
