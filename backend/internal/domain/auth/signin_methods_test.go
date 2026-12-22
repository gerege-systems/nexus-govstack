package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The core ships e-ID as the way in: a username with its password, and a passkey, are a distribution's to
// switch on (AUTH_USERNAME_LOGIN, AUTH_PASSKEY_LOGIN, or an administrator in /admin).
func TestSignInMethodsDefaultToEIDOnly(t *testing.T) {
	eid, username := SignInMethods()
	if !eid || username {
		t.Fatalf("defaults: eid=%v username=%v, want e-ID alone", eid, username)
	}
	if SignInMethodEnabled(MethodPasskey) {
		t.Fatal("passkey sign-in is on by default")
	}
}

// An operator who switched off the last method did not mean to lock everybody
// out: e-ID stays on.
func TestSwitchingBothMethodsOffKeepsEID(t *testing.T) {
	t.Setenv("AUTH_EID_LOGIN", "false")
	t.Setenv("AUTH_USERNAME_LOGIN", "false")
	if eid, username := SignInMethods(); !eid || username {
		t.Fatalf("both off: eid=%v username=%v, want eid kept on", eid, username)
	}
}

func TestUsernameOnly(t *testing.T) {
	t.Setenv("AUTH_EID_LOGIN", "false")
	t.Setenv("AUTH_USERNAME_LOGIN", "true")
	if eid, username := SignInMethods(); eid || !username {
		t.Fatalf("username only: eid=%v username=%v", eid, username)
	}
}

// A passkey has its own switch, on by default, and is refused when off.
func TestPasskeySwitch(t *testing.T) {
	t.Setenv("AUTH_USERNAME_LOGIN", "true")
	t.Setenv("AUTH_PASSKEY_LOGIN", "true")
	if !SignInMethodEnabled(MethodPasskey) {
		t.Fatal("passkey sign-in stays off when a distribution switches it on")
	}
	t.Setenv("AUTH_PASSKEY_LOGIN", "false")
	rec := httptest.NewRecorder()
	RequireSignInMethod(MethodPasskey, func(w http.ResponseWriter, r *http.Request) { t.Fatal("reached") })(rec, httptest.NewRequest(http.MethodPost, "/auth/passkey/begin", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("switched off: got %d, want 403", rec.Code)
	}
}

// With the username sign-in off, a passkey is off too, whatever its own switch says.
func TestPasskeyFollowsUsername(t *testing.T) {
	t.Setenv("AUTH_USERNAME_LOGIN", "false")
	t.Setenv("AUTH_PASSKEY_LOGIN", "true")
	if SignInMethodEnabled(MethodPasskey) {
		t.Fatal("passkey on while the username sign-in is off")
	}
}

// A switched-off method is refused by the server, not only left out of the
// card; a switched-on one reaches its handler.
func TestRequireSignInMethod(t *testing.T) {
	t.Setenv("AUTH_USERNAME_LOGIN", "false")
	reached := false
	handler := RequireSignInMethod(MethodUsername, func(w http.ResponseWriter, r *http.Request) { reached = true })

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/auth/login", nil))
	var body struct{ Code string }
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if rec.Code != http.StatusForbidden || body.Code != "sign_in_method_disabled" || reached {
		t.Fatalf("switched off: got %d %q reached=%v, want 403 sign_in_method_disabled", rec.Code, body.Code, reached)
	}

	t.Setenv("AUTH_USERNAME_LOGIN", "true")
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/auth/login", nil))
	if !reached {
		t.Fatalf("switched on: the handler was not reached (status %d)", rec.Code)
	}
}
