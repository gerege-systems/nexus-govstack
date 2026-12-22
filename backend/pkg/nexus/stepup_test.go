/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

type stubChecker struct {
	fresh bool
	err   error
	token string
}

func (s *stubChecker) SignedInWithin(_ context.Context, token string, _ time.Duration) (time.Time, bool, error) {
	s.token = token
	return time.Unix(1700000000, 0), s.fresh, s.err
}

func provideChecker(t *testing.T, c FreshSignInChecker) {
	t.Helper()
	Provide[FreshSignInChecker](c)
	t.Cleanup(func() { Provide[FreshSignInChecker](nil) })
}

func stepUpCall(ctx context.Context) *httptest.ResponseRecorder {
	h := RequireFreshSignIn(10 * time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/x", nil).WithContext(ctx))
	return res
}

// A dangerous act passes only on a fresh sign-in; a stale one is told so in
// the shape the shell turns into the sign-in sheet; nothing answers "yes" by
// default.
func TestAStepUpRouteNeedsAFreshSignIn(t *testing.T) {
	signedIn := WithSessionToken(WithUser(context.Background(), UserClaims{UserID: "u1"}), "tok")

	t.Run("no checker is a 503, never a pass", func(t *testing.T) {
		Provide[FreshSignInChecker](nil)
		if res := stepUpCall(signedIn); res.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d", res.Code)
		}
	})
	t.Run("no caller is a 401", func(t *testing.T) {
		provideChecker(t, &stubChecker{fresh: true})
		if res := stepUpCall(context.Background()); res.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", res.Code)
		}
	})
	t.Run("fresh passes, with this request's token", func(t *testing.T) {
		c := &stubChecker{fresh: true}
		provideChecker(t, c)
		if res := stepUpCall(signedIn); res.Code != http.StatusNoContent {
			t.Fatalf("got %d %s", res.Code, res.Body)
		}
		if c.token != "tok" {
			t.Fatalf("the checker was asked about %q", c.token)
		}
	})
	t.Run("stale is 403 fresh_sign_in_required", func(t *testing.T) {
		provideChecker(t, &stubChecker{})
		res := stepUpCall(signedIn)
		var body struct {
			Code   string `json:"code"`
			Within int64  `json:"within_seconds"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if res.Code != http.StatusForbidden || body.Code != FreshSignInRequiredCode || body.Within != 600 {
			t.Fatalf("got %d %s", res.Code, res.Body)
		}
	})
	t.Run("no session token is not fresh", func(t *testing.T) {
		provideChecker(t, &stubChecker{fresh: true})
		if res := stepUpCall(WithUser(context.Background(), UserClaims{UserID: "u1"})); res.Code != http.StatusForbidden {
			t.Fatalf("got %d", res.Code)
		}
	})
	t.Run("a failed lookup is a 503", func(t *testing.T) {
		provideChecker(t, &stubChecker{fresh: true, err: errors.New("down")})
		if res := stepUpCall(signedIn); res.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d", res.Code)
		}
	})
}

type fixedAddress string

func (a fixedAddress) ClientAddress(*http.Request) string { return string(a) }

// Without the platform's rule a module gets the peer and never a header; with
// it, whatever the platform decided, normalised.
func TestClientIPIsThePlatformsAnswer(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "203.0.113.7:5555"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")
	r.Header.Set("X-Real-IP", "198.51.100.1")

	Provide[ClientAddresses](nil)
	if got := ClientIP(r); got != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("no capability: %v", got)
	}
	r.RemoteAddr = "not an address"
	if got := ClientIP(r); got.IsValid() {
		t.Fatalf("an unreadable peer: %v", got)
	}

	Provide[ClientAddresses](fixedAddress("::ffff:192.0.2.9"))
	t.Cleanup(func() { Provide[ClientAddresses](nil) })
	if got := ClientIP(r); got != netip.MustParseAddr("192.0.2.9") {
		t.Fatalf("a mapped address is not unmapped: %v", got)
	}
}
