/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// ENVIRONMENT=Production passes the production startup checks, so the session
// cookie it sets is Secure too — set and cleared alike.
func TestTheSessionCookieIsSecureForEveryProductionSpelling(t *testing.T) {
	t.Setenv("ENVIRONMENT", "Production")
	set := httptest.NewRecorder()
	auth.SetSessionCookie(set, "token", time.Now().Add(time.Hour))
	cleared := httptest.NewRecorder()
	auth.ClearSessionCookie(cleared)
	for name, rec := range map[string]*httptest.ResponseRecorder{"set": set, "clear": cleared} {
		if cookies := rec.Result().Cookies(); len(cookies) != 1 || !cookies[0].Secure {
			t.Errorf("%s: the session cookie is not Secure: %+v", name, cookies)
		}
	}
}
