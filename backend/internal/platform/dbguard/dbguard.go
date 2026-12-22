// Package dbguard binds a pooled database connection to the workspace the caller
// is acting for, so PostgreSQL row-level security can enforce the isolation the
// application layer already intends.
//
// Every query in this codebase carries `WHERE workspace_id = $1`, and that stays
// the primary control. This is the layer underneath it: a handler that forgets
// the clause — in a module written next year, by somebody who has not read
// every other module — returns nothing rather than another workspace's rows.
//
// How it works: pgxpool hands out a connection per query, and BeforeAcquire
// runs with the acquiring request's context. That is the one place that knows
// both which physical connection is about to be used and whose request is about
// to use it, so it is where the binding is made.
//
//	workspace in context     → SET ROLE gerege_nexus_workspace, app.current_workspace = <id>
//	person in context     → SET ROLE gerege_nexus_workspace, no workspace at all
//	neither               → SET ROLE NONE (the login role; see LoginRole)
//
// A fourth value rides along: app.current_user, whenever the request has
// resolved claims. Most policies do not read it — they isolate by workspace,
// which is what almost everything on this platform belongs to. The ones that do
// are the tables that belong to a *person* rather than to a workspace, where
// the thing being isolated is the human being and the isolation key has to be
// the human being too. It is set on every bound connection rather than only for
// those, because a binding that is sometimes present is one a policy author has
// to reason about.
//
// The last case is not a gap, it is the platform path, and it is the reason
// this design needed no change to a single existing query. Signing in has no
// workspace yet; resolving a session is what discovers the workspace; the OAuth
// callback and the e-mail verification landing are reached by people who have
// not signed in; the housekeeping sweeps deliberately cross every workspace. All
// of those run as the login role and see everything, exactly as they always
// have. Since migration 00115 that login role need not be the owner: LoginRole
// sees everything through a `platform_path` policy of its own, and cannot
// alter a table, switch a policy off or reach the host the way postgres can.
//
// The person path is the case that had nowhere to go. Somebody signed in with
// no workspace is not the platform and must not borrow its role — that would
// hand the least privileged caller on the system the most privileged connection
// on it. They are bound to the workspace role with no workspace, which is the
// strictest binding this package can make: every workspace policy compares a
// column to a NULL and matches nothing, and the tables that are the person's
// own match on app.current_user instead. It has to be asked for rather than
// inferred from "there are claims but no workspace", because that is also the
// shape of nexus.WithoutWorkspace — a deliberate step onto the platform path,
// taken by handlers that mean to cross workspaces. The marker lives in
// pkg/nexus beside that function for exactly that reason: WithoutWorkspace has
// to be able to clear it, or a citizen who has just been accepted into an
// workspace could never switch into it.
package dbguard

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// WorkspaceRole is the unprivileged role the workspace-scoped policies are written
// for. Migration 00029 creates it as gerege_nexus_app and migration 00079 gives
// it the precise name below. "App" had come to mean three unrelated things: a
// database request role, a module somebody installs, and the platform binary.
// "Workspace" names only whose behalf the query runs on. The role owns nothing.
const WorkspaceRole = "gerege_nexus_workspace"

// LoginRole is the role migration 00115 creates for DATABASE_URL: LOGIN, not a
// superuser, no BYPASSRLS, owning nothing, a member of WorkspaceRole so this
// package can SET ROLE to it. The platform path (no workspace) runs as it, and reaches the protected tables through the
// `platform_path` policy that migration writes for this role alone.
//
// There is deliberately no separate "platform" role to SET ROLE to: the process
// can always RESET ROLE back to whatever it logged in as, so the login role is
// the ceiling on what the process can do, and it is what has to be small.
const LoginRole = "gerege_nexus_api"

// OnPlatformPath takes a context off every binding this package would apply —
// the workspace and the person scope — so the queries made with it run as the
// login role.
//
// Named, rather than done with context.Background() at the call site, so that
// the request's deadline, trace and cancellation survive, and so that every
// step onto the platform path is one grep away. Like nexus.WithoutWorkspace it
// must only follow an authorisation check the caller has already made.
func OnPlatformPath(ctx context.Context) context.Context {
	return nexus.WithoutWorkspace(ctx)
}

// bindStatement sets all three variables in one round trip.
//
// `role` is an ordinary GUC, so set_config assigns it exactly as SET ROLE would
// and the whole binding costs one message rather than two. Both values are
// parameters: the workspace id arrives from a session row, and building this
// string by concatenation would put a SET ROLE one quote away from user data.
const bindStatement = `SELECT set_config('role', $1, false), ` +
	`set_config('app.current_workspace', $2, false), set_config('app.allowed_workspaces', $3, false), ` +
	`set_config('app.current_user', $4, false)`

// allowedLiteral renders the read set as PostgreSQL's array literal, which is
// what the policy casts. Empty stays empty rather than becoming '{}': the
// policy reads that as "no workspaces at all", where an unset value means
// "fall back to the one being acted in" — which is every session that has not
// asked for more.
func allowedLiteral(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "{" + strings.Join(ids, ",") + "}"
}

// Guard installs the binding and reports whether it is live.
//
// It starts disabled. Enable is called after Probe has confirmed the database
// is actually carrying the policies, because a pool that tried to SET ROLE to a
// role that does not exist would fail every acquisition — an outage caused by
// the security control, on a deployment whose migrations had not caught up.
type Guard struct {
	enabled atomic.Bool
	// probed is set once a Probe has completed: the guard is on, or the
	// database has no isolation to switch on. Readiness waits for this, not for
	// enabled, so a deployment legitimately without the policies still serves.
	probed atomic.Bool
	// loginPrivileged is true when DATABASE_URL signs in as a superuser, a
	// role with BYPASSRLS, a role that can SET ROLE to one, or the owner of a
	// table with row-level security. Everything
	// above is then advisory: such a connection can RESET ROLE and turn the
	// policies off. See checkLoginRole.
	loginPrivileged atomic.Bool
}

// loginPrivilegedGauge exports checkLoginRole's verdict as
// `db_login_role_privileged` (1 or 0) on the default registry /metrics serves.
// A label-less vector rather than a plain gauge so the series is absent, not a
// reassuring 0, until checkLoginRole has actually run.
var loginPrivilegedGauge = promauto.NewGaugeVec(prometheus.GaugeOpts{
	Name: "db_login_role_privileged",
	Help: "1 when the API's database login role is a superuser, has BYPASSRLS, can become one or owns a row-secured table",
}, nil)

// Install attaches the binding to a pool configuration. It must be called
// before the pool is created, and takes effect only once Probe succeeds.
//
// PrepareConn rather than the older BeforeAcquire: the two cannot coexist —
// pgxpool ignores BeforeAcquire entirely when PrepareConn is set — so a library
// or a later change that reaches for the current hook would silently switch
// this one off, and the isolation would be gone with nothing to show for it.
func (g *Guard) Install(cfg *pgxpool.Config) {
	// The platform's clock, on every connection this pool hands out.
	//
	// It sits here rather than beside the pool because this is the one place
	// every pool in this codebase is configured — production's in
	// internal/server/run.go and every database-backed test's — and a second call
	// somebody has to remember is how a timezone bug comes back. It is a
	// connection parameter rather than a statement, so it is set once when the
	// connection is made and costs nothing per query.
	//
	// What it decides: `created_at::date`, `CURRENT_DATE`, `date_trunc` and
	// every other reduction of an instant to a calendar. Postgres stores
	// timestamptz as an instant; the session's zone is what reads it. Left to
	// the server's default the answer would be UTC, and a daily figure for a
	// Mongolian office would end at eight in the morning — see
	// pkg/nexus/clock.go.
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = nexus.TimezoneName()

	cfg.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		if !g.enabled.Load() {
			return true, nil
		}
		role, workspaceID, allowed := "none", "", ""
		// Empty when nobody is signed in, which is the honest answer and the
		// safe one: a policy comparing a column to NULL matches no row, so an
		// unbound connection reads nothing rather than everything.
		var userID string
		if claims, err := nexus.UserFromContext(ctx); err == nil {
			userID = claims.UserID
		}
		id, idErr := nexus.WorkspaceID(ctx)
		switch {
		case idErr == nil && id != "":
			role, workspaceID = WorkspaceRole, id
			// Only ever widened by the session, and only past the same
			// membership check that produced the acting workspace.
			allowed = allowedLiteral(nexus.AllowedWorkspaces(ctx))
		case nexus.IsUserScoped(ctx) && userID != "":
			// The workspace role with nothing to be a workspace of. Deliberately
			// after the case above: somebody who is in a workspace reads it
			// as one, and the person plane's marker does not take that away.
			role = WorkspaceRole
		}
		if _, err := conn.Exec(ctx, bindStatement, role, workspaceID, allowed, userID); err != nil {
			// False destroys the connection rather than handing over one whose
			// workspace binding is whatever the previous request left behind — the
			// failure this package exists to prevent. The error travels with it
			// so the query fails saying why, instead of pgxpool working through
			// the pool and reporting that it ran out of attempts.
			slog.Error("dbguard: could not bind the connection to a workspace",
				"role", role, "error", err)
			return false, fmt.Errorf("dbguard: could not bind the connection to workspace %q: %w",
				workspaceID, err)
		}
		return true, nil
	}
}

// Enabled reports whether the binding is being applied.
func (g *Guard) Enabled() bool { return g.enabled.Load() }

// Probed reports whether a Probe has completed without error — whether or not
// it could switch the guard on. False means no probe has reached the database
// yet, or every one has failed.
func (g *Guard) Probed() bool { return g.probed.Load() }

// Probe checks that the database can enforce what the guard assumes, and turns
// the guard on if it can.
//
// A deployment whose migrations have not reached 00079 is a normal state during
// a rollout, and it is left running with the application-level filtering it has
// always had rather than being taken down. It is reported at WARN because a
// deployment that stays in that state is running with one layer, not two.
func (g *Guard) Probe(ctx context.Context, pool *pgxpool.Pool) error {
	g.checkLoginRole(ctx, pool)

	var roleExists, policiesExist bool
	err := pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1),
		       EXISTS (SELECT 1 FROM pg_policies
		                WHERE schemaname = 'workspace' AND policyname = 'workspace_isolation')`,
		WorkspaceRole).Scan(&roleExists, &policiesExist)
	if err != nil {
		return fmt.Errorf("dbguard: could not inspect the database: %w", err)
	}
	if !roleExists || !policiesExist {
		slog.Warn("dbguard: row-level workspace isolation is not installed; "+
			"the application filter is the only layer",
			"role_present", roleExists, "policies_present", policiesExist,
			"remedy", "run the database migrations up to 00169_baseline")
		g.probed.Store(true)
		return nil
	}

	// The role has to be reachable from whoever we connect as. If it is not,
	// enabling the guard would break every workspace-scoped query, so this is
	// checked before anything is switched on rather than discovered by traffic.
	//
	// One connection is held for both halves of the check. Two Exec calls would
	// be free to land on two different pooled connections, and the first of them
	// would go back to the pool still wearing the role — which nothing would
	// correct until the guard is on and starts rebinding on every acquisition.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("dbguard: could not take a connection to verify the role: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, bindStatement, WorkspaceRole, "", "", ""); err != nil {
		return fmt.Errorf("dbguard: cannot assume %s (grant it to the login role in DATABASE_URL): %w",
			WorkspaceRole, err)
	}
	if _, err := conn.Exec(ctx, bindStatement, "none", "", "", ""); err != nil {
		return fmt.Errorf("dbguard: cannot return to the login role: %w", err)
	}

	g.enabled.Store(true)
	g.probed.Store(true)
	slog.Info("dbguard: row-level workspace isolation is active", "role", WorkspaceRole)
	return nil
}

// loginRoleStatement asks about the role DATABASE_URL signed in as — session_user,
// not current_user, which a bound connection has changed. "Can become" is
// membership in any superuser or BYPASSRLS role: SET ROLE to it is one
// statement away. A superuser is a member of every role, which only repeats
// what rolsuper already says.
//
// The last column is ownership of a table with row-level security, directly
// or through a role it is a member of. FORCE ROW LEVEL SECURITY holds an owner
// to the policies, but ALTER TABLE … NO FORCE (or DISABLE) is the owner's to
// run — one statement away, like the membership above. gerege_nexus_api owns
// nothing; a login role that ran the migrations owns everything.
const loginRoleStatement = `
	SELECT session_user::text, r.rolsuper, r.rolbypassrls,
	       EXISTS (SELECT 1 FROM pg_roles p
	                WHERE (p.rolsuper OR p.rolbypassrls) AND p.oid <> r.oid
	                  AND pg_has_role(r.oid, p.oid, 'MEMBER')),
	       EXISTS (SELECT 1 FROM pg_class c
	                WHERE c.relrowsecurity AND pg_has_role(r.oid, c.relowner, 'MEMBER'))
	  FROM pg_roles r WHERE r.rolname = session_user`

// checkLoginRole reports a login role that is outside row-level security.
//
// It does not refuse to start. Every deployment before migration 00115
// connects as postgres, and taking them down on upgrade would be an outage
// caused by the fix; the switch is the operator's (docs/OPERATIONS.md). What it
// does instead is make the state impossible to miss: an ERROR on every start in
// production, `db_login_role_privileged` = 1 for an alert, and
// LoginPrivileged for the configuration warnings.
func (g *Guard) checkLoginRole(ctx context.Context, pool *pgxpool.Pool) {
	var login string
	var super, bypass, canBecome, owns bool
	if err := pool.QueryRow(ctx, loginRoleStatement).Scan(&login, &super, &bypass, &canBecome, &owns); err != nil {
		slog.Warn("dbguard: could not inspect the database login role", "error", err)
		return
	}
	privileged := super || bypass || canBecome || owns
	g.loginPrivileged.Store(privileged)
	value := 0.0
	if privileged {
		value = 1
	}
	loginPrivilegedGauge.WithLabelValues().Set(value)
	if !privileged {
		slog.Info("dbguard: the database login role is unprivileged", "role", login)
		return
	}
	attrs := []any{"role", login, "superuser", super, "bypassrls", bypass, "can_become_privileged", canBecome,
		"owns_protected_table", owns, "remedy", "point DATABASE_URL at " + LoginRole + " (docs/OPERATIONS.md)"}
	if config.IsProduction() {
		slog.Error("dbguard: the API connects to the database as a privileged role; "+
			"row-level security is advisory for this process", attrs...)
		return
	}
	slog.Info("dbguard: the API connects to the database as a privileged role", attrs...)
}

// LoginPrivileged reports whether the last Probe found the login role to be a
// superuser, BYPASSRLS, able to become one, or the owner of a row-secured
// table. False before any Probe.
func (g *Guard) LoginPrivileged() bool { return g.loginPrivileged.Load() }

// ProbeUntilEnabled keeps probing until the guard is on or ctx is cancelled.
//
// It exists for the startup this process explicitly tolerates: the database
// being unreachable when the API comes up. /ready reports that, the pool
// reconnects on its own, and traffic starts working the moment the database
// does — but the guard is switched on by a probe, and a probe that ran once
// against nothing would leave the process serving that traffic for the rest of
// its life with the isolation switched off and nothing saying so.
//
// Connections acquired between the database returning and the probe succeeding
// are not bound. That window is bounded by interval and only exists on a
// degraded start; every acquisition after it is bound.
func (g *Guard) ProbeUntilEnabled(ctx context.Context, pool *pgxpool.Pool, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if g.Enabled() {
			return
		}
		probeCtx, cancel := context.WithTimeout(ctx, interval)
		err := g.Probe(probeCtx, pool)
		cancel()
		if err != nil {
			slog.Warn("dbguard: still cannot enable workspace isolation", "error", err)
			continue
		}
		if g.Enabled() {
			return
		}
	}
}
