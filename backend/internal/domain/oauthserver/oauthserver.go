/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package ssoprovider implements the platform's OAuth2 Authorization Server and
 * OpenID Connect Provider.
 *
 * Supported today, and advertised in the discovery document only because it is
 * supported: authorization_code with mandatory PKCE, refresh_token with
 * rotation and replay detection, and client_credentials for machine callers.
 * Access tokens are opaque and validated at /oauth2/introspect; id_tokens are
 * RS256 JWTs verifiable against /.well-known/jwks.json.
 */

package oauthserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Lifetimes. Access tokens are short because they cannot be revoked mid-flight
// by a resource server that caches introspection results; refresh tokens carry
// the long-lived grant and rotate on every use.
const (
	accessTokenTTL  = 1 * time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour
	authCodeTTL     = 5 * time.Minute
)

// ErrInvalidClient covers every client authentication failure. Callers must not
// distinguish "unknown client" from "wrong secret", or the endpoint becomes a
// client_id oracle.
var ErrInvalidClient = errors.New("invalid_client")

// SSOProvider is the authorization server.
type SSOProvider struct {
	store  *Store
	issuer string

	// sessions resolves the platform session behind a browser hitting the
	// authorization endpoint. Wired by AttachSessions after construction,
	// because the session store and the provider are both built by the Server.
	sessions SessionResolver

	// endSessions ends that session when a relying party sends the browser to
	// the logout endpoint. See AttachSessionEnder.
	endSessions SessionEnder

	// installs answers whether the signing-in user's workspace has installed the
	// app a client belongs to. Nil means nothing is gated. See InstallGate.
	installs InstallGate

	keyMu sync.RWMutex
	key   *signingKey
	// keyLoaded is when key was read. The cache expires after keyCacheTTL so a
	// rotation made elsewhere reaches this process without a restart.
	keyLoaded time.Time
	// keyRetryAt is when a failed load may be tried again. Without it a
	// database outage turned every mint into another query, each one queued
	// behind the last.
	keyRetryAt time.Time
	// keyLoading is set while one goroutine is reading the key, so the others
	// keep signing with the cached key instead of joining the query.
	keyLoading bool
	// loadKey and now are the database read and the clock, replaceable in
	// tests. Nil means store.ActiveSigningKey and time.Now.
	loadKey func(context.Context) (*signingKey, error)
	now     func() time.Time
}

// keyRetryBackoff is how long a failed signing-key load is not retried.
const keyRetryBackoff = 30 * time.Second

// keyLoadTimeout bounds one signing-key load, independent of any request.
const keyLoadTimeout = 5 * time.Second

// NewSSOProvider builds the provider over a database. The previous constructor
// took no arguments and kept clients and tokens in Go maps, which meant every
// deploy silently deregistered every integration.
func NewSSOProvider(db *pgxpool.Pool) *SSOProvider {
	issuer := config.SelfOrigin()
	if issuer == "http://localhost:8080" {
		slog.Warn("SSO_ISSUER is not set; falling back to localhost, which no external client can reach",
			"issuer", issuer)
	}

	return &SSOProvider{store: NewStore(db), issuer: issuer}
}

// Issuer is the origin this provider names itself by in tokens and discovery.
func (s *SSOProvider) Issuer() string { return s.issuer }

// Store exposes persistence to the developer portal module, which manages
// clients on a workspace's behalf.
func (s *SSOProvider) Store() *Store { return s.store }

// signingKey returns the active key, cached for keyCacheTTL.
//
// The database is never read under the exclusive lock: a slow or unreachable
// database would otherwise stall every token mint in the process behind one
// query. One goroutine loads at a time; the rest keep the cached key. A failed
// load is retried after keyRetryBackoff, and meanwhile a key that was good a
// moment ago still signs — only a process that never loaded one fails.
func (s *SSOProvider) signingKey(ctx context.Context) (*signingKey, error) {
	now := s.clock()

	// The common case, a fresh key, takes only the read lock.
	s.keyMu.RLock()
	if s.key != nil && now.Sub(s.keyLoaded) < keyCacheTTL {
		key := s.key
		s.keyMu.RUnlock()
		return key, nil
	}
	s.keyMu.RUnlock()

	s.keyMu.Lock()
	cached := s.key
	switch {
	case cached != nil && now.Sub(s.keyLoaded) < keyCacheTTL:
		s.keyMu.Unlock()
		return cached, nil
	case cached != nil && (s.keyLoading || now.Before(s.keyRetryAt)):
		s.keyMu.Unlock()
		return cached, nil
	case cached == nil && now.Before(s.keyRetryAt):
		s.keyMu.Unlock()
		return nil, errSigningKeyUnavailable
	}
	s.keyLoading = true
	s.keyMu.Unlock()

	load := s.loadKey
	if load == nil {
		load = s.store.ActiveSigningKey
	}
	// Detached from the request: the load serves every waiter, and one caller
	// giving up must not become the whole process backing off with no key.
	// And on the platform path: registry.oauth2_signing_keys is the login
	// role's alone (00116), and a launch (MintLaunchToken) asks from behind the
	// session middleware, bound to a workspace.
	loadCtx, cancel := context.WithTimeout(nexus.WithoutWorkspace(context.WithoutCancel(ctx)), keyLoadTimeout)
	key, err := load(loadCtx)
	cancel()

	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	s.keyLoading = false
	if err != nil {
		// A cancellation says nothing about the database; only a real failure
		// earns the backoff.
		if !errors.Is(err, context.Canceled) {
			s.keyRetryAt = s.clock().Add(keyRetryBackoff)
		}
		if s.key != nil {
			slog.Warn("could not refresh the OIDC signing key; keeping the cached one", "error", err)
			return s.key, nil
		}
		return nil, fmt.Errorf("load the OIDC signing key: %w", err)
	}
	s.key, s.keyLoaded, s.keyRetryAt = key, s.clock(), time.Time{}
	return key, nil
}

// errSigningKeyUnavailable is a load inside its backoff with no key to fall
// back on.
var errSigningKeyUnavailable = errors.New("the OIDC signing key is unavailable; retrying shortly")

func (s *SSOProvider) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// StartJanitor sweeps spent codes and dead tokens until ctx is cancelled, and
// the assistants' registrations nobody ever used (connector_sweep.go).
// Without it the tables grow without bound, which is the durable version of the
// unbounded token map this provider used to keep in memory.
func (s *SSOProvider) StartJanitor(ctx context.Context, every time.Duration) {
	async.Every(ctx, "oauth2-janitor", every, func(ctx context.Context) error {
		sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		removed, err := s.store.DeleteExpired(sweepCtx)
		if err != nil {
			slog.Warn("oauth2 janitor sweep failed", "error", err)
			return err
		}
		if removed > 0 {
			slog.Info("oauth2 janitor reclaimed expired rows", "rows", removed)
		}
		// In the same bounded pass: the registration endpoint is open, and
		// what it wrote and nobody used is this janitor's to take away too.
		unused, err := s.store.DeleteUnusedConnectors(sweepCtx, ConnectorUnusedRetention)
		if err != nil {
			slog.Warn("oauth2 janitor could not remove unused assistant registrations", "error", err)
			return err
		}
		if unused > 0 {
			slog.Info("oauth2 janitor removed assistant registrations nobody used",
				"clients", unused, "unused_for", ConnectorUnusedRetention.String())
		}
		return nil
	})
}

// NewIdentifier returns n hex characters of crypto/rand output, for callers
// outside the package that need to mint a client_id or a secret.
func NewIdentifier(n int) string { return generateRandomString(n) }

// HashSecret digests a client secret the way the store expects to find it.
// Exported so the developer portal can hand over a hash and never a secret.
func HashSecret(secret string) string { return secrethash.Hex(secret) }

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, status, map[string]string{"error": code, "error_description": description})
}

// generateRandomString returns n hex characters of crypto/rand output.
//
// The original implementation drew n bytes and then truncated the 2n-character
// hex string back to n, silently halving the entropy of every secret it made.
func generateRandomString(n int) string {
	if n <= 0 {
		return ""
	}
	b := make([]byte, (n+1)/2)
	_, _ = rand.Read(b) // cannot fail since Go 1.24: it crashes rather than return predictable bytes
	return hex.EncodeToString(b)[:n]
}
