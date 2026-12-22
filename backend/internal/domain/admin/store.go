/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package admin

import (
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	appcatalog "github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// The deployment's App Store is the part of the catalogue its administrator
// offers (registry.local_apps): people and teams install only from it. An app
// that ships with the binary is always offered and needs no row.

// CodeUnknownApp is an id the catalogue does not have.
const CodeUnknownApp = "unknown_app"

// Catalog is what the administration needs of the app catalogue.
type Catalog interface {
	Apps() []catalog.CatalogApp
	Shipped(appID string) bool
}

// StoreApp is one catalogue app as the administrator sees it.
type StoreApp struct {
	ID          string   `json:"id"`
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Type        string   `json:"type"`
	Surfaces    []string `json:"surfaces"`
	Tools       bool     `json:"tools"`
	Offered     bool     `json:"offered"`
	Shipped     bool     `json:"shipped"`
}

// HandleListStore: GET /api/v1/admin/apps → {"apps":[…]}.
func (h *Handlers) HandleListStore(w http.ResponseWriter, r *http.Request) {
	local, err := appcatalog.LocalApps(dbguard.OnPlatformPath(r.Context()), h.db)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the App Store")
		return
	}
	out := []StoreApp{}
	if h.catalog != nil {
		for _, app := range h.catalog.Apps() {
			shipped := h.catalog.Shipped(app.ID)
			surfaces := app.Manifest.Surfaces
			if surfaces == nil {
				surfaces = []string{}
			}
			out = append(out, StoreApp{
				ID: app.ID, Slug: app.Slug, Name: app.Name, Description: app.Description, Type: app.Manifest.Type,
				Surfaces: surfaces, Tools: app.Manifest.External != nil && app.Manifest.External.MCPURL != "",
				Offered: shipped || local[app.ID], Shipped: shipped,
			})
		}
	}
	slices.SortFunc(out, func(a, b StoreApp) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		return 0
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"apps": out})
}

// HandleOffer: PUT /api/v1/admin/apps/{id} → 204. Idempotent.
func (h *Handlers) HandleOffer(w http.ResponseWriter, r *http.Request) {
	h.changeStore(w, r, true)
}

// HandleWithdraw: DELETE /api/v1/admin/apps/{id} → 204. Who installed it keeps
// it; nobody new can install it.
func (h *Handlers) HandleWithdraw(w http.ResponseWriter, r *http.Request) {
	h.changeStore(w, r, false)
}

func (h *Handlers) changeStore(w http.ResponseWriter, r *http.Request, offer bool) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	known := h.catalog != nil && slices.ContainsFunc(h.catalog.Apps(), func(a catalog.CatalogApp) bool { return a.ID == id })
	if !known {
		httpx.ErrorCode(w, http.StatusNotFound, CodeUnknownApp, "no such app in the catalogue")
		return
	}
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		query, action := `DELETE FROM registry.local_apps WHERE app_id = $1`, "admin.app.withdrawn"
		args := []any{id}
		if offer {
			query, action = `INSERT INTO registry.local_apps (app_id, added_by) VALUES ($1, $2::uuid) ON CONFLICT DO NOTHING`, "admin.app.offered"
			args = append(args, claims.UserID)
		}
		tag, err := tx.Exec(ctx, query, args...)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, action, id, nil)
	})
	if err != nil {
		httpx.ServerError(w, r, err, "could not change the App Store")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
