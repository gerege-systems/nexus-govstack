/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A deployment that signs people in through a GovStack Identity block keeps
 * the accounts that its own e-ID sign-in opened, and what they may do.
 */

package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	kerneleid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
)

func TestTheIdentityBlockLeadsToTheAccountOfTheEID(t *testing.T) {
	t.Setenv("EID_ACCOUNT_KEY", "a key of the test")
	server, store, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	civil := fmt.Sprintf("%012d", stamp%1_000_000_000_000)

	mine, _, err := server.accounts.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{CivilID: civil, FirstName: "Иргэн", LastName: "Сорил"})
	if err != nil {
		t.Fatal(err)
	}
	forget := func(id string) {
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, id) })
	}
	forget(mine)

	cfg := federation.Config{Issuer: fmt.Sprintf("https://sso-%d.example", stamp), EID: true}
	who := func(sub, civil string) *federation.Identity {
		return &federation.Identity{Subject: sub, CivilNumber: civil,
			Claims: map[string]any{"userinfo": map[string]any{"given_name": "Иргэн", "family_name": "Сорил"}}}
	}
	for range 2 { // by the number, then by the subject
		if got, _, err := server.resolveOrProvisionSSOUser(ctx, cfg, who("a", civil)); err != nil || got != mine {
			t.Fatalf("resolved to %q (%v), want the account of the e-ID %q", got, err, mine)
		}
	}
	// Without the number nobody is guessed at, and no second account is opened.
	if got, _, err := server.resolveOrProvisionSSOUser(ctx, cfg, who("b", "")); err == nil {
		t.Fatalf("a person without a number resolved to %q", got)
	}
	// Somebody new gets the account that their e-ID leads to as well.
	other := fmt.Sprintf("%012d", (stamp+1)%1_000_000_000_000)
	opened, _, err := server.resolveOrProvisionSSOUser(ctx, cfg, who("c", other))
	if err != nil || opened == mine {
		t.Fatalf("a new person resolved to %q (%v)", opened, err)
	}
	forget(opened)
	if got, _, err := server.accounts.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{CivilID: other}); err != nil || got != opened {
		t.Errorf("their e-ID leads to %q (%v), want %q", got, err, opened)
	}
	// A private deployment still opens accounts to nobody.
	setSSOMode(t, pool, store, settings.AccessPrivate)
	if got, _, err := server.resolveOrProvisionSSOUser(ctx, cfg, who("d", fmt.Sprintf("%012d", (stamp+2)%1_000_000_000_000))); err == nil {
		t.Errorf("a private deployment opened %q", got)
	}
}

func TestASessionIsAsOldAsTheSignInAtTheProvider(t *testing.T) {
	_, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	sessions := auth.NewSessionStore(pool, 0)
	h := auth.New(auth.Deps{DB: pool, Sessions: sessions})
	var user string
	if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Citizen') RETURNING id::text`,
		fmt.Sprintf("age-%d@example.org", time.Now().UnixNano())).Scan(&user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, user) })
	token, _, err := sessions.Create(ctx, user, "", auth.MethodSSOWithEID, "", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := sessions.StandingOf(ctx, token); err != nil || !s.SecondFactor {
		t.Errorf("the e-ID behind the provider is no second factor: %+v %v", s, err)
	}
	for _, at := range []time.Time{time.Now().Add(-3 * time.Hour), time.Now().Add(time.Hour)} {
		if err := h.SignedInAt(ctx, token, at); err != nil {
			t.Fatal(err)
		}
		if _, fresh, err := sessions.SignedInWithin(ctx, token, 10*time.Minute); err != nil || fresh {
			t.Errorf("a sign-in of three hours ago counts as recent (%v)", err)
		}
	}
	weak, _, err := sessions.Create(ctx, user, "", "sso", "", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := sessions.StandingOf(ctx, weak); err != nil || s.SecondFactor {
		t.Errorf("any provider counts as a second factor: %+v %v", s, err)
	}
}

func TestSigningOutAtTheProviderEndsTheSessionHere(t *testing.T) {
	_, _, pool := ssoModeServer(t, settings.AccessPublic)
	ctx := context.Background()
	sessions := auth.NewSessionStore(pool, 0)
	h := auth.New(auth.Deps{DB: pool, Sessions: sessions})
	var user string
	stamp := fmt.Sprint(time.Now().UnixNano())
	if err := pool.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Citizen') RETURNING id::text`,
		"out-"+stamp+"@example.org").Scan(&user); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, user) })
	open := func(at string) string {
		token, _, err := sessions.Create(ctx, user, "", auth.MethodSSOWithEID, "", "127.0.0.1")
		if err == nil && at != "" {
			err = h.OpenedAtProvider(ctx, token, at)
		}
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	ended, other, local := open("s-"+stamp), open("t-"+stamp), open("")
	for want, sid := range map[int64]string{1: "s-" + stamp, 0: ""} {
		if n, err := h.EndProviderSession(ctx, sid); err != nil || n != want {
			t.Errorf("%q ended %d sessions, want %d (%v)", sid, n, want, err)
		}
	}
	for token, live := range map[string]bool{ended: false, other: true, local: true} {
		if _, err := sessions.Resolve(ctx, token); (err == nil) != live {
			t.Errorf("a session is live: %v, want %v (%v)", err == nil, live, err)
		}
	}
	// What is no word of the provider's ends nothing.
	server := federatedServer(t)
	rec := httptest.NewRecorder()
	server.HandleSSOBackchannelLogout(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 400 {
		t.Errorf("an empty request answered %d", rec.Code)
	}
}

func TestAStepThatWantsTheSignInAgainAsksTheProviderForIt(t *testing.T) {
	provider := httptest.NewServer(nil)
	defer provider.Close()
	provider.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			provider.URL, provider.URL+"/authorize", provider.URL+"/token", provider.URL+"/jwks")
	})
	h := New(Deps{SSO: federation.New(federation.Config{Issuer: provider.URL, ClientID: "nexus", RedirectURI: "https://nexus.example/api/v1/auth/sso/callback", Scopes: []string{"openid"}})})
	for path, want := range map[string]string{"/start": "", "/start?again=1": "login"} {
		rec := httptest.NewRecorder()
		h.HandleSSOStart(rec, httptest.NewRequest("GET", path, nil))
		to, err := rec.Result().Location()
		if err != nil || to.Query().Get("prompt") != want || to.Query().Get("state") == "" {
			t.Errorf("%s goes to %v (%v)", path, to, err)
		}
	}
}
