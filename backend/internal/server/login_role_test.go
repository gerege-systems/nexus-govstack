package server

import (
	"slices"
	"strings"
	"testing"
)

// DATABASE_URL has no default in any environment: a missing one is an error
// that names the variable, never a silent connection as the compose file's
// postgres superuser.
func TestDatabaseURLHasNoDefault(t *testing.T) {
	_, err := databaseURL(envOf(nil))
	if err == nil {
		t.Fatal("an unset DATABASE_URL was accepted")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") || strings.Contains(err.Error(), "postgres://") {
		t.Fatalf("the error should name the variable and carry no DSN: %v", err)
	}

	const dsn = "postgres://gerege_nexus_api:secret@db:5432/platform_db?sslmode=disable"
	got, err := databaseURL(envOf(map[string]string{"DATABASE_URL": dsn}))
	if err != nil || got != dsn {
		t.Fatalf("databaseURL = %q, %v; want the variable as given", got, err)
	}
}

type fakeLoginRole bool

func (f fakeLoginRole) LoginPrivileged() bool { return bool(f) }

// A privileged login role is on the configuration-warnings list, after the workspace
// plane's own; an unprivileged one, or no probe at all, adds nothing.
func TestThePrivilegedLoginRoleIsAConsoleWarning(t *testing.T) {
	base := func() []string { return []string{"seeder"} }
	for name, tc := range map[string]struct {
		guard loginRoleGuard
		want  []string
	}{
		"privileged":    {fakeLoginRole(true), []string{"seeder", privilegedLoginWarning}},
		"unprivileged":  {fakeLoginRole(false), []string{"seeder"}},
		"not yet wired": {nil, []string{"seeder"}},
	} {
		w := &deploymentWarnings{base: base, guard: tc.guard}
		if got := w.list(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: warnings %q, want %q", name, got, tc.want)
		}
	}
	for _, part := range []string{"gerege_nexus_api", "DATABASE_URL", "superuser", "BYPASSRLS"} {
		if !strings.Contains(privilegedLoginWarning, part) {
			t.Errorf("the warning does not say %q", part)
		}
	}
}

// What Run hands in is the guard itself, so the warning follows its probe.
func TestServerWarningsFollowTheGuard(t *testing.T) {
	s := &server{warnings: &deploymentWarnings{base: func() []string { return nil }}}
	if got := s.warnings.list(); len(got) != 0 {
		t.Fatalf("a server with no guard warns: %q", got)
	}
	s.warnAboutLoginRole(fakeLoginRole(true))
	if got := s.warnings.list(); !slices.Equal(got, []string{privilegedLoginWarning}) {
		t.Fatalf("after warnAboutLoginRole the warnings are %q", got)
	}
}
