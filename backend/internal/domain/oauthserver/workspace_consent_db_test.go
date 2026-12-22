/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

// An administrator's consent covers every member of their workspace and no
// other: it stands beside a person's own grant without becoming part of it, so
// taking it back leaves the person's own grant, and ends the tokens the
// application held in that workspace.
func TestAWorkspacesConsentCoversItsMembersAndNobodyElse(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	team, other := makeWorkspace(t, pool), makeWorkspace(t, pool)
	var admin, member string
	for _, id := range []*string{&admin, &member} {
		if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name)
			VALUES ('wc-'||$1||'@example.com', 'x', 'WC') RETURNING id::text`, NewIdentifier(8)).Scan(id); err != nil {
			t.Fatal(err)
		}
		uid := *id
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, uid) })
	}
	client, err := NewStore(pool).CreateClient(ctx, &Client{
		WorkspaceID: team, ClientID: "app_wc_" + NewIdentifier(8), ClientName: "Payroll",
		ClientType: clientTypeConfidential, RedirectURIs: []string{"https://client.test/cb"},
		GrantTypes: SupportedGrantTypes, Scopes: []string{"openid", "email", "phone"},
	}, HashSecret("sec_"+NewIdentifier(48)), admin)
	if err != nil {
		t.Fatal(err)
	}

	app := NewStore(testutil.AppPool(t))
	asAdmin := testutil.WorkspaceContext(team, admin)
	if err := app.ConsentForWorkspace(asAdmin, team, client.ClientID, admin, []string{"openid", "email"}); err != nil {
		t.Fatal(err)
	}
	// The member has a narrower grant of their own, for phone.
	asMember := testutil.WorkspaceContext(team, member)
	if err := app.SaveConsent(asMember, team, member, client.ClientID, []string{"phone"}); err != nil {
		t.Fatal(err)
	}
	personal, effective, err := app.Granted(asMember, team, member, client.ClientID)
	if err != nil || !slices.Equal(personal, []string{"phone"}) || !isSubset([]string{"openid", "email", "phone"}, effective) {
		t.Fatalf("the member's grant: personal %v, effective %v, %v", personal, effective, err)
	}
	// Another workspace is not covered, and cannot even see the consent.
	asOther := testutil.WorkspaceContext(other, member)
	if _, effective, err := app.Granted(asOther, other, member, client.ClientID); err != nil || len(effective) != 0 {
		t.Errorf("another workspace is covered for %v, %v", effective, err)
	}
	if list, err := app.WorkspaceConsents(asOther, other); err != nil || len(list) != 0 {
		t.Errorf("another workspace lists %v, %v", list, err)
	}
	if err := app.WithdrawForWorkspace(asOther, other, client.ClientID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace withdrew the consent: %v", err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO workspace.oauth2_tokens (token_hash, token_type, client_id, workspace_id, user_id, expires_at)
		VALUES (encode(sha256(gen_random_uuid()::text::bytea), 'hex'), 'refresh', $1, $2, $3, $4)`,
		client.ClientID, team, member, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := app.WithdrawForWorkspace(asAdmin, team, client.ClientID); err != nil {
		t.Fatal(err)
	}
	personal, effective, err = app.Granted(asMember, team, member, client.ClientID)
	if err != nil || !slices.Equal(personal, []string{"phone"}) || !slices.Equal(effective, []string{"phone"}) {
		t.Errorf("after withdrawing, the member holds personal %v, effective %v, %v", personal, effective, err)
	}
	var live int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM workspace.oauth2_tokens WHERE client_id = $1 AND revoked_at IS NULL`, client.ClientID).Scan(&live)
	if live != 0 {
		t.Errorf("%d tokens outlived the workspace's consent", live)
	}
}
