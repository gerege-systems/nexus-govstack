/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
)

// The id_token signing key, at rest and over its lifetime.
//
// The private half is sealed with INTEGRATION_ENCRYPTION_KEY before it reaches
// the database (migration 00116): a backup of registry.oauth2_signing_keys used
// to be the ability to mint an id_token in this deployment's name. Rows written
// before that are plain PEM; they are accepted on read and sealed again as soon
// as a key is available, in Go, because a key in a SQL migration is a key in
// the migration history.
//
// The public half is read through registry.oauth2_signing_keys_public(), which
// never returns the private column. The developer portal lists kids on a
// tenant-bound connection, and the workspace role holds no grant on the table.

// sealedPrefix marks a sealed private key. Legacy rows start "-----BEGIN".
const sealedPrefix = "sealed:v1:"

// keyCacheTTL bounds how long a process keeps signing with the key it loaded.
// A rotation made by another process (or the CLI) reaches every replica within
// it.
const keyCacheTTL = 5 * time.Minute

// retiredKeyGrace is how long a retired key stays in the JWKS: every id_token
// it signed must have expired (accessTokenTTL), a replica that had not yet
// noticed the rotation may still have signed with it (keyCacheTTL), and a relying
// party may be holding a JWKS fetched just before (the endpoint's max-age).
const retiredKeyGrace = accessTokenTTL + keyCacheTTL + 10*time.Minute

// signingKey is the active RSA key pair plus the kid published in the JWKS.
type signingKey struct {
	KID     string
	Private *rsa.PrivateKey
}

// sealPrivateKey turns a PEM into what is stored.
//
// Without a key: production refuses, the same way every other credential in
// this codebase does (security.ErrNoEncryptionKey) — a new private key written
// in the clear is worse than a sign-in that fails loudly. A development
// database keeps working with a plain PEM and a warning.
func sealPrivateKey(privatePEM string) (string, error) {
	if !security.EncryptionConfigured() {
		if config.IsProduction() {
			return "", fmt.Errorf("seal the OIDC signing key: %w", security.ErrNoEncryptionKey)
		}
		slog.Warn("oidc signing key stored unsealed: " + security.EncryptionKeyEnv + " is not set (development only)")
		return privatePEM, nil
	}
	sealed, err := security.Seal([]byte(privatePEM))
	if err != nil {
		return "", fmt.Errorf("seal the OIDC signing key: %w", err)
	}
	return sealedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// openPrivateKey reverses sealPrivateKey and reports whether the stored value
// was a legacy plaintext PEM that should be sealed again.
func openPrivateKey(stored string) (pemText string, legacy bool, err error) {
	if !strings.HasPrefix(stored, sealedPrefix) {
		return stored, true, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, sealedPrefix))
	if err != nil {
		return "", false, errors.New("the stored OIDC signing key is not valid base64")
	}
	opened, err := security.Open(raw)
	if err != nil {
		return "", false, fmt.Errorf("open the OIDC signing key: %w", err)
	}
	return string(opened), false, nil
}

// ActiveSigningKey loads the active key, generating and storing one the first
// time. Persisting it matters twice over: a restart would otherwise invalidate
// every id_token in flight, and two replicas would publish different JWKS.
func (s *Store) ActiveSigningKey(ctx context.Context) (*signingKey, error) {
	var kid, stored string
	err := s.db.QueryRow(ctx,
		`SELECT kid, private_key_pem FROM registry.oauth2_signing_keys WHERE active LIMIT 1`).
		Scan(&kid, &stored)

	if errors.Is(err, pgx.ErrNoRows) {
		return s.generateSigningKey(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("load the active signing key: %w", err)
	}
	return s.decodeStoredKey(ctx, kid, stored)
}

// decodeStoredKey opens a stored key and, when it was still plaintext, seals
// it in place. The reseal is conditional on the value being unchanged, so two
// replicas doing it at once cannot overwrite each other's ciphertext, and its
// failure only costs another attempt at the next load.
func (s *Store) decodeStoredKey(ctx context.Context, kid, stored string) (*signingKey, error) {
	pemText, legacy, err := openPrivateKey(stored)
	if err != nil {
		return nil, err
	}
	key, err := parsePrivateKeyPEM(pemText)
	if err != nil {
		return nil, err
	}
	if legacy && security.EncryptionConfigured() {
		if err := s.resealKey(ctx, kid, stored); err != nil {
			slog.Warn("could not seal a legacy OIDC signing key", "kid", kid, "error", err)
		}
	}
	return &signingKey{KID: kid, Private: key}, nil
}

func (s *Store) resealKey(ctx context.Context, kid, legacy string) error {
	sealed, err := sealPrivateKey(legacy)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `
		UPDATE registry.oauth2_signing_keys SET private_key_pem = $3
		 WHERE kid = $1 AND private_key_pem = $2`, kid, legacy, sealed); err != nil {
		return fmt.Errorf("reseal signing key: %w", err)
	}
	return nil
}

// SealLegacySigningKeys seals every key still stored as plain PEM, retired
// ones included (their private half is never read again, so read-through would
// leave them in the clear for ever). It returns how many it sealed.
func (s *Store) SealLegacySigningKeys(ctx context.Context) (int, error) {
	if !security.EncryptionConfigured() {
		return 0, security.ErrNoEncryptionKey
	}
	rows, err := s.db.Query(ctx, `
		SELECT kid, private_key_pem FROM registry.oauth2_signing_keys
		 WHERE private_key_pem NOT LIKE 'sealed:%'`)
	if err != nil {
		return 0, fmt.Errorf("list legacy signing keys: %w", err)
	}
	type legacyKey struct{ kid, pem string }
	legacy, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (legacyKey, error) {
		var k legacyKey
		return k, row.Scan(&k.kid, &k.pem)
	})
	if err != nil {
		return 0, fmt.Errorf("list legacy signing keys: %w", err)
	}
	for _, k := range legacy {
		if err := s.resealKey(ctx, k.kid, k.pem); err != nil {
			return 0, err
		}
	}
	return len(legacy), nil
}

// newKeyMaterial generates a key pair and returns it with its stored forms.
func newKeyMaterial() (key *rsa.PrivateKey, kid, sealed, publicPEM string, err error) {
	key, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("generate signing key: %w", err)
	}
	kid = "sig-" + generateRandomString(16)
	privatePEM := string(pem.EncodeToMemory(&pem.Block{
		Type: "PRIVATE KEY", Bytes: mustMarshalPKCS8(key),
	}))
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("marshal public key: %w", err)
	}
	publicPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))
	sealed, err = sealPrivateKey(privatePEM)
	if err != nil {
		return nil, "", "", "", err
	}
	return key, kid, sealed, publicPEM, nil
}

func (s *Store) generateSigningKey(ctx context.Context) (*signingKey, error) {
	key, kid, sealed, publicPEM, err := newKeyMaterial()
	if err != nil {
		return nil, err
	}

	// A partial unique index allows one active key. If two replicas boot
	// together, one insert loses the race — it then reads the winner's key
	// rather than failing, so both end up signing with the same kid.
	_, err = s.db.Exec(ctx, `
		INSERT INTO registry.oauth2_signing_keys (kid, private_key_pem, public_key_pem)
		VALUES ($1,$2,$3)`, kid, sealed, publicPEM)
	if err != nil {
		var loadedKID, loadedStored string
		if lookupErr := s.db.QueryRow(ctx,
			`SELECT kid, private_key_pem FROM registry.oauth2_signing_keys WHERE active LIMIT 1`).
			Scan(&loadedKID, &loadedStored); lookupErr == nil {
			return s.decodeStoredKey(ctx, loadedKID, loadedStored)
		}
		return nil, fmt.Errorf("store signing key: %w", err)
	}

	return &signingKey{KID: kid, Private: key}, nil
}

// SigningKeyRotation is what RotateSigningKey did.
type SigningKeyRotation struct {
	NewKID     string   `json:"new_kid"`
	RetiredKID []string `json:"retired_kids"`
}

// RotateSigningKey makes a new key the active one and retires the previous.
//
// The retired key keeps its row and stays in the JWKS for retiredKeyGrace, so
// an id_token signed a moment before the rotation still verifies. Both
// statements share a transaction: the partial unique index on `active` would
// refuse the insert while the old key is still active, and a rotation that
// retired the old key without committing a new one would leave the provider
// generating one on its next sign-in instead.
func (s *Store) RotateSigningKey(ctx context.Context) (SigningKeyRotation, error) {
	_, kid, sealed, publicPEM, err := newKeyMaterial()
	if err != nil {
		return SigningKeyRotation{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SigningKeyRotation{}, fmt.Errorf("rotate signing key: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		UPDATE registry.oauth2_signing_keys SET active = FALSE, retired_at = clock_timestamp()
		 WHERE active RETURNING kid`)
	if err != nil {
		return SigningKeyRotation{}, fmt.Errorf("rotate signing key: retire: %w", err)
	}
	retired, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return SigningKeyRotation{}, fmt.Errorf("rotate signing key: retire: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO registry.oauth2_signing_keys (kid, private_key_pem, public_key_pem)
		VALUES ($1,$2,$3)`, kid, sealed, publicPEM); err != nil {
		return SigningKeyRotation{}, fmt.Errorf("rotate signing key: insert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SigningKeyRotation{}, fmt.Errorf("rotate signing key: commit: %w", err)
	}
	if retired == nil {
		retired = []string{}
	}
	return SigningKeyRotation{NewKID: kid, RetiredKID: retired}, nil
}

// publishedKey is one row of registry.oauth2_signing_keys_public().
type publishedKey struct {
	Info      SigningKeyInfo
	PublicPEM string
}

// maxSigningKeys caps what one read of the key list returns. A deployment
// rotates a handful of times a year; the cap is a bound, not a page size.
const maxSigningKeys = 100

func (s *Store) publishedKeys(ctx context.Context) ([]publishedKey, error) {
	rows, err := s.db.Query(ctx, `
		SELECT kid, algorithm, public_key_pem, active, created_at, retired_at
		  FROM registry.oauth2_signing_keys_public()
		 LIMIT $1`, maxSigningKeys)
	if err != nil {
		return nil, fmt.Errorf("list signing keys: %w", err)
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (publishedKey, error) {
		var k publishedKey
		err := row.Scan(&k.Info.KID, &k.Info.Algorithm, &k.PublicPEM, &k.Info.Active,
			&k.Info.CreatedAt, &k.Info.RetiredAt)
		return k, err
	})
	if err != nil {
		return nil, fmt.Errorf("list signing keys: %w", err)
	}
	return keys, nil
}

// inJWKS reports whether a key is still published: the active key, a retired
// key inside its grace period, and a key retired before retired_at was kept
// (NULL), which the JWKS always published.
func (k publishedKey) inJWKS(now time.Time) bool {
	return k.Info.Active || k.Info.RetiredAt == nil || now.Sub(*k.Info.RetiredAt) < retiredKeyGrace
}

func rsaPublicKey(publicPEM string) (*rsa.PublicKey, bool) {
	block, _ := pem.Decode([]byte(publicPEM))
	if block == nil {
		return nil, false
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, false
	}
	pub, ok := parsed.(*rsa.PublicKey)
	return pub, ok
}

// PublicKeys returns every key that should appear in the JWKS: the active one
// plus any retired key whose tokens have not all expired yet.
func (s *Store) PublicKeys(ctx context.Context) ([]map[string]any, error) {
	published, err := s.publishedKeys(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	keys := make([]map[string]any, 0, 2)
	for _, k := range published {
		if !k.inJWKS(now) {
			continue
		}
		if pub, ok := rsaPublicKey(k.PublicPEM); ok {
			keys = append(keys, publicJWK(k.Info.KID, pub))
		}
	}
	return keys, nil
}

// VerificationKeys returns the public halves by kid, for the one place this
// provider reads a token it signed itself: the id_token_hint on a logout
// request. Retired keys are included — an id_token minted before a rotation is
// still a truthful hint about who is signing out.
func (s *Store) VerificationKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	published, err := s.publishedKeys(ctx)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey, len(published))
	for _, k := range published {
		if pub, ok := rsaPublicKey(k.PublicPEM); ok {
			keys[k.Info.KID] = pub
		}
	}
	return keys, nil
}

func parsePrivateKeyPEM(data string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(data))
	if block == nil {
		return nil, errors.New("signing key is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("signing key is not RSA")
	}
	return key, nil
}

func mustMarshalPKCS8(key *rsa.PrivateKey) []byte {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		// Marshalling an RSA key we just generated cannot fail.
		panic("ssoprovider: marshal generated key: " + err.Error())
	}
	return der
}

// SigningKeyInfo describes a published key without any private material.
type SigningKeyInfo = nexus.SSOSigningKey

// SigningKeys lists the keys behind the JWKS, through the function that has no
// private column to return, so the portal cannot leak one by accident.
func (s *Store) SigningKeys(ctx context.Context) ([]SigningKeyInfo, error) {
	published, err := s.publishedKeys(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]SigningKeyInfo, 0, len(published))
	for _, k := range published {
		keys = append(keys, k.Info)
	}
	return keys, nil
}

// SealLegacySigningKeys runs the startup half of the read-through: every key
// still stored as plain PEM is sealed once INTEGRATION_ENCRYPTION_KEY is set.
// It never stops the process — a cold database is reported by /ready, and a key
// that could not be sealed now is sealed on the next start or the next load.
func (s *SSOProvider) SealLegacySigningKeys(ctx context.Context) {
	sealed, err := s.store.SealLegacySigningKeys(ctx)
	switch {
	case errors.Is(err, security.ErrNoEncryptionKey):
		if config.IsProduction() {
			slog.Error("the OIDC signing key cannot be sealed: " + security.EncryptionKeyEnv +
				" is not set; a new or rotated key will be refused until it is")
		}
	case err != nil:
		slog.Warn("could not seal legacy OIDC signing keys", "error", err)
	case sealed > 0:
		slog.Info("sealed legacy OIDC signing keys", "keys", sealed)
	}
}
