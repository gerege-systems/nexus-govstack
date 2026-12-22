/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The assistant calls an app's tools only with what the person (or their
// workspace) let in: no token before consent, one reused token after it, never
// a refresh token, and none the moment the consent is taken back.
func TestTheAssistantGetsAToolTokenOnlyForWhatWasLetIn(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	here := makeWorkspace(t, pool)
	var me string
	if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name)
		VALUES ('tool-'||$1||'@example.com', 'x', 'Tool') RETURNING id::text`, NewIdentifier(8)).Scan(&me); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, me) })
	client, err := NewStore(pool).CreateClient(ctx, &Client{
		WorkspaceID: here, ClientID: "app_tool_" + NewIdentifier(8), ClientName: "Payroll",
		ClientType: clientTypeConfidential, RedirectURIs: []string{"https://client.test/cb"},
		GrantTypes: SupportedGrantTypes, Scopes: []string{"openid", "email", "offline_access"},
	}, HashSecret("sec_"+NewIdentifier(48)), me)
	if err != nil {
		t.Fatal(err)
	}

	sso := NewSSOProvider(testutil.AppPool(t))
	in := testutil.WorkspaceContext(here, me)
	scopes := []string{"openid", "email", "offline_access"}
	if _, err := sso.ToolToken(in, here, me, client.ClientID, scopes); !errors.Is(err, ErrConsentRequired) {
		t.Fatalf("before consent: %v", err)
	}
	if err := sso.store.SaveConsent(in, here, me, client.ClientID, []string{"openid", "email"}); err != nil {
		t.Fatal(err)
	}
	first, err := sso.ToolToken(in, here, me, client.ClientID, scopes)
	if err != nil {
		t.Fatalf("after consent: %v", err)
	}
	again, _ := sso.ToolToken(in, here, me, client.ClientID, scopes)
	if again != first {
		t.Error("a second question minted a second token")
	}
	var access, refresh int
	_ = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE token_type = 'access'), count(*) FILTER (WHERE token_type = 'refresh')
		FROM workspace.oauth2_tokens WHERE client_id = $1 AND user_id = $2`, client.ClientID, me).Scan(&access, &refresh)
	if access != 1 || refresh != 0 {
		t.Errorf("tokens stored: %d access, %d refresh", access, refresh)
	}
	if err := sso.store.Withdraw(in, here, me, client.ClientID); err != nil {
		t.Fatal(err)
	}
	if _, err := sso.ToolToken(in, here, me, client.ClientID, scopes); !errors.Is(err, ErrConsentRequired) {
		t.Errorf("after the consent was taken back: %v", err)
	}
	// Let in again: a new, live token, not the one the withdrawal revoked.
	if err := sso.store.SaveConsent(in, here, me, client.ClientID, []string{"openid", "email"}); err != nil {
		t.Fatal(err)
	}
	renewed, err := sso.ToolToken(in, here, me, client.ClientID, scopes)
	if err != nil || renewed == first {
		t.Errorf("after consenting again: same token %v, %v", renewed == first, err)
	}
}
