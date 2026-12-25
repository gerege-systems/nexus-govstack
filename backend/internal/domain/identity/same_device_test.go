/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The flows other than the sign-in — a profile link, a binding — on a phone
 * under v3 device links: the QR session starts with the return address the
 * screen asked for, so the CA issues the same-device link, and the return
 * that comes back through /auth/eid/callback is held to its approval.
 */

package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	coreeid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid/rp"
)

// callbackRP records the callback a QR start was asked for.
type callbackRP struct {
	coreeid.Client
	callback *string
}

func (p callbackRP) QRInitiate(_ context.Context, _, callbackURL, _ string) (*coreeid.StartResult, error) {
	*p.callback = callbackURL
	return &coreeid.StartResult{SessionID: fmt.Sprintf("cb-%d", time.Now().UnixNano()), VerificationCode: "1234"}, nil
}

const phoneReturn = "https://nexus.gerege.net/auth/eid/callback?retScheme=googlechromes"

// Legacy links serve a phone without a callback, and the link start keeps
// sending none whatever the screen asked for — its behaviour does not move
// until the switch. Under v3 the phone's return goes to the CA, held to the
// sign-in's rules.
func TestALinkStartSendsTheReturnOnlyUnderV3Links(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.gerege.net")
	for _, tc := range []struct {
		name   string
		mode   coreeid.DeviceLinkMode
		body   string
		status int
		want   string
	}{
		{"legacy, a phone", coreeid.DeviceLinkLegacy, `{"callbackUrl":"` + phoneReturn + `"}`, http.StatusOK, ""},
		{"legacy, a foreign return is not even read", coreeid.DeviceLinkLegacy, `{"callbackUrl":"https://evil.example/auth/eid/callback"}`, http.StatusOK, ""},
		{"v3, a desktop", coreeid.DeviceLinkV3, ``, http.StatusOK, ""},
		{"v3, a phone", coreeid.DeviceLinkV3, `{"callbackUrl":"` + phoneReturn + `"}`, http.StatusOK, phoneReturn},
		{"v3, a foreign return", coreeid.DeviceLinkV3, `{"callbackUrl":"https://evil.example/auth/eid/callback"}`, http.StatusBadRequest, ""},
		{"v3, another page", coreeid.DeviceLinkV3, `{"callbackUrl":"https://nexus.gerege.net/profile"}`, http.StatusBadRequest, ""},
	} {
		sent := "unset"
		h := &Handlers{
			eidSvc: eid.NewEIDServiceWith(callbackRP{callback: &sent}, coreeid.VerifyEnforce).UseDeviceLinkMode(tc.mode),
			flows:  newFakeFlows(), pushLocal: newPushLimiter(), signIns: freshSignIn{},
		}
		w := httptest.NewRecorder()
		h.HandleLinkEIDStart(w, linkRequest("/api/v1/me/identities/eid/start", tc.body))
		if w.Code != tc.status {
			t.Fatalf("%s: answered %d: %s", tc.name, w.Code, w.Body.String())
		}
		if tc.status != http.StatusOK {
			if sent != "unset" {
				t.Fatalf("%s: a refused return still reached the CA", tc.name)
			}
			continue
		}
		if sent != tc.want {
			t.Fatalf("%s: the CA was sent callback %q, want %q", tc.name, sent, tc.want)
		}
	}
}

// A mock deployment has no device links at all, v3 or not.
func TestSameDeviceReturnsAreAV3Matter(t *testing.T) {
	legacy := eid.NewEIDServiceWith(callbackRP{}, coreeid.VerifyEnforce)
	if legacy.SameDeviceReturns() {
		t.Fatal("a legacy service asks for same-device returns")
	}
	if !legacy.UseDeviceLinkMode(coreeid.DeviceLinkV3).SameDeviceReturns() {
		t.Fatal("a v3 service does not ask for same-device returns")
	}
	var none *eid.EIDService
	if none.SameDeviceReturns() {
		t.Fatal("no service asks for same-device returns")
	}
}

// A profile link finished from /auth/eid/callback carries the verifier the
// e-ID app returned with. One that is not this approval's is refused before
// the link's flow is spent, as the sign-in's is.
func TestALinkReturnMustCarryTheApprovalsVerifier(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	const verifier = "dGhlLXZlcmlmaWVyLXRoZS1waG9uZS1nZW5lcmF0ZWQt"
	sum := sha256.Sum256([]byte(verifier))
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(challengeRP{userChallenge: base64.RawURLEncoding.EncodeToString(sum[:])}, coreeid.VerifyEnforce), flows: flows, signIns: freshSignIn{}}
	token, _ := flows.Open(context.Background(), linkFlowKey("s1"))
	finish := func(extra string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.HandleLinkEID(w, linkRequest("/api/v1/me/identities/eid", `{"session_id":"s1","flow_token":"`+token+`"`+extra+`}`))
		return w
	}
	if w := finish(`,"user_challenge_verifier":"not a verifier!"`); w.Code != http.StatusBadRequest {
		t.Fatalf("a malformed verifier answered %d: %s", w.Code, w.Body.String())
	}
	if w := finish(`,"user_challenge_verifier":"c29tZWJvZHktZWxzZXMtdmVyaWZpZXItZm9yLWFub3RoZXI"`); w.Code != http.StatusForbidden {
		t.Fatalf("a verifier for another approval answered %d: %s", w.Code, w.Body.String())
	}
	if flows.spent[linkFlowKey("s1")] {
		t.Fatal("a refused verifier spent the link's flow")
	}
}
