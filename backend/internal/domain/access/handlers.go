package access

import (
	"log/slog"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// maxOverviewRows bounds each list the access screens read. A workspace
// with more roles or members than this is told so by `*truncated` rather than
// handed a response the size of its whole directory; the screen writes one row
// at a time, so a truncated list hides rows but can never revoke them.
const maxOverviewRows = 500

// adminSetLockSQL serialises the changes to who holds which role in one
// workspace ($1), until the transaction ends. Any other path that changes a
// workspace's roles must take the same key, so two demotions wait for each
// other.
const adminSetLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('access.admins:' || $1::uuid::text, 0))`

type accessRole struct {
	ID          string   `json:"id"`
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Active      bool     `json:"active"`
	System      bool     `json:"system"`
	Permissions []string `json:"permissions"`
}

type accessPermission struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	App         string `json:"app"`
	// RootOnly is the workspace's root's alone; the screen shows it and
	// cannot hand it out.
	RootOnly bool `json:"root_only"`
}

func (h *Handlers) HandleAccessOverview(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT r.id::text,r.code,r.name,r.description,r.active,r.is_system,
		       COALESCE(array_agg(p.code ORDER BY p.code) FILTER (WHERE p.code IS NOT NULL),'{}')
		FROM workspace.roles r
		LEFT JOIN workspace.role_permissions rp ON rp.role_id=r.id
		LEFT JOIN registry.permissions p ON p.id=rp.permission_id
		WHERE r.workspace_id=$1 GROUP BY r.id ORDER BY r.is_system DESC,r.name LIMIT $2`, workspaceID, maxOverviewRows+1)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to load roles")
		return
	}
	// A stream that fails partway through leaves rows.Next() returning false —
	// exactly like a clean end. CollectRows reports it, so the screen never
	// renders a short list as if it were the whole one, and the administrator
	// never saves that truncated view back, silently revoking whatever fell off
	// the end.
	roles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (accessRole, error) {
		var v accessRole
		err := row.Scan(&v.ID, &v.Code, &v.Name, &v.Description, &v.Active, &v.System, &v.Permissions)
		return v, err
	})
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read roles")
		return
	}

	rows, err = h.db.Query(r.Context(), `SELECT code,name,description,split_part(code,'.',1),root_only FROM registry.permissions ORDER BY split_part(code,'.',1),code`)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to load permissions")
		return
	}
	permissions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[accessPermission])
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read permissions")
		return
	}

	rolesTruncated := len(roles) > maxOverviewRows
	if rolesTruncated {
		roles = roles[:maxOverviewRows]
	}
	httpx.JSON(w, http.StatusOK, map[string]any{
		"roles": roles, "permissions": permissions, "roles_truncated": rolesTruncated,
	})
}

func (h *Handlers) HandleSetMemberRoles(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	var req struct {
		Roles []string `json:"roles"`
	}
	if httpx.DecodeLimited(r, &req, 1<<16) != nil {
		httpx.Error(w, 400, "invalid role assignment payload")
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.ServerError(w, r, err, "failed to start role assignment")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	var exists bool
	if tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM workspace.members WHERE id=$1 AND workspace_id=$2)`, id, workspaceID).Scan(&exists) != nil || !exists {
		httpx.Error(w, 404, "membership not found")
		return
	}
	// One change to a workspace's role assignments at a time, held to the
	// commit and taken before anything below is read: two changes cannot each
	// count the other's administrator as the one who remains.
	//
	// Lock order, the same on every path: this lock first, the workspace's
	// registry.workspaces row second — here that is the key writeAccessChange's
	// row takes on it below. Nothing above this
	// line may lock the workspace row.
	if _, err = tx.Exec(r.Context(), adminSetLockSQL, workspaceID); err != nil {
		httpx.ServerError(w, r, err, "failed to start role assignment")
		return
	}
	seen := map[string]bool{}
	clean := []string{}
	for _, v := range req.Roles {
		if !seen[v] {
			seen[v] = true
			clean = append(clean, v)
		}
	}
	var valid int
	if len(clean) > 0 {
		_ = tx.QueryRow(r.Context(), `SELECT count(*) FROM workspace.roles WHERE workspace_id=$1 AND active AND id=ANY($2)`, workspaceID, clean).Scan(&valid)
		if valid != len(clean) {
			httpx.Error(w, 400, "one or more roles are invalid or inactive")
			return
		}
	}
	before, err := collectStrings(r.Context(), tx, `SELECT role_id::text FROM workspace.member_roles WHERE member_id=$1 ORDER BY role_id`, id)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the current role assignment")
		return
	}
	// Root is the founder's, set by founding the workspace; nobody assigns
	// or removes it here. Handing it to someone else is a transfer of the
	// workspace, which this screen does not do (out of scope for now).
	var rootChanges bool
	if err = tx.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM workspace.member_roles mr JOIN workspace.roles r ON r.id=mr.role_id WHERE mr.member_id=$1 AND r.code=$4)
		    <> EXISTS(SELECT 1 FROM workspace.roles r WHERE r.id=ANY($2) AND r.workspace_id=$3 AND r.code=$4)`,
		id, clean, workspaceID, nexus.RoleRoot).Scan(&rootChanges); err != nil {
		httpx.ServerError(w, r, err, "failed to validate the root assignment")
		return
	}
	if rootChanges {
		httpx.Error(w, http.StatusForbidden, "the root role belongs to the director who founded the workspace and cannot be assigned or removed")
		return
	}
	// Taking admin away: never from the owner, and never from the last
	// active member who holds it (a deactivated administrator cannot sign in
	// to the workspace, so they are not who it is left with).
	var removedAdmin, owner bool
	if err = tx.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM workspace.member_roles mr JOIN workspace.roles r ON r.id=mr.role_id WHERE mr.member_id=$1 AND r.code='admin')
		   AND NOT EXISTS(SELECT 1 FROM workspace.roles r WHERE r.id=ANY($2) AND r.workspace_id=$3 AND r.code='admin'),
		       EXISTS(SELECT 1 FROM workspace.member_roles mr JOIN workspace.roles r ON r.id=mr.role_id WHERE mr.member_id=$1 AND r.code=$4)`,
		id, clean, workspaceID, nexus.RoleRoot).Scan(&removedAdmin, &owner); err != nil {
		httpx.ServerError(w, r, err, "failed to validate administrator assignment")
		return
	}
	if removedAdmin && owner {
		httpx.ErrorCode(w, http.StatusForbidden, "owner", "the owner stays an administrator")
		return
	}
	if removedAdmin {
		if err = keepsAnAdmin(r.Context(), tx, workspaceID, id); refused(w, err) {
			return
		} else if err != nil {
			httpx.ServerError(w, r, err, "failed to validate administrators")
			return
		}
	}
	if _, err = tx.Exec(r.Context(), `DELETE FROM workspace.member_roles WHERE member_id=$1`, id); err == nil && len(clean) > 0 {
		_, err = tx.Exec(r.Context(), `INSERT INTO workspace.member_roles(member_id,role_id) SELECT $1,id FROM workspace.roles WHERE workspace_id=$2 AND active AND id=ANY($3)`, id, workspaceID, clean)
	}
	if err == nil {
		err = writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "member.roles", "member", id, before, clean)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		slog.Error("access: could not assign roles", "error", err, "workspace_id", workspaceID, "member_id", id)
		httpx.Error(w, 500, "failed to assign roles")
		return
	}
	h.afterAccessChange(r, claims.UserID, "member.roles", "member", id)
	httpx.JSON(w, 200, map[string]string{"status": "updated"})
}
