/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/directory"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/emailverify"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/files"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eidmongolia"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// capabilitySources are the values New has built by the time the platform
// publishes what it lends its modules.
type capabilitySources struct {
	DB          *pgxpool.Pool
	Bus         *cache.Bus
	Platform    nexus.Platform
	EIDMongolia *eidmongolia.Service
	SSOProvider *oauthserver.SSOProvider
	EID         *eid.EIDService
	// EmailVerify is the plane's own rail, built before the modules so that
	// the one service — and its quota — is the portal's and theirs alike.
	EmailVerify *emailverify.Service
	// Installed answers nexus.InstalledApps. It is published here, before any
	// module exists, and filled by New once the store handlers do.
	Installed *installedApps
}

// installedApps is the store's answer to "which apps has this workspace
// installed", published before the store exists. New fills store after the
// modules are built; until then the answer is an error, which is what the SDK
// promises a module that asks during construction.
//
// Atomic because it is published to every module before New fills it: a module
// goroutine reading it while New writes it would otherwise be a data race.
type installedApps struct {
	store atomic.Pointer[apps.Handlers]
}

func (a *installedApps) answer(ctx context.Context, workspaceID string) (map[string]bool, error) {
	store := a.store.Load()
	if store == nil {
		return nil, errors.New("the platform is still starting; ask which apps a workspace has after it has")
	}
	return store.InstalledAppSet(ctx, workspaceID)
}

// publishCapabilities is every nexus.Provide the platform makes, in the order
// it makes them. It runs before any module is constructed; src.Installed is
// filled by New once the plane exists, which is what InstalledApps waits for.
func publishCapabilities(src capabilitySources) {
	db, bus, eidMN, ssoProvider := src.DB, src.Bus, src.EIDMongolia, src.SSOProvider
	eidSvc := src.EID

	// What the platform lends its modules. Published rather than passed, so
	// that lending one more is a line here instead of a change to a signature
	// every distribution would have to chase — see pkg/nexus/capability.go.
	// All of it before Bootstrap, which asks the registry for each in turn.
	nexus.Provide(eidMN)
	nexus.Provide(ssoProvider)
	// The audit trail, as a contract rather than as this repository's types:
	// a module that reached for it through its own SQL over audit_events could
	// not be compiled anywhere else.
	nexus.Provide[nexus.AuditReader](audit.AsReader(db))
	// The authorization server, for whichever app administers it. That app was
	// internal/apps/sso_clients until 2026-08-25 and reached straight into
	// ssoprovider for twenty exported names; it is the App Store's now, and
	// this line is the whole of what it has instead.
	nexus.Provide[nexus.SSOClientRegistry](oauthserver.AsClientRegistry(ssoProvider))
	// The identity rails a module signs with, and the two platform services a
	// module cannot build for itself: a rate limiter whose budget is shared
	// across the deployment, and the signature counter, whose registry stays
	// here so that no module can declare a metric with a workspace label.
	nexus.Provide[nexus.EIDSigner](eid.AsSigner(eidSvc))
	// Who e-ID proved a person to be, for a person app's own routes.
	nexus.Provide[nexus.UserIdentities](apps.UserIdentities(db))
	nexus.Provide[nexus.RateLimiter](asRateLimiter(bus.Client()))
	// The address that limiter counts by, for a module's IP allowlist and its
	// audit: the trusted-proxy rule is this deployment's, not each module's.
	nexus.Provide[nexus.ClientAddresses](asClientAddresses())
	// The step-up a module puts in front of a dangerous act (nexus.FreshSignIn,
	// RequireFreshSignIn): the session middleware puts the token in the
	// context, and this answers from the session row. Only the pool is read,
	// so a store of its own here is the same answer as the plane's.
	nexus.Provide[nexus.FreshSignInChecker](auth.AsFreshSignInChecker(auth.NewSessionStore(db, auth.DefaultSessionTTL)))
	// The monthly allowance a workspace has, as middleware a module can ask
	// for by name. The assistant is the one metered kind today and it is an
	// app now, so without this the app would be enforcing a number nobody set
	// — or nothing at all.
	nexus.Provide[nexus.Quota](auth.NewQuotaRail(db))
	nexus.Provide[nexus.SignatureCounter](asSignatureCounter())
	// Who belongs to a workspace. The platform's most careful tables, and
	// the ones a module was reading with its own SQL until migration 00076 and
	// pkg/nexus/directory.go between them made that unnecessary.
	nexus.Provide[nexus.Directory](directory.New(db))
	// Whether one person is a current member, past People's cap.
	nexus.Provide[nexus.MemberCheck](directory.NewMemberCheck(db))
	// Where a module keeps a file it has to be able to show again: a
	// certificate, a permit, a photograph. Append-only, per workspace — see
	// pkg/nexus/files.go.
	nexus.Provide[nexus.FileStore](files.New(db))
	// Proving an email address: the rail invitations and the portal's /verify
	// use, lent rather than rebuilt — a module asking whether a merchant's
	// support address is really theirs had nowhere to send the code. The same
	// service the plane keeps, so a workspace's allowance is one allowance.
	nexus.Provide[nexus.EmailVerifier](emailverify.AsEmailVerifier(src.EmailVerify))
	// What this deployment is wired to. Read per call rather than captured as a
	// snapshot, and assembled here because this is the only place both
	// clients are in scope. The shape is staterail's, not the app's: the
	// platform may not import an app to name a type it builds.
	nexus.Provide[nexus.StateRails](func() []nexus.StateRail {
		return []nexus.StateRail{
			{ID: "eid", Name: config.EID().Name, Mode: eidSvc.Mode(), Endpoint: eidSvc.Endpoint()},
		}
	})
	// The deployment's one cipher for credentials at rest, published because a
	// module that stores somebody else's OAuth token has to encrypt it and must
	// not decide how. The connectors were the first caller and were in this
	// repository; they are an app in another one now, and the key is still the
	// deployment's — see pkg/nexus/secrets.go.
	nexus.Provide[nexus.SecretSealer](security.Sealer{})
	// A method value on a holder New fills later, so the named type is what
	// carries it: an unnamed func would key the registry on a shape every other
	// callback of the same signature shares.
	//
	// The nil check inside answer is not decoration. Distribution modules are
	// constructed below, while the holder is still empty, and this capability is
	// the one they can now resolve before it means anything — an error is the
	// answer the SDK promises for that, not a panic inside New.
	nexus.Provide[nexus.InstalledApps](src.Installed.answer)
}
