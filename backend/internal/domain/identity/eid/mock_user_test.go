/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// On the mock rail nothing reaches the CA: the CA here fails the test on any
// request. The mock this replaced wrapped the real client, so a read it did
// not override went to the CA with no relying-party secret and answered 502.
func TestTheMockRailNeverReachesTheCA(t *testing.T) {
	ca := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the mock rail asked the CA: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer ca.Close()
	t.Setenv("EID_BASE_URL", ca.URL)
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("EID_MOCK_MODE", "true")

	rp := NewEIDService().RP()
	for _, resource := range []string{"summary", "certificates", "devices", "activity", "children", "representations"} {
		body, status, err := rp.UserPKI(context.Background(), resource, "mock-etsi", "limit=20&offset=0")
		if err != nil || status != 200 || !json.Valid(body) {
			t.Errorf("%s: status %d, err %v, body %s", resource, status, err, body)
		}
	}
	if _, _, err := rp.UserPKI(context.Background(), "passwords", "mock-etsi", ""); !errors.Is(err, coreeid.ErrUnknownUserResource) {
		t.Errorf("an unknown resource: err %v, want ErrUnknownUserResource", err)
	}
	reps, err := rp.Representations(context.Background(), "mock-etsi")
	if err != nil || len(reps) != len(coreeid.MockRepresentations) || reps[0].OrgRegister != coreeid.MockRepresentations[0].OrgRegister {
		t.Errorf("representations: %v, %v", reps, err)
	}
	if _, err := rp.Session(context.Background(), "x", 0); !errors.Is(err, coreeid.ErrMockSession) {
		t.Errorf("a session asked of the mock client: err %v, want ErrMockSession", err)
	}
}
