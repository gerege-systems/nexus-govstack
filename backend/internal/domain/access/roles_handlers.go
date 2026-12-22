package access

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/pgerr"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var roleCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{1,62}[a-z0-9]$`)

// The widths of workspace.roles.name (00001) and .description (00103). A longer
// value is refused here with a 400 rather than reaching the database as 22001
// and coming back as a 500. varchar counts characters, so these do too.
const (
	maxRoleName        = 255
	maxRoleDescription = 4000
)

// roleTextFits reports whether a role's name and description fit their columns.
func roleTextFits(name, description string) bool {
	return utf8.RuneCountInString(name) <= maxRoleName && utf8.RuneCountInString(description) <= maxRoleDescription
}

func (h *Handlers) HandleCreateRole(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	var req struct {
		Code        string `json:"code"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if httpx.DecodeLimited(r, &req, 1<<16) != nil {
		httpx.Error(w, 400, "invalid role payload")
		return
	}
	req.Code = strings.ToLower(strings.TrimSpace(req.Code))
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	if !roleCodePattern.MatchString(req.Code) || req.Name == "" {
		httpx.Error(w, 400, "role code or name is invalid")
		return
	}
	if !roleTextFits(req.Name, req.Description) {
		httpx.Error(w, http.StatusBadRequest, "role name or description is too long")
		return
	}
	// A role called root would be handed the root's permissions by the
	// installer in a workspace that has no root of its own.
	if req.Code == nexus.RoleRoot {
		httpx.Error(w, http.StatusConflict, "the root role is set by founding the workspace")
		return
	}
	id := uuid.NewString()
	err := h.inAccessChange(r, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `INSERT INTO workspace.roles(id,workspace_id,code,name,description) VALUES($1,$2,$3,$4,$5)`, id, workspaceID, req.Code, req.Name, req.Description); err != nil {
			return fmt.Errorf("insert the role: %w", err)
		}
		return writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "role.create", "role", id, nil, req)
	})
	if pgerr.IsUniqueViolation(err) {
		httpx.Error(w, http.StatusConflict, "role code already exists")
		return
	}
	if pgerr.IsValueTooLong(err) {
		httpx.Error(w, http.StatusBadRequest, "role name or description is too long")
		return
	}
	if err != nil {
		slog.Error("access: could not create a role", "error", err, "workspace_id", workspaceID, "role_code", req.Code)
		httpx.Error(w, http.StatusInternalServerError, "failed to create role")
		return
	}
	h.afterAccessChange(r, claims.UserID, "role.create", "role", id)
	httpx.JSON(w, 201, map[string]string{"id": id})
}

func (h *Handlers) HandleUpdateRole(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Active      bool   `json:"active"`
	}
	if httpx.DecodeLimited(r, &req, 1<<16) != nil || strings.TrimSpace(req.Name) == "" {
		httpx.Error(w, 400, "invalid role payload")
		return
	}
	if !roleTextFits(strings.TrimSpace(req.Name), strings.TrimSpace(req.Description)) {
		httpx.Error(w, http.StatusBadRequest, "role name or description is too long")
		return
	}
	var system bool
	var beforeName, beforeDesc string
	var beforeActive bool
	if h.db.QueryRow(r.Context(), `SELECT is_system,name,description,active FROM workspace.roles WHERE id=$1 AND workspace_id=$2`, id, workspaceID).Scan(&system, &beforeName, &beforeDesc, &beforeActive) != nil {
		httpx.Error(w, 404, "role not found")
		return
	}
	if system && !req.Active {
		httpx.Error(w, 409, "system roles cannot be disabled")
		return
	}
	err := h.inAccessChange(r, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `UPDATE workspace.roles SET name=$1,description=$2,active=$3 WHERE id=$4 AND workspace_id=$5`, strings.TrimSpace(req.Name), strings.TrimSpace(req.Description), req.Active, id, workspaceID); err != nil {
			return fmt.Errorf("update the role: %w", err)
		}
		return writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "role.update", "role", id, map[string]any{"name": beforeName, "description": beforeDesc, "active": beforeActive}, req)
	})
	if pgerr.IsValueTooLong(err) {
		httpx.Error(w, http.StatusBadRequest, "role name or description is too long")
		return
	}
	if err != nil {
		slog.Error("access: could not update a role", "error", err, "workspace_id", workspaceID, "role_id", id)
		httpx.Error(w, 500, "failed to update role")
		return
	}
	h.afterAccessChange(r, claims.UserID, "role.update", "role", id)
	httpx.JSON(w, 200, map[string]string{"status": "updated"})
}

func (h *Handlers) HandleDeleteRole(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	var system bool
	var code string
	if h.db.QueryRow(r.Context(), `SELECT is_system,code FROM workspace.roles WHERE id=$1 AND workspace_id=$2`, id, workspaceID).Scan(&system, &code) != nil {
		httpx.Error(w, 404, "role not found")
		return
	}
	if system {
		httpx.Error(w, 409, "system roles cannot be deleted")
		return
	}
	if err := h.inAccessChange(r, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM workspace.roles WHERE id=$1 AND workspace_id=$2`, id, workspaceID); err != nil {
			return fmt.Errorf("delete the role: %w", err)
		}
		return writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "role.delete", "role", id, map[string]string{"code": code}, nil)
	}); err != nil {
		slog.Error("access: could not delete a role", "error", err, "workspace_id", workspaceID, "role_id", id)
		httpx.Error(w, 500, "failed to delete role")
		return
	}
	h.afterAccessChange(r, claims.UserID, "role.delete", "role", id)
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handlers) HandleSetRolePermissions(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	var req struct {
		Permissions []string `json:"permissions"`
	}
	if httpx.DecodeLimited(r, &req, 1<<16) != nil {
		httpx.Error(w, 400, "invalid permission payload")
		return
	}
	var code string
	if h.db.QueryRow(r.Context(), `SELECT code FROM workspace.roles WHERE id=$1 AND workspace_id=$2 AND active`, id, workspaceID).Scan(&code) != nil {
		httpx.Error(w, 404, "active role not found")
		return
	}
	if code == "admin" {
		httpx.Error(w, 409, "administrator permissions are managed automatically")
		return
	}
	if code == nexus.RoleRoot {
		httpx.Error(w, http.StatusForbidden, "root permissions are managed automatically")
		return
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(req.Permissions))
	for _, p := range req.Permissions {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			clean = append(clean, p)
		}
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.ServerError(w, r, err, "failed to start permission update")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	var valid int
	if len(clean) > 0 {
		if err = tx.QueryRow(r.Context(), `SELECT count(*) FROM registry.permissions WHERE code=ANY($1)`, clean).Scan(&valid); err != nil || valid != len(clean) {
			httpx.Error(w, 400, "one or more permissions are unknown")
			return
		}
	}
	before, err := collectStrings(r.Context(), tx, `SELECT p.code FROM workspace.role_permissions rp JOIN registry.permissions p ON p.id=rp.permission_id WHERE rp.role_id=$1 ORDER BY p.code`, id)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the current permissions")
		return
	}
	// A root-only permission is the root's alone: not granted to, nor taken
	// from, any role by hand.
	var rootOnly string
	err = tx.QueryRow(r.Context(), `
		SELECT p.code FROM registry.permissions p
		 WHERE p.root_only
		   AND (p.code = ANY($2)) <> EXISTS(SELECT 1 FROM workspace.role_permissions rp WHERE rp.role_id=$1 AND rp.permission_id=p.id)
		 LIMIT 1`, id, clean).Scan(&rootOnly)
	if err == nil {
		httpx.Error(w, http.StatusForbidden, "permission "+rootOnly+" belongs only to the workspace's root and cannot be granted or revoked by hand")
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		httpx.ServerError(w, r, err, "failed to validate root-only permissions")
		return
	}
	if _, err = tx.Exec(r.Context(), `DELETE FROM workspace.role_permissions WHERE role_id=$1`, id); err != nil {
		httpx.ServerError(w, r, err, "failed to clear permissions")
		return
	}
	if len(clean) > 0 {
		_, err = tx.Exec(r.Context(), `INSERT INTO workspace.role_permissions(role_id,permission_id) SELECT $1,id FROM registry.permissions WHERE code=ANY($2)`, id, clean)
	}
	if err == nil {
		err = writeAccessChange(r.Context(), tx, workspaceID, claims.UserID, "role.permissions", "role", id, before, clean)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		slog.Error("access: could not save role permissions", "error", err, "workspace_id", workspaceID, "role_id", id)
		httpx.Error(w, 500, "failed to save permissions")
		return
	}
	h.afterAccessChange(r, claims.UserID, "role.permissions", "role", id)
	httpx.JSON(w, 200, map[string]string{"status": "updated"})
}
