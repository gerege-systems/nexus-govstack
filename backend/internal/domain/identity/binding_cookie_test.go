/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The binding's cookie half, without a database: a token is nothing to a
 * browser that was not handed it.
 */

package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

func TestABindingTokenNeedsItsCookie(t *testing.T) {
	const token = "0123456789abcdef"
	if holdsBindingCookie(httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session", nil), token) {
		t.Error("a request with no cookie holds the binding")
	}
	stranger := httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session", nil)
	stranger.AddCookie(&http.Cookie{Name: bindingCookieName, Value: secrethash.Hex("another")})
	if holdsBindingCookie(stranger, token) {
		t.Error("another browser's cookie holds the binding")
	}
	// The token itself is not the cookie's value: a cookie is not a second
	// place to keep the secret.
	raw := httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session", nil)
	raw.AddCookie(&http.Cookie{Name: bindingCookieName, Value: token})
	if holdsBindingCookie(raw, token) {
		t.Error("the raw token in the cookie holds the binding")
	}
	holder := httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session", nil)
	holder.AddCookie(&http.Cookie{Name: bindingCookieName, Value: secrethash.Hex(token)})
	if !holdsBindingCookie(holder, token) {
		t.Error("the browser the binding was handed to does not hold it")
	}
	if holdsBindingCookie(holder, "") {
		t.Error("an empty token is held by anybody with a cookie")
	}
}

// Every binding endpoint answers a token without its cookie as it answers a
// token that never existed — before the table is asked, which is why this
// needs no database.
func TestABindingEndpointRefusesATokenWithoutItsCookie(t *testing.T) {
	h := &Handlers{}
	for name, call := range map[string]func(w http.ResponseWriter){
		"session": func(w http.ResponseWriter) {
			h.HandleBindingSession(w, httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session?b=tok", nil))
		},
		"consent": func(w http.ResponseWriter) {
			h.HandleBindingConsent(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/identity-binding/consent", strings.NewReader(`{"binding":"tok"}`)))
		},
		"eid/start": func(w http.ResponseWriter) {
			h.HandleBindingEIDStart(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/identity-binding/eid/start", strings.NewReader(`{"binding":"tok"}`)))
		},
		"eid/poll": func(w http.ResponseWriter) {
			h.HandleBindingEIDPoll(w, httptest.NewRequest(http.MethodPost, "/api/v1/auth/identity-binding/eid/poll", strings.NewReader(`{"binding":"tok","session_id":"s1"}`)))
		},
	} {
		w := httptest.NewRecorder()
		call(w)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s answered %d to a token without its cookie: %s", name, w.Code, w.Body.String())
		}
	}
}

func TestTheBindingCookieIsHttpOnlyAndScoped(t *testing.T) {
	w := httptest.NewRecorder()
	setBindingCookie(w, "tok")
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != bindingCookieName || cookies[0].Value != secrethash.Hex("tok") ||
		!cookies[0].HttpOnly || cookies[0].Path != bindingCookiePath || cookies[0].SameSite != http.SameSiteLaxMode ||
		cookies[0].MaxAge != int(bindingTTL.Seconds()) {
		t.Fatalf("unexpected binding cookie: %+v", cookies)
	}
	w = httptest.NewRecorder()
	clearBindingCookie(w)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Path != bindingCookiePath || cookies[0].MaxAge >= 0 {
		t.Fatalf("clearing did not drop the cookie: %+v", cookies)
	}
}
