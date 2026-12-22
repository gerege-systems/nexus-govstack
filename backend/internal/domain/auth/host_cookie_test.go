/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// In production the session cookie is __Host- prefixed, Secure, host-only and
// at Path=/ — the browser enforces all four — and a plain session_token, which
// a sibling subdomain could have planted, is not read at all.
func TestProductionSessionsUseAHostOnlyCookie(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	rec := httptest.NewRecorder()
	SetSessionCookie(rec, "tok", time.Now().Add(time.Hour))
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies: %v", cookies)
	}
	c := cookies[0]
	if c.Name != "__Host-session_token" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie: %+v", c)
	}
	planted := httptest.NewRequest(http.MethodGet, "/", nil)
	planted.AddCookie(&http.Cookie{Name: "session_token", Value: "planted"})
	if got := TokenFromRequest(planted); got != "" {
		t.Errorf("a plain session_token was read in production: %q", got)
	}
	ours := httptest.NewRequest(http.MethodGet, "/", nil)
	ours.AddCookie(c)
	if got := TokenFromRequest(ours); got != "tok" {
		t.Errorf("the host cookie was not read: %q", got)
	}
}
