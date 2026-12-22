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
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A person sees the applications they let in, in the workspace they are in,
// and taking one back ends the access the application had: its consent and
// every token it holds in their name there — not anybody else's, and not the
// same person's grant in another workspace.
func TestAPersonTakesAnApplicationsAccessBack(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	here, there := makeWorkspace(t, pool), makeWorkspace(t, pool)
	person := func() string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name)
			VALUES ('grant-'||$1||'@example.com', 'x', 'Grant') RETURNING id::text`, NewIdentifier(8)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, id) })
		return id
	}
	me, other := person(), person()
	store := NewStore(pool)
	client, err := store.CreateClient(ctx, &Client{
		WorkspaceID: here, ClientID: "app_grant_" + NewIdentifier(8), ClientName: "Calendar",
		ClientType: clientTypeConfidential, RedirectURIs: []string{"https://client.test/cb"},
		GrantTypes: SupportedGrantTypes, Scopes: []string{"openid", "email"},
	}, HashSecret("sec_"+NewIdentifier(48)), me)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []struct{ workspace, user string }{{here, me}, {there, me}, {here, other}} {
		if err := store.SaveConsent(ctx, g.workspace, g.user, client.ClientID, []string{"openid", "email"}); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO workspace.oauth2_tokens (token_hash, token_type, client_id, workspace_id, user_id, expires_at)
			VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'refresh', $1, $2, $3, $4)`,
			client.ClientID, g.workspace, g.user, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	// The code under test runs as a request would: the workspace role, bound
	// to the person and the workspace they are in.
	app := NewStore(testutil.AppPool(t))
	in := testutil.WorkspaceContext(here, me)
	grants, err := app.Grants(in, here, me)
	if err != nil || len(grants) != 1 || grants[0].Name != "Calendar" || len(grants[0].Scopes) != 2 {
		t.Fatalf("the person's grants here: %+v, %v", grants, err)
	}
	if err := app.Withdraw(in, here, me, client.ClientID); err != nil {
		t.Fatal(err)
	}
	if err := app.Withdraw(in, here, me, client.ClientID); !errors.Is(err, ErrNotFound) {
		t.Errorf("withdrawing twice: %v", err)
	}
	live := func(workspace, user string) (consents, tokens int) {
		_ = pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM workspace.oauth2_consents WHERE workspace_id = $1 AND user_id = $2 AND client_id = $3),
			(SELECT count(*) FROM workspace.oauth2_tokens WHERE workspace_id = $1 AND user_id = $2 AND client_id = $3 AND revoked_at IS NULL)`,
			workspace, user, client.ClientID).Scan(&consents, &tokens)
		return
	}
	if c, tk := live(here, me); c != 0 || tk != 0 {
		t.Errorf("after withdrawing, the application still has %d consents and %d tokens", c, tk)
	}
	if c, tk := live(there, me); c != 1 || tk != 1 {
		t.Errorf("the same person's grant in another workspace went too: %d, %d", c, tk)
	}
	if c, tk := live(here, other); c != 1 || tk != 1 {
		t.Errorf("somebody else's grant went too: %d, %d", c, tk)
	}
}
