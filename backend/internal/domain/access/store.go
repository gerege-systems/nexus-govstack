/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * PostgreSQL-backed permission lookup.
 */

package access

import (
	"context"
	"maps"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// grantTTL is how long a member's effective grant is reused before it is asked
// for again. It is short because it is an authorisation answer: an
// administrator who takes a permission away on another replica has to wait this
// long for it to be true everywhere, and that wait is the whole cost of not
// running this five-table join in front of every request.
const grantTTL = 30 * time.Second

// grants is deliberately package-level. Five different components build their
// own SQLPermissionStore — the platform, documents, gov_services, esign — and a
// cache held per store would mean an administrator's change dropped one of five
// copies. Sharing it is what makes Invalidate mean anything.
var grants = memo.New[map[string]bool](grantTTL)

// GrantCache exposes the shared cache so the invalidation bus can address it,
// and so a replica told by another replica that a workspace has changed can drop
// the same entries this process's own handlers would have.
func GrantCache() *memo.Cache[map[string]bool] { return grants }

// GrantCacheName is what the bus knows this cache as.
const GrantCacheName = "grants"

// WorkspacePrefix is the key prefix covering every grant held for one workspace.
// Handlers hand this to the bus rather than calling the cache directly, so the
// drop reaches the other replicas as well as this one.
func WorkspacePrefix(workspaceID string) string { return memo.Key(workspaceID, "") }

// InvalidateWorkspace drops every cached grant belonging to one workspace in this
// process only. Prefer routing through the bus; this remains for callers that
// have no bus, such as tests.
func InvalidateWorkspace(workspaceID string) {
	grants.InvalidatePrefix(WorkspacePrefix(workspaceID))
}

// SQLPermissionStore resolves the permission codes granted to a user inside one
// workspace, walking membership → membership_roles → role_permissions.
//
// RequirePermission has existed since the first migration but had no
// implementation behind its PermissionStore interface, so nothing could
// actually enforce a permission. This is that implementation.
type SQLPermissionStore struct {
	db *pgxpool.Pool
}

func NewSQLPermissionStore(db *pgxpool.Pool) *SQLPermissionStore {
	return &SQLPermissionStore{db: db}
}

func (s *SQLPermissionStore) GetUserPermissions(ctx context.Context, workspaceID, userID string) (map[string]bool, error) {
	key := memo.Key(workspaceID, userID)
	if cached, ok := grants.Get(key); ok {
		// A copy, because the map goes out to callers that keep it: gov_services
		// hangs it off an Actor for the length of a request. One of them writing
		// to it would be granting a permission to everybody sharing the entry.
		return maps.Clone(cached), nil
	}

	rows, err := s.db.Query(ctx,
		`SELECT p.code
		   FROM workspace.members m
		   JOIN workspace.member_roles mr ON mr.member_id = m.id
		   JOIN workspace.role_permissions rp ON rp.role_id = mr.role_id
		   JOIN registry.permissions p ON p.id = rp.permission_id
		   JOIN workspace.roles r ON r.id = mr.role_id AND r.workspace_id = m.workspace_id AND r.active
		  WHERE m.workspace_id = $1 AND m.user_id = $2 AND m.active`, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		// A stream that broke halfway is a shorter list of permissions, and
		// caching it would turn one failed read into thirty seconds of a member
		// being told they may not do their job.
		return nil, err
	}
	perms := make(map[string]bool, len(codes))
	for _, code := range codes {
		perms[code] = true
	}

	grants.Put(key, perms)
	return maps.Clone(perms), nil
}
