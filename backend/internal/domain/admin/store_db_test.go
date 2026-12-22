/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/admin"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

type fixedCatalog []catalog.CatalogApp

func (c fixedCatalog) Apps() []catalog.CatalogApp { return c }
func (fixedCatalog) Shipped(id string) bool       { return id == "mn.test.store.core" }

var testCatalog = fixedCatalog{
	{ID: "mn.test.store.notes", Slug: "store-notes", Name: "Notes", Manifest: catalog.Manifest{Type: catalog.TypeExternal,
		Surfaces: []string{catalog.SurfaceUser}, External: &catalog.ExternalSpec{LaunchURL: "https://notes.example.mn/", MCPURL: "https://notes.example.mn/mcp"}}},
	{ID: "mn.test.store.core", Slug: "store-core", Name: "Core"},
}

// The administrator decides what the deployment's App Store offers: an app
// from the catalogue goes in and comes out, each change on the record; one
// the catalogue does not have is refused; a shipped app is always offered.
func TestTheAdministratorChoosesWhatTheAppStoreOffers(t *testing.T) {
	f := newFixture(t)
	// The catalogue sync's part: every catalogue app has its registry row.
	for _, app := range testCatalog {
		if _, err := f.owner.Exec(context.Background(),
			`INSERT INTO registry.apps (id, slug, name) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`, app.ID, app.Slug, app.Name); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = f.owner.Exec(context.Background(), `DELETE FROM registry.apps WHERE id LIKE 'mn.test.store.%'`)
	})
	offered := func() map[string]admin.StoreApp {
		rec := f.do(t, f.admin, freshToken, http.MethodGet, "/api/v1/admin/apps", "")
		var body struct{ Apps []admin.StoreApp }
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		out := map[string]admin.StoreApp{}
		for _, a := range body.Apps {
			out[a.ID] = a
		}
		return out
	}
	apps := offered()
	if apps["mn.test.store.notes"].Offered || !apps["mn.test.store.notes"].Tools || !apps["mn.test.store.core"].Offered {
		t.Fatalf("before: %+v", apps)
	}
	if rec := f.do(t, f.admin, freshToken, http.MethodPut, "/api/v1/admin/apps/mn.test.store.notes", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("offer: %d %s", rec.Code, rec.Body)
	}
	if !offered()["mn.test.store.notes"].Offered || f.audited(t, f.admin, "admin.app.offered", "mn.test.store.notes") != 1 {
		t.Fatal("the app was not offered, or not on the record")
	}
	if rec := f.do(t, f.admin, staleToken, http.MethodDelete, "/api/v1/admin/apps/mn.test.store.notes", ""); rec.Code == http.StatusNoContent {
		t.Fatal("a stale sign-in withdrew an app")
	}
	if rec := f.do(t, f.admin, freshToken, http.MethodDelete, "/api/v1/admin/apps/mn.test.store.notes", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("withdraw: %d", rec.Code)
	}
	if offered()["mn.test.store.notes"].Offered || f.audited(t, f.admin, "admin.app.withdrawn", "mn.test.store.notes") != 1 {
		t.Fatal("the app was not withdrawn, or not on the record")
	}
	refused(t, f.do(t, f.admin, freshToken, http.MethodPut, "/api/v1/admin/apps/mn.nowhere", ""), http.StatusNotFound, admin.CodeUnknownApp, "an unknown app")
}
