/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package appsdk is the app half of a package app (docs/PACKAGES.md): what a
// container the platform runs needs in order to be one.
//
// A package serves three things on one port, at paths the host relies on:
//
//	/api/     its API — every request carries the person the host let through
//	/ui/      its screens, which the shell frames
//	/healthz  200 once it is ready, which is what an install or update waits for
//
// The host proxies /api/v1/apps/<slug>/api/* to /api/* unchanged. It signs the person
// in by their ordinary session, checks the app is installed for them, and
// attaches a short-lived token it signed for the app's id as a bearer token.
// The browser never holds that token. The SDK checks it against the platform's
// JWKS, so the app never trusts a header the network could have set.
package appsdk

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/jwtverify"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Options is the app.
type Options struct {
	// ID is the app id from the manifest. Tokens must be issued for it.
	ID string
	// API serves /api/. It only ever sees requests with a verified caller.
	API http.Handler
	// UI is served at /ui/. Nil means the app has no screens.
	UI fs.FS
	// Migrations are goose SQL files applied at start, in the app's own schema.
	Migrations fs.FS
}

// Environment the host sets on the container.
const (
	EnvPort        = "PORT"         // where to listen
	EnvIssuer      = "NEXUS_ISSUER" // the platform's OIDC issuer
	EnvDatabaseURL = "DATABASE_URL" // the app's own role; its search_path is its schema
	// EnvJWKSURL overrides <issuer>/.well-known/jwks.json, for a container that
	// reaches the platform by an internal address rather than its public one.
	EnvJWKSURL = "NEXUS_JWKS_URL"
)

// Caller is who the host let through.
type Caller struct {
	UserID        string
	WorkspaceID   string
	WorkspaceSlug string
	Name          string
	Email         string
	Roles         []string
	// Who e-ID proved the person to be; empty for an account it never proved.
	RegNumber, GivenName, Surname string
}

// IsAdmin reports whether the caller administers the workspace they act for.
func (c Caller) IsAdmin() bool { return slices.Contains(c.Roles, "admin") }

type callerKey struct{}

// CallerFrom returns the verified caller of an /api/ request.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

// WithCaller is ctx carrying c, as Verifier.Middleware leaves it.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// Verifier checks the token the host attaches to a forwarded request.
type Verifier struct {
	id, issuer, jwks string
	keys             *jwtverify.KeySet
	now              func() time.Time
}

// NewVerifier reads the issuer (and JWKS override) from the environment.
// Tokens must be issued for id.
func NewVerifier(id string) (*Verifier, error) {
	if id == "" {
		return nil, errors.New("appsdk: an app id is required")
	}
	issuer := strings.TrimRight(os.Getenv(EnvIssuer), "/")
	if issuer == "" {
		return nil, fmt.Errorf("appsdk: %s is not set", EnvIssuer)
	}
	jwks := os.Getenv(EnvJWKSURL)
	if jwks == "" {
		jwks = issuer + "/.well-known/jwks.json"
	}
	return &Verifier{id: id, issuer: issuer, jwks: jwks,
		keys: jwtverify.NewKeySet(&http.Client{Timeout: 10 * time.Second}), now: time.Now}, nil
}

// Middleware lets through only a request carrying a valid host token, with
// its caller in the context (CallerFrom).
func (v *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			refuse(w, "no host token")
			return
		}
		caller, err := v.Verify(r.Context(), token)
		if err != nil {
			slog.Info("host token refused", "app", v.id, "error", err)
			refuse(w, "host token refused")
			return
		}
		next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), caller)))
	})
}

// App is a running package.
type App struct {
	opts     Options
	verifier *Verifier
	db       *pgxpool.Pool
}

// New builds the app from the environment. DATABASE_URL is optional: an app
// without a schema needs no database.
func New(ctx context.Context, opts Options) (*App, error) {
	verifier, err := NewVerifier(opts.ID)
	if err != nil {
		return nil, err
	}
	a := &App{opts: opts, verifier: verifier}
	if url := os.Getenv(EnvDatabaseURL); url != "" {
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			return nil, fmt.Errorf("appsdk: open the database: %w", err)
		}
		a.db = pool
	}
	return a, nil
}

// DB is the app's pool, nil without DATABASE_URL. Queries that touch an
// workspace's rows go through InWorkspace.
func (a *App) DB() *pgxpool.Pool { return a.db }

// Handler is the app's HTTP surface.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if a.db != nil {
			if err := a.db.Ping(r.Context()); err != nil {
				http.Error(w, "database unreachable", http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	if a.opts.API != nil {
		mux.Handle("/api/", a.verifier.Middleware(a.opts.API))
	}
	if a.opts.UI != nil {
		mux.Handle("/ui/", http.StripPrefix("/ui/", http.FileServerFS(a.opts.UI)))
	}
	return mux
}

// Run migrates, then serves until the process is stopped.
func Run(opts Options) error {
	ctx := context.Background()
	a, err := New(ctx, opts)
	if err != nil {
		return err
	}
	if opts.Migrations != nil {
		if a.db == nil {
			return fmt.Errorf("appsdk: migrations given but %s is not set", EnvDatabaseURL)
		}
		if err := Migrate(ctx, a.db, opts.Migrations); err != nil {
			return err
		}
	}
	port := os.Getenv(EnvPort)
	if port == "" {
		port = "8080"
	}
	slog.Info("package app listening", "app", opts.ID, "port", port)
	srv := &http.Server{Addr: ":" + port, Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

func refuse(w http.ResponseWriter, why string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": why})
}

// Verify checks the token the way an OIDC client checks an id_token: RS256 from
// the issuer's key set, this issuer, this app as audience, not expired.
func (v *Verifier) Verify(ctx context.Context, token string) (Caller, error) {
	_, claims, err := jwtverify.RS256(token, func(kid string) (*rsa.PublicKey, error) {
		return v.keys.Key(ctx, v.jwks, kid)
	})
	if err != nil {
		return Caller{}, err
	}
	if iss, _ := claims["iss"].(string); strings.TrimRight(iss, "/") != v.issuer {
		return Caller{}, fmt.Errorf("issued by %q", iss)
	}
	if !hasAudience(claims["aud"], v.id) {
		return Caller{}, errors.New("not issued for this app")
	}
	exp, _ := claims["exp"].(float64)
	if v.now().Unix() >= int64(exp) {
		return Caller{}, errors.New("expired")
	}
	c := Caller{
		UserID:        str(claims["sub"]),
		WorkspaceID:   str(claims["workspace_id"]),
		WorkspaceSlug: str(claims["workspace_slug"]),
		Name:          str(claims["name"]),
		Email:         str(claims["email"]),
		RegNumber:     str(claims["eid_reg_number"]),
		GivenName:     str(claims["eid_given_name"]),
		Surname:       str(claims["eid_surname"]),
	}
	if c.UserID == "" {
		return Caller{}, errors.New("names nobody")
	}
	if roles, ok := claims["roles"].([]any); ok {
		for _, r := range roles {
			if s, ok := r.(string); ok {
				c.Roles = append(c.Roles, s)
			}
		}
	}
	return c, nil
}

func hasAudience(aud any, id string) bool {
	switch v := aud.(type) {
	case string:
		return v == id
	case []any:
		for _, x := range v {
			if x == id {
				return true
			}
		}
	}
	return false
}

func str(v any) string { s, _ := v.(string); return s }
