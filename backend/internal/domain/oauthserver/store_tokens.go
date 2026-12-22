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

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/jackc/pgx/v5"
)

// SaveAuthCode stores an issued authorization code by digest, good for
// lifetime from now.
//
// The expiry is the database's clock plus the lifetime, and ac.ExpiresAt is
// not written: ConsumeAuthCode compares the column with the database's NOW(),
// and an instant computed in this process would be off by however far the two
// clocks disagree. ConsumeAuthCode reads the stored instant back.
func (s *Store) SaveAuthCode(ctx context.Context, ac *AuthCode, lifetime time.Duration) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO workspace.oauth2_authorization_codes
			(code_hash, client_id, workspace_id, user_id, redirect_uri, scopes,
			 code_challenge, code_challenge_method, nonce, expires_at, auth_time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW() + $10::interval,$11)`,
		ac.CodeHash, ac.ClientID, ac.WorkspaceID, ac.UserID, ac.RedirectURI, ac.Scopes,
		ac.CodeChallenge, ac.CodeChallengeMethod, ac.Nonce, lifetime.String(), ac.AuthTime)
	return err
}

// ErrCodeReplayed signals that a code was presented a second time. The caller
// must revoke everything already minted from it (RFC 6749 §4.1.2).
var ErrCodeReplayed = errors.New("authorization code already used")

// ConsumeAuthCode marks a code used and returns it, in one statement. The
// `consumed_at IS NULL` predicate inside the UPDATE is what makes redemption
// single-use even when two requests race: exactly one UPDATE can match.
func (s *Store) ConsumeAuthCode(ctx context.Context, codeHash string) (*AuthCode, error) {
	var ac AuthCode
	err := s.db.QueryRow(ctx, `
		UPDATE workspace.oauth2_authorization_codes
		   SET consumed_at = NOW()
		 WHERE code_hash = $1 AND consumed_at IS NULL AND expires_at > NOW()
		RETURNING code_hash, client_id, workspace_id, user_id, redirect_uri, scopes,
		          code_challenge, code_challenge_method, nonce, expires_at, auth_time`, codeHash).
		Scan(&ac.CodeHash, &ac.ClientID, &ac.WorkspaceID, &ac.UserID, &ac.RedirectURI, &ac.Scopes,
			&ac.CodeChallenge, &ac.CodeChallengeMethod, &ac.Nonce, &ac.ExpiresAt, &ac.AuthTime)

	if errors.Is(err, pgx.ErrNoRows) {
		// Either it never existed, it expired, or it was already redeemed.
		// Only the last case is an attack, and it is worth distinguishing.
		var consumed bool
		if lookupErr := s.db.QueryRow(ctx,
			`SELECT consumed_at IS NOT NULL FROM workspace.oauth2_authorization_codes WHERE code_hash = $1`,
			codeHash).Scan(&consumed); lookupErr == nil && consumed {
			return nil, ErrCodeReplayed
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ac, nil
}

// SaveToken records an issued token by digest.
func (s *Store) SaveToken(ctx context.Context, t *Token) (*Token, error) {
	if err := insertToken(ctx, s.db, t); err != nil {
		return nil, err
	}
	return t, nil
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func insertToken(ctx context.Context, q rowQuerier, t *Token) error {
	return q.QueryRow(ctx, `
		INSERT INTO workspace.oauth2_tokens
			(token_hash, token_type, client_id, workspace_id, user_id, scopes,
			 parent_id, auth_code_hash, expires_at, auth_time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING id`,
		t.TokenHash, t.TokenType, t.ClientID, t.WorkspaceID, t.UserID, t.Scopes,
		t.ParentID, t.AuthCodeHash, t.ExpiresAt, t.AuthTime).Scan(&t.ID)
}

// RotateRefreshToken retires a refresh token and stores its successors in one
// transaction, and reports whether this call was the one that retired it.
//
// Retiring first and saving afterwards in separate statements left a client
// with no valid token whenever the save failed: the old one was already
// revoked, the new one never existed. Here a failed save rolls the retirement
// back, so the client can simply try again with the token it holds.
//
// refresh may be nil when the grant does not carry offline_access any more.
// retired=false means another request retired the token first (a replay or a
// concurrent refresh); nothing is written and the caller decides what that
// means.
func (s *Store) RotateRefreshToken(ctx context.Context, oldTokenID string, access, refresh *Token) (retired bool, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("rotate refresh token: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
		 WHERE id = $1 AND token_type = 'refresh' AND revoked_at IS NULL`, oldTokenID)
	if err != nil {
		return false, fmt.Errorf("rotate refresh token: retire: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if err := insertToken(ctx, tx, access); err != nil {
		return false, fmt.Errorf("rotate refresh token: save access token: %w", err)
	}
	if refresh != nil {
		if err := insertToken(ctx, tx, refresh); err != nil {
			return false, fmt.Errorf("rotate refresh token: save refresh token: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("rotate refresh token: commit: %w", err)
	}
	return true, nil
}

// GetToken looks up a live token of the given type by its plaintext value.
func (s *Store) GetToken(ctx context.Context, token, tokenType string) (*Token, error) {
	var t Token
	err := s.db.QueryRow(ctx, `
		SELECT id, token_hash, token_type, client_id, workspace_id, user_id, scopes,
		       parent_id, auth_code_hash, expires_at, revoked_at, auth_time
		  FROM workspace.oauth2_tokens
		 WHERE token_hash = $1 AND token_type = $2`,
		secrethash.Hex(token), tokenType).
		Scan(&t.ID, &t.TokenHash, &t.TokenType, &t.ClientID, &t.WorkspaceID, &t.UserID, &t.Scopes,
			&t.ParentID, &t.AuthCodeHash, &t.ExpiresAt, &t.RevokedAt, &t.AuthTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// RevokeToken invalidates a single token, whatever its type.
func (s *Store) RevokeToken(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx,
		`UPDATE workspace.oauth2_tokens SET revoked_at = NOW() WHERE token_hash = $1 AND revoked_at IS NULL`,
		secrethash.Hex(token))
	return err
}

// RevokeFamily revokes a token and everything descended from it.
//
// Refresh rotation makes each new token a child of the one it replaced, so when
// a rotated token is presented again — the signature of a stolen token being
// replayed — this cuts off the whole lineage rather than just the copy that was
// replayed, which is the behaviour RFC 6819 §5.2.2.3 asks for.
func (s *Store) RevokeFamily(ctx context.Context, tokenID string) error {
	_, err := s.db.Exec(ctx, `
		WITH RECURSIVE family AS (
			SELECT id FROM workspace.oauth2_tokens WHERE id = $1
			UNION ALL
			SELECT t.id FROM workspace.oauth2_tokens t JOIN family f ON t.parent_id = f.id
		)
		UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
		 WHERE id IN (SELECT id FROM family) AND revoked_at IS NULL`, tokenID)
	return err
}

// RevokeByAuthCode kills every token minted from one authorization code, which
// is what a replayed code calls for.
func (s *Store) RevokeByAuthCode(ctx context.Context, codeHash string) error {
	_, err := s.db.Exec(ctx,
		`UPDATE workspace.oauth2_tokens SET revoked_at = NOW() WHERE auth_code_hash = $1 AND revoked_at IS NULL`,
		codeHash)
	return err
}

// DeleteExpired reclaims spent codes and dead tokens. Nothing did this before:
// the in-memory token map grew for the lifetime of the process.
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) {
	codes, err := s.db.Exec(ctx,
		`DELETE FROM workspace.oauth2_authorization_codes WHERE expires_at < NOW() - INTERVAL '1 hour'`)
	if err != nil {
		return 0, err
	}
	// Revoked tokens are kept for a day so that introspection can still answer
	// "inactive" rather than "never existed" for a token just pulled.
	tokens, err := s.db.Exec(ctx,
		`DELETE FROM workspace.oauth2_tokens
		  WHERE expires_at < NOW() - INTERVAL '24 hours'
		     OR (revoked_at IS NOT NULL AND revoked_at < NOW() - INTERVAL '24 hours')`)
	if err != nil {
		return codes.RowsAffected(), err
	}
	return codes.RowsAffected() + tokens.RowsAffected(), nil
}
