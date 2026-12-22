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
	"slices"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Gemini registers its own callback beside one we do not allow: the allowed
// one is kept and the registration stands; with none allowed it is refused.
func TestAnAssistantKeepsTheCallbacksItMayHave(t *testing.T) {
	pool := testutil.DB(t)
	makeWorkspace(t, pool)
	s := NewSSOProvider(pool)
	register := func(body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		s.HandleRegister(rec, httptest.NewRequest(http.MethodPost, "/oauth2/register", strings.NewReader(body)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	gemini := "https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1-mcp_nexus"
	code, out := register(`{"client_name":"Gemini","token_endpoint_auth_method":"none","redirect_uris":["` +
		gemini + `","https://unknown.googleusercontent.example/r/x"]}`)
	uris, _ := out["redirect_uris"].([]any)
	if code != http.StatusCreated || len(uris) != 1 || uris[0] != gemini {
		t.Fatalf("mixed callbacks: %d %v", code, out)
	}
	stored, err := s.store.GetClient(t.Context(), out["client_id"].(string))
	if err != nil || !slices.Equal(stored.RedirectURIs, []string{gemini}) {
		t.Fatalf("stored callbacks: %v %v", stored, err)
	}
	if code, _ := register(`{"redirect_uris":["https://evil.example/cb"]}`); code != http.StatusBadRequest {
		t.Fatalf("no allowed callback: %d", code)
	}
}
