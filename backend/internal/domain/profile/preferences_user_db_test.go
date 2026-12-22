package profile

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// Preferences are the person's own, so a session standing in no workspace
// reads and saves them too. The PUT used to save and then answer 401 from
// the GET it ends with, which a client reads as "signed out".
func TestPreferencesWorkWithNoWorkspace(t *testing.T) {
	f := newProfileFixture(t)
	srv := New(f.pool, f.sessions, nil)
	call := func(method, body string, h http.HandlerFunc) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/me/preferences", strings.NewReader(body))
		r = r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: f.userID}))
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}

	res := call(http.MethodPut, `{"locale":"en"}`, srv.HandleUpdatePreferences)
	if res.Code != http.StatusOK {
		t.Fatalf("saving preferences with no workspace answered %d: %s", res.Code, res.Body)
	}
	var prefs Preferences
	if err := json.Unmarshal(res.Body.Bytes(), &prefs); err != nil {
		t.Fatal(err)
	}
	if prefs.Locale != "en" {
		t.Errorf("preferences came back as %+v", prefs)
	}
	if res := call(http.MethodGet, "", srv.HandleGetPreferences); res.Code != http.StatusOK {
		t.Fatalf("reading preferences with no workspace answered %d", res.Code)
	}
}
