package credentials

import "testing"

// Google sign-in is set in /admin like the other buttons, under the
// environment variables it has always read, and it is not the Drive/Meet
// connector's client: enabling a document connector must not open a door.
func TestGoogleSignInCredentialsAreTheirOwn(t *testing.T) {
	for name, env := range map[string]string{
		GoogleClientID:     "GOOGLE_LOGIN_CLIENT_ID",
		GoogleClientSecret: "GOOGLE_LOGIN_CLIENT_SECRET",
	} {
		spec, ok := Lookup(name)
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		if spec.Env != env {
			t.Errorf("%s falls back to %q, want %q", name, spec.Env, env)
		}
		if spec.Description == "" {
			t.Errorf("%s has no description for the admin screen", name)
		}
	}
}

// An administrator's value wins over the environment, and clearing it falls back.
func TestGoogleSignInPrefersTheConsoleValue(t *testing.T) {
	t.Setenv("GOOGLE_LOGIN_CLIENT_ID", "from-the-environment")

	store := &Store{values: map[string]string{}, hints: map[string]string{}}
	previous := Default
	UseStore(store)
	t.Cleanup(func() { UseStore(previous) })

	if got := Get(GoogleClientID); got != "from-the-environment" {
		t.Fatalf("without a stored value Get answered %q", got)
	}
	store.mu.Lock()
	store.values[GoogleClientID] = "from-the-console"
	store.mu.Unlock()
	if got := Get(GoogleClientID); got != "from-the-console" {
		t.Fatalf("with a stored value Get answered %q", got)
	}
}
