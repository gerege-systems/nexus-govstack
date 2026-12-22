/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// ownSessionsRouter serves the three self-service routes on the API's own
// role, with userID already resolved — the middleware in front is not what is
// under test.
func ownSessionsRouter(t *testing.T, userID string) http.Handler {
	t.Helper()
	app := testutil.AppPool(t)
	h := auth.New(auth.Deps{
		DB:        app,
		Sessions:  auth.NewSessionStore(app, time.Hour),
		Suspended: memo.New[bool](auth.SuspendedTTL),
	})
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUserContext(req.Context(), auth.UserClaims{UserID: userID})))
		})
	})
	h.Routes(r)
	return r
}

func ownRequest(t *testing.T, router http.Handler, method, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(""))
	if token != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

type ownList struct {
	Sessions []auth.OwnSession `json:"sessions"`
}

func readOwnList(t *testing.T, router http.Handler, token string) ownList {
	t.Helper()
	res := ownRequest(t, router, http.MethodGet, "/me/sessions", token)
	if res.Code != http.StatusOK {
		t.Fatalf("list: %d %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "token_hash") {
		t.Fatalf("the list carries a digest: %s", res.Body.String())
	}
	var out ownList
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, res.Body.String())
	}
	return out
}

func sessionIDOf(t *testing.T, pool *pgxpool.Pool, token string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`SELECT id::text FROM workspace.sessions WHERE token_hash = $1`, auth.HashSessionToken(token)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The list is the caller's own open sessions with the current one marked;
// another person's session answers 404 and survives; ending the current one
// clears the cookie.
func TestAUserListsAndEndsTheirOwnSessions(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	userID, workspaceID := seedMember(t, pool)
	otherID := seedUser(t, pool)
	store := auth.NewSessionStore(pool, time.Hour)

	current, _, err := store.Create(ctx, userID, workspaceID, "eid", "this-browser", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _, err := store.Create(ctx, userID, "", "password", "that-laptop", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	ended, _, err := store.Create(ctx, userID, "", "password", "gone", "10.0.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(ctx, ended); err != nil {
		t.Fatal(err)
	}
	someoneElses, _, err := store.Create(ctx, otherID, "", "password", "theirs", "10.0.0.4")
	if err != nil {
		t.Fatal(err)
	}

	router := ownSessionsRouter(t, userID)
	list := readOwnList(t, router, current)
	if len(list.Sessions) != 2 {
		t.Fatalf("sessions = %+v, want the two open ones", list.Sessions)
	}
	currentID, elsewhereID := sessionIDOf(t, pool, current), sessionIDOf(t, pool, elsewhere)
	for _, s := range list.Sessions {
		switch s.ID {
		case currentID:
			if !s.Current || s.WorkspaceName == "" || s.UserAgent != "this-browser" {
				t.Errorf("the current session reads %+v", s)
			}
		case elsewhereID:
			if s.Current || s.WorkspaceName != "" || s.IPAddress != "10.0.0.2" {
				t.Errorf("the other session reads %+v", s)
			}
		default:
			t.Errorf("a session that is not open, or not theirs, is listed: %+v", s)
		}
	}

	// Somebody else's session, an unknown id and one that is not a uuid: 404.
	for _, id := range []string{sessionIDOf(t, pool, someoneElses), "00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if res := ownRequest(t, router, http.MethodPost, "/me/sessions/"+id+"/revoke", current); res.Code != http.StatusNotFound {
			t.Fatalf("revoking %s answered %d, want 404", id, res.Code)
		}
	}
	if claims, err := store.Resolve(ctx, someoneElses); err != nil || claims.UserID != otherID {
		t.Fatalf("another person's session did not survive: %v", err)
	}

	res := ownRequest(t, router, http.MethodPost, "/me/sessions/"+elsewhereID+"/revoke", current)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"current":true`) || len(res.Result().Cookies()) != 0 {
		t.Fatalf("revoking another of their sessions: %d %s", res.Code, res.Body.String())
	}
	if _, err := store.Resolve(ctx, elsewhere); err == nil {
		t.Fatal("the revoked session still resolves")
	}
	if res := ownRequest(t, router, http.MethodPost, "/me/sessions/"+elsewhereID+"/revoke", current); res.Code != http.StatusNotFound {
		t.Fatalf("revoking it twice answered %d, want 404", res.Code)
	}

	res = ownRequest(t, router, http.MethodPost, "/me/sessions/"+currentID+"/revoke", current)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"current":true`) {
		t.Fatalf("revoking the current session: %d %s", res.Code, res.Body.String())
	}
	cleared := false
	for _, c := range res.Result().Cookies() {
		if c.Name == auth.SessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("ending the current session left its cookie")
	}
	if _, err := store.Resolve(ctx, current); err == nil {
		t.Fatal("the current session still resolves after it was ended")
	}
}
