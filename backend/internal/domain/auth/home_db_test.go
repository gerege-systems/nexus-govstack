/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Nobody is turned away at the door.
 *
 * Before migration 00085 a person who belonged to no workspace could not
 * sign in at all: LandingWorkspaceFor found no membership and returned
 * ErrNoOrganisation, and the session was never made. The schema had said
 * otherwise for months — registry.users is global and ge_id is unique across
 * the deployment — so this was the one place where the code refused what the
 * data model allowed.
 *
 * 00085 answered it by making every such person a workspace of their own, and
 * that is the answer this platform keeps. It was taken away for a day on the
 * strength of a measurement — a million people is 3.9 GB of rows in the
 * customer table and its children — and put back because a cost is not a
 * verdict: every platform of this shape gives each person a space, so that
 * "personal" and "paid team" differ by a plan rather than by a migration.
 *
 * What the detour left behind is in the tests below: 00092 stopped seeding an
 * workspace's three roles into a space with one member, and 00093 keyed a
 * person's own rows on the person rather than on the space, so they follow
 * their owner into a company and out again.
 */

package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedUser is an account and nothing else: no workspace, no membership.
func seedUser(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var userID string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
		"hometest-"+suffix+"@example.mn", "Иргэн "+suffix).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID)
	})
	return userID
}

func handlersFor(pool *pgxpool.Pool) *auth.Handlers {
	return auth.New(auth.Deps{DB: pool})
}

// The whole point: a person in no workspace still gets a workspace.
func TestSomebodyInNoWorkspaceSignsIntoTheirOwn(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	opened, err := h.LandingWorkspaceFor(ctx, userID)
	if err != nil {
		t.Fatalf("a person in no workspace was refused a workspace to sign in to: %v", err)
	}
	if opened == "" {
		t.Fatal("LandingWorkspaceFor returned no workspace and no error")
	}

	var kind, owner string
	if err := pool.QueryRow(ctx,
		`SELECT type, COALESCE(owner_user_id::text,'') FROM registry.workspaces WHERE id = $1::uuid`,
		opened).Scan(&kind, &owner); err != nil {
		t.Fatalf("the sign-in opened a workspace that is not there: %v", err)
	}
	if kind != "personal" || owner != userID {
		t.Errorf("the sign-in opened a %q workspace owned by %q", kind, owner)
	}
}

// Signing in twice is one workspace, not two.
//
// The check that matters is the second call taking the first call's row rather
// than making its own: the partial unique index is what enforces it, and a test
// that only called once would pass with no index at all.
func TestASecondSignInFindsTheSameWorkspace(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	first, err := h.LandingWorkspaceFor(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.LandingWorkspaceFor(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Errorf("two sign-ins opened two workspaces: %s and %s", first, second)
	}

	var workspaces, members int
	if err := pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM registry.workspaces WHERE owner_user_id = $1::uuid),
		        (SELECT count(*) FROM workspace.members WHERE user_id = $1::uuid)`,
		userID).Scan(&workspaces, &members); err != nil {
		t.Fatal(err)
	}
	if workspaces != 1 || members != 1 {
		t.Errorf("signing in twice left %d workspace(s) and %d membership(s); want one of each",
			workspaces, members)
	}
}

// One role, not three.
//
// What 00092 left behind. A workspace gets admin, manager and user so an
// administrator can hand different levels to different staff; a space with one
// member who owns it has nobody to hand anything to. The one that survives is
// the one assign_default_membership_role() looks for, so the owner is no worse
// off than an employee on their first day.
func TestAPersonalWorkspaceIsSeededWithOneRole(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	opened, err := h.LandingWorkspaceFor(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}

	var roles, granted int
	if err := pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM workspace.roles WHERE workspace_id = $1::uuid),
		        (SELECT count(*) FROM workspace.members m
		           JOIN workspace.member_roles mr ON mr.member_id = m.id
		           JOIN workspace.role_permissions rp ON rp.role_id = mr.role_id
		          WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid)`,
		opened, userID).Scan(&roles, &granted); err != nil {
		t.Fatal(err)
	}
	if roles != 1 {
		t.Errorf("a personal workspace was seeded with %d roles, want one", roles)
	}
	if granted == 0 {
		t.Error("the owner holds no permissions in their own workspace")
	}
}

// Somebody who works somewhere still has their own space, and a first sign-in
// opens there.
//
// The workspace is theirs — two memberships, so the switcher offers it —
// but with no session to return to the door opens on «Миний гэр»; after that,
// where the last session was (TestASignInOpensWhereTheLastSessionWas).
func TestAMemberOfAnWorkspaceOpensAtHomeAndKeepsTheirWorkspace(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var orgID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1,$1) RETURNING id::text`,
		"work-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid,$2::uuid)`,
		orgID, userID); err != nil {
		t.Fatal(err)
	}

	opened, err := h.LandingWorkspaceFor(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if opened == orgID {
		t.Errorf("an employee opened in their workspace %q, want their own home", orgID)
	}
	var kind string
	if err := pool.QueryRow(ctx,
		`SELECT type FROM registry.workspaces WHERE id = $1::uuid AND owner_user_id = $2::uuid`,
		opened, userID).Scan(&kind); err != nil || kind != "personal" {
		t.Errorf("an employee opened in %q (kind %q, %v), want their own personal workspace", opened, kind, err)
	}

	// And the space exists anyway, with a membership — which is what the
	// switcher lists, and the only thing that makes /me reachable for them.
	var owned, members int
	if err := pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM registry.workspaces WHERE owner_user_id = $1::uuid AND type='personal'),
		        (SELECT count(*) FROM workspace.members WHERE user_id = $1::uuid)`,
		userID).Scan(&owned, &members); err != nil {
		t.Fatal(err)
	}
	if owned != 1 {
		t.Errorf("an employee owns %d personal workspace(s), want one — without it the "+
			"switcher never appears and the personal side cannot be reached", owned)
	}
	if members != 2 {
		t.Errorf("an employee holds %d membership(s), want two: their work and their own space", members)
	}
}

// A workspace may not claim an owner, and a personal space may not go
// without one.
//
// The constraint is what makes the idea coherent: kind and owner_user_id agree
// or the row means nothing. A row with type='team' and an owner would
// be filtered off the team list by nothing and found by a person's lookup
// by nothing — visible in neither place, the worst of the two ways to be wrong.
func TestKindAndOwnerMustAgree(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	userID := seedUser(t, pool)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	_, err := pool.Exec(ctx,
		`INSERT INTO registry.workspaces (slug, name, type) VALUES ($1,$1,'personal')`, "orphan-"+suffix)
	if err == nil {
		t.Error("a personal workspace was made with no owner")
	} else if !strings.Contains(err.Error(), "workspaces_home_has_an_owner") {
		t.Errorf("refused for an unexpected reason: %v", err)
	}

	_, err = pool.Exec(ctx,
		`INSERT INTO registry.workspaces (slug, name, owner_user_id) VALUES ($1,$1,$2::uuid)`,
		"owned-org-"+suffix, userID)
	if err == nil {
		t.Error("a workspace was given an owner")
	} else if !strings.Contains(err.Error(), "workspaces_home_has_an_owner") {
		t.Errorf("refused for an unexpected reason: %v", err)
	}
}

// Signing in with a password, belonging to no workspace.
//
// The regression this exists for: HandleLogin looked the account up with an
// inner join onto memberships, so somebody with none matched no row and was
// told "invalid email or password". It was found on production, by signing in
// as a citizen for the first time.
//
// Asserted through the handler rather than through LandingWorkspaceFor, because
// LandingWorkspaceFor was right the whole time. What was wrong was that nothing
// called it here — which is exactly the shape of bug a test one layer down
// cannot see.
func TestSomebodyInNoWorkspaceCanSignInWithAPassword(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email := "passwordonly-" + suffix + "@example.mn"

	hash, err := auth.HashPassword("Password123!")
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,$2,$3) RETURNING id::text`,
		email, hash, "Иргэн "+suffix).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	body := `{"email":"` + email + `","password":"Password123!"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
	request.Header.Set("Origin", "https://nexus.invalid")
	recorder := httptest.NewRecorder()
	auth.New(auth.Deps{
		DB:        pool,
		Sessions:  auth.NewSessionStore(pool, time.Hour),
		Suspended: memo.New[bool](auth.SuspendedTTL),
	}).HandleLogin(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("a citizen with no workspace was refused a password sign-in: %d %s",
			recorder.Code, recorder.Body.String())
	}

	var answer struct {
		User struct {
			WorkspaceID string `json:"workspace_id"`
			IsAdmin     bool   `json:"is_admin"`
		} `json:"user"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	var kind string
	if err := pool.QueryRow(ctx,
		`SELECT type FROM registry.workspaces WHERE id = $1::uuid`, answer.User.WorkspaceID).Scan(&kind); err != nil {
		t.Fatalf("the sign-in opened a workspace that is not there: %v", err)
	}
	if kind != "personal" {
		t.Errorf("the sign-in opened a %q workspace, want the person's own", kind)
	}
	// Nobody administers a workspace with one person in it, and saying
	// otherwise would draw an administrator's rail in it.
	if answer.User.IsAdmin {
		t.Error("a citizen is an administrator of their own workspace")
	}
}

// AUTH_SIGNIN_LANDING=workspace opens the session in the workspace, and
// keeps everything else the default does: somebody in no workspace still
// opens at home, the home is made either way, and a membership that was taken
// away is not somewhere to open.
func TestALandingOfWorkspaceOpensTheWorkspace(t *testing.T) {
	pool := openPool(t)
	h := handlersFor(pool)
	ctx := context.Background()
	t.Setenv("AUTH_SIGNIN_LANDING", "team")

	newOrg := func(t *testing.T) string {
		t.Helper()
		suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		var orgID string
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.workspaces (slug, name) VALUES ($1,$1) RETURNING id::text`,
			"land-"+suffix).Scan(&orgID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
		return orgID
	}
	join := func(t *testing.T, orgID, userID string, active bool) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id, active) VALUES ($1::uuid,$2::uuid,$3)`,
			orgID, userID, active); err != nil {
			t.Fatal(err)
		}
	}
	isHome := func(t *testing.T, workspaceID, userID string) bool {
		t.Helper()
		var kind string
		err := pool.QueryRow(ctx,
			`SELECT type FROM registry.workspaces WHERE id = $1::uuid AND owner_user_id = $2::uuid`,
			workspaceID, userID).Scan(&kind)
		return err == nil && kind == "personal"
	}

	t.Run("a member opens in their workspace and still has a home", func(t *testing.T) {
		userID := seedUser(t, pool)
		orgID := newOrg(t)
		join(t, orgID, userID, true)

		opened, err := h.LandingWorkspaceFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if opened != orgID {
			t.Errorf("opened %q, want the workspace %q", opened, orgID)
		}
		var homes int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM registry.workspaces WHERE owner_user_id = $1::uuid AND type='personal'`,
			userID).Scan(&homes); err != nil {
			t.Fatal(err)
		}
		if homes != 1 {
			t.Errorf("the member owns %d home(s), want one — the switcher lists it only once it exists", homes)
		}
	})

	t.Run("somebody in no workspace opens at home", func(t *testing.T) {
		userID := seedUser(t, pool)
		opened, err := h.LandingWorkspaceFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if !isHome(t, opened, userID) {
			t.Errorf("opened %q, want their own home", opened)
		}
	})

	t.Run("a deactivated membership is passed over", func(t *testing.T) {
		userID := seedUser(t, pool)
		gone, kept := newOrg(t), newOrg(t)
		join(t, gone, userID, false)
		join(t, kept, userID, true)

		opened, err := h.LandingWorkspaceFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if opened != kept {
			t.Errorf("opened %q, want the workspace they still belong to %q (not %q)", opened, kept, gone)
		}
	})
}

// The session opens where the last one was (docs/PORTALS.md, step 7): somebody
// who works in their workspace every day does not switch to it every
// morning. The home stays the door for a first sign-in, and the newest session
// is passed over when it was an operator's visit or its workspace is no longer
// the person's to open.
func TestASignInOpensWhereTheLastSessionWas(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()

	newOrg := func(t *testing.T) string {
		t.Helper()
		suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		var orgID string
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.workspaces (slug, name) VALUES ($1,$1) RETURNING id::text`,
			"last-"+suffix).Scan(&orgID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, orgID) })
		return orgID
	}
	join := func(t *testing.T, orgID, userID string) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid,$2::uuid)`, orgID, userID); err != nil {
			t.Fatal(err)
		}
	}
	// A session as the store writes one, ago before now.
	session := func(t *testing.T, userID, workspaceID string, ago time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, created_at, expires_at)
			 VALUES ($1, $2::uuid, $3::uuid, NOW() - $4::interval, NOW() + INTERVAL '1 hour')`,
			strings.Repeat("0", 32)+strings.ReplaceAll(uuid.NewString(), "-", ""), userID, workspaceID,
			ago.String()); err != nil {
			t.Fatal(err)
		}
	}
	opens := func(t *testing.T, userID string) string {
		t.Helper()
		opened, err := handlersFor(pool).LandingWorkspaceFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return opened
	}

	t.Run("a first sign-in opens at home", func(t *testing.T) {
		userID := seedUser(t, pool)
		join(t, newOrg(t), userID)
		home, err := handlersFor(pool).HomeFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if got := opens(t, userID); got != home {
			t.Errorf("opened %q, want the home %q", got, home)
		}
	})

	t.Run("the workspace the last session was in", func(t *testing.T) {
		userID := seedUser(t, pool)
		first, last := newOrg(t), newOrg(t)
		join(t, first, userID)
		join(t, last, userID)
		session(t, userID, first, 2*time.Hour)
		session(t, userID, last, time.Hour)
		if got := opens(t, userID); got != last {
			t.Errorf("opened %q, want the last one worked in %q", got, last)
		}
	})

	t.Run("a workspace they have left is passed over", func(t *testing.T) {
		userID := seedUser(t, pool)
		kept, left := newOrg(t), newOrg(t)
		join(t, kept, userID)
		join(t, left, userID)
		session(t, userID, kept, 2*time.Hour)
		session(t, userID, left, time.Hour)
		if _, err := pool.Exec(ctx, `UPDATE workspace.members SET active = false WHERE user_id = $1::uuid AND workspace_id = $2::uuid`,
			userID, left); err != nil {
			t.Fatal(err)
		}
		if got := opens(t, userID); got != kept {
			t.Errorf("opened %q, want %q (not %q, which they left)", got, kept, left)
		}
	})

	t.Run("a suspended workspace is not the door", func(t *testing.T) {
		userID := seedUser(t, pool)
		closed := newOrg(t)
		join(t, closed, userID)
		session(t, userID, closed, time.Hour)
		if _, err := pool.Exec(ctx, `UPDATE registry.workspaces SET suspended_at = NOW() WHERE id = $1::uuid`, closed); err != nil {
			t.Fatal(err)
		}
		home, err := handlersFor(pool).HomeFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if got := opens(t, userID); got != home {
			t.Errorf("opened %q, want the home %q: the workspace is suspended", got, home)
		}
	})

	t.Run("the home, when that is where they were", func(t *testing.T) {
		userID := seedUser(t, pool)
		org := newOrg(t)
		join(t, org, userID)
		home, err := handlersFor(pool).HomeFor(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		session(t, userID, org, 2*time.Hour)
		session(t, userID, home, time.Hour)
		if got := opens(t, userID); got != home {
			t.Errorf("opened %q, want the home %q, where the last session was", got, home)
		}
	})
}
