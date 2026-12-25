/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package blocksdk is what a GovStack building block of this platform is made
// of (docs/BLOCKS.md). A block is a service of its own, with its own address,
// container and database, that other systems call over HTTP. The SDK gives it
//
//   - keys for the systems that call it, each with permissions and a rate limit;
//   - sign-in for its administrators, with the platform's launch token;
//   - an append-only audit log, written in the transaction it is about;
//   - webhooks: signed, retried, and handled once by the block that receives;
//   - an OpenAPI document that a test holds to the routes;
//   - migrations, health checks, JSON logs, metrics and an orderly stop.
//
// What is left for the block is its tables and what its routes do.
package blocksdk

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/async"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/netguard"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/outbound"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/appsdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"
)

// The environment of a block, besides DATABASE_URL, PORT and NEXUS_ISSUER of
// appsdk.
const (
	// EnvSecret is what the secrets of webhooks and the key for sealed data are
	// derived from. Changing it changes every subscription's secret, and what
	// was sealed can no longer be read.
	EnvSecret = "BLOCK_SECRET"
	// EnvClientID is the block's client at the platform (the manifest's
	// sso_client_id), and EnvWorkspace the workspace whose administrators run
	// the block. Without NEXUS_ISSUER the block has no administrators' routes,
	// and its keys are managed from the command line.
	EnvClientID  = "BLOCK_CLIENT_ID"
	EnvWorkspace = "BLOCK_WORKSPACE_ID"
	// EnvRate is how many requests a minute one key may make.
	EnvRate = "BLOCK_RATE_PER_MINUTE"
	// EnvCert and EnvKey let the block serve TLS 1.3 itself.
	EnvCert = "TLS_CERT_FILE"
	EnvKey  = "TLS_KEY_FILE"
)

const defaultRate = 600

// MaxBody is the largest body of a request, unless Options.MaxBody says more.
const MaxBody = 1 << 20

// Options is the block.
type Options struct {
	// ID is the block's id in its manifest.
	ID string
	// Permissions are what a key can be allowed to do, besides PermWebhooks.
	Permissions []string
	// Events are the types the block publishes.
	Events []string
	// Migrations are goose SQL files for the block's own tables.
	Migrations fs.FS
	// Shared are tables that several blocks have alike: blockapi.Tables().
	Shared fs.FS
	// OpenAPI describes the block's own routes; the SDK adds its own.
	OpenAPI []byte
	// Web is the administrators' tab, served at /.
	Web fs.FS
	// MaxBody is how many bytes a request's body may have. Nil is 1 MiB for
	// every request; a block that takes documents says for which it is more.
	MaxBody func(*http.Request) int64
}

// people is what the block asks the platform about a person: appsdk.Verifier.
type people interface {
	Verify(ctx context.Context, token string) (appsdk.Caller, error)
}

// Block is a running building block. Add its routes to Router.
type Block struct {
	Router chi.Router

	opts      Options
	db        *pgxpool.Pool
	secret    []byte
	people    people // nil without the platform
	host      string // the platform's origin, "" without it
	workspace string
	http      *http.Client
	openapi   []byte
	issuer    *issuer // nil but in a sandbox

	jobs      []job
	perMinute int
	mu        sync.Mutex
	limits    map[string]*rate.Limiter
}

// New opens the database, brings its tables up to date and builds the block
// from the environment.
func New(ctx context.Context, opts Options) (*Block, error) {
	if err := outbound.Check(); err != nil {
		return nil, err
	}
	secret := os.Getenv(EnvSecret)
	if len(secret) < 32 {
		return nil, fmt.Errorf("blocksdk: %s needs at least 32 characters: openssl rand -hex 32", EnvSecret)
	}
	perMinute := defaultRate
	if raw := os.Getenv(EnvRate); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("blocksdk: %s must be a positive number, got %q", EnvRate, raw)
		}
		perMinute = n
	}
	b := &Block{
		opts: opts, secret: []byte(secret), perMinute: perMinute, limits: map[string]*rate.Limiter{},
		http: &http.Client{Timeout: 10 * time.Second, Transport: netguard.Transport(),
			// A receiver that moved says so to its owner, not to us: following
			// would send the event to an address nobody subscribed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if issuer := os.Getenv(appsdk.EnvIssuer); issuer != "" {
		verifier, err := appsdk.NewVerifier(os.Getenv(EnvClientID))
		if err != nil {
			return nil, err
		}
		if b.workspace = os.Getenv(EnvWorkspace); b.workspace == "" {
			return nil, fmt.Errorf("blocksdk: %s is not set: whose administrators run this block?", EnvWorkspace)
		}
		b.people, b.host = verifier, origin(issuer)
	}
	if err := b.issuerFromEnv(); err != nil {
		return nil, err
	}
	var err error
	if b.openapi, err = mergeOpenAPI(opts.OpenAPI); err != nil {
		return nil, err
	}
	config, err := pgxpool.ParseConfig(os.Getenv(appsdk.EnvDatabaseURL))
	if err != nil {
		return nil, fmt.Errorf("blocksdk: %s is not a database address", appsdk.EnvDatabaseURL) // err repeats it, password and all
	}
	// Times leave the block in UTC, wherever it runs.
	config.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
		return nil
	}
	if b.db, err = pgxpool.NewWithConfig(ctx, config); err != nil {
		return nil, fmt.Errorf("blocksdk: open the database: %w", err)
	}
	if err := b.migrate(ctx); err != nil {
		b.db.Close()
		return nil, err
	}
	b.Every("block-webhooks", time.Second, b.deliverDue)
	b.Every("block-sweep", time.Hour, b.sweep)
	b.routes()
	return b, nil
}

func (b *Block) migrate(ctx context.Context) error {
	own, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	if err := appsdk.MigrateIn(ctx, b.db, own, "block_schema_version"); err != nil {
		return err
	}
	if b.opts.Shared != nil {
		if err := appsdk.MigrateIn(ctx, b.db, b.opts.Shared, "shared_schema_version"); err != nil {
			return err
		}
	}
	if b.opts.Migrations == nil {
		return nil
	}
	return appsdk.Migrate(ctx, b.db, b.opts.Migrations)
}

// DB is the block's pool.
func (b *Block) DB() *pgxpool.Pool { return b.db }

// HTTP calls addresses that somebody gave the block. It reaches no private
// network unless the operator allows it, and follows no redirect.
func (b *Block) HTTP() *http.Client { return b.http }

// Close gives the database's connections back.
func (b *Block) Close() { b.db.Close() }

func (b *Block) routes() {
	limit := b.opts.MaxBody
	if limit == nil {
		limit = func(*http.Request) int64 { return MaxBody }
	}
	r := chi.NewRouter()
	r.Use(chimiddleware.RequestID, telemetry.RequestLogger, telemetry.RecoveryMiddleware, telemetry.MetricsMiddleware,
		b.headers, httpx.RequireUTF8, httpx.LimitBody(limit))
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		Fail(w, http.StatusNotFound, "NOT_FOUND", "no such address")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		// chi says which methods there are only in its own plain-text answer.
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if r.Match(chi.NewRouteContext(), method, req.URL.Path) {
				w.Header().Add("Allow", method)
			}
		}
		Fail(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "this address does not take that method")
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
		if err := b.db.Ping(r.Context()); err != nil {
			Fail(w, http.StatusServiceUnavailable, "NOT_READY", "the database does not answer")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Handle("/metrics", telemetry.MetricsHandler())
	r.Get("/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b.openapi)
	})
	// Also without a platform: a page for the public has the same look.
	r.Get("/look/{file}", lookFile)
	b.webhookRoutes(r)
	if b.people != nil {
		b.adminRoutes(r)
	}
	if b.issuer != nil {
		b.issueRoutes(r)
	}
	b.Router = r
}

// headers sets the security headers: the platform's shell may frame the
// administrators' tab, nobody else may.
func (b *Block) headers(next http.Handler) http.Handler {
	ancestors := b.host
	if ancestors == "" {
		ancestors = "'none'"
	}
	policy := "frame-ancestors " + ancestors + "; default-src 'self'; script-src 'self' " + b.host + "; connect-src 'self'; img-src 'self' blob:; object-src 'none'; base-uri 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", policy)
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// origin is scheme://host of an address, or "" when it has none.
func origin(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Main is the whole program: `<block>` serves, `<block> key …` manages keys.
// setup adds the block's routes.
func Main(opts Options, setup func(*Block)) {
	telemetry.SetupLogging(slog.LevelInfo)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, opts, setup, os.Args[1:]); err != nil {
		slog.Error("the block stopped", "block", opts.ID, "error", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, opts Options, setup func(*Block), args []string) error {
	b, err := New(ctx, opts)
	if err != nil {
		return err
	}
	defer b.Close()
	if len(args) > 0 {
		return b.command(ctx, args, os.Stdin, os.Stdout)
	}
	setup(b)
	return b.serve(ctx)
}

func (b *Block) serve(ctx context.Context) error {
	port := os.Getenv(appsdk.EnvPort)
	if port == "" {
		port = "8080"
	}
	b.startJobs(ctx)
	server := &http.Server{Addr: ":" + port, Handler: b.Router,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	stopped := make(chan error, 1)
	async.Go("block-shutdown", func() {
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		stopped <- server.Shutdown(grace)
	})
	slog.Info("the block is listening", "block", b.opts.ID, "port", port)
	var err error
	if cert, key := os.Getenv(EnvCert), os.Getenv(EnvKey); cert != "" && key != "" {
		server.TLSConfig = tls13()
		err = server.ListenAndServeTLS(cert, key)
	} else {
		err = server.ListenAndServe()
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}
