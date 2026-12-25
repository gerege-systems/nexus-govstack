/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package app is the composition root of the workspace plane: the plane that
// acts for one workspace. It is the one package here that imports every
// feature package; pkg/host is the one place it meets the other planes.
//
// Everything here runs on somebody's behalf: a session belongs to a person
// inside a workspace, every query is bounded by the workspace the request
// carries, and the row-level policies underneath refuse anything that is not.
// The deployment's own administration (internal/domain/admin, /admin) acts
// for the deployment, on behalf of all of them at once, through the same
// session and its own is_admin check.
//
// What they share is underneath both: internal/platform holds the pool guard, the
// caches, the settings and flag stores, and the small contracts where one plane
// has to name something the other owns. Where the planes genuinely meet, they
// meet at five tables the platform writes and a workspace reads — see
// db/migrations/ownership_test.go — and at the seam that assembles them, which
// is pkg/host.
package app

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/admin"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/access"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/accounts"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/apps"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/chat"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/emailverify"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eidmongolia"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/profile"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/sandbox"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache/memo"
	appcatalog "github.com/govstack-mn/nexus-govstack/backend/internal/platform/catalog"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/config"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/flags"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/gateway"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/settings"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

type Service struct {
	db        *pgxpool.Pool
	installer *apps.AppInstaller
	// catalogSource is where the catalogue came from and where a refresh goes.
	// In file mode it is the bundled file and nothing else; with a registry
	// configured it is that registry, its disk cache and the file behind them.
	catalogSource *appcatalog.Provider
	sessions      *auth.SessionStore
	// authn is the sign-in half of this plane: the handlers, the middleware
	// every authenticated route sits behind, and the two checks that run on
	// every request — is this workspace suspended, and is the deployment
	// read-only. It is the bottom of the plane, so everything else may reach
	// for it and it reaches for nothing here.
	authn *auth.Handlers
	// accounts is who an e-ID citizen is here: resolving, opening and linking
	// the account, and legacyPasswords the retirement of the passwords such
	// accounts used to be opened with — the latter is also auth's login guard.
	accounts        *accounts.Accounts
	legacyPasswords *accounts.LegacyPasswords
	loginLimiter    *security.IPRateLimiter
	pollLimiter     *security.IPRateLimiter
	// eidStartLimiter is the QR/App2App start alone; see auth.EIDStartRatePerMinute.
	eidStartLimiter *security.IPRateLimiter
	eidQRLimiter    *security.IPRateLimiter
	// emailVerify is the shared "prove this address" service. It belongs to
	// every app module rather than to the platform's own handlers, so when a
	// module needs it, the accessor to add is one line — it is unexported now
	// only because no module has asked yet, and an exported accessor nobody
	// called read as a dependency the modules already had.
	emailVerify *emailverify.Service
	eidSvc      *eid.EIDService
	ssoProvider *oauthserver.SSOProvider
	// sandbox is the trial keys of the developer page; empty without a sandbox.
	sandbox *sandbox.Handlers
	// ssoClient is the other half: the provider this deployment signs its own
	// people in through, when it has one. Nil means it authenticates them
	// itself, which is every deployment that has not set SSO_CLIENT_ISSUER.
	ssoClient *federation.Client
	aiSvc     *ai.Service
	// chat is a member's kept conversations with the assistant.
	chat *chat.Handlers
	// identity is who somebody is, as told by somebody else: the national e-ID,
	// Google and whichever provider this deployment federates with.
	identity *identity.Handlers
	// appinstall is what a workspace has installed: the store screens, the
	// gate every module's routes sit behind, and the catalogue sync that keeps
	// the three in step.
	appinstall *apps.Handlers
	// access is who may do what inside one workspace, and the invitations
	// that let somebody in.
	access *access.Handlers
	// profile is what a person and a workspace say about themselves.
	profile     *profile.Handlers
	permissions *access.SQLPermissionStore
	appGate     *memo.Cache[bool]
	// settings and featureFlags are the two things an administrator can change
	// without a deployment. Both are memory with a timer behind them; both are
	// on the invalidation bus so a change is felt on every replica at once.
	settings     *settings.Store
	featureFlags *flags.Store
	// suspended answers "is this workspace closed" without a query per
	// request. Registered on the invalidation bus, so resuming one takes
	// effect everywhere rather than after every replica's own TTL.
	suspended *memo.Cache[bool]
	bus       *cache.Bus
	// perUser is a signed-in person's request budget (signedIn).
	perUser        func(http.Handler) http.Handler
	sharedLogin    *security.SharedLimiter
	sharedPoll     *security.SharedLimiter
	sharedEIDStart *security.SharedLimiter
	sharedEIDQR    *security.SharedLimiter
	eidMN          *eidmongolia.Service
}

// appGateTTL bounds how long the gate keeps believing an app is installed after
// somebody else's replica has uninstalled it. Installing is rare and deliberate,
// so this is about the replica that did not serve the button press.
const appGateTTL = 30 * time.Second

// appGateCacheName is what the invalidation bus knows the gate cache as.
const appGateCacheName = "appgate"

// ExtraModules registers modules this binary carries beyond the platform's own.
//
// A distribution repository compiles its modules in and needs them constructed
// with the same nexus.Platform the built-in ones get, at the same moment —
// after the pool exists, before any route is mounted. It is a variadic option
// rather than a parameter so every existing caller, and every test, keeps
// compiling.
type ExtraModules func(nexus.Platform)

// Deps are what this plane is given rather than what it builds.
//
// The pool, the invalidation bus and the two stores /admin edits are the
// deployment's, not this plane's: the seam builds them once and hands the same
// values to every user of them, so a setting an administrator changes is felt
// by the running platform rather than by a second copy of it.
type Deps struct {
	DB          *pgxpool.Pool
	Bus         *cache.Bus
	Settings    *settings.Store
	Flags       *flags.Store
	CatalogPath string
	Modules     []ExtraModules
}

// New builds the workspace plane. Nothing here requires Redis: the bus may be a
// local-only one.
func New(deps Deps) (*Service, error) {
	db, bus, catalogPath, extra := deps.DB, deps.Bus, deps.CatalogPath, deps.Modules
	// Instantiate compile-time Go modules once. Each constructor registers the
	// module in the global app registry; calling them twice (here and again in
	// registerAppModuleRoutes) built two instances per app.
	eidMN, err := eidmongolia.New(db)
	if err != nil {
		return nil, fmt.Errorf("gerege ID service: %w", err)
	}

	ssoProvider := oauthserver.NewSSOProvider(db)
	trial, err := sandbox.New(config.SandboxFromEnv())
	if err != nil {
		return nil, err
	}
	// The store handlers are not built yet, so InstalledApps is published over a
	// holder that is filled below. Reports are listed per request, long after
	// this line.
	installed := new(installedApps)

	// The e-ID client, built before the modules because the signing rails a
	// module is lent are built over it.
	eidSvc := eid.NewEIDService(eid.StorePendingIn(db))
	eidSvc.KeepDecoysIn(db)

	permissions := access.NewSQLPermissionStore(db)

	modulePlatform := apps.NewModulePlatform(db)

	emailVerify := emailverify.NewService(db)

	publishCapabilities(capabilitySources{
		DB: db, Bus: bus, Platform: modulePlatform, EIDMongolia: eidMN, SSOProvider: ssoProvider,
		EID: eidSvc, EmailVerify: emailVerify, Installed: installed,
	})

	// A distribution's modules register themselves here, beside the platform's
	// own, so appregistry sees one list and the store, the menu and the gate
	// cannot tell the two apart — which is the point of the SDK.
	//
	// After every Provide above and before Bootstrap below, and both halves of
	// that matter. This loop used to run first, which meant a module carried by
	// a distribution was constructed before the platform had published anything
	// — so client-gerege-nexus's e-Government module asked for the state
	// registry, got nothing, logged a warning and served a degraded screen on a
	// deployment that had the rail all along. Nothing failed; the app was
	// simply built too early. Before Bootstrap, because the reports app is
	// constructed last on purpose: a module that registers a report after it
	// would be missing from the first listing.
	for _, register := range extra {
		if register != nil {
			register(modulePlatform)
		}
	}

	federatedSignIn, err := federatedSignInFromEnv()
	if err != nil {
		return nil, err
	}
	catalogSource, installer, err := loadCatalogue(db, catalogPath)
	if err != nil {
		return nil, err
	}

	s := &Service{
		db:              db,
		installer:       installer,
		catalogSource:   catalogSource,
		sessions:        auth.NewSessionStore(db, auth.DefaultSessionTTL),
		loginLimiter:    auth.NewLoginLimiter(),
		pollLimiter:     auth.NewPollLimiter(),
		eidStartLimiter: auth.NewEIDStartLimiter(),
		eidQRLimiter:    auth.NewEIDQRLimiter(),
		// Every send is a call to somebody else's service on a shared key, so
		// there is a cruder guard in front of the per-workspace allowance the
		// service itself applies: one per second sustained, twenty in a burst.
		emailVerify:  emailVerify,
		eidSvc:       eidSvc,
		ssoProvider:  ssoProvider,
		sandbox:      trial,
		ssoClient:    federatedSignIn,
		aiSvc:        ai.NewService(db),
		permissions:  permissions,
		appGate:      memo.New[bool](appGateTTL),
		suspended:    memo.New[bool](auth.SuspendedTTL),
		settings:     deps.Settings,
		featureFlags: deps.Flags,
		bus:          bus,
		eidMN:        eidMN,
	}
	s.perUser = security.PerCaller(
		security.NewUserLimiter(bus.Client(), "api-user", func() int { return settings.Int(settings.APIRequestsPerMinute) }, time.Minute),
		func(r *http.Request) string {
			if claims, err := nexus.UserFromContext(r.Context()); err == nil {
				return claims.UserID
			}
			return ""
		})

	s.chat = chat.New(db, assistant{s.aiSvc}, chat.NewLive(bus.Client()))
	s.buildPackages(federatedSignIn)

	// And now InstalledApps has something to ask.
	installed.store.Store(s.appinstall)

	s.attachToSSOProvider()
	s.registerCachesAndBudgets()

	return s, nil
}

// buildPackages builds the plane's subpackages over the fields New has set,
// in dependency order.
func (s *Service) buildPackages(federatedSignIn *federation.Client) {
	db, bus, permissions, installer, catalogSource := s.db, s.bus, s.permissions, s.installer, s.catalogSource
	eidSvc := s.eidSvc

	s.legacyPasswords = accounts.NewLegacyPasswords(db)
	s.authn = auth.New(auth.Deps{
		DB: db, Sessions: s.sessions, Suspended: s.suspended, Bus: bus,
		Permissions: permissions,
		// Nil unless this deployment federates: a sign-out then has a second
		// half, at the provider that signed the person in.
		EndSession:      endSessionURL(federatedSignIn),
		LegacyPasswords: s.legacyPasswords,
	})
	// After the sign-in package: an account opens in the workspace it picks.
	s.accounts = accounts.New(db, s.authn)
	// A membership or role an accepted invitation adds applies at once: the
	// workspace's cached grants are dropped everywhere, as access's own
	// role and membership writes do.
	s.accounts.UseGrantInvalidation(func(workspaceID string) {
		bus.Invalidate(access.GrantCacheName, access.WorkspacePrefix(workspaceID))
	})

	s.identity = identity.New(identity.Deps{
		DB: db, Sessions: s.sessions, EID: eidSvc,
		// No Google client: identity resolves it from the stored
		// credentials on every request (ssoclient.GoogleLogin).
		SSO: federatedSignIn, Authn: s.authn,
		Accounts: s.accounts,
	})
	// A distribution's own sign-in buttons finish here (pkg/nexus/signin.go).
	nexus.Provide[nexus.FederatedSignIn](s.identity.AsFederatedSignIn())
	// After identity, whose list of ways in the person's screen shows.
	s.profile = profile.New(db, s.sessions, s.identity)
	// An address change mails its code on the relay notifications use.
	// Its letters are HTML (profile/mail.go).
	mailer := func() func(ctx context.Context, to, subject, body string) error {
		client := gateway.FromEnv()
		if !client.CanSend() {
			return nil
		}
		return func(ctx context.Context, to, subject, body string) error {
			return client.SendEmail(ctx, gateway.Email{To: []string{to}, Subject: subject, Body: body, HTML: true})
		}
	}
	s.profile.UseMailer(func() profile.Mailer {
		if send := mailer(); send != nil {
			return profile.Mailer(send)
		}
		return nil
	})
	s.access = access.New(db, bus, s.authn)
	// A team's invitation is mailed on the same relay.
	s.access.UseMailer(func() access.Mailer {
		if send := mailer(); send != nil {
			return access.Mailer(send)
		}
		return nil
	})
	s.appinstall = apps.New(apps.Deps{
		DB: db, Installer: installer, Catalogue: catalogSource,
		Permissions: permissions, Gate: s.appGate, Bus: bus, Authn: s.authn,
	})
}

// attachToSSOProvider hands the authorization server what only the finished
// plane has, and registers the clients it cannot start without.
func (s *Service) attachToSSOProvider() {
	ssoProvider := s.ssoProvider

	// The authorization endpoint has to know who is signing in, which is the
	// platform session rather than anything OAuth owns.
	ssoProvider.AttachSessions(s.sessions)

	// And how to end one, for a relying party that sends somebody here to sign
	// out. Without this the logout endpoint could only clear the cookie in
	// front of it and would leave the session it names alive.
	ssoProvider.AttachSessionEnder(s.sessions)

	// And whether the workspace they are signing in for has installed the
	// app behind the client. For an external app that is the only gate there
	// is: nothing of it runs here for appGateMiddleware to stand in front of.
	ssoProvider.AttachInstallGate(s.appinstall.NewExternalAppGate())

	// And the other direction: the store opens apps' tabs with a token only
	// the provider can sign.
	s.appinstall.AttachLauncher(ssoProvider)
	s.appinstall.AttachToolTokens(ssoProvider)
	s.appinstall.AttachPackageTokens(ssoProvider)

	// Clients live in Postgres now, so the built-in one is registered once
	// rather than rebuilt into a map on every boot. A cold database must not
	// stop the process from starting: /ready reports that separately.
	ssoCtx, cancelSSO := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelSSO()
	ssoProvider.EnsureDefaultClient(ssoCtx)
	// The id_token signing key is sealed at rest (00116); rows written before
	// that are sealed here, once, rather than in a migration that would need
	// the key.
	ssoProvider.SealLegacySigningKeys(ssoCtx)
}

// registerCachesAndBudgets puts the plane's caches on the invalidation bus and
// builds the deployment-wide rate budgets.
func (s *Service) registerCachesAndBudgets() {
	// The bus has to know the caches before a message can arrive for one, and a
	// message can arrive as soon as the subscriber connects.
	s.bus.Register(access.GrantCacheName, access.GrantCache())
	s.bus.Register(appGateCacheName, s.appGate)
	s.bus.Register(auth.SuspendedCacheName, s.suspended)
	// Said once at startup and kept in the configuration warnings, because a
	// contradiction between two pieces of configuration is exactly the thing
	// nobody notices until it matters.
	auth.WarnAboutConflictingConfiguration()

	// Deployment-wide budgets for the endpoints where a per-replica one is not
	// a budget at all. Each is nil without Redis, and a nil one allows.
	client := s.bus.Client()
	s.sharedLogin = security.NewSharedLimiter(client, "login", auth.LoginRatePerMinute, time.Minute)
	s.sharedPoll = security.NewSharedLimiter(client, "poll", auth.PollRatePerMinute, time.Minute)
	s.sharedEIDStart = security.NewSharedLimiter(client, "eid-start", auth.EIDStartRatePerMinute, time.Minute)
	s.sharedEIDQR = security.NewSharedLimiter(client, "eid-qr", auth.EIDQRRatePerMinute, time.Minute)
	// e-ID pushes per registration number, across replicas (identity/push_limit.go).
	s.identity.UseSharedPushLimiter(client)
}

// AppTools are the tools of the apps a person has in a workspace and let in,
// for the assistant (internal/domain/apps/tools.go).
func (s *Service) AppTools(ctx context.Context, workspaceID, userID string) []apps.Tool {
	return s.appinstall.AssistantTools(ctx, workspaceID, userID)
}

// StoreCatalog is the catalogue the administrator's App Store screen offers from.
func (s *Service) StoreCatalog() admin.Catalog { return s.appinstall }

// AdminSessions answers the administration how its caller signed in.
func (s *Service) AdminSessions() admin.Sessions { return s.sessions }

// CatalogStatus is when the app catalogue was last fetched, whether it worked,
// and why not.
func (s *Service) CatalogStatus() (time.Time, bool, string) { return s.appinstall.CatalogStatus() }

// Catalog is the deployment's app catalogue, lent through pkg/host.
func (s *Service) Catalog() *appcatalog.Provider { return s.catalogSource }

// SyncCatalog refreshes the catalogue from the registry, on demand rather
// than on the hourly timer.
func (s *Service) SyncCatalog(ctx context.Context) (bool, error) {
	return s.appinstall.SyncCatalog(ctx)
}

// ForgetSuspension drops one workspace's cached lifecycle state, here and
// on every replica, after an administrator has changed it.
func (s *Service) ForgetSuspension(workspaceID string) { s.authn.ForgetSuspension(workspaceID) }

// WorkspaceApps is what a workspace could have here: the list of the apps
// one is allowed.
func (s *Service) WorkspaceApps(locale string) []apps.WorkspaceApp {
	return s.appinstall.WorkspaceApps(locale)
}

// ForgetWorkspace drops everything this plane caches about one workspace that
// an administrator can change — its lifecycle state and its apps' gate (the apps it
// is allowed) — here and on every replica.
func (s *Service) ForgetWorkspace(workspaceID string) {
	s.authn.ForgetSuspension(workspaceID)
	s.appinstall.ForgetGate(workspaceID)
}

// ForgetGates drops every workspace's cached app gate, here and on every
// replica: who an app is open to has changed.
func (s *Service) ForgetGates() { s.appinstall.ForgetGates() }

// CoreAppsChanged installs the core apps now, rather than at the next sweep.
func (s *Service) CoreAppsChanged() { s.appinstall.CoreAppsChanged() }

// ConfigurationWarnings are this deployment's own complaints about how it is
// configured (internal/server/warnings.go): the access mode's,
// and the apps apps.isolation = enforce would hold back.
func (s *Service) ConfigurationWarnings() []string {
	return append(auth.ConfigurationWarnings(), s.installer.IsolationWarnings()...)
}

// Mail is the rail that invites a workspace's first administrator.
// Exposed rather than rebuilt elsewhere: one rail, one set of
// records, one place a send is rate limited.
func (s *Service) Mail() *emailverify.Service { return s.emailVerify }

// EID is the plane's e-ID client, lent through pkg/host.
func (s *Service) EID() *eid.EIDService { return s.eidSvc }

// PreRegisterEIDUser files a person by register number before they
// first sign in (accounts.Accounts.PreRegisterEIDUser), lent through pkg/host.
func (s *Service) PreRegisterEIDUser(ctx context.Context, regNumber, name, email string) (string, bool, error) {
	return s.accounts.PreRegisterEIDUser(ctx, regNumber, name, email)
}

// ProvisionEIDUserForOperator makes an operator's own e-ID a platform
// person (accounts.Accounts.ProvisionForOperator), lent through pkg/host.
func (s *Service) ProvisionEIDUserForOperator(ctx context.Context, identity *eid.EIDIdentity) (string, error) {
	return s.accounts.ProvisionForOperator(ctx, identity)
}

// InstallAppForWorkspace installs a catalogue app without a request behind it.
//
// It exists for the demo seeder, which needs the same dependency resolution and
// compiled-module check the store endpoint performs — writing app_installations
// rows directly would let a demo workspace claim an app whose Go module is not in
// the binary, and the shell would then render a menu leading nowhere.
func (s *Service) InstallAppForWorkspace(ctx context.Context, workspaceID, appSlug, userID string) error {
	return s.installer.InstallApp(ctx, workspaceID, appSlug, userID)
}

// Handlers

// SetDefaultApps records which apps every workspace gets without asking.
//
// The distribution's decision, arriving through platform.Options.DefaultApps.
// Call it before NewServer: the catalogue check reads the list while the server
// is built, and the sweep in appinstaller reads it afterwards on a timer.
//
// Cloned rather than kept. The caller's slice is usually a literal and never
// touched again, but a header shared with something that appends later would be
// read by that timer with no synchronisation at all, and the list decides what
// gets installed into every workspace.
//
// Process-global and meant for a distribution's main() before New: every
// installer in the process reads the same list, and a later call changes what
// the next workspace receives. Tests that set it restore the previous list
// in t.Cleanup.
func SetDefaultApps(appIDs []string) { apps.DefaultApps = slices.Clone(appIDs) }

// SetDefaultUserApps is SetDefaultApps for a person's own store, from
// platform.Options.DefaultUserApps.
func SetDefaultUserApps(appIDs []string) { apps.DefaultUserApps = slices.Clone(appIDs) }

// SetCoreApps is SetDefaultApps for the platform's core apps, every
// workspace's and nobody's to remove, from platform.Options.CoreApps.
func SetCoreApps(appIDs []string) { apps.CoreApps = slices.Clone(appIDs) }

// endSessionURL is the federated half of signing out, as a callback the
// sign-in package can hold without naming the client.
//
// Nil when this deployment authenticates its own people, which is what
// auth.Handlers checks: there is no provider to return anybody to.
func endSessionURL(client *federation.Client) auth.EndSessionURLFunc {
	if client == nil || !client.Config().Enabled() {
		return nil
	}
	return func(w http.ResponseWriter, r *http.Request) string {
		url := client.EndSessionURL(r.Context(), federation.IDTokenFromRequest(r))
		federation.ClearIDTokenCookie(w)
		return url
	}
}
