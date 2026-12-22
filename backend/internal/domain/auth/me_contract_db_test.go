/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/google/uuid"
)

// What the real handlers send during Maintenance has the shape of the two
// fixtures the frontend is tested against, and says "maintenance" where they
// do. me_contract_test.go holds the structs to the files; this holds the
// handlers to them, with the notices read from the settings and the table
// rather than written into a test.
func TestWhatIsSentDuringMaintenanceIsWhatTheFixturesSay(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()

	store := settings.NewStore(pool)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.platform_settings (key, value) VALUES ($1, 'true')
		 ON CONFLICT (key) DO UPDATE SET value = 'true'`, settings.Maintenance); err != nil {
		t.Fatalf("turn Maintenance on: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM registry.platform_settings WHERE key = $1`, settings.Maintenance)
	})
	if err := store.Load(ctx); err != nil {
		t.Fatalf("load the settings: %v", err)
	}

	// A person standing in no workspace — the handler then asks the database
	// for nothing but the person and the notices — and an announcement for
	// everybody (no workspace), newer than any other in the table.
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','t') RETURNING id::text`,
		"mecontract-"+suffix+"@example.mn").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	title := "mecontract-" + suffix
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.announcements (kind, title, body) VALUES ('warning', $1, 'body')`, title); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.announcements WHERE title = $1`, title)
	})

	handlers := New(Deps{DB: pool})

	// GET /me.
	request := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	request = request.WithContext(WithUserContext(request.Context(), UserClaims{UserID: userID}))
	recorder := httptest.NewRecorder()
	handlers.HandleMe(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("/me answered %d: %s", recorder.Code, recorder.Body)
	}
	var me map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &me); err != nil {
		t.Fatalf("/me is not JSON: %v", err)
	}
	fixture := wireFixture(t, "me.json").(map[string]any)
	sameShape(t, "me", fixture, me)

	notices, _ := me["notices"].([]any)
	if len(notices) < 2 {
		t.Fatalf("/me carries %d notices during Maintenance with an announcement running; want both: %s",
			len(notices), recorder.Body)
	}
	// The Maintenance window comes first, under the fixture's kind.
	wantKind := fixture["notices"].([]any)[0].(map[string]any)["kind"]
	if kind := notices[0].(map[string]any)["kind"]; kind != wantKind {
		t.Errorf("the Maintenance notice is of kind %q; the shell draws its read-only banner for %q", kind, wantKind)
	}
	// The announcement arrives as it was stored.
	announced := false
	for _, notice := range notices[1:] {
		if notice, _ := notice.(map[string]any); notice["title"] == title {
			announced = true
			if notice["kind"] != "warning" || notice["body"] != "body" {
				t.Errorf("the announcement arrived as %v; want kind warning, body body", notice)
			}
		}
	}
	if !announced {
		t.Errorf("the announcement %q is not among the notices: %s", title, recorder.Body)
	}

	// A write, refused.
	recorder = httptest.NewRecorder()
	if !handlers.RefuseIfReadOnly(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/workspace", nil), "") {
		t.Fatal("a write was let through during Maintenance")
	}
	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("the refusal answered %d, want 503", recorder.Code)
	}
	var refusal map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &refusal); err != nil {
		t.Fatalf("the refusal is not JSON: %v", err)
	}
	sameShape(t, "refusal", wireFixture(t, "maintenance_refusal.json"), refusal)
	if maintenance, _ := refusal["maintenance"].(map[string]any); maintenance["active"] != true {
		t.Errorf("the refusal does not say Maintenance is active: %s", recorder.Body)
	}
	if message, _ := refusal["error"].(string); message == "" {
		t.Errorf("the refusal carries no message for the person: %s", recorder.Body)
	}
}
