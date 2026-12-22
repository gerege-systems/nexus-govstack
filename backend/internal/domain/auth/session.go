package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// SessionCookieName is the session cookie's name outside production; a
// production deployment uses security.HostSessionCookie. security.SessionCookie
// says which, and is what the code reads and writes.
const SessionCookieName = security.WorkspaceSessionCookie

// DefaultSessionTTL bounds how long a single login stays valid when nothing
// says otherwise. The value the platform uses comes from sessionTTL below,
// which asks the settings registry (session.ttl, SESSION_TTL) first; this is
// what a store constructed without one falls back to, and the setting's
// default is the same twelve hours.
const DefaultSessionTTL = 12 * time.Hour

// DefaultIdleTimeout ends a session nobody has used.
//
// It answers a different question from DefaultSessionTTL: not "how long may
// one sign-in last" but "how long may an unattended machine keep somebody
// signed in". Eight hours of work should never be interrupted, and a screen
// left in a shared office should not still be signed in after lunch.
//
// The desktop clients are why this is a duration rather than something
// tighter: a native client sitting open on somebody's second monitor is doing
// nothing for long stretches and must not be signed out for it. Deployments
// that want a stricter rule set SESSION_IDLE_TIMEOUT; setting it to 0 turns
// the timeout off and leaves only the absolute lifetime.
const DefaultIdleTimeout = 90 * time.Minute

// touchInterval is how stale last_seen_at may get before it is written again.
// Without it every authenticated read would carry a write.
const touchInterval = time.Minute

// HoldsAdminSQL is an SQL predicate: the workspace.memberships row aliased m
// holds its own workspace's active admin role. The one definition of "is this
// member an administrator" that sessions, sign-in and the access screen share.
const HoldsAdminSQL = `EXISTS (SELECT 1 FROM workspace.member_roles admin_mr
	JOIN workspace.roles admin_r ON admin_r.id = admin_mr.role_id
	WHERE admin_mr.member_id = m.id AND admin_r.workspace_id = m.workspace_id
	  AND admin_r.code = 'admin' AND admin_r.active)`

// IdleTimeoutFromEnv reads SESSION_IDLE_TIMEOUT as a Go duration ("45m", "2h").
// An unset or unreadable value gives the default; "0" turns it off.
//
// Still exported and still reading the environment, because the environment is
// still the fallback — but the value the platform actually uses now comes from
// idleTimeout below, which asks the settings registry first. A deployment that
// only sets the variable behaves exactly as it did.
func IdleTimeoutFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SESSION_IDLE_TIMEOUT"))
	if raw == "" {
		return DefaultIdleTimeout
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed < 0 {
		slog.Warn("SESSION_IDLE_TIMEOUT is not a duration; using the default",
			"value", raw, "default", DefaultIdleTimeout)
		return DefaultIdleTimeout
	}
	return parsed
}

// idleTimeout is what Resolve enforces, read per request rather than captured
// at construction.
//
// Per request because the point of making it a setting is that changing it
// takes effect — an operator who shortens the timeout during an incident
// should not have to restart the platform to mean it. The read is a map lookup
// behind a read lock, which is what the store exists to make cheap.
func (s *SessionStore) idleTimeout() time.Duration {
	if settings.Default == nil {
		// No store: the value captured at construction, which is the
		// environment or the default. This is every test and the first moments
		// of a process.
		return s.idle
	}
	return settings.Duration(settings.SessionIdleTimeout)
}

// sessionTTL is the lifetime Create gives a new session, read per sign-in
// rather than captured at construction, the way idleTimeout is per request.
//
// Only new sessions: the lifetime is written into the row as expires_at when
// the session is issued, and Resolve compares with that, so changing the
// setting moves nobody who is already signed in — in either direction. The
// registry refuses a value outside its bounds (one hour to ninety days), so a
// typo cannot issue a session that ends at once or never.
func (s *SessionStore) sessionTTL() time.Duration {
	if settings.Default == nil {
		// No store: the lifetime the caller constructed this with.
		return s.ttl
	}
	if ttl := settings.Duration(settings.SessionTTL); ttl > 0 {
		return ttl
	}
	return s.ttl
}

var ErrSessionInvalid = errors.New("session is invalid or expired")

// ErrNotAMember is returned when somebody asks to act for a workspace they hold no
// membership in. It is deliberately distinct from ErrSessionInvalid: the
// session is fine, the destination is not.
var ErrNotAMember = errors.New("no membership in that workspace")

// SessionStore issues and resolves opaque server-side session tokens.
//
// Tokens are 256 bits of crypto/rand output; only their SHA-256 digest is
// persisted, so a database leak cannot be replayed as a login.
type SessionStore struct {
	db   *pgxpool.Pool
	ttl  time.Duration
	idle time.Duration
}

func NewSessionStore(db *pgxpool.Pool, ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &SessionStore{db: db, ttl: ttl, idle: IdleTimeoutFromEnv()}
}

// HashSessionToken is the digest a session row is found by.
//
// Exported so code outside this package that finds a session by its token
// produces exactly the digest Resolve looks for.
func HashSessionToken(token string) string { return secrethash.Hex(token) }

// NewSessionToken mints a token in the same shape as this package's own.
// The error is always nil (crypto/rand.Read cannot fail since Go 1.24); the
// signature is kept for callers outside this package.
func NewSessionToken() (string, error) { return newToken(), nil }

func newToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// Create issues a new session and returns the plaintext token. The token is
// shown to the caller exactly once — only its digest is stored.
func (s *SessionStore) Create(ctx context.Context, userID, workspaceID, authMethod, userAgent, ip string) (string, time.Time, error) {
	token := newToken()

	// An empty workspace is a person signing in as themselves, and it has to reach
	// the database as NULL rather than as the empty string: the column is a
	// uuid, and "" is not one. Since 00094 the column admits NULL, which is how
	// somebody who belongs to no workspace has a session at all.
	var workspace any
	if workspaceID != "" {
		workspace = workspaceID
	}

	if authMethod == "" {
		authMethod = "password"
	}

	// The expiry is the lifetime added to the database's clock, not to this
	// process's: Resolve compares it with the database's NOW(), and a replica
	// whose clock runs ahead or behind would otherwise issue sessions that are
	// shorter or longer than the lifetime by exactly that much.
	//
	// Only for an active account: every way of signing in ends here, so an
	// account a deployment administrator switched off gets no session by any of them.
	var expiresAt time.Time
	err := s.db.QueryRow(ctx,
		`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, auth_method, user_agent, ip_address, expires_at)
		 SELECT $1, u.id, $3, $4, $5, $6, NOW() + $7::interval
		   FROM registry.users u
		  WHERE u.id = $2::uuid AND u.active
		 RETURNING expires_at`,
		secrethash.Hex(token), userID, workspace, authMethod, userAgent, ip, s.sessionTTL().String()).Scan(&expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, ErrAccountInactive
	}
	if err != nil {
		return "", time.Time{}, fmt.Errorf("persist session: %w", err)
	}

	return token, expiresAt, nil
}

// Resolve validates a token and returns the claims bound to it.
//
// The membership join is a check and not a lookup: a session naming an
// workspace the person has since been removed from must stop working at
// once, rather than at whatever hour it would have expired. It was an inner
// join for exactly that, and is now a left join with the same condition spelled
// out, because since 00094 a session may name no workspace at all — and an
// inner join answers "no membership" and "no workspace" with the same empty
// result, which would have signed every citizen out.
func (s *SessionStore) Resolve(ctx context.Context, token string) (UserClaims, error) {
	if token == "" {
		return UserClaims{}, ErrSessionInvalid
	}

	// Validating and touching in one statement, because this runs in front of
	// every authenticated request and a second round trip here is a second
	// round trip everywhere. The UPDATE writes at most once a minute per
	// session; the rest of the time its WHERE matches nothing and the CTE costs
	// an index lookup.
	//
	// The idle timeout is handed over as a length and measured from the
	// database's NOW(), the clock last_seen_at was written with; a cutoff taken
	// from this process's clock would be off by however far the two disagree.
	// NULL is the timeout turned off, so the query does not have to branch.
	var idleTimeout any
	if idle := s.idleTimeout(); idle > 0 {
		idleTimeout = idle.String()
	}

	var claims UserClaims
	err := s.db.QueryRow(ctx,
		`WITH live AS (
		    SELECT id FROM workspace.sessions
		     WHERE token_hash = $1
		       AND revoked_at IS NULL
		       AND expires_at > NOW()
		       AND ($2::interval IS NULL OR last_seen_at > NOW() - $2::interval)
		), touched AS (
		    UPDATE workspace.sessions SET last_seen_at = NOW()
		     WHERE id IN (SELECT id FROM live)
		       AND last_seen_at < NOW() - $3::interval
		)
		SELECT s.user_id::text, COALESCE(s.workspace_id::text, ''), u.email, u.name,
		        ARRAY(SELECT a::text FROM unnest(s.allowed_workspace_ids) a
		               WHERE EXISTS (SELECT 1 FROM workspace.members am
		                              WHERE am.workspace_id = a AND am.user_id = s.user_id
		                                AND am.active)) AS allowed,
		        EXISTS (
		            SELECT 1 FROM workspace.members m
		            WHERE m.workspace_id=s.workspace_id AND m.user_id=s.user_id
		              AND `+HoldsAdminSQL+`
		        ) AS is_admin
		   FROM workspace.sessions s
		   JOIN live ON live.id = s.id
		   JOIN registry.users u ON u.id = s.user_id
		   LEFT JOIN workspace.members sm
		          ON sm.workspace_id = s.workspace_id AND sm.user_id = s.user_id
		  WHERE u.active AND (s.workspace_id IS NULL OR (sm.user_id IS NOT NULL AND sm.active))`,
		secrethash.Hex(token), idleTimeout, touchInterval.String()).
		Scan(&claims.UserID, &claims.WorkspaceID, &claims.Email, &claims.Name, &claims.AllowedWorkspaceIDs,
			&claims.IsAdmin)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UserClaims{}, ErrSessionInvalid
		}
		return UserClaims{}, fmt.Errorf("resolve session: %w", err)
	}

	return claims, nil
}

// Revoke invalidates a single session. Revoking an unknown token is a no-op so
// that logout never leaks whether a token existed.
func (s *SessionStore) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.Exec(ctx,
		`UPDATE workspace.sessions SET revoked_at = NOW() WHERE token_hash = $1 AND revoked_at IS NULL`,
		secrethash.Hex(token))
	return err
}
