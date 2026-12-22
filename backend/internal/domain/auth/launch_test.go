/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Until an administrator launches the site, no route signs anybody in: every one of
// them ends in IssueSession, and it refuses with 403.
func TestNobodySignsInBeforeLaunch(t *testing.T) {
	pool := testutil.DB(t)
	// The settings are loaded, and the handlers run, as the API runs them: on
	// the platform path, as gerege_nexus_api. pool is the superuser, for the row.
	app := testutil.AppPool(t)

	store := settings.NewStore(app)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO registry.platform_settings (key, value) VALUES ($1, 'false')
		 ON CONFLICT (key) DO UPDATE SET value = 'false'`, settings.Launched); err != nil {
		t.Fatalf("close the site: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.platform_settings WHERE key = $1`, settings.Launched)
	})
	if err := store.Load(context.Background()); err != nil {
		t.Fatalf("load the settings: %v", err)
	}

	handlers := New(Deps{DB: app})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	_, _, err := handlers.IssueSession(req, "00000000-0000-0000-0000-000000000001", "", "password")
	if !errors.Is(err, ErrNotLaunched) {
		t.Fatalf("got %v, want ErrNotLaunched", err)
	}
	rec := httptest.NewRecorder()
	ReportSessionFailure(rec, err)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("answered %d, want 403", rec.Code)
	}
}
