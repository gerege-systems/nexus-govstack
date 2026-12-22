/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Linking an e-ID from the profile, end to end: the start that names the
 * account, the finish that writes to it — and the finish refusing to make
 * one citizen's account another's.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/domain/identity/...
 */

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
)

// linkEIDFromProfile starts a link session as the fixture's signed-in person
// and polls it until the mock provider's approval lands, returning the last
// answer.
func linkEIDFromProfile(t *testing.T, f *linkFixture) *httptest.ResponseRecorder {
	t.Helper()
	asUser := func(r *http.Request) *http.Request {
		return r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: f.userID}))
	}
	rec := httptest.NewRecorder()
	f.server.HandleLinkEIDStart(rec, asUser(httptest.NewRequest(http.MethodPost, "/api/v1/me/identities/eid/start", nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("the link start returned %d: %s", rec.Code, rec.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.SessionID == "" || started.FlowToken == "" {
		t.Fatalf("no e-ID session and flow token came back: %s", rec.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec = httptest.NewRecorder()
		f.server.HandleLinkEID(rec, asUser(httptest.NewRequest(http.MethodPost, "/api/v1/me/identities/eid",
			strings.NewReader(`{"session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`))))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"RUNNING"`) {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatal("the link never left RUNNING")
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// The fixture's person already has an e-ID: whoever the mock provider says
// approved this is somebody else, and their approval must not make the
// account theirs.
func TestLinkingFromTheProfileRefusesAnotherCitizensApproval(t *testing.T) {
	t.Setenv("ENVIRONMENT", "test") // a mock runs only in a named non-production environment
	t.Setenv("EID_MOCK_MODE", "true")
	// The mock approves on its own here, as these flows were written for.
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	f := newLinkFixture(t)
	f.server.eidSvc = eid.NewEIDService()

	rec := linkEIDFromProfile(t, f)
	if rec.Code != http.StatusConflict {
		t.Fatalf("another citizen's approval answered %d, want 409: %s", rec.Code, rec.Body.String())
	}
	var etsi string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT user_etsi FROM registry.user_eid_identities WHERE user_id = $1`, f.userID).Scan(&etsi); err != nil {
		t.Fatal(err)
	}
	if etsi == kerneleid.UserEtsi("CID-AA90010111") {
		t.Fatal("the account was rebound to the citizen who approved the link")
	}
}

// The same citizen linking again is a refresh, as it always was.
func TestLinkingFromTheProfileRefreshesTheSameCitizen(t *testing.T) {
	t.Setenv("ENVIRONMENT", "test") // a mock runs only in a named non-production environment
	t.Setenv("EID_MOCK_MODE", "true")
	// The mock approves on its own here, as these flows were written for.
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	f := newLinkFixture(t)
	f.server.eidSvc = eid.NewEIDService()
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE registry.user_eid_identities SET user_etsi = $2 WHERE user_id = $1`,
		f.userID, kerneleid.UserEtsi("CID-AA90010111")); err != nil {
		t.Fatalf("point the e-ID identity at the mock: %v", err)
	}

	rec := linkEIDFromProfile(t, f)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"COMPLETE"`) {
		t.Fatalf("the same citizen's link answered %d: %s", rec.Code, rec.Body.String())
	}
}
