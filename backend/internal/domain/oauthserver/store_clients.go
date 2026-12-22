/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/jackc/pgx/v5"
)

const clientColumns = `id, COALESCE(workspace_id::text, ''), client_id, client_name, client_uri, logo_uri,
	client_type, redirect_uris, grant_types, scopes, post_logout_redirect_uris, disabled,
	created_at, updated_at, secret_rotated_at, last_used_at`

func scanClient(row pgx.Row) (*Client, error) {
	var c Client
	err := row.Scan(&c.ID, &c.WorkspaceID, &c.ClientID, &c.ClientName, &c.ClientURI, &c.LogoURI,
		&c.ClientType, &c.RedirectURIs, &c.GrantTypes, &c.Scopes, &c.PostLogoutRedirectURIs, &c.Disabled,
		&c.CreatedAt, &c.UpdatedAt, &c.SecretRotatedAt, &c.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// CreateClient inserts a client. secretHash is empty for public clients.
func (s *Store) CreateClient(ctx context.Context, c *Client, secretHash, createdBy string) (*Client, error) {
	var hash, creator *string
	if secretHash != "" {
		hash = &secretHash
	}
	if createdBy != "" {
		creator = &createdBy
	}
	row := s.db.QueryRow(ctx, `
		INSERT INTO workspace.oauth2_clients
			(workspace_id, client_id, client_secret_hash, client_name, client_uri, logo_uri,
			 client_type, redirect_uris, grant_types, scopes, post_logout_redirect_uris, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING `+clientColumns,
		c.WorkspaceID, c.ClientID, hash, c.ClientName, c.ClientURI, c.LogoURI,
		c.ClientType, list(c.RedirectURIs), list(c.GrantTypes), list(c.Scopes),
		list(c.PostLogoutRedirectURIs), creator)
	return scanClient(row)
}

// GetClient resolves a client by its OAuth2 identifier, across workspaces: the
// token endpoint has to find it before any workspace context exists.
func (s *Store) GetClient(ctx context.Context, clientID string) (*Client, error) {
	return scanClient(s.db.QueryRow(ctx,
		`SELECT `+clientColumns+` FROM workspace.oauth2_clients WHERE client_id = $1`, clientID))
}

// GetWorkspaceClient resolves a client that the given workspace owns. Every developer
// portal read and write goes through this, so one workspace cannot name another
// workspace's client_id and act on it.
func (s *Store) GetWorkspaceClient(ctx context.Context, workspaceID, clientID string) (*Client, error) {
	return scanClient(s.db.QueryRow(ctx,
		`SELECT `+clientColumns+` FROM workspace.oauth2_clients WHERE workspace_id = $1 AND client_id = $2`,
		workspaceID, clientID))
}

// maxListedClients bounds the portal's per-workspace client lists. A workspace
// with more registered applications than this has a different problem; the
// bound is there so the answer to one request is never the whole table.
const maxListedClients = 500

// ListClients returns one workspace's clients, newest first.
func (s *Store) ListClients(ctx context.Context, workspaceID string) ([]*Client, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+clientColumns+` FROM workspace.oauth2_clients WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT $2`,
		workspaceID, maxListedClients)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Client, error) { return scanClient(row) })
}

// UpdateClient applies the editable fields of a workspace's client.
func (s *Store) UpdateClient(ctx context.Context, workspaceID string, c *Client) (*Client, error) {
	return scanClient(s.db.QueryRow(ctx, `
		UPDATE workspace.oauth2_clients
		   SET client_name = $3, client_uri = $4, logo_uri = $5,
		       redirect_uris = $6, grant_types = $7, scopes = $8,
		       post_logout_redirect_uris = $9, disabled = $10, updated_at = NOW()
		 WHERE workspace_id = $1 AND client_id = $2
		RETURNING `+clientColumns,
		workspaceID, c.ClientID, c.ClientName, c.ClientURI, c.LogoURI,
		list(c.RedirectURIs), list(c.GrantTypes), list(c.Scopes),
		list(c.PostLogoutRedirectURIs), c.Disabled))
}

// list turns a nil slice into an empty one.
//
// A nil Go slice is sent as SQL NULL, and every array column here is NOT NULL
// with an empty-array default — so a client registered without post-logout
// addresses, which is most of them, failed the insert outright. The default
// only applies when the column is left out of the statement, and these are
// listed explicitly.
func list(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// RotateClientSecret replaces the stored digest and stamps the rotation.
func (s *Store) RotateClientSecret(ctx context.Context, workspaceID, clientID, secretHash string) error {
	tag, err := s.db.Exec(ctx, `
		UPDATE workspace.oauth2_clients
		   SET client_secret_hash = $3, secret_rotated_at = NOW(), updated_at = NOW()
		 WHERE workspace_id = $1 AND client_id = $2 AND client_type = 'confidential'`,
		workspaceID, clientID, secretHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteClient removes a client. Codes, tokens and consents cascade with it, so
// deleting a compromised integration cuts off everything it ever issued.
func (s *Store) DeleteClient(ctx context.Context, workspaceID, clientID string) error {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM workspace.oauth2_clients WHERE workspace_id = $1 AND client_id = $2`, workspaceID, clientID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// VerifyClientSecret reports whether the presented secret matches the stored
// digest. Both the unknown-client and the wrong-secret paths return the same
// error, so the endpoint cannot be used to enumerate client_ids.
func (s *Store) VerifyClientSecret(ctx context.Context, clientID, secret string) (*Client, error) {
	var stored *string
	err := s.db.QueryRow(ctx,
		`SELECT client_secret_hash FROM workspace.oauth2_clients WHERE client_id = $1 AND NOT disabled`,
		clientID).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidClient
	}
	if err != nil {
		return nil, err
	}
	if !secretMatches(stored, secret) {
		return nil, ErrInvalidClient
	}
	return s.GetClient(ctx, clientID)
}

// secretMatches compares the presented secret's digest with the stored one in
// constant time. `!=` on two strings returns at the first differing byte, and
// the token endpoint is reachable by anyone who knows a client_id — which the
// authorization URL of every integration prints.
func secretMatches(stored *string, secret string) bool {
	if stored == nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(*stored), []byte(secrethash.Hex(secret))) == 1
}

// TouchClient records that a client just exchanged a token; the portal shows it
// so an integrator can spot a credential nobody uses any more.
//
// A failure does not fail the exchange — the token is already earned — but it
// is logged: a column that silently stops moving is how the portal ends up
// telling somebody a live credential is unused and safe to delete.
func (s *Store) TouchClient(ctx context.Context, clientID string) {
	if _, err := s.db.Exec(ctx, `UPDATE workspace.oauth2_clients SET last_used_at = NOW() WHERE client_id = $1`, clientID); err != nil {
		slog.Warn("could not record the OAuth2 client's last use", "client_id", clientID, "error", err)
	}
}
