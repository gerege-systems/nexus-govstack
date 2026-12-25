/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package admin_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/admin"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/me"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/credentials"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// freshTokens is the step-up checker: a token is fresh when the test says so.
type freshTokens map[string]bool

func (f freshTokens) SignedInWithin(_ context.Context, token string, _ time.Duration) (time.Time, bool, error) {
	return time.Now(), f[token], nil
}

// standingKey carries how the test says the caller signed in: "" is a passkey
// a minute ago, "password" a password alone, "old" a passkey nine hours ago.
type standingKey struct{}

type standings struct{}

func (standings) StandingOfCaller(ctx context.Context) (auth.Standing, error) {
	switch ctx.Value(standingKey{}) {
	case "password":
		return auth.Standing{Found: true, Age: time.Minute}, nil
	case "old":
		return auth.Standing{Found: true, Age: 9 * time.Hour, SecondFactor: true}, nil
	default:
		return auth.Standing{Found: true, Age: time.Minute, SecondFactor: true}, nil
	}
}

// The tokens the fixture's sessions carry.
const (
	freshToken = "fresh"
	staleToken = "stale"
)

type fixture struct {
	owner  *pgxpool.Pool
	router chi.Router
	admin  string // the administrator's id
	email  string // and address
	// forgotten is every workspace whose cached suspension was dropped.
	forgotten []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	owner, app := testutil.DB(t), testutil.AppPool(t)
	alone(t, owner)

	nexus.Provide[nexus.FreshSignInChecker](freshTokens{freshToken: true})
	t.Cleanup(func() { nexus.Provide[nexus.FreshSignInChecker](nil) })

	email := user(t, owner)
	if _, err := admin.Promote(context.Background(), app, email); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := owner.QueryRow(context.Background(),
		`SELECT id::text FROM registry.users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}

	f := &fixture{owner: owner, admin: id, email: email}
	router := chi.NewRouter()
	// The session middleware's part: the claims and the token, from headers the
	// test sets, so each request says who it is.
	session := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := nexus.UserClaims{
				UserID:  r.Header.Get("X-Test-User"),
				IsAdmin: r.Header.Get("X-Test-Workspace-Admin") != "",
			}
			ctx := nexus.WithSessionToken(nexus.WithUser(r.Context(), claims), r.Header.Get("X-Test-Token"))
			ctx = context.WithValue(ctx, standingKey{}, r.Header.Get("X-Test-Standing"))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	admin.NewHandlers(app, settings.NewStore(app), credentials.NewStore(app), func(id string) { f.forgotten = append(f.forgotten, id) }, testCatalog, standings{}).Routes(router, session)
	f.router = router
	return f
}

// do sends a request as userID with the given token; headers adds the rest.
func (f *fixture) do(t *testing.T, userID, token, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Test-User", userID)
	req.Header.Set("X-Test-Token", token)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func refused(t *testing.T, rec *httptest.ResponseRecorder, status int, code, what string) {
	t.Helper()
	if rec.Code != status || !strings.Contains(rec.Body.String(), code) {
		t.Fatalf("%s answered %d %s; want %d %s", what, rec.Code, rec.Body.String(), status, code)
	}
}

// audited reports how many audit rows actor wrote for action about resource.
func (f *fixture) audited(t *testing.T, actor, action, resource string) int {
	t.Helper()
	var n int
	if err := f.owner.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.audit_events
		  WHERE workspace_id IS NULL AND user_id = $1 AND action = $2 AND resource = $3`,
		actor, action, resource).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Only somebody whose own account is the deployment's administrator gets in:
// not a workspace's administrator, and not an administrator wearing somebody
// else's account.
func TestOnlyADeploymentAdministratorActingAsThemselvesIsLetIn(t *testing.T) {
	f := newFixture(t)
	var other string
	if err := f.owner.QueryRow(context.Background(),
		`SELECT id::text FROM registry.users WHERE email = $1`, user(t, f.owner)).Scan(&other); err != nil {
		t.Fatal(err)
	}

	refused(t, f.do(t, other, freshToken, http.MethodGet, "/api/v1/admin/settings", "", "X-Test-Workspace-Admin", "1"),
		http.StatusForbidden, admin.CodeNotAdmin, "a workspace's administrator")
	if rec := f.do(t, f.admin, staleToken, http.MethodGet, "/api/v1/admin/settings", ""); rec.Code != http.StatusOK {
		t.Fatalf("an administrator reading the settings answered %d: %s", rec.Code, rec.Body.String())
	}
}

// A change needs a fresh sign-in, is checked against the setting's own rule,
// and is recorded twice: in the setting's history and in the audit trail.
func TestChangingASettingNeedsAFreshSignInAndLeavesATrail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	key := settings.AccessMode
	t.Cleanup(func() {
		_, _ = f.owner.Exec(ctx, `DELETE FROM registry.platform_settings WHERE key = $1`, key)
		_, _ = f.owner.Exec(ctx, `DELETE FROM platform.platform_settings_history WHERE changed_by::text = $1`, f.admin)
	})
	path := "/api/v1/admin/settings/" + key
	body := `{"value":"` + settings.AccessPrivate + `","reason":"a test"}`

	refused(t, f.do(t, f.admin, staleToken, http.MethodPut, path, body),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "a change from a stale session")
	refused(t, f.do(t, f.admin, freshToken, http.MethodPut, path, `{"value":"sideways"}`),
		http.StatusBadRequest, admin.CodeInvalidValue, "a value the setting does not accept")
	refused(t, f.do(t, f.admin, freshToken, http.MethodPut, "/api/v1/admin/settings/no.such.setting", body),
		http.StatusNotFound, admin.CodeUnknownSetting, "an unknown setting")

	if rec := f.do(t, f.admin, freshToken, http.MethodPut, path, body); rec.Code != http.StatusOK {
		t.Fatalf("the change answered %d: %s", rec.Code, rec.Body.String())
	}
	var value, by string
	if err := f.owner.QueryRow(ctx,
		`SELECT s.value, h.changed_by::text FROM registry.platform_settings s
		   JOIN platform.platform_settings_history h ON h.key = s.key
		  WHERE s.key = $1 ORDER BY h.changed_at DESC LIMIT 1`, key).Scan(&value, &by); err != nil {
		t.Fatal(err)
	}
	if value != settings.AccessPrivate || by != f.admin {
		t.Fatalf("stored %q by %q; want %q by the administrator", value, by, settings.AccessPrivate)
	}
	if n := f.audited(t, f.admin, "admin.setting.changed", key); n != 1 {
		t.Fatalf("audit rows for the change = %d, want 1", n)
	}

	rec := f.do(t, f.admin, staleToken, http.MethodGet, "/api/v1/admin/settings/history?key="+key, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), f.email) {
		t.Fatalf("the history answered %d and should name who changed it: %s", rec.Code, rec.Body.String())
	}
}

// A key goes in and never comes back out, not even to the administrator who
// wrote it; clearing one needs no fresh sign-in, because a leaked key must be
// removable at once.
func TestACredentialIsWrittenButNeverReadBack(t *testing.T) {
	t.Setenv(security.EncryptionKeyEnv, "a-passphrase-for-this-test")
	f := newFixture(t)
	ctx := context.Background()
	name := credentials.GeminiAPIKey
	t.Cleanup(func() {
		_, _ = f.owner.Exec(ctx, `DELETE FROM platform.platform_credentials WHERE name = $1`, name)
	})
	const secret = "AIza-the-secret-under-test-1234"
	path := "/api/v1/admin/credentials/" + name
	body := `{"value":"` + secret + `"}`

	refused(t, f.do(t, f.admin, staleToken, http.MethodPut, path, body),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "a key from a stale session")
	refused(t, f.do(t, f.admin, freshToken, http.MethodPut, path, `{"value":"  "}`),
		http.StatusBadRequest, admin.CodeEmptyValue, "an empty key")
	if rec := f.do(t, f.admin, freshToken, http.MethodPut, path, body); rec.Code != http.StatusNoContent {
		t.Fatalf("writing the key answered %d: %s", rec.Code, rec.Body.String())
	}

	rec := f.do(t, f.admin, freshToken, http.MethodGet, "/api/v1/admin/credentials", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("the list answered %d and must never carry the key: %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Credentials []credentials.Status `json:"credentials"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range listed.Credentials {
		found = found || (c.Name == name && c.Source == "database")
	}
	if !found {
		t.Fatalf("the list does not show %s as stored: %s", name, rec.Body.String())
	}
	var details string
	if err := f.owner.QueryRow(ctx,
		`SELECT coalesce(string_agg(details::text, ''), '') FROM workspace.audit_events
		  WHERE user_id = $1 AND action = 'admin.credential.set' AND resource = $2`, f.admin, name).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if f.audited(t, f.admin, "admin.credential.set", name) != 1 || strings.Contains(details, secret) {
		t.Fatalf("the audit row must record the write and not the key: %q", details)
	}

	if rec := f.do(t, f.admin, staleToken, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("clearing the key from a stale session answered %d: %s", rec.Code, rec.Body.String())
	}
	var left int
	if err := f.owner.QueryRow(ctx, `SELECT count(*) FROM platform.platform_credentials WHERE name = $1`, name).Scan(&left); err != nil || left != 0 {
		t.Fatalf("stored rows after clearing = %d, %v", left, err)
	}
}

// An administrator grants another (fresh sign-in) and revokes one (none
// needed), but never the last.
func TestAdministratorsAreGrantedAndRevokedButNeverTheLast(t *testing.T) {
	f := newFixture(t)
	next := user(t, f.owner)
	grant := `{"email":"` + next + `"}`

	refused(t, f.do(t, f.admin, staleToken, http.MethodPost, "/api/v1/admin/admins", grant),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "a grant from a stale session")
	refused(t, f.do(t, f.admin, freshToken, http.MethodPost, "/api/v1/admin/admins", `{"email":"nobody@example.mn"}`),
		http.StatusNotFound, admin.CodeNoSuchUser, "a grant to nobody")

	rec := f.do(t, f.admin, freshToken, http.MethodPost, "/api/v1/admin/admins", grant)
	if rec.Code != http.StatusOK {
		t.Fatalf("the grant answered %d: %s", rec.Code, rec.Body.String())
	}
	var granted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &granted); err != nil || granted.ID == "" {
		t.Fatalf("the grant's answer %s: %v", rec.Body.String(), err)
	}
	if f.audited(t, f.admin, "admin.granted", granted.ID) != 1 {
		t.Fatal("the grant left no audit row")
	}
	if rec := f.do(t, f.admin, staleToken, http.MethodGet, "/api/v1/admin/admins", ""); !strings.Contains(rec.Body.String(), next) {
		t.Fatalf("the list does not show the new administrator: %s", rec.Body.String())
	}

	if rec := f.do(t, f.admin, staleToken, http.MethodDelete, "/api/v1/admin/admins/"+granted.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("the revoke answered %d: %s", rec.Code, rec.Body.String())
	}
	refused(t, f.do(t, f.admin, staleToken, http.MethodDelete, "/api/v1/admin/admins/"+f.admin, ""),
		http.StatusConflict, admin.CodeLastAdmin, "revoking the last administrator")
	if f.audited(t, f.admin, "admin.revoked", f.admin) != 0 {
		t.Fatal("a refused revoke left an audit row")
	}
}

// idOf is the id of the account with this address.
func (f *fixture) idOf(t *testing.T, email string) string {
	t.Helper()
	var id string
	if err := f.owner.QueryRow(context.Background(),
		`SELECT id::text FROM registry.users WHERE email = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// workspace writes a workspace as the superuser; owner is set for a personal one.
func (f *fixture) workspace(t *testing.T, kind, owner string) string {
	t.Helper()
	ctx := context.Background()
	slug := "adm-" + strings.ToLower(rand.Text()[:12])
	var id string
	if err := f.owner.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name, type, owner_user_id)
		 VALUES ($1, $1, $2, NULLIF($3, '')::uuid) RETURNING id::text`, slug, kind, owner).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.owner.Exec(ctx, `DELETE FROM registry.workspaces WHERE id::text = $1`, id) })
	return id
}

// session writes a live session for userID, in workspaceID when it is not empty.
func (f *fixture) session(t *testing.T, userID, workspaceID string) string {
	t.Helper()
	var id string
	if err := f.owner.QueryRow(context.Background(),
		`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, expires_at)
		 VALUES ($1, $2::uuid, NULLIF($3, '')::uuid, NOW() + INTERVAL '1 hour') RETURNING id::text`,
		strings.Repeat("0", 32)+strings.ToLower(rand.Text()[:26])+"000000", userID, workspaceID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) revoked(t *testing.T, sessionID string) bool {
	t.Helper()
	var revoked bool
	if err := f.owner.QueryRow(context.Background(),
		`SELECT revoked_at IS NOT NULL FROM workspace.sessions WHERE id::text = $1`, sessionID).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	return revoked
}

// Suspending a team workspace closes it and signs out everyone in it at once;
// reopening it needs a fresh sign-in, and is refused for one being deleted.
func TestSuspendingAWorkspaceStopsEveryoneInIt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	member := f.idOf(t, user(t, f.owner))
	team := f.workspace(t, "team", "")
	if _, err := f.owner.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, team, member); err != nil {
		t.Fatal(err)
	}
	inside, elsewhere := f.session(t, member, team), f.session(t, member, "")
	path := "/api/v1/admin/workspaces/" + team + "/suspension"
	// An application let in, which has yet to exchange the code it was sent.
	client := "app_suspended_" + team
	if _, err := f.owner.Exec(ctx,
		`INSERT INTO workspace.oauth2_clients (workspace_id, client_id, client_name, client_type)
		 VALUES ($1::uuid, $2, 'Suspended', 'public')`, team, client); err != nil {
		t.Fatal(err)
	}
	if _, err := f.owner.Exec(ctx,
		`INSERT INTO workspace.oauth2_authorization_codes
		        (code_hash, client_id, workspace_id, user_id, redirect_uri, code_challenge, expires_at)
		 VALUES (encode(sha256($1::bytea), 'hex'), $2, $3::uuid, $4::uuid, 'https://client.test/cb', 'x', NOW() + INTERVAL '5 minutes')`,
		[]byte(client), client, team, member); err != nil {
		t.Fatal(err)
	}

	refused(t, f.do(t, f.admin, staleToken, http.MethodPost, path, `{"reason":" "}`),
		http.StatusBadRequest, admin.CodeReasonRequired, "a suspension without a reason")
	refused(t, f.do(t, f.admin, staleToken, http.MethodPost,
		"/api/v1/admin/workspaces/"+f.workspace(t, "personal", member)+"/suspension", `{"reason":"spam"}`),
		http.StatusConflict, admin.CodeNotATeam, "suspending a personal workspace")

	if rec := f.do(t, f.admin, staleToken, http.MethodPost, path, `{"reason":"spam"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("the suspension answered %d: %s", rec.Code, rec.Body.String())
	}
	var reason string
	if err := f.owner.QueryRow(ctx,
		`SELECT suspension_reason FROM registry.workspaces WHERE id::text = $1 AND suspended_at IS NOT NULL`, team).Scan(&reason); err != nil || reason != "spam" {
		t.Fatalf("the workspace is not suspended for the reason given: %q, %v", reason, err)
	}
	if !f.revoked(t, inside) || f.revoked(t, elsewhere) {
		t.Fatal("the session in the workspace must end, and the member's session elsewhere must not")
	}
	var codes int
	if err := f.owner.QueryRow(ctx,
		`SELECT count(*) FROM workspace.oauth2_authorization_codes WHERE client_id = $1`, client).Scan(&codes); err != nil || codes != 0 {
		t.Fatalf("%d codes can still be exchanged for tokens in the workspace, %v", codes, err)
	}
	if len(f.forgotten) != 1 || f.forgotten[0] != team || f.audited(t, f.admin, "admin.workspace.suspended", team) != 1 {
		t.Fatalf("the suspension must reach every replica and the trail: forgotten %v", f.forgotten)
	}

	refused(t, f.do(t, f.admin, staleToken, http.MethodDelete, path, ""),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "reopening from a stale session")
	if rec := f.do(t, f.admin, freshToken, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("reopening answered %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := f.owner.Exec(ctx,
		`UPDATE registry.workspaces SET suspended_at = NOW(), deletion_scheduled_at = NOW() + INTERVAL '30 days'
		  WHERE id::text = $1`, team); err != nil {
		t.Fatal(err)
	}
	refused(t, f.do(t, f.admin, freshToken, http.MethodDelete, path, ""),
		http.StatusConflict, admin.CodeBeingDeleted, "reopening a workspace being deleted")
}

// A founder may delete a suspended team and an administrator suspend one being
// deleted, but taking the deletion back never lifts the suspension: only an
// administrator does, and the team then waits as its founder left it.
func TestAFounderCannotLiftASuspension(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	founder := f.idOf(t, user(t, f.owner))
	founders := me.New(testutil.AppPool(t))
	for _, suspendedFirst := range []bool{true, false} {
		var team string
		if err := f.owner.QueryRow(ctx, `SELECT registry.create_team($1::uuid, 'Suspended')::text`, founder).Scan(&team); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = f.owner.Exec(ctx, `DELETE FROM registry.workspaces WHERE id = $1::uuid`, team) })
		path := "/api/v1/admin/workspaces/" + team + "/suspension"
		steps := []func(){
			func() {
				if rec := f.do(t, f.admin, staleToken, http.MethodPost, path, `{"reason":"phishing"}`); rec.Code != http.StatusNoContent {
					t.Fatalf("the suspension answered %d: %s", rec.Code, rec.Body.String())
				}
			},
			func() {
				if _, err := founders.DeleteWorkspace(ctx, founder, team); err != nil {
					t.Fatalf("the founder could not delete: %v", err)
				}
			},
		}
		if !suspendedFirst {
			slices.Reverse(steps)
		}
		for _, step := range steps {
			step()
		}

		if err := founders.RestoreWorkspace(ctx, founder, team); !errors.Is(err, me.ErrNotFounder) {
			t.Errorf("suspended first %v: the founder's restore answered %v, want a refusal", suspendedFirst, err)
		}
		state := func() (closed bool, reason string) {
			t.Helper()
			if err := f.owner.QueryRow(ctx,
				`SELECT suspended_at IS NOT NULL, suspension_reason FROM registry.workspaces WHERE id = $1::uuid`, team).Scan(&closed, &reason); err != nil {
				t.Fatal(err)
			}
			return closed, reason
		}
		if closed, reason := state(); !closed || reason != "phishing" || f.audited(t, f.admin, "admin.workspace.suspended", team) != 1 {
			t.Errorf("suspended first %v: the suspension is gone: closed %v, reason %q", suspendedFirst, closed, reason)
		}

		if rec := f.do(t, f.admin, freshToken, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
			t.Fatalf("lifting the suspension answered %d: %s", rec.Code, rec.Body.String())
		}
		if closed, _ := state(); !closed {
			t.Errorf("suspended first %v: lifting the suspension cancelled the founder's deletion", suspendedFirst)
		}
		refused(t, f.do(t, f.admin, freshToken, http.MethodDelete, path, ""),
			http.StatusConflict, admin.CodeBeingDeleted, "reopening a team its founder is deleting")
		if err := founders.RestoreWorkspace(ctx, founder, team); err != nil {
			t.Errorf("suspended first %v: the founder could not take their own deletion back: %v", suspendedFirst, err)
		}
		if closed, _ := state(); closed {
			t.Errorf("suspended first %v: the restored team is still closed", suspendedFirst)
		}
	}
}

// Locking an account ends everything it holds; the administrator cannot lock
// themselves, and unlocking needs a fresh sign-in and brings nothing back.
func TestLockingAnAccountEndsEverySession(t *testing.T) {
	f := newFixture(t)
	email := user(t, f.owner)
	target := f.idOf(t, email)
	live := f.session(t, target, "")
	path := "/api/v1/admin/users/" + target + "/lock"

	refused(t, f.do(t, f.admin, staleToken, http.MethodPost, "/api/v1/admin/users/"+f.admin+"/lock", `{"reason":"x"}`),
		http.StatusConflict, admin.CodeSelf, "locking oneself")
	if rec := f.do(t, f.admin, staleToken, http.MethodPost, path, `{"reason":"stolen"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("the lock answered %d: %s", rec.Code, rec.Body.String())
	}
	if !f.revoked(t, live) || f.audited(t, f.admin, "admin.user.locked", target) != 1 {
		t.Fatal("the lock must end the account's sessions and leave a trail")
	}
	rec := f.do(t, f.admin, staleToken, http.MethodPost, "/api/v1/admin/users/search", `{"q":"`+email+`"}`)
	if !strings.Contains(rec.Body.String(), `"active":false`) {
		t.Fatalf("the search should show the account locked: %s", rec.Body.String())
	}

	refused(t, f.do(t, f.admin, staleToken, http.MethodDelete, path, ""),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "unlocking from a stale session")
	if rec := f.do(t, f.admin, freshToken, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("unlocking answered %d: %s", rec.Code, rec.Body.String())
	}
	if !f.revoked(t, live) {
		t.Fatal("unlocking must not bring a revoked session back")
	}
	refused(t, f.do(t, f.admin, freshToken, http.MethodDelete, "/api/v1/admin/users/00000000-0000-0000-0000-000000000000/lock", ""),
		http.StatusNotFound, admin.CodeNoSuchUser, "unlocking nobody")
}

// An administrator who signed in with a password alone, or a working day ago,
// is turned away from the administration; a passkey or e-ID sign-in today is
// let in. A phished password does not open the deployment.
func TestTheAdministrationAsksForMoreThanAPassword(t *testing.T) {
	f := newFixture(t)
	refused(t, f.do(t, f.admin, freshToken, http.MethodGet, "/api/v1/admin/admins", "", "X-Test-Standing", "password"),
		http.StatusForbidden, admin.CodeSecondFactor, "an administrator with a password alone")
	refused(t, f.do(t, f.admin, freshToken, http.MethodGet, "/api/v1/admin/admins", "", "X-Test-Standing", "old"),
		http.StatusForbidden, nexus.FreshSignInRequiredCode, "an administrator signed in nine hours ago")
	if rec := f.do(t, f.admin, freshToken, http.MethodGet, "/api/v1/admin/admins", ""); rec.Code != http.StatusOK {
		t.Fatalf("an administrator with a passkey answered %d %s", rec.Code, rec.Body.String())
	}
}

// The settings' history is a record, not a draft: the API's own role can add
// to it and read it, and cannot rewrite or remove what an administrator did.
func TestTheSettingsHistoryCannotBeRewritten(t *testing.T) {
	app := testutil.AppPool(t)
	ctx := dbguard.OnPlatformPath(context.Background())
	for _, q := range []string{
		`UPDATE platform.platform_settings_history SET reason = 'rewritten'`,
		`DELETE FROM platform.platform_settings_history`,
	} {
		if _, err := app.Exec(ctx, q); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("%s: err=%v, want permission denied", q, err)
		}
	}
}
