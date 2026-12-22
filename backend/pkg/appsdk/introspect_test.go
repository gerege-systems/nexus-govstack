/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package appsdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An app takes the platform's word for a token only when it is active and was
// issued to this very app.
func TestAnAppTakesOnlyItsOwnTokens(t *testing.T) {
	answers := map[string]map[string]any{
		"mine":    {"active": true, "client_id": "app_notes", "sub": "u1", "workspace_id": "w1"},
		"theirs":  {"active": true, "client_id": "app_calendar", "sub": "u1", "workspace_id": "w1"},
		"dead":    {"active": false},
		"machine": {"active": true, "client_id": "app_notes", "sub": "app_notes"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostFormValue("client_id") != "app_notes" {
			http.Error(w, "who", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(answers[r.PostFormValue("token")])
	}))
	t.Cleanup(srv.Close)
	t.Setenv(EnvIssuer, "https://nexus.example.mn")
	t.Setenv(EnvIntrospectURL, srv.URL)
	v, err := NewVerifier("app_notes")
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Introspect(context.Background(), "mine")
	if err != nil || c.UserID != "u1" || c.WorkspaceID != "w1" {
		t.Fatalf("its own token: %+v %v", c, err)
	}
	for _, token := range []string{"theirs", "dead", "machine"} {
		if _, err := v.Introspect(context.Background(), token); !errors.Is(err, ErrInactive) {
			t.Errorf("%s was taken: %v", token, err)
		}
	}
}
