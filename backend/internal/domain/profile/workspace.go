// What a workspace is called, and what the person using it prefers.
//
// A team is a name, as in Claude or ChatGPT: there is no legal profile behind
// it. The person's preferences follow them between workspaces.

package profile

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Workspace is the workspace as a screen shows it.
type Workspace struct {
	WorkspaceID string `json:"workspace_id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Type        string `json:"type"`
}

// maxWorkspaceName is the longest name a team may carry, as registry.create_team allows.
const maxWorkspaceName = 100

// HandleGetWorkspaceProfile answers any member of the workspace.
func (h *Handlers) HandleGetWorkspaceProfile(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}
	var o Workspace
	if err := h.db.QueryRow(r.Context(),
		`SELECT id::text, slug, name, type FROM registry.workspaces WHERE id = $1`, workspaceID).
		Scan(&o.WorkspaceID, &o.Slug, &o.Name, &o.Type); err != nil {
		httpx.ServerError(w, r, err, "could not load the workspace")
		return
	}
	httpx.JSON(w, http.StatusOK, o)
}

// HandleUpdateWorkspaceProfile renames the workspace; it is mounted behind requireAdmin.
func (h *Handlers) HandleUpdateWorkspaceProfile(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if httpx.DecodeLimited(r, &body, 1<<12) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid payload")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxWorkspaceName {
		httpx.Error(w, http.StatusBadRequest, "a name of 1 to 100 characters is required")
		return
	}
	if _, err := h.db.Exec(r.Context(),
		`UPDATE registry.workspaces SET name = $1 WHERE id = $2`, name, workspaceID); err != nil {
		httpx.ServerError(w, r, err, "could not save the workspace")
		return
	}
	actor, _ := auth.UserFromContext(r.Context())
	audit.Record(r.Context(), workspaceID, actor.UserID, "workspace.renamed", "workspace", map[string]any{"name": name})
	h.HandleGetWorkspaceProfile(w, r)
}

// Preferences are the person's own, and follow them between workspaces.
type Preferences struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Locale   string `json:"locale"`
	Timezone string `json:"timezone"`
}

func (h *Handlers) HandleGetPreferences(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var p Preferences
	if err := h.db.QueryRow(r.Context(),
		`SELECT u.name, u.email, u.phone, u.locale, u.timezone
		   FROM registry.users u WHERE u.id = $1`, claims.UserID).
		Scan(&p.Name, &p.Email, &p.Phone, &p.Locale, &p.Timezone); err != nil {
		slog.Error("workspace: could not read preferences", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not load your preferences")
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func (h *Handlers) HandleUpdatePreferences(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}

	var body struct {
		Name     *string `json:"name"`
		Phone    *string `json:"phone"`
		Locale   *string `json:"locale"`
		Timezone *string `json:"timezone"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, "malformed request body")
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) == "" {
		httpx.Error(w, http.StatusBadRequest, "a name cannot be empty")
		return
	}
	// The email is deliberately not editable here. It is the login and the
	// address a verification link goes to, so changing it is a proof-of-address
	// flow rather than a text field — see emailverify.
	if _, err := h.db.Exec(r.Context(),
		`UPDATE registry.users SET
		     name     = COALESCE($2, name),
		     phone    = COALESCE($3, phone),
		     locale   = COALESCE($4, locale),
		     timezone = COALESCE($5, timezone)
		 WHERE id = $1`,
		claims.UserID, body.Name, body.Phone, body.Locale, body.Timezone); err != nil {
		slog.Error("workspace: could not save preferences", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not save your preferences")
		return
	}
	h.HandleGetPreferences(w, r)
}
