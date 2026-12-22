/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexustest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexustest"
)

// canary is a module the size of a test, written the way a distribution writes
// one: its store takes nexus.DB, its handlers read the caller from the context,
// and neither says WHERE workspace_id or WHERE user_id. Row-level security is the
// only thing deciding what each caller gets, which is the property under test.
type canary struct{ db nexus.DB }

func (canary) ID() string                                { return "io.example.nexustest_canary" }
func (canary) Name() string                              { return "Kit canary" }
func (canary) Version() string                           { return "1.0.0" }
func (canary) Dependencies() []nexus.Dependency          { return nil }
func (canary) Permissions() []nexus.PermissionDefinition { return nil }
func (canary) Menus() []nexus.MenuDefinition             { return nil }
func (canary) MenuPermission() string                    { return "kitcanary.read" }
func (canary) RoutePermissionPrefix() string             { return "kitcanary" }

func (c canary) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.With(gate).Get("/api/v1/kitcanary/notes", c.list(`SELECT body FROM workspace.kit_canary_notes`))
	// Public: no gate, so the platform path.
	r.Get("/api/v1/kitcanary/count", c.list(`SELECT count(*)::text FROM workspace.kit_canary_notes`))
}

func (c canary) RegisterUserRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.With(gate).Get("/api/v1/kitcanary/mine", c.list(`SELECT body FROM workspace.kit_canary_mine`))
}

func (c canary) list(sql string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := c.db.Query(r.Context(), sql+` ORDER BY 1`)
		if err != nil {
			nexus.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		bodies, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			nexus.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		nexus.JSON(w, http.StatusOK, bodies)
	}
}

// The canary's schema, as its migration would write it: FORCE row-level
// security, a workspace policy, a person policy and the platform_path policy every
// protected table carries (00115). Created inside the test's transaction, so it
// is rolled back with everything else.
const canarySchema = `
CREATE TABLE workspace.kit_canary_notes (
    id        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES registry.workspaces (id),
    body      text NOT NULL
);
ALTER TABLE workspace.kit_canary_notes ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace.kit_canary_notes FORCE ROW LEVEL SECURITY;
CREATE POLICY workspace_isolation ON workspace.kit_canary_notes TO gerege_nexus_workspace
    USING (workspace_id = NULLIF(current_setting('app.current_workspace', true), '')::uuid)
    WITH CHECK (workspace_id = NULLIF(current_setting('app.current_workspace', true), '')::uuid);
CREATE POLICY platform_path ON workspace.kit_canary_notes TO gerege_nexus_api USING (true) WITH CHECK (true);
GRANT SELECT, INSERT ON workspace.kit_canary_notes TO gerege_nexus_workspace, gerege_nexus_api;

CREATE TABLE workspace.kit_canary_mine (
    id      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES registry.users (id),
    body    text NOT NULL
);
ALTER TABLE workspace.kit_canary_mine ENABLE ROW LEVEL SECURITY;
ALTER TABLE workspace.kit_canary_mine FORCE ROW LEVEL SECURITY;
CREATE POLICY user_isolation ON workspace.kit_canary_mine TO gerege_nexus_workspace
    USING (user_id = NULLIF(current_setting('app.current_user', true), '')::uuid)
    WITH CHECK (user_id = NULLIF(current_setting('app.current_user', true), '')::uuid);
CREATE POLICY platform_path ON workspace.kit_canary_mine TO gerege_nexus_api USING (true) WITH CHECK (true);
GRANT SELECT, INSERT ON workspace.kit_canary_mine TO gerege_nexus_workspace, gerege_nexus_api;
`

func get(t *testing.T, h http.Handler, path string) (int, []string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var bodies []string
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &bodies); err != nil {
			t.Fatalf("GET %s: %v (%s)", path, err, rec.Body)
		}
	}
	return rec.Code, bodies
}

func exec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestTheKitServesAModuleThroughTheRealPolicies(t *testing.T) {
	pool := nexustest.Open(t)
	nexustest.Migrate(t, nil)
	tx := nexustest.Tx(t, pool)
	ctx := context.Background()
	exec(t, tx, canarySchema)

	a, b := nexustest.NewWorkspace(t, tx), nexustest.NewWorkspace(t, tx)
	alice, bob := nexustest.NewUser(t, tx), nexustest.NewUser(t, tx)
	nexustest.AddMember(t, tx, a, alice, "kitcanary.read")
	nexustest.AddMember(t, tx, b, bob)

	// Written as each workspace: the policy's WITH CHECK admits a workspace's own row.
	nexustest.AsWorkspace(t, tx, a, alice)
	exec(t, tx, `INSERT INTO workspace.kit_canary_notes (workspace_id, body) VALUES ($1, 'a-note')`, a)
	nexustest.AsWorkspace(t, tx, b, bob)
	exec(t, tx, `INSERT INTO workspace.kit_canary_notes (workspace_id, body) VALUES ($1, 'b-note')`, b)
	// …and refuses a row for somebody else's workspace.
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Exec(ctx, `INSERT INTO workspace.kit_canary_notes (workspace_id, body) VALUES ($1, 'forged')`, a); err == nil {
		t.Error("workspace B wrote a row into workspace A")
	}
	_ = sp.Rollback(ctx)

	nexustest.AsUser(t, tx, alice)
	exec(t, tx, `INSERT INTO workspace.kit_canary_mine (user_id, body) VALUES ($1, 'alice-own')`, alice)
	nexustest.AsUser(t, tx, bob)
	exec(t, tx, `INSERT INTO workspace.kit_canary_mine (user_id, body) VALUES ($1, 'bob-own')`, bob)

	m := canary{db: nexustest.DB(tx)}
	serve := func(caller nexus.UserClaims) http.Handler { return nexustest.Handler(t, tx, m, caller) }

	t.Run("workspace A sees only its own row", func(t *testing.T) {
		code, bodies := get(t, serve(nexus.UserClaims{UserID: alice, WorkspaceID: a}), "/api/v1/kitcanary/notes")
		if code != http.StatusOK || !slices.Equal(bodies, []string{"a-note"}) {
			t.Fatalf("alice in A: %d %v, want 200 [a-note]", code, bodies)
		}
	})
	t.Run("the route permission is enforced", func(t *testing.T) {
		if code, _ := get(t, serve(nexus.UserClaims{UserID: bob, WorkspaceID: b}), "/api/v1/kitcanary/notes"); code != http.StatusForbidden {
			t.Fatalf("bob without kitcanary.read: %d, want 403", code)
		}
	})
	t.Run("an administrator passes and still sees only B", func(t *testing.T) {
		code, bodies := get(t, serve(nexus.UserClaims{UserID: bob, WorkspaceID: b, IsAdmin: true}), "/api/v1/kitcanary/notes")
		if code != http.StatusOK || !slices.Equal(bodies, []string{"b-note"}) {
			t.Fatalf("bob admin in B: %d %v, want 200 [b-note]", code, bodies)
		}
	})
	t.Run("nobody signed in is refused by the gate", func(t *testing.T) {
		if code, _ := get(t, serve(nexus.UserClaims{}), "/api/v1/kitcanary/notes"); code != http.StatusUnauthorized {
			t.Fatalf("anonymous: %d, want 401", code)
		}
	})
	t.Run("an ungated route runs on the platform path", func(t *testing.T) {
		code, bodies := get(t, serve(nexus.UserClaims{}), "/api/v1/kitcanary/count")
		if code != http.StatusOK || !slices.Equal(bodies, []string{"2"}) {
			t.Fatalf("public count: %d %v, want 200 [2]", code, bodies)
		}
	})
	t.Run("a person sees their own rows and no workspace's", func(t *testing.T) {
		// alice's session has a workspace; the person gate takes it away.
		h := serve(nexus.UserClaims{UserID: alice, WorkspaceID: a})
		code, bodies := get(t, h, "/api/v1/kitcanary/mine")
		if code != http.StatusOK || !slices.Equal(bodies, []string{"alice-own"}) {
			t.Fatalf("alice as a person: %d %v, want 200 [alice-own]", code, bodies)
		}
		nexustest.AsUser(t, tx, alice)
		var notes int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.kit_canary_notes`).Scan(&notes); err != nil {
			t.Fatal(err)
		}
		if notes != 0 {
			t.Fatalf("a person with no workspace sees %d workspace rows, want 0", notes)
		}
	})
	t.Run("the platform sees both", func(t *testing.T) {
		nexustest.AsPlatform(t, tx)
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.kit_canary_notes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Fatalf("the platform path sees %d rows, want 2", n)
		}
	})
	t.Run("a fixture between two queries leaves the binding alone", func(t *testing.T) {
		nexustest.AsWorkspace(t, tx, a, alice)
		nexustest.NewUser(t, tx)
		var bodies []string
		rows, err := tx.Query(ctx, `SELECT body FROM workspace.kit_canary_notes`)
		if err == nil {
			bodies, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil || !slices.Equal(bodies, []string{"a-note"}) {
			t.Fatalf("after NewUser as workspace A: %v %v, want [a-note]", bodies, err)
		}
	})
}

func TestTheFakesAnswerLikeTheRails(t *testing.T) {
	ctx := context.Background()
	eid := &nexustest.EID{}
	ceremony, err := eid.StartSignature(ctx, "УБ99010112", "Гэрээ", "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := eid.Poll(ctx, ceremony.SessionID)
	if err != nil || got.Identity == nil || got.Identity.RegNumber != "УБ99010112" {
		t.Fatalf("e-ID poll: %+v %v", got, err)
	}

	people := nexustest.People{"u1": "УБ99010112"}
	if _, err := people.UserOf(nexus.WithUser(ctx, nexus.UserClaims{UserID: "u2"})); !errors.Is(err, nexus.ErrNoEID) {
		t.Fatalf("a user without e-ID: %v, want ErrNoEID", err)
	}
}

// The fake keeps the rules a module is written against: one workspace's
// verification is nothing to another, a code is good once, five wrong ones
// spend it.
func TestTheEmailVerifierFakeKeepsTheRailsRules(t *testing.T) {
	ctx := context.Background()
	rail := &nexustest.EmailVerifier{}
	v, err := rail.Send(ctx, "ws-a", nexus.EmailVerificationRequest{Email: " Help@Example.com "})
	if err != nil || v.Email != "help@example.com" || v.Verified {
		t.Fatalf("send answered %+v, %v", v, err)
	}
	if _, err := rail.Check(ctx, "ws-b", v.ID, "123456"); !errors.Is(err, nexus.ErrEmailCodeSpent) {
		t.Fatalf("another workspace's check answered %v", err)
	}
	if _, err := rail.Check(ctx, "ws-a", v.ID, "000000"); !errors.Is(err, nexus.ErrEmailCodeWrong) {
		t.Fatalf("a wrong code answered %v", err)
	}
	if got, err := rail.Check(ctx, "ws-a", v.ID, "123456"); err != nil || !got.Verified {
		t.Fatalf("the right code answered %+v, %v", got, err)
	}
	if _, err := rail.Check(ctx, "ws-a", v.ID, "123456"); !errors.Is(err, nexus.ErrEmailCodeSpent) {
		t.Fatalf("a second check answered %v", err)
	}

	spent, _ := rail.Send(ctx, "ws-a", nexus.EmailVerificationRequest{Email: "x@example.com"})
	for range 5 {
		_, _ = rail.Check(ctx, "ws-a", spent.ID, "000000")
	}
	if _, err := rail.Check(ctx, "ws-a", spent.ID, "123456"); !errors.Is(err, nexus.ErrEmailCodeSpent) {
		t.Fatalf("after five wrong codes the right one answered %v", err)
	}
	if got := rail.Sent(); len(got) != 2 {
		t.Fatalf("Sent = %v", got)
	}

	off := &nexustest.EmailVerifier{Disabled: true}
	if off.Enabled() {
		t.Fatal("a disabled fake says it is enabled")
	}
	if _, err := off.Send(ctx, "ws-a", nexus.EmailVerificationRequest{Email: "x@example.com"}); !errors.Is(err, nexus.ErrEmailVerificationUnavailable) {
		t.Fatalf("a disabled fake's send answered %v", err)
	}
}

// NewHome makes the person's one personal workspace, owned by them.
func TestNewHomeIsTheUsersPersonalWorkspace(t *testing.T) {
	pool := nexustest.Open(t)
	nexustest.Migrate(t, nil)
	tx := nexustest.Tx(t, pool)
	user := nexustest.NewUser(t, tx)
	home := nexustest.NewHome(t, tx, user)
	var n int
	if err := tx.QueryRow(context.Background(), `SELECT count(*) FROM registry.workspaces
		WHERE id = $1::uuid AND type = 'personal' AND owner_user_id = $2::uuid`, home, user).Scan(&n); err != nil || n != 1 {
		t.Fatalf("home %s: count %d, err %v", home, n, err)
	}
}
