/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * What a module's routes say about who may call them, read through the gates
 * the platform really hands a module.
 *
 * pkg/nexus/routeaccess_test.go covers the reading itself with stand-in gates.
 * What only this package can show is that appinstall's GateMiddleware and
 * PersonGateMiddleware are recognised as the gates, that the platform's own
 * routes and middleware are never counted as a module's, and that a declared
 * permission is enforced in front of a handler behind a real session.
 */

package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/access"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// accessProbeModule serves one route per way of saying — or not saying — who
// may call it. Every one of them is behind the gate: the module is registered
// with nexus in one test below, and the registry is the process's.
type accessProbeModule struct {
	id, slug, prefix string
	store            nexus.PermissionStore
	reached          *int
}

func (m accessProbeModule) ID() string                    { return m.id }
func (accessProbeModule) Name() string                    { return "Access probe" }
func (accessProbeModule) Version() string                 { return "1.0.0" }
func (accessProbeModule) MenuPermission() string          { return "" }
func (m accessProbeModule) RoutePermissionPrefix() string { return m.prefix }

func (accessProbeModule) Dependencies() []nexus.Dependency          { return nil }
func (accessProbeModule) Permissions() []nexus.PermissionDefinition { return nil }
func (accessProbeModule) Menus() []nexus.MenuDefinition             { return nil }

// permission is "access.<suffix>.manage" for the slug "access-<suffix>".
func (m accessProbeModule) permission() string {
	return strings.ReplaceAll(m.slug, "-", ".") + ".manage"
}

func (m accessProbeModule) serve(w http.ResponseWriter, _ *http.Request) {
	if m.reached != nil {
		*m.reached++
	}
	w.WriteHeader(http.StatusOK)
}

func (m accessProbeModule) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.Route("/api/v1/"+m.slug, func(pr chi.Router) {
		pr.Use(gate)
		pr.Get("/bare", m.serve)
		pr.With(nexus.MembersOnly()).Get("/members", m.serve)
		pr.With(nexus.RequirePermission(m.store, m.permission())).Post("/declared", m.serve)
	})
}

// accessProbeSurfaces adds what a registered probe must not have: routes
// outside the gate, a person surface and pages. It is mounted by hand, on a
// router of the test's own.
type accessProbeSurfaces struct{ accessProbeModule }

func (m accessProbeSurfaces) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	m.accessProbeModule.RegisterRoutes(r, gate)
	r.Get("/api/v1/"+m.slug+"/open", m.serve)
	r.With(nexus.Public()).Get("/api/v1/"+m.slug+"/public", m.serve)
}

func (m accessProbeSurfaces) RegisterUserRoutes(r chi.Router, userGate func(http.Handler) http.Handler) {
	r.With(userGate).Get("/api/v1/"+m.slug+"/mine", m.serve)
}

func (m accessProbeSurfaces) RegisterPages(r chi.Router, _ func(http.Handler) http.Handler) {
	r.Get("/home", m.serve)
}

// mountedLikeThePlatform mounts m the way registerAppModuleRoutes does, with
// the service's real gates, on a router that already carries a process-wide
// middleware and a route of the platform's own, and returns what m added.
func mountedLikeThePlatform(s *Service, m accessProbeSurfaces) []moduleRoute {
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler { return next })
	router.Get("/api/v1/workspace/apps", m.serve)

	known := map[string]bool{}
	newRoutes(router, known)

	gate, userGate := s.appinstall.GateMiddleware(m.ID()), s.appinstall.UserGateMiddleware(m.ID())
	m.RegisterRoutes(router, gate)
	m.RegisterUserRoutes(router, userGate)
	mountPages(router, "/r/"+pageSlug(m.ID()), gate, m.RegisterPages)
	return newRoutes(router, known)
}

// The platform names exactly the routes that say nothing: the one outside the
// gate and the one behind it with no permission. A permission on the route,
// MembersOnly, Public, the person gate and the platform's own page mount are
// each a declaration, and the platform's own routes are nobody's module.
func TestTheRoutesAModuleLeavesUndeclaredAreNamed(t *testing.T) {
	s := serviceWithoutDatabase(t)
	m := accessProbeSurfaces{accessProbeModule{id: "io.gerege.test.access_probe", slug: "access-probe"}}

	routes := mountedLikeThePlatform(s, m)
	if len(routes) != 7 {
		t.Fatalf("the module added %d routes, the test expects 7: %+v", len(routes), routes)
	}
	got := undeclaredRoutes(m, routes)
	want := []string{
		"GET /api/v1/access-probe/bare is behind the gate and asks for no permission",
		"GET /api/v1/access-probe/open is not behind the gate",
	}
	if len(got) != len(want) {
		t.Fatalf("named %d routes, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("line %d is %q, want it to start %q", i, got[i], want[i])
		}
	}
}

// A module that hands its permissions to the platform (RoutePermissionPrefix)
// has declared every route behind the gate without touching one of them — the
// style every app written before this uses — and is still told about a route
// it left outside.
func TestAPermissionPrefixDeclaresEveryRouteBehindTheGate(t *testing.T) {
	s := serviceWithoutDatabase(t)
	m := accessProbeSurfaces{accessProbeModule{id: "io.gerege.test.access_probe", slug: "access-probe", prefix: "accessprobe"}}

	got := undeclaredRoutes(m, mountedLikeThePlatform(s, m))
	if len(got) != 1 || !strings.HasPrefix(got[0], "GET /api/v1/access-probe/open is not behind the gate") {
		t.Errorf("want only the route outside the gate named, got:\n%s", strings.Join(got, "\n"))
	}
}

// Start-up says it in the log, once per module, and mounts the routes anyway:
// an app already installed somewhere keeps answering.
func TestStartUpNamesUndeclaredRoutesAndStillMountsThem(t *testing.T) {
	s := serviceWithoutDatabase(t)
	m := accessProbeModule{id: "io.gerege.test.access_boot", slug: "access-boot"}
	nexus.Register(m)

	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	router := chi.NewRouter()
	s.Routes(router)

	var line string
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.Contains(l, `"app_id":"`+m.ID()+`"`) {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("start-up logged nothing about %s:\n%s", m.ID(), logged.String())
	}
	if !strings.Contains(line, `"level":"WARN"`) || !strings.Contains(line, "GET /api/v1/access-boot/bare is behind the gate") {
		t.Errorf("the warning does not name the undeclared route: %s", line)
	}
	for _, declared := range []string{"/api/v1/access-boot/members", "/api/v1/access-boot/declared"} {
		if strings.Contains(line, declared) {
			t.Errorf("the warning names %s, which says who may call it: %s", declared, line)
		}
	}

	var mounted []string
	_ = chi.Walk(router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted = append(mounted, method+" "+pattern)
		return nil
	})
	if !slices.Contains(mounted, "GET /api/v1/access-boot/bare") {
		t.Error("the undeclared route was not mounted; naming it must not take it away")
	}
}

// Behind a real session: a route that names a permission refuses a member who
// does not hold it before its handler runs, and a route that names none — or
// says MembersOnly — answers that member exactly as it did before routes could
// say anything.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/server/app/
func TestADeclaredPermissionIsEnforcedInFrontOfTheHandler(t *testing.T) {
	f := newGateFixture(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	reached := 0
	m := accessProbeModule{
		id: "io.gerege.test.access." + suffix, slug: "access-" + suffix,
		store: f.server.permissions, reached: &reached,
	}

	if _, err := f.pool.Exec(ctx,
		`INSERT INTO registry.apps (id, slug, name) VALUES ($1, $2, 'Access probe')`, m.id, m.slug); err != nil {
		t.Fatalf("app: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = $1`, m.id)
	})
	f.install(t, m.id)

	// The fixture's caller is an administrator, whom RequirePermission lets
	// through without asking. An ordinary member with no role is the caller a
	// missing permission check is open to.
	if _, err := f.pool.Exec(ctx,
		`DELETE FROM workspace.member_roles WHERE member_id = $1`, f.memberID); err != nil {
		t.Fatalf("remove the administrator role: %v", err)
	}
	access.InvalidateWorkspace(f.workspaceID)

	router := chi.NewRouter()
	m.RegisterRoutes(router, f.server.appinstall.GateMiddleware(m.id))
	do := func(method, path string) int {
		req := httptest.NewRequest(method, "/api/v1/"+m.slug+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.token})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	if got := do(http.MethodGet, "/bare"); got != http.StatusOK {
		t.Errorf("a route that declares nothing answered a member %d; it must answer as it always has", got)
	}
	if got := do(http.MethodGet, "/members"); got != http.StatusOK {
		t.Errorf("a MembersOnly route answered a member %d", got)
	}

	before := reached
	if got := do(http.MethodPost, "/declared"); got != http.StatusForbidden {
		t.Errorf("a member without %s got %d from the route that declares it, want 403", m.permission(), got)
	}
	if reached != before {
		t.Error("the handler ran for a member without the permission its route declares")
	}

	var roleID string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO workspace.roles (workspace_id, code, name) VALUES ($1, $2, 'Access probe') RETURNING id::text`,
		f.workspaceID, "access_"+suffix).Scan(&roleID); err != nil {
		t.Fatalf("role: %v", err)
	}
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO registry.permissions (code, name) VALUES ($1, 'Access probe')`, m.permission()); err != nil {
		t.Fatalf("permission: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM workspace.roles WHERE id = $1`, roleID)
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.permissions WHERE code = $1`, m.permission())
	})
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO workspace.member_roles (member_id, role_id) VALUES ($1, $2)`,
		f.memberID, roleID); err != nil {
		t.Fatalf("membership role: %v", err)
	}
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO workspace.role_permissions (role_id, permission_id)
		 SELECT $1, id FROM registry.permissions WHERE code = $2`, roleID, m.permission()); err != nil {
		t.Fatalf("role permission: %v", err)
	}
	access.InvalidateWorkspace(f.workspaceID)

	if got := do(http.MethodPost, "/declared"); got != http.StatusOK {
		t.Errorf("a member holding %s got %d, want 200", m.permission(), got)
	}
	if reached != before+1 {
		t.Error("the handler did not run for a member holding the permission")
	}
}
