/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sandbox

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// platform is the routes over one block that answers and one that does not.
// asked is what the block was last asked.
func platform(t *testing.T, status int, answer string) (http.Handler, *string) {
	t.Helper()
	asked := new(string)
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*asked = r.Method + " " + r.URL.String() + " " + r.Header.Get("Authorization") + " " + string(body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(b.Close)
	gone := httptest.NewServer(nil)
	gone.Close()
	t.Setenv(EnvURL, "https://sandbox.example.mn/")
	t.Setenv(EnvKey, "issuer")
	t.Setenv(EnvBlocks, "messaging="+b.URL+", workflow="+gone.URL)
	h, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	h.Routes(r)
	return r, asked
}

func call(h http.Handler, user, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		req = req.WithContext(nexus.WithUser(req.Context(), nexus.UserClaims{UserID: user}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAKeyIsAskedForTheOneWhoIsSignedIn(t *testing.T) {
	h, asked := platform(t, 201, `{"id":"k1","name":"My app","key":"blk_x","expires_at":"2027-03-25T00:00:00Z"}`)
	// An owner in the request changes nothing.
	rec := call(h, "ann", "POST", "/sandbox-keys?owner=bob", `{"block":"messaging","name":"My app","owner":"bob"}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"key":"blk_x"`) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("answered %d %s", rec.Code, rec.Body)
	}
	if *asked != `POST /issued-keys?owner=ann Bearer issuer {"name":"My app"}` {
		t.Fatalf("asked %s", *asked)
	}
	for body, status := range map[string]int{`{"block":"payments","name":"x"}`: 404, `{`: 400, `{"block":"workflow","name":"x"}`: 502} {
		if rec := call(h, "ann", "POST", "/sandbox-keys", body); rec.Code != status {
			t.Errorf("%s answered %d, want %d", body, rec.Code, status)
		}
	}
	if rec := call(h, "", "POST", "/sandbox-keys", `{"block":"messaging","name":"x"}`); rec.Code != 401 {
		t.Errorf("nobody got %d", rec.Code)
	}
}

func TestWhatTheBlockRefusesIsSaid(t *testing.T) {
	for from, to := range map[int]int{400: 400, 409: 409, 401: 502, 500: 502} {
		h, _ := platform(t, from, `{}`)
		if rec := call(h, "ann", "POST", "/sandbox-keys", `{"block":"messaging","name":"x"}`); rec.Code != to {
			t.Errorf("%d became %d, want %d", from, rec.Code, to)
		}
	}
	h, asked := platform(t, 404, `{}`)
	if rec := call(h, "ann", "DELETE", "/sandbox-keys/messaging/a%3Fowner=bob", ""); rec.Code != 404 {
		t.Errorf("answered %d", rec.Code)
	}
	if !strings.HasSuffix(strings.Fields(*asked)[1], "?owner=ann") || strings.Count(*asked, "owner=ann") != 1 || strings.Contains(*asked, "?owner=bob") {
		t.Errorf("asked %s", *asked)
	}
}

func TestABlockThatIsDownDoesNotHideTheOthers(t *testing.T) {
	h, _ := platform(t, 200, `{"keys":[{"id":"k1","name":"My app"}]}`)
	rec := call(h, "ann", "GET", "/sandbox-keys", "")
	for _, part := range []string{`"url":"https://sandbox.example.mn"`, `"id":"messaging","available":true,"keys":[{"id":"k1"`, `"id":"workflow","available":false,"keys":[]`} {
		if !strings.Contains(rec.Body.String(), part) {
			t.Errorf("no %s in %s", part, rec.Body)
		}
	}
}

func TestSettingsGoTogether(t *testing.T) {
	for _, env := range [][3]string{{"https://s.example.mn", "", ""}, {"https://s.example.mn", "a=http://b:1", ""}, {"", "a=http://b:1", "k"}, {"https://s.example.mn", "a", "k"}} {
		t.Setenv(EnvURL, env[0])
		t.Setenv(EnvBlocks, env[1])
		t.Setenv(EnvKey, env[2])
		if _, err := FromEnv(); err == nil {
			t.Errorf("%v was taken", env)
		}
	}
	t.Setenv(EnvURL, "")
	t.Setenv(EnvBlocks, "")
	t.Setenv(EnvKey, "")
	h, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	h.Routes(r)
	if rec := call(r, "ann", "GET", "/sandbox-keys", ""); !strings.Contains(rec.Body.String(), `"blocks":[]`) {
		t.Errorf("without a sandbox: %s", rec.Body)
	}
}
