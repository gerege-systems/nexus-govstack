package settings

import (
	"testing"
	"time"
)

// The registry's guarantees, which are the ones the rest of the platform
// depends on: a secret cannot be declared, a default that does not validate is
// caught at startup rather than in production, and an unregistered key answers
// with nothing rather than with something.

func TestASecretCannotBeRegistered(t *testing.T) {
	for _, key := range []string{
		"gemini.api_key", "sso.client_secret", "smtp.password",
		"integration.token", "signing.private_key",
	} {
		t.Run(key, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("%q was accepted as a setting", key)
				}
			}()
			Register(Spec{Key: key, Kind: KindString, Default: ""})
		})
	}
}

func TestAnInvalidDefaultIsRefusedAtStartup(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a duration setting with a nonsense default was accepted")
		}
	}()
	Register(Spec{Key: "test.bad_default", Kind: KindDuration, Default: "soon"})
}

func TestValidateFollowsTheKind(t *testing.T) {
	cases := []struct {
		name  string
		spec  Spec
		value string
		ok    bool
	}{
		{"a duration", Spec{Kind: KindDuration}, "45m", true},
		{"not a duration", Spec{Kind: KindDuration}, "45 minutes", false},
		{"a negative duration", Spec{Kind: KindDuration}, "-1h", false},
		{"a bool", Spec{Kind: KindBool}, "true", true},
		{"not a bool", Spec{Kind: KindBool}, "yes please", false},
		{"an int in range", Spec{Kind: KindInt, Min: 1, Max: 10}, "5", true},
		{"an int out of range", Spec{Kind: KindInt, Min: 1, Max: 10}, "50", false},
		{"an enum option", Spec{Kind: KindEnum, Options: []string{"public", "private"}}, "public", true},
		{"not an enum option", Spec{Kind: KindEnum, Options: []string{"public", "private"}}, "sometimes", false},
		{"any string", Spec{Kind: KindString}, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.spec.Validate(c.value)
			if (err == nil) != c.ok {
				t.Fatalf("Validate(%q) = %v, want ok=%v", c.value, err, c.ok)
			}
		})
	}
}

// The access mode is public unless somebody has closed it, and that has to be
// true of a process with no database as well.
func TestTheAccessModeIsPublicByDefault(t *testing.T) {
	if got := Get(AccessMode); got != AccessPublic {
		t.Fatalf("the default access mode is %q, want %q", got, AccessPublic)
	}
}

// A deployment for a closed circle says so in its compose file, rather than
// needing an administrator to change it in /admin after every fresh deployment.
func TestADeploymentCanDeclareItselfPrivate(t *testing.T) {
	t.Setenv("PLATFORM_ACCESS_MODE", "private")
	if got := Get(AccessMode); got != AccessPrivate {
		t.Fatalf("the access mode is %q, want %q", got, AccessPrivate)
	}
	// A value the setting does not know is the default, as for every setting.
	t.Setenv("PLATFORM_ACCESS_MODE", "privat")
	if got := Get(AccessMode); got != AccessPublic {
		t.Fatalf("an invalid mode gave %q, want the default %q", got, AccessPublic)
	}
}

// The environment stays the fallback, so a deployment that has never changed a
// setting in /admin behaves exactly as it did before this package existed.
func TestTheEnvironmentIsStillRead(t *testing.T) {
	t.Setenv("SESSION_IDLE_TIMEOUT", "45m")
	if got := Get(SessionIdleTimeout); got != "45m" {
		t.Fatalf("the environment value was ignored: %q", got)
	}
	if got := Duration(SessionIdleTimeout).Minutes(); got != 45 {
		t.Fatalf("Duration read %v minutes", got)
	}

	// And a value the environment holds that the registry would refuse falls
	// back to the default rather than being obeyed.
	t.Setenv("SESSION_IDLE_TIMEOUT", "half an hour")
	if got := Get(SessionIdleTimeout); got != "90m" {
		t.Fatalf("a nonsense environment value was used: %q", got)
	}
}

func TestAnUnregisteredKeyAnswersWithNothing(t *testing.T) {
	if got := Get("platform.does_not_exist"); got != "" {
		t.Fatalf("an unregistered key answered %q", got)
	}
}

// A duration may be bounded the way an int is, and the bound holds on every
// path a value takes: the admin API's write, the stored row, the environment.
func TestADurationCanBeBounded(t *testing.T) {
	spec := Spec{Kind: KindDuration, MinDuration: time.Hour, MaxDuration: 90 * 24 * time.Hour}
	for value, ok := range map[string]bool{
		"1h": true, "12h": true, "2160h": true,
		"59m": false, "0": false, "2161h": false,
	} {
		if err := spec.Validate(value); (err == nil) != ok {
			t.Errorf("Validate(%q) = %v, want ok=%v", value, err, ok)
		}
	}
}

// The absolute lifetime of a session is twelve hours unless somebody says
// otherwise, and what they may say is one hour to ninety days.
func TestTheSessionLifetimeIsTwelveHoursAndBounded(t *testing.T) {
	t.Setenv("SESSION_TTL", "")
	if got := Duration(SessionTTL); got != 12*time.Hour {
		t.Fatalf("the default session lifetime is %v, want 12h", got)
	}

	t.Setenv("SESSION_TTL", "720h")
	if got := Duration(SessionTTL); got != 720*time.Hour {
		t.Fatalf("SESSION_TTL=720h gave %v", got)
	}

	for _, value := range []string{"30m", "2161h", "forever"} {
		t.Setenv("SESSION_TTL", value)
		if got := Get(SessionTTL); got != "12h" {
			t.Errorf("SESSION_TTL=%s gave %q, want the default", value, got)
		}
	}

	spec, _ := Lookup(SessionTTL)
	for _, value := range []string{"1h", "2160h"} {
		if err := spec.Validate(value); err != nil {
			t.Errorf("the bound %s itself was refused: %v", value, err)
		}
	}
}
