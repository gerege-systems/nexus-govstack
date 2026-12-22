/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package modulehost

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const appID = "mn.example.notes"

// notes is a module as a distribution would compile it: a workspace's
// route behind the workspace gate, a person's behind the person gate, and a
// public one behind nothing.
type notes struct{ db nexus.DB }

func (notes) ID() string                                { return "mn.example.notes.module" }
func (notes) Name() string                              { return "Notes" }
func (notes) Version() string                           { return "1.0.0" }
func (notes) Dependencies() []nexus.Dependency          { return nil }
func (notes) Permissions() []nexus.PermissionDefinition { return nil }
func (notes) Menus() []nexus.MenuDefinition             { return nil }

func (m notes) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.With(gate).Get("/api/v1/notes", func(w http.ResponseWriter, r *http.Request) {
		var bodies []string
		rows, err := m.db.Query(r.Context(), `SELECT body FROM notes ORDER BY body`)
		if err == nil {
			bodies, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		if err != nil {
			nexus.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		nexus.JSON(w, http.StatusOK, bodies)
	})
	r.With(nexus.RateLimit(60, 2)).Get("/api/v1/notes/limited", func(w http.ResponseWriter, r *http.Request) {
		nexus.JSON(w, http.StatusOK, "ok")
	})
	r.Get("/api/v1/notes/count", func(w http.ResponseWriter, r *http.Request) {
		var n int
		if err := m.db.QueryRow(r.Context(), `SELECT count(*) FROM notes`).Scan(&n); err != nil {
			nexus.Error(w, http.StatusInternalServerError, err.Error())
			return
		}
		nexus.JSON(w, http.StatusOK, n)
	})
}

func (m notes) RegisterUserRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.With(gate).Get("/api/v1/notes/me", func(w http.ResponseWriter, r *http.Request) {
		p, err := nexus.UserOf(r.Context())
		_, inOrg := nexus.WorkspaceID(r.Context())
		nexus.JSON(w, http.StatusOK, map[string]any{"reg": p.RegNumber, "eid": err == nil, "org": inOrg == nil})
	})
}

func TestAModuleRunsAsAPackage(t *testing.T) {
	dsn := testutil.DSN(t)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	const workspaceA, workspaceB = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	setup := `
		DROP SCHEMA IF EXISTS nexus_pkg_mhtest CASCADE;
		DROP ROLE IF EXISTS nexus_pkg_mhtest; DROP ROLE IF EXISTS nexus_pkg_mhtest_tenant;
		CREATE ROLE nexus_pkg_mhtest LOGIN PASSWORD 'mhtest' NOINHERIT;
		CREATE ROLE nexus_pkg_mhtest_tenant NOLOGIN;
		GRANT nexus_pkg_mhtest_tenant TO nexus_pkg_mhtest;
		CREATE SCHEMA nexus_pkg_mhtest AUTHORIZATION nexus_pkg_mhtest;
		ALTER ROLE nexus_pkg_mhtest SET search_path = nexus_pkg_mhtest;
		GRANT USAGE ON SCHEMA nexus_pkg_mhtest TO nexus_pkg_mhtest_tenant;
		SET ROLE nexus_pkg_mhtest;
		CREATE TABLE nexus_pkg_mhtest.notes (workspace_id uuid NOT NULL, body varchar(20) NOT NULL);
		ALTER TABLE nexus_pkg_mhtest.notes ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
		GRANT SELECT ON nexus_pkg_mhtest.notes TO nexus_pkg_mhtest_tenant;
		CREATE POLICY workspace ON nexus_pkg_mhtest.notes TO nexus_pkg_mhtest_tenant
			USING (workspace_id = NULLIF(current_setting('app.current_workspace', true), '')::uuid);
		CREATE POLICY platform_path ON nexus_pkg_mhtest.notes TO nexus_pkg_mhtest USING (true);
		INSERT INTO nexus_pkg_mhtest.notes VALUES ('` + workspaceA + `', 'a1'), ('` + workspaceA + `', 'a2'), ('` + workspaceB + `', 'b1');
		RESET ROLE;`
	if _, err := admin.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, `DROP SCHEMA IF EXISTS nexus_pkg_mhtest CASCADE;
			DROP ROLE IF EXISTS nexus_pkg_mhtest; DROP ROLE IF EXISTS nexus_pkg_mhtest_tenant`)
		_ = admin.Close(ctx)
	})

	u, _ := url.Parse(dsn)
	u.User = url.UserPassword("nexus_pkg_mhtest", "mhtest")
	iss := newIssuer(t)
	t.Setenv(appsdk.EnvIssuer, iss.url)
	t.Setenv(appsdk.EnvDatabaseURL, u.String())

	handler, db, err := New(ctx, Options{ID: appID, Build: func(p nexus.Platform) { nexus.Register(notes{db: p.DB()}) }})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := httptest.NewServer(handler)
	defer srv.Close()

	get := func(path, token string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	member := func(workspace, reg string) string {
		return iss.mint(t, map[string]any{"iss": iss.url, "aud": appID, "sub": "33333333-3333-3333-3333-333333333333",
			"workspace_id": workspace, "eid_reg_number": reg, "exp": time.Now().Add(time.Minute).Unix()})
	}

	if code, body := get("/api/v1/notes", member(workspaceA, "")); code != 200 || body != `["a1","a2"]`+"\n" {
		t.Errorf("workspace A sees %d %s, want only its own two notes", code, body)
	}
	if code, body := get("/api/v1/notes", member(workspaceB, "")); code != 200 || body != `["b1"]`+"\n" {
		t.Errorf("workspace B sees %d %s", code, body)
	}
	if code, _ := get("/api/v1/notes", ""); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, _ := get("/api/v1/notes", member("", "")); code != http.StatusForbidden {
		t.Errorf("a workspace's route with nobody's workspace: %d", code)
	}
	if code, body := get("/api/v1/notes/me", member(workspaceA, "УУ12345678")); code != 200 ||
		body != `{"eid":true,"org":false,"reg":"УУ12345678"}`+"\n" {
		t.Errorf("person route: %d %s, want the register from the token and no workspace", code, body)
	}
	if code, body := get("/public/api/v1/notes/count", ""); code != 200 || body != "3\n" {
		t.Errorf("public route on the platform path: %d %s", code, body)
	}
	if code, _ := get("/public/api/v1/notes", ""); code != http.StatusUnauthorized {
		t.Errorf("a gated route reached through /public/: %d", code)
	}
	limited := func(ip string) int {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/public/api/v1/notes/limited", nil)
		req.Header.Set("X-Real-IP", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	var codes []int
	for range 3 {
		codes = append(codes, limited("203.0.113.1"))
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != http.StatusTooManyRequests {
		t.Errorf("one address, burst 2: %v, want [200 200 429]", codes)
	}
	if limited("203.0.113.2") != 200 {
		t.Error("one address's limit held another back")
	}
	if code, _ := get("/healthz", ""); code != 200 {
		t.Errorf("/healthz: %d", code)
	}
}

type issuer struct {
	url string
	key *rsa.PrivateKey
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	return &issuer{url: srv.URL, key: key}
}

func (i *issuer) mint(t *testing.T, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string { raw, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(raw) }
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1"}) + "." + enc(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}
