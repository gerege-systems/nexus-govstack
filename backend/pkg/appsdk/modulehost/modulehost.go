/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package modulehost runs a module written for the platform (pkg/nexus) as a
// package app (docs/PACKAGES.md), so one module's code serves both a
// distribution that compiles it in and a deployment that installs it from the
// App Store.
//
// What the platform gives a compiled module, this gives it from inside the
// container:
//
//   - nexus.Platform: a database bound per connection the way dbguard binds the
//     platform's — the request's workspace and person, and SET ROLE to the
//     package's workspace role (<login role>_tenant) once there is one — and a
//     PermissionStore.
//   - the gates its routes sit behind: the workspace gate and the person gate,
//     both admitting only a request with the host's token (appsdk.Verifier).
//   - nexus.UserOf, from the e-ID claims in that token.
//
// Routes the module mounts without a gate (a public verification page) are
// reached through the host's /api/v1/apps/<slug>/public/…, which forwards
// without a session and arrives here under /public/.
//
// nexus.RateLimit is per client address, the one the host's proxy sends in
// X-Real-IP (only the host reaches the container).
//
// What it does not give: an admin surface and notifications —
// nexus.Notify answers an error, as on a deployment that provides none.
// ponytail: those two, when a package needs them, as host services.
package modulehost

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"golang.org/x/time/rate"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Options is the package.
type Options struct {
	// ID is the package's app id in the catalogue: the audience of its tokens.
	ID string
	// Build constructs the module(s); they nexus.Register themselves as they
	// would in a distribution's main.go.
	Build func(p nexus.Platform)
	// Migrations are the package's own schema (goose), not the module's
	// compiled-in ones: those are written for the platform's roles.
	Migrations fs.FS
	// UI is served at /ui/.
	UI fs.FS
}

// Run builds, migrates and serves until the process is stopped.
func Run(opts Options) error {
	ctx := context.Background()
	handler, db, err := New(ctx, opts)
	if err != nil {
		return err
	}
	defer db.Close()
	if opts.Migrations != nil {
		if err := appsdk.Migrate(ctx, db, opts.Migrations); err != nil {
			return err
		}
	}
	port := os.Getenv(appsdk.EnvPort)
	if port == "" {
		port = "8080"
	}
	slog.Info("package listening", "app", opts.ID, "port", port)
	srv := &http.Server{Addr: ":" + port, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

// New is Run without the listening: the handler and the bound pool.
func New(ctx context.Context, opts Options) (http.Handler, *pgxpool.Pool, error) {
	verifier, err := appsdk.NewVerifier(opts.ID)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv(appsdk.EnvDatabaseURL))
	if err != nil {
		return nil, nil, fmt.Errorf("modulehost: %s: %w", appsdk.EnvDatabaseURL, err)
	}
	bind(cfg)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}

	nexus.Provide[nexus.UserIdentities](userIdentities{})
	nexus.Provide[nexus.RateLimiter](rateLimiter{})
	nexus.Provide[nexus.ClientAddresses](clientAddresses{})
	opts.Build(nexus.NewPlatform(db, permissions{}))

	gate := func(next http.Handler) http.Handler {
		return verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := appsdk.CallerFrom(r.Context())
			if c.WorkspaceID == "" {
				nexus.Error(w, http.StatusForbidden, "this screen is a workspace's")
				return
			}
			ctx := nexus.WithWorkspaceID(nexus.WithUser(r.Context(), claimsOf(c)), c.WorkspaceID)
			next.ServeHTTP(w, r.WithContext(ctx))
		}))
	}
	userGate := func(next http.Handler) http.Handler {
		return verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := appsdk.CallerFrom(r.Context())
			claims := claimsOf(c)
			claims.WorkspaceID, claims.AllowedWorkspaceIDs, claims.IsAdmin = "", nil, false
			ctx := nexus.WithUserScope(nexus.WithoutWorkspace(nexus.WithUser(r.Context(), claims)))
			next.ServeHTTP(w, r.WithContext(ctx))
		}))
	}

	modules := chi.NewRouter()
	for _, m := range nexus.List() {
		m.RegisterRoutes(modules, gate)
		if p, ok := m.(nexus.UserApp); ok {
			p.RegisterUserRoutes(modules, userGate)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			http.Error(w, "database unreachable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if opts.UI != nil {
		mux.Handle("/ui/", http.StripPrefix("/ui/", http.FileServerFS(opts.UI)))
	}
	// Anonymous: whatever the module mounted ungated answers, and a gated
	// route refuses for want of a token, exactly as on the platform.
	mux.Handle("/public/", http.StripPrefix("/public", modules))
	mux.Handle("/api/", modules)
	return mux, db, nil
}

func claimsOf(c appsdk.Caller) nexus.UserClaims {
	return nexus.UserClaims{UserID: c.UserID, WorkspaceID: c.WorkspaceID, Email: c.Email, IsAdmin: c.IsAdmin()}
}

// bindStatement is dbguard's, plus who e-ID proved the caller to be — which a
// compiled module's policies read from registry.own_eid_identity and a
// package's read from app.current_reg_number (and the name beside it).
const bindStatement = `SELECT set_config('role', $1, false), ` +
	`set_config('app.current_workspace', $2, false), set_config('app.allowed_workspaces', $3, false), ` +
	`set_config('app.current_user', $4, false), set_config('app.current_reg_number', $5, false), ` +
	`set_config('app.current_given_name', $6, false), set_config('app.current_surname', $7, false)`

// bind sets, on every connection the pool hands out, who the request is for.
// No caller — a sweep, a public page — is the login role, which the package's
// policies treat as its own platform path.
func bind(cfg *pgxpool.Config) {
	workspaceRole := cfg.ConnConfig.User + "_tenant"
	cfg.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		role, workspace, allowed, user, reg, given, surname := "none", "", "", "", "", "", ""
		if claims, err := nexus.UserFromContext(ctx); err == nil {
			user = claims.UserID
		}
		if c, ok := appsdk.CallerFrom(ctx); ok {
			reg, given, surname = c.RegNumber, c.GivenName, c.Surname
		}
		id, err := nexus.WorkspaceID(ctx)
		switch {
		case err == nil && id != "":
			role, workspace = workspaceRole, id
			allowed = "{" + strings.Join(nexus.AllowedWorkspaces(ctx), ",") + "}"
		case nexus.IsUserScoped(ctx) && user != "":
			role = workspaceRole
		}
		if _, err := conn.Exec(ctx, bindStatement, role, workspace, allowed, user, reg, given, surname); err != nil {
			return false, fmt.Errorf("modulehost: could not bind the connection: %w", err)
		}
		return true, nil
	}
}

// userIdentities answers nexus.UserOf from the token.
type userIdentities struct{}

func (userIdentities) UserOf(ctx context.Context) (nexus.UserIdentity, error) {
	c, ok := appsdk.CallerFrom(ctx)
	if !ok || c.RegNumber == "" {
		return nexus.UserIdentity{}, nexus.ErrNoEID
	}
	return nexus.UserIdentity{UserID: c.UserID, RegNumber: c.RegNumber}, nil
}

// permissions: an administrator holds every permission (nexus.RequirePermission
// passes them without asking); anybody else, none.
// ponytail: the workspace's permission codes, carried in the token, when a
// package needs members who are not administrators to manage.
type permissions struct{}

func (permissions) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

// clientAddresses is nexus.ClientAddresses for a package: the address the
// host forwarded (X-Real-IP), else the peer — the same one rateLimiter counts.
// Only the host reaches a package (the verifier refuses anything without its
// token), so the header is the host's, not the caller's.
// No nexus.FreshSignInChecker here: a package holds no session, so
// RequireFreshSignIn answers 503 rather than a 403 nobody could get past.
// ponytail: a sign-in time in the host's token, when a package needs a step-up.
type clientAddresses struct{}

func (clientAddresses) ClientAddress(r *http.Request) string {
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	return ip
}

// rateLimiter is nexus.RateLimiter for a package: one bucket per client
// address and route, in this process.
// ponytail: per replica; shared buckets once a package runs more than one.
type rateLimiter struct{}

func (rateLimiter) Limit(perMinute float64, burst int) func(http.Handler) http.Handler {
	limiter := security.NewIPRateLimiter(rate.Limit(perMinute/60), burst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := r.Header.Get("X-Real-IP")
			if ip == "" {
				ip, _, _ = net.SplitHostPort(r.RemoteAddr)
			}
			if !limiter.GetLimiter(security.RateLimitKey(ip)).Allow() {
				nexus.Error(w, http.StatusTooManyRequests, "too many requests, try again later")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
