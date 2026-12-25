/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Whose session may change an account's ways in: one signed in a moment ago
 * and, where the account has a factor, with one. Every way in is asked about,
 * at its start and at its finish.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/domain/identity/
 */

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	kerneleid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// setSignIn makes the fixture's session one opened by method, ago ("5 hours").
func (f *linkFixture) setSignIn(t *testing.T, method, ago string) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE workspace.sessions SET auth_method = $2, created_at = NOW() - $3::interval WHERE user_id = $1`,
		f.userID, method, ago); err != nil {
		t.Fatalf("set the session's sign-in: %v", err)
	}
}

// refusals tries every change of the account's ways in and answers the code
// each was refused with; "" is a change that was let through.
func (f *linkFixture) refusals(t *testing.T) map[string]string {
	t.Helper()
	fetched := func(handler http.HandlerFunc, body string) string {
		rec := httptest.NewRecorder()
		handler(rec, f.asUser(httptest.NewRequest(http.MethodPost, "/api/v1/me/identities", strings.NewReader(body))))
		if rec.Code != http.StatusForbidden {
			return ""
		}
		var answer struct{ Code string }
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the refusal is not JSON: %s", rec.Body.String())
		}
		return answer.Code
	}
	navigated := func(handler http.HandlerFunc) string {
		req := httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/link", nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.session})
		rec := httptest.NewRecorder()
		handler(rec, req)
		location, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		return location.Query().Get("link_error")
	}
	google := &federation.Identity{Subject: "s-" + uuid.NewString()}
	github := slices.IndexFunc(federation.Socials, func(s federation.Social) bool { return s.Key == "github" })
	social := federation.Socials[github]
	fed := f.server.AsFederatedSignIn()
	return map[string]string{
		"start linking an e-ID":  fetched(f.server.HandleLinkEIDStart, ``),
		"finish linking an e-ID": fetched(f.server.HandleLinkEID, `{"session_id":"s1","flow_token":"guess"}`),
		"unlink the e-ID":        fetched(f.server.HandleUnlinkIdentity, `{"kind":"eid","subject":"no-such"}`),
		"start linking Google":   navigated(f.server.HandleGoogleLinkStart),
		"finish linking Google": navigated(func(w http.ResponseWriter, r *http.Request) {
			f.server.linkGoogleToCurrentAccount(w, r, f.google.server.URL, google, "")
		}),
		"start linking a social account": navigated(f.server.socialLinkStart(social)),
		"finish linking a social account": navigated(func(w http.ResponseWriter, r *http.Request) {
			f.server.linkSocialToCurrentAccount(w, r, social, &federation.Identity{Subject: "s-" + uuid.NewString()}, "")
		}),
		"start linking by a distribution's button": navigated(func(w http.ResponseWriter, r *http.Request) {
			if reason := fed.CanLink(r); reason != "" {
				fed.Fail(w, r, "club", reason, true)
			}
		}),
	}
}

func newWaysInFixture(t *testing.T) *linkFixture {
	t.Helper()
	t.Setenv("ENVIRONMENT", "test") // a mock runs only in a named non-production environment
	t.Setenv("EID_MOCK_MODE", "true")
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	t.Setenv("AUTH_GITHUB_LOGIN", "true")
	t.Setenv("GITHUB_LOGIN_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_LOGIN_CLIENT_SECRET", "test-secret")
	f := newLinkFixture(t)
	f.server.eidSvc = eid.NewEIDService()
	return f
}

// A session says who signed in, not who holds it now. An old one adds no way
// in and takes none off, however it was opened.
func TestAnOldSessionChangesNoWayIn(t *testing.T) {
	f := newWaysInFixture(t)
	for _, method := range []string{"password", "eid"} {
		f.setSignIn(t, method, "5 hours")
		for change, code := range f.refusals(t) {
			if code != nexus.FreshSignInRequiredCode {
				t.Errorf("%s session: %s answered %q, want %s", method, change, code, nexus.FreshSignInRequiredCode)
			}
		}
	}
	if identities := f.server.LinkedIdentities(context.Background(), f.userID); len(identities) != 1 || identities[0].Kind != "eid" {
		t.Errorf("the ways in are %+v, want the e-ID alone", identities)
	}
}

// The account has an e-ID, and the session was opened a moment ago without it
// or any other factor: a phished password or a hijacked social account.
func TestASignInWithoutTheAccountsFactorChangesNoWayIn(t *testing.T) {
	f := newWaysInFixture(t)
	for _, method := range []string{"password", "google"} {
		f.setSignIn(t, method, "1 minute")
		for change, code := range f.refusals(t) {
			if code != secondFactorRequired {
				t.Errorf("%s session: %s answered %q, want %s", method, change, code, secondFactorRequired)
			}
		}
	}
	if identities := f.server.LinkedIdentities(context.Background(), f.userID); len(identities) != 1 || identities[0].Kind != "eid" {
		t.Errorf("the ways in are %+v, want the e-ID alone", identities)
	}
}

// An account with no factor gets its first from any fresh sign-in, one by a
// distribution's own button among them.
func TestAnAccountWithoutAFactorLinksAnEIDFromAFreshSignIn(t *testing.T) {
	f := newWaysInFixture(t)
	SetSignInButtons([]nexus.SignInButton{{Key: "club", Name: "Club", Issuer: "club-" + uuid.NewString(), Hidden: true}})
	t.Cleanup(func() { SetSignInButtons(nil) })
	for _, method := range []string{"google", "club"} {
		if _, err := f.pool.Exec(context.Background(),
			`DELETE FROM registry.user_eid_identities WHERE user_id = $1 OR user_etsi = $2`,
			f.userID, kerneleid.UserEtsi("CID-AA90010111")); err != nil {
			t.Fatal(err)
		}
		f.setSignIn(t, method, "1 minute")
		if rec := linkEIDFromProfile(t, f); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"COMPLETE"`) {
			t.Errorf("%s session: linking the first e-ID answered %d: %s", method, rec.Code, rec.Body.String())
		}
	}
}

// The session is asked about again when the provider answers: a link started
// in time and finished long after adds nothing.
func TestALinkIsCheckedAgainWhenTheProviderAnswers(t *testing.T) {
	f := newLinkFixture(t)
	authorizeURL, jar := f.press(t, f.session)
	if !strings.HasPrefix(authorizeURL, f.google.server.URL) {
		t.Fatalf("a fresh session's link went to %q, want the provider", authorizeURL)
	}
	f.setSignIn(t, "eid", "11 minutes")
	if landing := f.returnFromGoogle(t, authorizeURL, jar, f.session); !strings.HasSuffix(landing, "/profile?link_error="+nexus.FreshSignInRequiredCode) {
		t.Errorf("landed at %q, want the profile with the reason", landing)
	}
}
