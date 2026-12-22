/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A distribution's own button lands on the Socials' rail: a first sign-in
 * waits on e-ID, the second does not, an unverified address is not kept, and
 * an identity is never moved off somebody else's account.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/domain/identity/
 */

package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func TestADistributionsButtonLandsOnTheSocialRail(t *testing.T) {
	f := newBindFixture(t)
	issuer := "club-" + uuid.NewString()
	SetSignInButtons([]nexus.SignInButton{{Key: "club", Name: "Club", Issuer: issuer, StartURL: "https://nexus.test.invalid/api/v1/auth/club/start"}})
	t.Cleanup(func() { SetSignInButtons(nil) })
	fed := f.server.AsFederatedSignIn()
	id := nexus.FederatedIdentity{Subject: "s-" + uuid.NewString(), Name: "Club person", Email: "club@identity.invalid"}

	signIn := func(id nexus.FederatedIdentity) string {
		rec := httptest.NewRecorder()
		fed.SignIn(rec, httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/club/callback", nil), "club", id, "/account/dashboard")
		f.callbackCookies = rec.Result().Cookies()
		return rec.Header().Get("Location")
	}

	if f.server.GoogleLoginEnabled() {
		t.Error("the core's Google button is still offered beside the distribution's")
	}
	if got := ownLogins(); len(got) != 1 || got[0]["key"] != "club" {
		t.Errorf("the sign-in screen offers %v, want the club button alone", got)
	}
	if got := f.server.BindingProviderName(issuer); got != "Club" {
		t.Errorf("the binding screen calls it %q, want Club", got)
	}

	token := bindingTokenFrom(t, signIn(id))
	if rec := f.completeEID(t, token); rec.Code != http.StatusOK {
		t.Fatalf("the first sign-in failed with %d: %s", rec.Code, rec.Body.String())
	}
	var owner, email string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT user_id::text, COALESCE(email,'') FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		issuer, id.Subject).Scan(&owner, &email); err != nil {
		t.Fatalf("the first sign-in linked nothing: %v", err)
	}
	if owner != f.userID {
		t.Errorf("linked to %s, want the person e-ID named (%s)", owner, f.userID)
	}
	if email != "" {
		t.Errorf("an unverified address was kept: %q", email)
	}

	landing := signIn(id)
	if strings.Contains(landing, "/login/bind") || strings.Contains(landing, "sso_error") {
		t.Fatalf("the second sign-in did not land: %s", landing)
	}
	if !strings.HasSuffix(landing, "/account/dashboard") {
		t.Errorf("landed at %s, want the next it was given", landing)
	}

	if landing := signIn(nexus.FederatedIdentity{}); !strings.Contains(landing, "sso_error=provisioning_failed") {
		t.Errorf("an identity with no subject landed at %s", landing)
	}
	rec := httptest.NewRecorder()
	fed.SignIn(rec, httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/club/callback", nil), "club", id, "//evil.invalid/x")
	if got := rec.Header().Get("Location"); strings.Contains(got, "evil.invalid") {
		t.Errorf("next was not kept inside the shell: %s", got)
	}

	// Somebody else, signed in, links the same account: refused, not moved.
	_, other := f.newSignedInUser(t)
	req := httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/club/callback", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: other})
	rec = httptest.NewRecorder()
	fed.Link(rec, req, "club", id, "/profile")
	if got := rec.Header().Get("Location"); !strings.Contains(got, "already_linked_elsewhere") {
		t.Errorf("a link of somebody else's account went to %s", got)
	}

	// A link start another site asked for is refused before anything else.
	if reason := fed.CanLink(httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/club/link", nil)); reason == "" {
		t.Error("a link start with no navigation of its own was allowed")
	}
}

func TestSignInButtonsRefuseWhatTheyCannotServe(t *testing.T) {
	t.Cleanup(func() { SetSignInButtons(nil) })
	SetSignInButtons([]nexus.SignInButton{
		{Key: "eid", Name: "x", Issuer: "a", StartURL: "/s"},
		{Key: "Bad Key", Name: "x", Issuer: "b", StartURL: "/s"},
		{Key: "noissuer", Name: "x", StartURL: "/s"},
		{Key: "ok", Name: "OK", Issuer: "c", StartURL: "/s"},
		{Key: "ok", Name: "again", Issuer: "d", StartURL: "/s"},
		{Key: "off", Name: "Off", Issuer: "e", StartURL: "/s", Enabled: func() bool { return false }},
	})
	if got := ownLogins(); len(got) != 1 || got[0]["key"] != "ok" || got[0]["name"] != "OK" || got[0]["peer"] != "true" {
		t.Errorf("offered %v, want the one usable, switched-on button", got)
	}
}

// A hidden way in is started by the distribution, not offered: the core's own
// buttons stay, the screen lists nothing of it, and it still lands on the rail
// — e-ID the first time, a session the next.
func TestAHiddenWayInKeepsTheCoresButtonsAndLandsOnTheRail(t *testing.T) {
	f := newBindFixture(t)
	issuer := "chat-" + uuid.NewString()
	SetSignInButtons([]nexus.SignInButton{{Key: "chat", Name: "Chat", Issuer: issuer, Hidden: true}})
	t.Cleanup(func() { SetSignInButtons(nil) })
	if OwnButtons() {
		t.Error("a hidden way in took the core's buttons away")
	}
	if got := ownLogins(); len(got) != 0 {
		t.Errorf("the sign-in screen offers %v, want nothing of the hidden way in", got)
	}
	fed := f.server.AsFederatedSignIn()
	id := nexus.FederatedIdentity{Subject: "s-" + uuid.NewString(), Name: "Chat person"}
	// A link forwarded to a browser that did not begin the sign-in names
	// nothing there: no binding cookie, no session.
	forwarded := httptest.NewRecorder()
	fed.SignIn(forwarded, httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/chat/sign-in", nil), "chat", id, "/account/dashboard")
	if loc := forwarded.Header().Get("Location"); strings.Contains(loc, "/login/bind") {
		t.Errorf("a hidden sign-in with no start went to %q, want a refusal", loc)
	}
	if slices.ContainsFunc(forwarded.Result().Cookies(), func(c *http.Cookie) bool {
		return (c.Name == bindingCookieName || c.Name == auth.SessionCookieName) && c.Value != ""
	}) {
		t.Error("a hidden sign-in with no start set a binding or session cookie")
	}
	signIn := func() string {
		begin := httptest.NewRecorder()
		started := id
		started.Start = fed.Begin(begin, httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/chat/start", nil), "chat")
		if started.Start == "" {
			t.Fatal("Begin gave no start for a hidden button")
		}
		req := httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/chat/sign-in", nil)
		for _, c := range begin.Result().Cookies() {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		fed.SignIn(rec, req, "chat", started, "/account/dashboard")
		f.callbackCookies = rec.Result().Cookies()
		return rec.Header().Get("Location")
	}
	token := bindingTokenFrom(t, signIn())
	if rec := f.completeEID(t, token); rec.Code != http.StatusOK {
		t.Fatalf("the first sign-in failed with %d: %s", rec.Code, rec.Body.String())
	}
	if loc := signIn(); strings.Contains(loc, "/login/bind") || !strings.HasSuffix(loc, "/account/dashboard") {
		t.Errorf("the second sign-in went to %q, want the dashboard with no e-ID", loc)
	}
	if !slices.ContainsFunc(f.callbackCookies, func(c *http.Cookie) bool { return c.Name == auth.SessionCookieName && c.Value != "" }) {
		t.Error("the second sign-in set no session")
	}
}
