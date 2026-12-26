package auth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/jackc/pgx/v5"
)

// WorkspaceOption is one workspace a person may act for.
type WorkspaceOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	// Type is "team" or "personal". The switcher draws the home
	// differently, and the shell hides a team's screens inside one —
	// a home has no app store and no legal identity to look at.
	Type string `json:"type"`
}

// WorkspacesForUser lists the workspaces a person holds a membership in, by name.
//
// The caller must pass a context with no workspace in it. memberships carries a
// workspace_id and is therefore under the row-level policy, so a context bound to
// the current workspace would answer this question with the one workspace the caller
// is already in — a switcher that only ever offers where you already are.
func (s *SessionStore) WorkspacesForUser(ctx context.Context, userID string) ([]WorkspaceOption, error) {
	// kind comes with them because the switcher has to say which row is the
	// person's own home. Sorted by kind first so the home is first: it is
	// where every sign-in opens (LandingWorkspaceFor), and the list reads in the
	// same order.
	//
	// Active memberships only, for the same reason SwitchWorkspace checks the
	// flag: a deactivated one is a workspace the workspace has taken back.
	// Listing it would offer a switch that is then refused with "not a
	// member", which to the person reads as a broken switcher rather than a
	// door that was closed on purpose.
	rows, err := s.db.Query(ctx,
		`SELECT t.id::text, t.name, t.slug, t.type
		   FROM workspace.members m
		   JOIN registry.workspaces t ON t.id = m.workspace_id
		  WHERE m.user_id = $1 AND m.active
		  ORDER BY (t.type <> 'personal'), t.name, t.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list workspaces for user: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (WorkspaceOption, error) {
		var option WorkspaceOption
		if err := row.Scan(&option.ID, &option.Name, &option.Slug, &option.Type); err != nil {
			return option, fmt.Errorf("read workspace option: %w", err)
		}
		return option, nil
	})
}

// SwitchWorkspace moves a live session to another workspace the same person belongs
// to, and returns the token that replaces the old one.
//
// The token is rotated rather than the row updated. A session token is the
// authority to act inside one workspace, and the workspace is what changes here; a
// token that silently means something different from what it meant a moment ago
// is the thing rotation exists to prevent. It also means the audit trail keeps
// one row per workspace a person acted in, rather than one row whose workspace column
// is only ever the last one they chose.
//
// The membership check is the authorization, and it is made here rather than by
// the caller so that no route can reach the insert without it.
//
// Like WorkspacesForUser, this needs a context with no workspace: sessions carries a
// workspace_id, and the policy's WITH CHECK would refuse a row belonging to the
// workspace being moved to.
func (s *SessionStore) SwitchWorkspace(ctx context.Context, token, workspaceID string) (string, time.Time, error) {
	if token == "" {
		return "", time.Time{}, ErrSessionInvalid
	}
	// An id that is not one is answered as one you hold no membership in, not as a failed query: an
	// /org/<slug>/… address is anybody's to type (docs/PORTALS.md, step 7), and what it gets back must not
	// tell a workspace that exists from one that does not, or from a typo.
	if _, err := uuid.Parse(workspaceID); err != nil {
		return "", time.Time{}, ErrNotAMember
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx,
		`SELECT user_id::text FROM workspace.sessions
		  WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`,
		secrethash.Hex(token)).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", time.Time{}, ErrSessionInvalid
		}
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}

	// active as well: a deactivated membership is one the workspace has
	// taken back, and switching into it would undo that with one request.
	var member bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace.members WHERE user_id = $1 AND workspace_id = $2 AND active)`,
		userID, workspaceID).Scan(&member); err != nil {
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}
	if !member {
		return "", time.Time{}, ErrNotAMember
	}

	next := newToken()
	// A switch is not a fresh sign-in: the new session expires when the old one
	// would have. Otherwise moving between two workspaces every so often would
	// extend a session indefinitely without anybody proving who they are again.
	var expiresAt time.Time
	if err := tx.QueryRow(ctx,
		// created_at is copied: it is OIDC's auth_time, and switching
		// workspace is not signing in again.
		`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, auth_method, user_agent, ip_address, expires_at, created_at, sso_session)
		 SELECT $2, user_id, $3, auth_method, user_agent, ip_address, expires_at, created_at, sso_session
		   FROM workspace.sessions WHERE token_hash = $1
		 RETURNING expires_at`,
		secrethash.Hex(token), secrethash.Hex(next), workspaceID).Scan(&expiresAt); err != nil {
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspace.sessions SET revoked_at = NOW() WHERE token_hash = $1 AND revoked_at IS NULL`,
		secrethash.Hex(token)); err != nil {
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, fmt.Errorf("switch workspace: %w", err)
	}
	return next, expiresAt, nil
}

// SetActiveWorkspaces records which workspaces a session reads across.
//
// Odoo calls this the allowed companies, and the shape is the same: a person
// ticks several of the workspaces they belong to and every list that opts in
// spans them, while new rows still go to the one they are acting in. That
// asymmetry is the safety of it, and it lives in the policies (see migration
// 00037) rather than being remembered by each caller.
//
// Every id is checked against an active membership before it is written, and
// the acting workspace is always included — a session that could read a set not
// containing the workspace it writes into would be able to create rows it
// then could not see.
func (s *SessionStore) SetActiveWorkspaces(ctx context.Context, token string, workspaceIDs []string) ([]string, error) {
	if token == "" {
		return nil, ErrSessionInvalid
	}
	// Crossing workspaces is the point, so this runs on the platform path: under
	// the caller's own policies, memberships in another workspace are not
	// visible and every id would look like one they do not hold.
	ctx = nexus.WithoutWorkspace(ctx)

	var current *string
	if err := s.db.QueryRow(ctx,
		`SELECT workspace_id::text FROM workspace.sessions
		  WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`,
		secrethash.Hex(token)).Scan(&current); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSessionInvalid
		}
		return nil, fmt.Errorf("read session: %w", err)
	}

	if current == nil {
		// A person standing in no workspace acts in none, so there is
		// nothing to read across: the selection is empty, not an error.
		return []string{}, nil
	}
	wanted := map[string]bool{*current: true}
	for _, id := range workspaceIDs {
		if id != "" {
			wanted[id] = true
		}
	}
	candidates := make([]string, 0, len(wanted))
	for id := range wanted {
		candidates = append(candidates, id)
	}

	// One query rather than one per id, and it answers with what the person
	// actually holds — an id they do not is dropped rather than refused, so a
	// stale tab that still lists a workspace somebody has left narrows
	// quietly instead of failing.
	rows, err := s.db.Query(ctx,
		`SELECT m.workspace_id::text FROM workspace.members m
		  JOIN workspace.sessions s ON s.token_hash = $1 AND s.user_id = m.user_id
		 WHERE m.workspace_id = ANY($2::uuid[]) AND m.active`,
		secrethash.Hex(token), candidates)
	if err != nil {
		return nil, fmt.Errorf("check members: %w", err)
	}
	allowed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("check members: %w", err)
	}
	sort.Strings(allowed)

	if _, err := s.db.Exec(ctx,
		`UPDATE workspace.sessions SET allowed_workspace_ids = $2::uuid[] WHERE token_hash = $1`,
		secrethash.Hex(token), allowed); err != nil {
		return nil, fmt.Errorf("save the active workspaces: %w", err)
	}
	return allowed, nil
}
