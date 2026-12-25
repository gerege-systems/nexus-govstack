/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Where the workspace plane becomes a process.
 *
 * There is no operator console: the deployment is administered from inside the
 * workspace by people with registry.users.is_admin. This file builds the shared
 * stores, the workspace plane and the person tree, mounts them, and answers the
 * routes that belong to the process rather than to a feature.
 */

package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/access"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/admin"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/chat"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/files"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/me"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/credentials"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/flags"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/gateway"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/live"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/resilience"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/telemetry"
	workspace "github.com/govstack-mn/nexus-govstack/backend/internal/server/app"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// The two caches the bus carries that belong to neither plane on its own. The
// names are this seam's arrangement, which is why they are declared where the
// stores are handed out rather than where they are read.
const (
	settingsCacheName    = "settings"
	flagsCacheName       = "flags"
	credentialsCacheName = "credentials"
)

// server is the assembled process: the workspace plane and its router.
type server struct {
	router      *chi.Mux
	workspace   *workspace.Service
	settings    *settings.Store
	flags       *flags.Store
	credentials *credentials.Store
	// person is the citizen's own tree; here for its mail sweep.
	user *me.Store
	// db is here for the push sweep, which reads the bell's rows and the
	// workspace plane's tokens and so belongs to neither.
	db *pgxpool.Pool
	// ready is what /ready requires beyond a database ping: see readiness.go.
	ready *readiness
	// warnings is the deployment's configuration-warnings list: see warnings.go.
	warnings *deploymentWarnings
}

// warnAboutLoginRole adds the guard's verdict on the database login role to
// the deployment's configuration warnings. Called by Run before the listener
// starts and before the background jobs, like requireReadiness.
func (s *server) warnAboutLoginRole(guard loginRoleGuard) {
	s.warnings.guard = guard
}

// requireReadiness makes /ready, and every route but the infrastructure ones,
// wait for workspace isolation and for a schema at least as new as this release.
// Called by Run before the listener starts.
func (s *server) requireReadiness(guard isolationGuard, schema *schemaGate) {
	s.ready.guard = guard
	s.ready.schema = schema
}

// newServer builds what the planes share, then each plane, then the router.
//
// The order is the dependency order and not a preference: the stores exist
// before either plane is given one, the workspace plane exists before the
// administration borrows the catalogue from it, and the router exists
// last because mounting is the only thing left to do.
func newServer(db *pgxpool.Pool, catalogPath string, bus *cache.Bus, extra ...workspace.ExtraModules) (*server, error) {
	// What /admin edits and the request path reads. One copy, handed to
	// everything that reads it: a second would mean a setting changed in /admin is felt
	// by half the process.
	settingsStore := settings.NewStore(db)
	flagsStore := flags.NewStore(db)
	// The keys, sealed. A third store rather than a third kind of setting: see
	// internal/platform/credentials for why the line between them is drawn in
	// code rather than in a comment.
	credentialStore := credentials.NewStore(db)

	workspacePlane, err := workspace.New(workspace.Deps{
		DB: db, Bus: bus, Settings: settingsStore, Flags: flagsStore,
		CatalogPath: catalogPath, Modules: extra,
	})
	if err != nil {
		return nil, err
	}

	// The configuration warnings: the workspace plane's, and the login role's
	// once Run has probed it (warnAboutLoginRole).
	warnings := &deploymentWarnings{base: workspacePlane.ConfigurationWarnings}

	// The process-wide stores the scattered consumers read: the idle timeout in
	// auth, the catalogue's interval, the copilot's model, and every
	// flags.Enabled in every module. Installed before the first request rather
	// than lazily, so no request is served with "no store, use the environment"
	// while a value sits in the database.
	settings.UseStore(settingsStore)
	flags.UseStore(flagsStore)
	credentials.UseStore(credentialStore)

	// A first read, so the platform starts with what an administrator last decided
	// rather than with the defaults for the first thirty seconds. A failure is
	// not fatal — the environment and the defaults are still there — but it is
	// worth saying, because a deployment that logs this every start has a
	// database the settings never load from.
	settingsCtx, cancelSettings := context.WithTimeout(context.Background(), 10*time.Second)
	if err := settingsStore.Load(settingsCtx); err != nil {
		slog.Warn("could not read the platform settings at startup", "error", err)
	}
	if err := flagsStore.Load(settingsCtx); err != nil {
		slog.Warn("could not read the feature flags at startup", "error", err)
	}
	if err := credentialStore.Load(settingsCtx); err != nil {
		slog.Warn("could not read the platform credentials at startup", "error", err)
	}
	cancelSettings()

	// The bus has to know the caches before a message can arrive for one, and a
	// message can arrive as soon as the subscriber connects.
	bus.Register(settingsCacheName, settingsStore)
	bus.Register(flagsCacheName, flagsStore)
	bus.Register(credentialsCacheName, credentialStore)
	settingsStore.OnChange(func() { bus.Invalidate(settingsCacheName, "") })
	flagsStore.OnChange(func() { bus.Invalidate(flagsCacheName, "") })
	credentialStore.OnChange(func() { bus.Invalidate(credentialsCacheName, "") })

	// The person's own tree. Built here because it is nobody's subpackage: see
	// the note beside its Routes call below.
	userPlane := me.New(db)
	// Leaving a team drops its cached grants everywhere, as removing a member does.
	userPlane.UseGrantInvalidation(func(workspaceID string) {
		bus.Invalidate(access.GrantCacheName, access.WorkspacePrefix(workspaceID))
	})
	// The rail a module publishes a citizen's request onto. Provided rather
	// than passed: a module that never touches a citizen should not have to
	// know this exists, and one that does asks for it by type.
	nexus.Provide[nexus.UserFeed](me.AsUserFeed(userPlane))
	nexus.Provide[nexus.Workspaces](me.AsWorkspaces(userPlane))
	// And the one a module tells a person something on: the bell, and a mail
	// when the deployment has a relay. Same reasoning as the feed above.
	nexus.Provide[nexus.Notifier](me.AsNotifier(userPlane))
	// The assistant uses the skills of the person asking (internal/domain/me/skills.go).
	ai.UseSkills(func(ctx context.Context, userID string) []ai.SkillCard {
		cards := userPlane.AssistantSkills(ctx, userID)
		out := make([]ai.SkillCard, len(cards))
		for i, c := range cards {
			out[i] = ai.SkillCard(c)
		}
		return out
	})
	// …and the tools of the services they connected (person/connectors.go),
	// and of the apps they have in this workspace and let in (apps/tools.go).
	ai.UseConnectors(func(ctx context.Context, userID string) []ai.ConnectorTool {
		tools := userPlane.AssistantConnectors(ctx, userID)
		out := make([]ai.ConnectorTool, 0, len(tools))
		for _, t := range tools {
			out = append(out, ai.ConnectorTool(t))
		}
		if claims, err := nexus.UserFromContext(ctx); err == nil && claims.WorkspaceID != "" {
			for _, t := range workspacePlane.AppTools(ctx, claims.WorkspaceID, userID) {
				out = append(out, ai.ConnectorTool(t))
			}
		}
		return out
	})

	// Filled in by Run before the listener starts; empty, it requires nothing,
	// which is what a test building a server directly wants.
	ready := &readiness{}

	return &server{
		router:      newRouter(db, workspacePlane, userPlane, admin.NewHandlers(db, settingsStore, credentialStore, workspacePlane.ForgetSuspension, workspacePlane.StoreCatalog(), workspacePlane.AdminSessions()), ready),
		ready:       ready,
		warnings:    warnings,
		workspace:   workspacePlane,
		settings:    settingsStore,
		flags:       flagsStore,
		credentials: credentialStore,
		user:        userPlane,
		db:          db,
	}, nil
}

// newRouter is the process's HTTP surface: what every request passes through,
// the three routes that belong to no plane, and then the planes themselves.
func newRouter(db *pgxpool.Pool, workspacePlane *workspace.Service, userPlane *me.Store, administration *admin.Handlers, ready *readiness) *chi.Mux {
	r := chi.NewRouter()

	// First, so everything below it — the access log, every slog line a handler
	// writes, and the X-Request-Id header the caller gets back — names the same
	// request. It is also what makes a log line joinable to a trace once
	// tracing is on.
	r.Use(chimiddleware.RequestID)
	// Before the logger, so a log line can name the trace it belongs to. It is
	// a no-op wrapper when OTEL_EXPORTER_OTLP_ENDPOINT is unset.
	r.Use(telemetry.TracingMiddleware)
	r.Use(telemetry.RequestLogger)
	// Not chi's Recoverer: that one prints a stack trace to stdout and nothing
	// else. This one logs it with the request id and the workspace, and reports it
	// to GlitchTip when SENTRY_DSN is set.
	r.Use(telemetry.RecoveryMiddleware)
	// Before the shedder, which counts a request whose body never comes like any
	// other: one address must not fill it with those.
	r.Use(security.LimitUnfinishedBodies(security.UnfinishedBodiesPerIP))
	// The probes are not counted: see LoadShedder.Exempt. Nor is the page's
	// event stream, which stays open as long as the page and is capped per
	// person (live.PerUser) instead: counted, a thousand open tabs would shed
	// everyone else's requests. A container marked
	// unhealthy because long polls filled the house is restarted, and the
	// restart is the outage.
	r.Use(resilience.NewLoadShedder(1000).Exempt("/health", "/ready", "/api/v1/me/live").Middleware)
	r.Use(telemetry.MetricsMiddleware)
	r.Use(security.HeadersMiddleware)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: security.SafeCORSOrigins(),
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		// A header the preflight does not name is a request the browser never
		// sends. In production the browser app and the API share an origin and
		// none of this is consulted. X-API-Key is the API gateway's credential,
		// for a browser client on an allowed origin.
		AllowedHeaders:   []string{"Accept", "Accept-Language", "Authorization", "Content-Type", "X-Workspace-ID", "X-API-Key"},
		AllowCredentials: true,
	}))
	// After CORS, so a browser can read the 413; before anything that reads a
	// body. See httpx.LimitBody for what this adds to the handlers' own caps.
	r.Use(httpx.LimitBody(requestBodyLimit))
	r.Use(httpx.RequireUTF8)
	// Before anything that could reach the database: until workspace isolation has
	// been probed, nothing but /health, /ready and /metrics is served. After
	// CORS, so a preflight is still answered and a refusal carries the headers
	// the browser needs to read it; nothing above this touches the database.
	r.Use(ready.failClosed)
	r.Use(security.CSRFMiddleware)

	// Who is told which build this is: a person with a live session.
	signedIn := carriesLiveSession(ready, workspacePlane.AuthMiddleware())

	// Infrastructure
	r.Get("/health", healthHandler(signedIn))
	r.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error", "message": "database unreachable"})
			return
		}
		if ready.isolationPending() {
			httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error", "message": "workspace isolation is not active yet"})
			return
		}
		if err := ready.schema.ready(r.Context(), db); err != nil {
			httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error", "message": "database schema is behind this release"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	})

	// Prometheus Metrics Endpoint
	r.Handle("/metrics", telemetry.MetricsHandler())

	workspacePlane.Routes(r)
	// The person's own tree, mounted here rather than by either plane.
	//
	// internal/domain/me answers for one subject — the human being — and neither
	// existing plane is that subject: workspace answers for a workspace
	// and operator answers for the deployment. Its rows live in the person's
	// own workspace and its queries run as the workspace role, so it is not a
	// third database boundary; it is a third *domain*, and the personal side is
	// the one with room to grow. Keeping it out of internal/workspace now is
	// cheaper than taking it out later, when it is four packages deep in a tree
	// named for workspaces.
	//
	// internal/planes_test.go holds the rule that makes that separation real: a
	// plane may not import another. This is the file allowed to name them all,
	// which is why the session middleware is handed across here.
	userPlane.Routes(r, workspacePlane.AuthMiddleware())
	// What an AI assistant sends the person, over MCP; its tokens are the
	// workspace plane's authorization server's, handed across like the gate.
	userPlane.MCPRoutes(r, workspacePlane.Connector())
	// The deployment's administration: its settings, its keys and who
	// administers it (internal/domain/admin). Mounted here because the stores
	// it edits are the process's, built above, not a plane's.
	administration.Routes(r, workspacePlane.AuthMiddleware())
	// The React shell (web/), when this process serves it: WEB_DIR is its
	// build. Without it the shell is served by something else in front.
	if dir := os.Getenv("WEB_DIR"); dir != "" {
		r.Get(security.ArtifactPath, artifactPage)
		r.NotFound(webShell(dir).ServeHTTP)
	}

	return r
}

// healthHandler is /health: "ok" to anybody — a probe reads the status code and
// nothing else — and the build to somebody signed in.
//
// The versions used to be in every answer. They are what a rollout is checked
// by and what the shell's footer shows, and neither of those is a stranger: a
// version number handed to anybody who asks is a list of what this deployment
// has not been patched for yet.
func healthHandler(signedIn func(*http.Request) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The answer depends on who asks, so nothing between here and them
		// may keep it for the next caller.
		w.Header().Set("Cache-Control", "no-store")
		answer := map[string]string{"status": "ok"}
		if signedIn(r) {
			answer["platform_version"] = config.PlatformVersion
			if config.ProductVersion != "" {
				answer["version"] = config.ProductVersion
			}
		}
		_ = json.NewEncoder(w).Encode(answer)
	}
}

// carriesLiveSession reports whether a request would pass one of the gates —
// each a session middleware — without serving anything through it.
//
// A request with no credential at all is answered without asking: that is
// every probe, and /health has to answer while the database is away. So is
// one that arrives before workspace isolation has been probed, when nothing but
// the infrastructure routes may reach the database (readiness.failClosed).
func carriesLiveSession(ready *readiness, gates ...func(http.Handler) http.Handler) func(*http.Request) bool {
	return func(r *http.Request) bool {
		if r.Header.Get("Cookie") == "" && r.Header.Get("Authorization") == "" {
			return false
		}
		if ready.isolationPending() {
			return false
		}
		for _, gate := range gates {
			passed := false
			gate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed = true })).
				ServeHTTP(discardResponse{header: http.Header{}}, r)
			if passed {
				return true
			}
		}
		return false
	}
}

// discardResponse receives a gate's refusal when only its verdict is wanted.
type discardResponse struct{ header http.Header }

func (d discardResponse) Header() http.Header       { return d.header }
func (discardResponse) Write(p []byte) (int, error) { return len(p), nil }
func (discardResponse) WriteHeader(int)             {}

// requestBodyLimit is the body ceiling for one request (httpx.LimitBody).
//
// Everything gets httpx.DefaultMaxBody except the upload routes a module declares, which nexus.FileStore caps. The
// raise is by path rather than by route because the cap has to be decided
// before chi has routed anything; a path under the prefix that matches no route
// is a 404 whatever its size, and every route under it is behind the
// workspace's session middleware.
func requestBodyLimit(r *http.Request) int64 {
	if r.Method != http.MethodPost {
		return httpx.DefaultMaxBody
	}
	// A question with its attachments: the send handler caps it itself.
	if strings.HasPrefix(r.URL.Path, "/api/v1/conversations/") && strings.HasSuffix(r.URL.Path, "/messages") {
		return chat.MaxSendBody
	}
	// A module's upload routes (nexus.UploadRoutes): the file store's limit,
	// and a megabyte for the multipart envelope around the file.
	for _, module := range nexus.List() {
		up, ok := module.(nexus.UploadRoutes)
		if !ok {
			continue
		}
		if up.UploadPrefix() != "" && strings.HasPrefix(r.URL.Path, up.UploadPrefix()) {
			return files.MaxBytes() + httpx.DefaultMaxBody
		}
	}
	return httpx.DefaultMaxBody
}

// Router is the assembled handler, for the HTTP server and for the tests that
// walk the route table.
func (s *server) Router() *chi.Mux { return s.router }

// StartBackgroundJobs starts the plane's periodic work and the refresh timers
// of the stores they share. jobs is the job pool (defaultJobPoolConns): the
// workspace plane hands it to the work that pins a connection for a whole run.
func (s *server) StartBackgroundJobs(ctx context.Context, jobs *pgxpool.Pool) {
	// What an administrator can change without a deployment. Both refresh on their
	// own timer as well as on the bus, so a deployment without Redis is at most
	// thirty seconds behind.
	s.settings.StartRefresh(ctx)
	s.flags.StartRefresh(ctx)
	s.credentials.StartRefresh(ctx)
	s.workspace.StartBackgroundJobs(ctx, jobs)
	// Notifications go out through the Gerege API Gateway.
	s.user.StartMail(ctx, func() me.Mailer {
		client := gateway.FromEnv()
		if !client.CanSend() {
			return nil
		}
		return func(ctx context.Context, to, subject, body string) error {
			return client.SendEmail(ctx, gateway.Email{To: []string{to}, Subject: subject, Body: body})
		}
	})
	// What changed, to the pages open on it the moment it does (GET /me/live): one pinned connection.
	live.Default.Start(ctx, jobs)
}
