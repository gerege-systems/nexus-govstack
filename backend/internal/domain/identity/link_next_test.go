/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A provider link returns to the page that started it (?next=), and only ever
 * to a path on this deployment. Without a database: these are the start's
 * refusals and the two helpers that build the way back.
 */

package identity

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
)

// Inputs that could leave the deployment, and so fall back to the default.
var unsafeNexts = []string{
	"",
	"//evil.example/account",
	"/\\evil.example",
	"\\\\evil.example",
	"https://evil.example/",
	"http:/evil.example",
	"javascript:alert(1)",
	"evil.example/account",
	"@evil.example",
	"/account\r\nSet-Cookie: x=y",
	"/account\x00",
	" //evil.example",
}

func TestALinkReturnsOnlyToAPathOnThisDeployment(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	for _, next := range unsafeNexts {
		if got := linkLanding(next); got != linkLandingPath {
			t.Errorf("linkLanding(%q) = %q, want %q", next, got, linkLandingPath)
		}
		if got := linkErrorURL(next, "session_expired"); got != "https://nexus.example/profile?link_error=session_expired" {
			t.Errorf("linkErrorURL(%q) = %q, want the profile", next, got)
		}
	}
	cases := map[string][2]string{
		"/account/security":          {"/account/security", "https://nexus.example/account/security?link_error=already_linked_elsewhere"},
		"/account/security?tab=sso":  {"/account/security?tab=sso", "https://nexus.example/account/security?link_error=already_linked_elsewhere&tab=sso"},
		"/account/security#linked":   {"/account/security#linked", "https://nexus.example/account/security?link_error=already_linked_elsewhere#linked"},
		"/account?link_error=forged": {"/account?link_error=forged", "https://nexus.example/account?link_error=already_linked_elsewhere"},
	}
	for next, want := range cases {
		if got := linkLanding(next); got != want[0] {
			t.Errorf("linkLanding(%q) = %q, want %q", next, got, want[0])
		}
		if got := linkErrorURL(next, "already_linked_elsewhere"); got != want[1] {
			t.Errorf("linkErrorURL(%q) = %q, want %q", next, got, want[1])
		}
	}
}

// A refused start goes back to the page it named, with the reason; a next that
// could leave the deployment is ignored and the profile gets the reason.
func TestARefusedLinkStartReturnsToTheNamedPage(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example")
	h := &Handlers{}
	starts := map[string]struct {
		handler http.HandlerFunc
		path    string
	}{
		"google": {h.HandleGoogleLinkStart, "/api/v1/auth/google/link"},
		"social": {h.socialLinkStart(federation.Social{Key: "github", Name: "GitHub"}), "/api/v1/auth/github/link"},
	}
	for name, start := range starts {
		t.Run(name, func(t *testing.T) {
			location := refusedLinkStart(t, start.handler, start.path+"?next="+url.QueryEscape("/account/security"))
			if location.Host != "nexus.example" || location.Path != "/account/security" ||
				location.Query().Get("link_error") != linkNotAskedFor {
				t.Fatalf("a refused start with a safe next went to %s", location)
			}
			for _, next := range unsafeNexts {
				location := refusedLinkStart(t, start.handler, start.path+"?next="+url.QueryEscape(next))
				if location.Host != "nexus.example" || location.Path != "/profile" ||
					location.Query().Get("link_error") != linkNotAskedFor {
					t.Fatalf("next=%q sent a refused start to %s", next, location)
				}
			}
		})
	}
}

// refusedLinkStart starts a link from another site, which is refused before
// anything is read, and answers where the browser was sent.
func refusedLinkStart(t *testing.T, handler http.HandlerFunc, target string) *url.URL {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://nexus.example"+target, nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "a-session"})
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("a link start answers with a redirect, got %d", rec.Code)
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("the redirect: %v", err)
	}
	return location
}
