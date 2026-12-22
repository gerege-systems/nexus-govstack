package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
)

func googleServer(t *testing.T, mutate ...func(*federation.Config)) *Handlers {
	t.Helper()
	cfg := federation.Config{
		EnvPrefix:   "GOOGLE_LOGIN",
		EnvClientID: "GOOGLE_LOGIN_CLIENT_ID",
		Issuer:      federation.GoogleIssuer,
		ClientID:    "123.apps.googleusercontent.com",
		RedirectURI: "https://open.gerege.mn" + federation.GoogleCallbackPath,
	}
	for _, m := range mutate {
		m(&cfg)
	}
	return New(Deps{Google: federation.New(cfg)})
}

func ssoConfigOf(t *testing.T, server *Handlers) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	server.HandleSSOConfig(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sso/config", nil))
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body
}

func TestGoogleIsOffUntilItIsConfigured(t *testing.T) {
	body := ssoConfigOf(t, New(Deps{}))
	google, _ := body["google"].(map[string]any)
	if google == nil || google["enabled"] != false {
		t.Fatalf("google = %v, want it reported as unavailable", body["google"])
	}

	// And the endpoints say so rather than starting a flow against a provider
	// that was never configured.
	for name, handler := range map[string]http.HandlerFunc{
		"start":    New(Deps{}).HandleGoogleStart,
		"callback": New(Deps{}).HandleGoogleCallback,
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/"+name, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", name, rec.Code)
		}
	}
}

func TestGoogleIsOfferedWhenConfigured(t *testing.T) {
	body := ssoConfigOf(t, googleServer(t))
	google, _ := body["google"].(map[string]any)
	if google["enabled"] != true {
		t.Fatalf("google = %v, want it offered", body["google"])
	}
	if google["start_url"] == "" || google["start_url"] == nil {
		t.Error("the screen is told Google is available but not where to send anybody")
	}
}

// A deployment that federates has handed the question of who somebody is to its
// provider. Google is one of this platform's own answers to that question, so
// it closes with the rest — otherwise the front door nobody manages is back.
func TestGoogleClosesWhenTheDeploymentFederates(t *testing.T) {
	server := googleServer(t)
	server.ssoClient = federation.New(federation.Config{
		Issuer: "https://open.gerege.mn", ClientID: "aimag",
		RedirectURI: "https://aimag.gerege.mn" + federation.CallbackPath,
	})

	if google, _ := ssoConfigOf(t, server)["google"].(map[string]any); google["enabled"] != false {
		t.Error("Google is still offered on a deployment that federates")
	}

	rec := httptest.NewRecorder()
	server.HandleGoogleStart(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/start", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403 with the federated sign-in address", rec.Code)
	}

	// Unless the operator kept the local paths open on purpose.
	server.ssoClient = federation.New(federation.Config{
		Issuer: "https://open.gerege.mn", ClientID: "aimag", LocalLogin: true,
		RedirectURI: "https://aimag.gerege.mn" + federation.CallbackPath,
	})
	if google, _ := ssoConfigOf(t, server)["google"].(map[string]any); google["enabled"] != true {
		t.Error("SSO_CLIENT_LOCAL_LOGIN did not keep the Google button")
	}
}

// An administrator's switch closes Google without a restart: the button goes and the
// endpoints refuse, while the client built at boot stays configured.
func TestGoogleClosesWhenTheConsoleSwitchesItOff(t *testing.T) {
	t.Setenv("AUTH_GOOGLE_LOGIN", "false")
	server := googleServer(t)

	if google, _ := ssoConfigOf(t, server)["google"].(map[string]any); google["enabled"] != false {
		t.Error("Google is still offered after it was switched off")
	}
	for name, handler := range map[string]http.HandlerFunc{
		"start":    server.HandleGoogleStart,
		"callback": server.HandleGoogleCallback,
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/"+name, nil))
		if rec.Code == http.StatusFound {
			t.Errorf("%s still goes to Google after it was switched off", name)
		}
	}
}
