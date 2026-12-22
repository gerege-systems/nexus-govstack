/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package appsdk_test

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
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const appID = "mn.example.hello"

// issuer is a stand-in platform: a JWKS endpoint and a way to mint the
// token the host proxy attaches to each request it forwards.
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
		if r.URL.Path != "/.well-known/jwks.json" {
			http.NotFound(w, r)
			return
		}
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	return &issuer{url: srv.URL, key: key}
}

func (i *issuer) mint(t *testing.T, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (i *issuer) claims() map[string]any {
	return map[string]any{
		"iss": i.url, "aud": appID, "sub": "user-1", "workspace_id": "workspace-1",
		"workspace_slug": "acme", "roles": []string{"admin"}, "exp": time.Now().Add(time.Minute).Unix(),
	}
}

func TestAPackageServesItsThreePathsAndOnlyTrustsTheHostsToken(t *testing.T) {
	iss := newIssuer(t)
	t.Setenv(appsdk.EnvIssuer, iss.url)
	t.Setenv(appsdk.EnvDatabaseURL, "")

	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := appsdk.CallerFrom(r.Context())
		_ = json.NewEncoder(w).Encode(c)
	})
	app, err := appsdk.New(context.Background(), appsdk.Options{
		ID: appID, API: api, UI: fstest.MapFS{"index.html": {Data: []byte("hello")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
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

	if code, _ := get("/healthz", ""); code != http.StatusOK {
		t.Errorf("/healthz = %d", code)
	}
	if code, body := get("/ui/", ""); code != http.StatusOK || body != "hello" {
		t.Errorf("/ui/ = %d %q", code, body)
	}

	code, body := get("/api/me", iss.mint(t, iss.claims()))
	if code != http.StatusOK || !strings.Contains(body, `"WorkspaceSlug":"acme"`) || !strings.Contains(body, `"admin"`) {
		t.Errorf("a valid token: %d %s", code, body)
	}

	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := &issuer{url: iss.url, key: other}
	for why, token := range map[string]string{
		"no token":            "",
		"another app's token": iss.mint(t, with(iss.claims(), "aud", "mn.example.other")),
		"another issuer":      iss.mint(t, with(iss.claims(), "iss", "https://elsewhere.test")),
		"an expired token":    iss.mint(t, with(iss.claims(), "exp", time.Now().Add(-time.Second).Unix())),
		"nobody named":        iss.mint(t, with(iss.claims(), "sub", "")),
		"a forged signature":  forged.mint(t, iss.claims()),
	} {
		if code, _ := get("/api/me", token); code != http.StatusUnauthorized {
			t.Errorf("%s: /api/ answered %d, want 401", why, code)
		}
	}
}

func with(claims map[string]any, k string, v any) map[string]any {
	claims[k] = v
	return claims
}

// Against a real Postgres: migrations land in the app's schema (its role's
// search_path), run once, and InWorkspace sets what row-level security reads.
func TestMigrationsAndWorkspaceScope(t *testing.T) {
	url := testutil.DSN(t)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	const schema = "appsdk_test"
	if _, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE; CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) })

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	migrations := fstest.MapFS{"00001_notes.sql": {Data: []byte(
		"-- +goose Up\nCREATE TABLE notes (workspace_id varchar(64) NOT NULL, body varchar(200));\n-- +goose Down\nDROP TABLE notes;\n")}}
	for range 2 {
		if err := appsdk.Migrate(ctx, db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	var tables int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = $1 AND table_name IN ('notes', 'goose_db_version')`, schema).Scan(&tables); err != nil || tables != 2 {
		t.Fatalf("expected notes and its history in %s, found %d (%v)", schema, tables, err)
	}

	var workspace, user string
	err = appsdk.InWorkspace(ctx, db, appsdk.Caller{WorkspaceID: "workspace-1", UserID: "user-1"}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('app.current_workspace'), current_setting('app.current_user')`).Scan(&workspace, &user)
	})
	if err != nil || workspace != "workspace-1" || user != "user-1" {
		t.Errorf("InWorkspace set %q/%q (%v)", workspace, user, err)
	}
}
