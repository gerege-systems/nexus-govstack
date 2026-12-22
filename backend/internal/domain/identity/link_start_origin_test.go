/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Starting a provider link is a GET that ends with a new way into the account.
 * It is answered only when a page of this deployment asked for it; without a
 * database, because the refusal comes before anything is read.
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

// linkStart asks handler to start a link the way a signed-in browser would,
// with the given request headers, and answers the link_error it was sent back
// with ("" when there was none) and whether a cookie was set.
func linkStart(t *testing.T, handler http.HandlerFunc, path string, headers map[string]string) (reason string, cookies int) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://nexus.example"+path, nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "a-session"})
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("a link start answers with a redirect, got %d", rec.Code)
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("the redirect: %v", err)
	}
	return location.Query().Get("link_error"), len(rec.Result().Cookies())
}

func TestALinkStartNoPageOfOursAskedForIsRefused(t *testing.T) {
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
	refused := map[string]map[string]string{
		"a link on another site":              {"Sec-Fetch-Site": "cross-site", "Referer": "https://elsewhere.example/"},
		"an address opened with no page":      {"Sec-Fetch-Site": "none"},
		"no evidence at all":                  {},
		"another product on the same site":    {"Sec-Fetch-Site": "same-site", "Referer": "https://other.example/"},
		"an old browser, from somewhere else": {"Referer": "https://elsewhere.example/page"},
	}
	for name, start := range starts {
		for reason, headers := range refused {
			t.Run(name+"/"+reason, func(t *testing.T) {
				got, cookies := linkStart(t, start.handler, start.path, headers)
				if got != linkNotAskedFor {
					t.Fatalf("link_error = %q, want %q", got, linkNotAskedFor)
				}
				if cookies != 0 {
					t.Fatalf("a refused link start set %d cookie(s): the flow must not begin", cookies)
				}
			})
		}
	}
}

// A page of ours gets past the check. This deployment has no Google client, so
// what answers is the next refusal in line — which is the point: the request
// was let through to it.
func TestALinkStartFromOurOwnPagePassesTheCheck(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example")
	h := &Handlers{}
	for name, headers := range map[string]map[string]string{
		"the browser says same-origin":          {"Sec-Fetch-Site": "same-origin"},
		"an old browser, from our own page":     {"Referer": "https://nexus.example/profile"},
		"same-site, from an origin on the list": {"Sec-Fetch-Site": "same-site", "Referer": "https://nexus.example/profile"},
	} {
		t.Run(name, func(t *testing.T) {
			got, _ := linkStart(t, h.HandleGoogleLinkStart, "/api/v1/auth/google/link", headers)
			if got != "google_not_configured" {
				t.Fatalf("link_error = %q, want the request to reach the next check (google_not_configured)", got)
			}
		})
	}
}
