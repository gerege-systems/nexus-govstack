/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func discoveryOf(t *testing.T, s *SSOProvider) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.HandleOIDCDiscovery(rec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("discovery answered %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	return doc
}

// An operator can close dynamic registration (ai.assistant_registration, or
// AI_ASSISTANT_REGISTRATION): the endpoint then refuses in the OAuth error
// shape before it reads the body or the database, and discovery stops
// advertising it. Left alone, the deployment behaves as it did before there
// was a switch.
func TestDynamicRegistrationCanBeTurnedOff(t *testing.T) {
	// No store: a closed endpoint must answer without one.
	s := &SSOProvider{issuer: testIssuer}

	if got := discoveryOf(t, s)["registration_endpoint"]; got != testIssuer+"/oauth2/register" {
		t.Fatalf("by default discovery advertises registration_endpoint %v", got)
	}

	t.Setenv("AI_ASSISTANT_REGISTRATION", "false")

	rec := httptest.NewRecorder()
	s.HandleRegister(rec, httptest.NewRequest(http.MethodPost, "/oauth2/register",
		strings.NewReader(`{"redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`)))
	var refusal map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("the refusal is not JSON: %s (%v)", rec.Body.String(), err)
	}
	if rec.Code != http.StatusForbidden || refusal["error"] != "access_denied" || refusal["error_description"] == "" {
		t.Fatalf("a closed registration answered %d %v, want 403 access_denied", rec.Code, refusal)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the refusal may be cached")
	}

	doc := discoveryOf(t, s)
	if _, advertised := doc["registration_endpoint"]; advertised {
		t.Error("discovery still advertises a registration endpoint that refuses")
	}
	if doc["token_endpoint"] != testIssuer+"/oauth2/token" {
		t.Errorf("closing registration changed the rest of discovery: token_endpoint %v", doc["token_endpoint"])
	}
}

func TestOnlyAnAssistantsOwnRegistrationIsDynamic(t *testing.T) {
	for id, want := range map[string]bool{
		connectorPrefix + "0123456789abcdef01234567": true,
		"app_notes_1a2b3c4d":                         false,
		"gerege-dev-portal":                          false,
		"mcp":                                        false,
		"":                                           false,
	} {
		if got := dynamicallyRegistered(id); got != want {
			t.Errorf("dynamicallyRegistered(%q) = %v, want %v", id, got, want)
		}
	}
}
