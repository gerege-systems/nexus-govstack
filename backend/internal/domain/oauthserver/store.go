/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned by every lookup that finds nothing, so callers never
// have to reach for pgx.ErrNoRows.
var ErrNotFound = errors.New("not found")

// Client is a registered OAuth2 relying party.
type Client struct {
	ID           string   `json:"id"`
	WorkspaceID  string   `json:"workspace_id"`
	ClientID     string   `json:"client_id"`
	ClientName   string   `json:"client_name"`
	ClientURI    string   `json:"client_uri,omitempty"`
	LogoURI      string   `json:"logo_uri,omitempty"`
	ClientType   string   `json:"client_type"`
	RedirectURIs []string `json:"redirect_uris"`
	GrantTypes   []string `json:"grant_types"`
	Scopes       []string `json:"scopes"`
	Disabled     bool     `json:"disabled"`
	// PostLogoutRedirectURIs is where this client may send somebody after
	// signing them out here. It is matched exactly, like RedirectURIs, and for
	// the same reason: an unchecked return address turns the logout endpoint
	// into an open redirector.
	PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris"`

	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	SecretRotatedAt *time.Time `json:"secret_rotated_at,omitempty"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`

	// Secret carries the plaintext client secret exactly once — in the
	// response to the call that created or rotated it. It is never read back
	// out of the database, because only its digest is stored.
	Secret string `json:"client_secret,omitempty"`
}

// IsPublic reports whether the client authenticates with PKCE alone.
func (c *Client) IsPublic() bool { return c.ClientType == clientTypePublic }

const (
	clientTypeConfidential = "confidential"
	clientTypePublic       = "public"
)

// AuthCode is an issued authorization code, bound to its PKCE challenge.
type AuthCode struct {
	CodeHash            string
	ClientID            string
	WorkspaceID         string
	UserID              string
	RedirectURI         string
	Scopes              []string
	CodeChallenge       string
	CodeChallengeMethod string
	Nonce               string
	ExpiresAt           time.Time
	// AuthTime is when the person behind the code actually authenticated —
	// their platform session's created_at — carried into the id_token's
	// auth_time. Nil when the session could not say.
	AuthTime *time.Time
}

// Token is an access or refresh token as stored — by digest, never in the clear.
type Token struct {
	ID           string
	TokenHash    string
	TokenType    string
	ClientID     string
	WorkspaceID  string
	UserID       *string
	Scopes       []string
	ParentID     *string
	AuthCodeHash *string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
	// AuthTime is inherited from the code, and through refresh rotation from
	// the parent, so a refreshed id_token keeps the original authentication time.
	AuthTime *time.Time
}

const (
	tokenTypeAccess  = "access"
	tokenTypeRefresh = "refresh"
)

// Store is the Postgres persistence layer for the provider.
//
// It replaces the two Go maps the provider used to keep on its struct. Those
// maps meant a client registered through the developer portal disappeared at
// the next deploy, that tokens survived no restart, and that expired entries
// were never reclaimed — the token map only ever grew.
type Store struct {
	db *pgxpool.Pool
}

func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// SessionAuthenticatedAt is when the platform session behind token was
// created, which is when its holder last authenticated. Nil when no live
// session matches.
func (s *Store) SessionAuthenticatedAt(ctx context.Context, sessionToken string) (*time.Time, error) {
	var at time.Time
	err := s.db.QueryRow(ctx, `
		SELECT created_at FROM workspace.sessions
		 WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`,
		auth.HashSessionToken(sessionToken)).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read session authentication time: %w", err)
	}
	return &at, nil
}

// UserIsActive reports whether the account a grant belongs to still exists and
// is active. A missing account answers false rather than ErrNotFound: to the
// token endpoint the two mean the same thing.
func (s *Store) UserIsActive(ctx context.Context, userID, workspaceID string) (bool, error) {
	var active bool
	// The account, and its membership of the workspace the grant was issued
	// in: a member switched off there (directory.SetActive) no longer acts
	// in it through an app either.
	err := s.db.QueryRow(ctx,
		`SELECT u.active AND NOT EXISTS (
		          SELECT 1 FROM workspace.members m
		           WHERE m.user_id = u.id AND m.workspace_id::text = $2 AND NOT m.active)
		   FROM registry.users u WHERE u.id = $1`, userID, workspaceID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the account behind a grant: %w", err)
	}
	return active, nil
}
