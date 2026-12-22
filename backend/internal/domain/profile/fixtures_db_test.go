// The fixture a profile test acts through: the platform's own unprivileged
// pool behind dbguard (app), and the superuser (owner) for fixtures and
// read-backs only, so row-level security is what the code under test meets.

package profile

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type linkFixture struct {
	owner  *pgxpool.Pool // the superuser: fixtures and read-backs only
	app    *pgxpool.Pool // gerege_nexus_api behind dbguard: everything under test
	suffix string
}

// caller is a session: the workspace it is acting in and the person.
// admin is what the session's claims say, which is what requireAdmin reads;
// whether the person holds the admin role in the database is a separate fact,
// set by member(), and the functions ask for that one.
type caller struct {
	workspaceID, userID string
	admin               bool
}

func (c caller) ctx() context.Context {
	ctx := nexus.WithWorkspaceID(context.Background(), c.workspaceID)
	return auth.WithUserContext(ctx, auth.UserClaims{
		UserID: c.userID, WorkspaceID: c.workspaceID, IsAdmin: c.admin,
	})
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	ctx := context.Background()
	f := &linkFixture{owner: testutil.DB(t), suffix: strings.ReplaceAll(uuid.NewString(), "-", "")[:12]}

	var apiRole bool
	if err := f.owner.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, dbguard.LoginRole).Scan(&apiRole); err != nil {
		t.Fatalf("look for the API role: %v", err)
	}
	if !apiRole {
		testutil.Skip(t, dbguard.LoginRole+" does not exist (run the migrations)")
	}

	cfg, err := pgxpool.ParseConfig(testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	// The session becomes the API's login role, so that dbguard's "role none"
	// is that role and not the superuser the connection authenticated as.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SET SESSION AUTHORIZATION `+dbguard.LoginRole)
		return err
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	f.app, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.app.Close)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, f.app); err != nil {
		t.Fatal(err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}

	// Said by the database rather than assumed: which role each path runs as.
	var current, session string
	var privileged bool
	if err := f.app.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT current_user::text, session_user::text,
		        (SELECT r.rolsuper OR r.rolbypassrls FROM pg_roles r WHERE r.rolname = current_user)`).
		Scan(&current, &session, &privileged); err != nil {
		t.Fatal(err)
	}
	if current != dbguard.LoginRole || session != dbguard.LoginRole || privileged {
		t.Fatalf("the platform path runs as %s (session %s, privileged %v); want %s, unprivileged",
			current, session, privileged, dbguard.LoginRole)
	}
	if err := f.app.QueryRow(nexus.WithWorkspaceID(ctx, uuid.NewString()),
		`SELECT current_user::text`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != dbguard.WorkspaceRole {
		t.Fatalf("a request in a workspace runs as %s; want %s", current, dbguard.WorkspaceRole)
	}
	return f
}

// org is a workspace of its own, named label and then the run's suffix.
func (f *linkFixture) org(t *testing.T, label string) (id, name string) {
	t.Helper()
	name = "Group " + f.suffix + " " + label
	if err := f.owner.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $2) RETURNING id::text`,
		"grp-"+f.suffix+"-"+strings.ToLower(label), name).Scan(&id); err != nil {
		t.Fatalf("workspace %s: %v", label, err)
	}
	t.Cleanup(func() { _, _ = f.owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, id) })
	return id, name
}

func (f *linkFixture) user(t *testing.T, label string) string {
	t.Helper()
	var id string
	if err := f.owner.QueryRow(context.Background(),
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', $2) RETURNING id::text`,
		"grp-"+f.suffix+"-"+label+"@example.mn", "Group "+label).Scan(&id); err != nil {
		t.Fatalf("person %s: %v", label, err)
	}
	t.Cleanup(func() { _, _ = f.owner.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, id) })
	return id
}

// member puts the person in the workspace, in the workspace's own rows.
func (f *linkFixture) member(t *testing.T, workspaceID, userID string, admin, active bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := f.owner.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id, active) VALUES ($1::uuid, $2::uuid, $3)`,
		workspaceID, userID, active); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if admin {
		grantAdmin(t, f.owner, workspaceID, userID)
	}
}

// grantAdmin gives a member the workspace's admin role, which is what
// workspace.administers_organisation and auth.HoldsAdminSQL both read.
func grantAdmin(t *testing.T, pool *pgxpool.Pool, workspaceID, userID string) {
	t.Helper()
	tag, err := pool.Exec(context.Background(),
		`INSERT INTO workspace.member_roles (member_id, role_id)
		 SELECT m.id, r.id
		   FROM workspace.members m
		   JOIN workspace.roles r ON r.workspace_id = m.workspace_id AND r.code = 'admin'
		  WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid`, workspaceID, userID)
	if err != nil {
		t.Fatalf("admin role: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("admin role: %d rows granted, want 1", tag.RowsAffected())
	}
}

// do sends one request as the caller through the profile's own route table.
func (f *linkFixture) do(t *testing.T, as caller, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	pass := func(next http.Handler) http.Handler { return next }
	// What auth.Handlers.RequireAdmin does: the session's claim, no database.
	requireAdmin := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if claims, err := auth.UserFromContext(r.Context()); err != nil || !claims.IsAdmin {
				httpx.Error(w, http.StatusForbidden, "forbidden: workspace administrator role required")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The caller's own context, carrying chi's routing state over: the
			// handlers read {id} from it.
			ctx := context.WithValue(as.ctx(), chi.RouteCtxKey, chi.RouteContext(r.Context()))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	New(f.app, auth.NewSessionStore(f.app, 0), nil).Routes(router, pass, requireAdmin)

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// ------------------------------------------------------------------ the SDK

// ------------------------------------------------------- the parent's answer

// ---------------------------------------------------------- the child's claim
