/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The workspace's name and the person's own settings.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/domain/profile/...
 */

package profile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type profileFixture struct {
	pool        *pgxpool.Pool
	router      chi.Router
	sessions    *auth.SessionStore
	workspaceID string
	userID      string
	otherID     string // a second workspace, to prove nothing leaks between them
	// mail is what the relay was handed (email_db_test.go); noRelay and
	// relayFails stand in for a deployment without one and one that is down.
	mail       []sentMail
	noRelay    bool
	relayFails bool
}

type sentMail struct{ to, subject, body string }

func newProfileFixture(t *testing.T) *profileFixture {
	t.Helper()
	ctx := context.Background()
	pool := testutil.DB(t)

	newWorkspace := func(prefix string) string {
		var id string
		if err := pool.QueryRow(ctx,
			`INSERT INTO registry.workspaces (slug, name) VALUES ($1 || substr(gen_random_uuid()::text, 1, 8), 'Profile test')
			 RETURNING id::text`, prefix).Scan(&id); err != nil {
			t.Fatalf("workspace: %v", err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, id) })
		return id
	}

	f := &profileFixture{
		pool:        pool,
		sessions:    auth.NewSessionStore(pool, 0),
		workspaceID: newWorkspace("prof-"),
		otherID:     newWorkspace("other-"),
	}

	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, is_admin)
		 VALUES ('prof-' || substr(gen_random_uuid()::text, 1, 8) || '@example.com', 'x', 'Profile Admin', TRUE)
		 RETURNING id::text`).Scan(&f.userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, f.userID) })

	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)`, f.workspaceID, f.userID); err != nil {
		t.Fatalf("membership: %v", err)
	}

	// The platform's own handlers, with the workspace and the caller already
	// resolved: what is under test is the handler, not the middleware in front
	// of it. No app is installed for this workspace and none is registered — which
	// is exactly the state these routes have to keep working in.
	srv := New(pool, f.sessions, nil)
	srv.UseMailer(func() Mailer {
		if f.noRelay {
			return nil
		}
		return func(_ context.Context, to, subject, body string) error {
			if f.relayFails {
				return errors.New("relay down")
			}
			f.mail = append(f.mail, sentMail{to: to, subject: subject, body: body})
			return nil
		}
	})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := nexus.WithWorkspaceID(r.Context(), f.workspaceID)
			ctx = auth.WithUserContext(ctx, auth.UserClaims{UserID: f.userID, WorkspaceID: f.workspaceID, IsAdmin: true})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	router.Get("/api/v1/workspace", srv.HandleGetWorkspaceProfile)
	router.Put("/api/v1/workspace", srv.HandleUpdateWorkspaceProfile)
	router.Get("/api/v1/me/preferences", srv.HandleGetPreferences)
	router.Put("/api/v1/me/preferences", srv.HandleUpdatePreferences)
	router.Post("/api/v1/me/authentication/password", srv.HandleChangePassword)
	router.Put("/api/v1/me/username", srv.HandleSetUsername)
	router.Get("/api/v1/me/email", srv.HandleGetEmail)
	router.Post("/api/v1/me/email/start", srv.HandleStartEmailChange)
	router.Post("/api/v1/me/email/confirm", srv.HandleConfirmEmailChange)
	router.Get("/api/v1/me/phone", srv.HandleGetPhone)
	router.Post("/api/v1/me/phone/start", srv.HandleStartPhone)
	router.Post("/api/v1/me/phone/confirm", srv.HandleConfirmPhone)
	router.Delete("/api/v1/me/phone", srv.HandleRemovePhone)
	router.Get("/api/v1/me/authentication/totp", srv.HandleTwoFactorStatus)
	router.Post("/api/v1/me/authentication/totp/setup", srv.HandleTwoFactorSetup)
	router.Post("/api/v1/me/authentication/totp/confirm", srv.HandleTwoFactorConfirm)
	router.Post("/api/v1/me/authentication/totp/disable", srv.HandleTwoFactorDisable)
	router.Post("/api/v1/me/authentication/totp/recovery-codes", srv.HandleRecoveryCodesRegenerate)
	f.router = router
	return f
}

func (f *profileFixture) do(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// The workspace is its name: any member reads it, an administrator renames it, and a
// blank or overlong name is refused.
func TestTheWorkspaceIsRenamed(t *testing.T) {
	f := newProfileFixture(t)
	res := f.do(t, http.MethodPut, "/api/v1/workspace", `{"name":"  Шинэ баг  "}`)
	if res.Code != http.StatusOK {
		t.Fatalf("rename answered %d: %s", res.Code, res.Body)
	}
	var got Workspace
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Шинэ баг" || got.WorkspaceID != f.workspaceID {
		t.Errorf("renamed workspace came back as %+v", got)
	}
	for _, body := range []string{`{"name":"   "}`, `{"name":"` + strings.Repeat("а", 101) + `"}`} {
		if res := f.do(t, http.MethodPut, "/api/v1/workspace", body); res.Code != http.StatusBadRequest {
			t.Errorf("%.20s answered %d", body, res.Code)
		}
	}
	var other string
	if err := f.pool.QueryRow(context.Background(), `SELECT name FROM registry.workspaces WHERE id = $1`, f.otherID).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if other != "Profile test" {
		t.Errorf("the other workspace was renamed to %q", other)
	}
}
