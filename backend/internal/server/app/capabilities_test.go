/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eidmongolia"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/flags"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A booking contract with nobody providing it is what this test used to exist
// for.
//
// nexus.MeetingBooker was declared in the SDK, an adapter was written for it the
// same day, and for six days nothing called either — there was no accessor and
// nothing published one. This test was the answer: build a server and check the
// capability is there.
//
// It outlived the thing it guarded. The contract had one implementation, in the
// connectors, and in a year no module ever asked for a meeting; on 2026-08-27
// the connectors became an app in another repository and the contract went with
// them, by the rule that a rail with no second
// caller is one product's code kept in everybody's binary. What is left of the
// lesson is the test below, which asserts that everything this server *does*
// publish is published before any module is built.

// Everything Bootstrap asks the registry for, the server has to have provided.
//
// The eight used to be parameters, and a missing one was a compile error. They
// are capabilities now, and a missing one is a slog.Error and a zero value in a
// module nobody looks at — which is a better failure for a distribution and a
// worse one for this repository, where forgetting a Provide is how a module
// would quietly be built without its dependency. This is the compile error,
// put back.
func TestTheServerProvidesEverythingBootstrapAsksFor(t *testing.T) {
	_ = serviceUnderTest(t)

	// One line per capability rather than a table, because each is a different
	// type and the type is the whole of what is being asserted.
	provided[*eidmongolia.Service](t)
	provided[*oauthserver.SSOProvider](t)
	provided[nexus.StateRails](t)
	provided[nexus.SecretSealer](t)
	// Keyed on the SDK's type since 2026-08-23, not on internal/apps' alias for
	// it: a distribution asking for this is asking by the exported name.
	provided[nexus.InstalledApps](t)
	provided[nexus.MemberCheck](t)
	provided[nexus.EmailVerifier](t)
}

func provided[T any](t *testing.T) {
	t.Helper()
	if _, err := nexus.Capability[T](); err != nil {
		t.Errorf("%v — server.go has to Provide it before any module is built", err)
	}
}

// This binary lends the assistant nothing, and that is the point.
//
// /ai/copilot and /ai/stock-forecast used to answer from products, contacts,
// warehouses and stock_levels — commerce's tables, which db/migrations still
// creates. On a deployment without commerce the queries succeeded and returned
// zeros: "0 products, 0 customers" from the copilot, `[]` from the forecast.
// An empty reorder list reads as "nothing to reorder", not as "this deployment
// cannot tell you".
//
// Nothing in this repository provides an assistant tool now, so the copilot
// declares only the platform's knowledge search and the forecast endpoint
// answers 404. Both routes stay mounted — a route table that changes shape with
// the environment is one nobody can reason about — which is why routes.txt does
// not move.
func TestThisBinaryLendsTheAssistantNothing(t *testing.T) {
	// Built for its side effects: every module in this binary is constructed,
	// and any of them could register a tool.
	_ = serviceUnderTest(t)

	if tools := nexus.AssistantToolset(); len(tools) != 0 {
		t.Errorf("this binary provides assistant tools %v; the core is not supposed to have any", tools)
	}
}

// serviceUnderTest builds the plane the way the process does, for the two tests
// above that are about what building it publishes.
//
// The bundled catalogue, so the modules under test are the ones this build
// ships rather than whatever a registry is serving today; and no Redis, because
// the bus degrades to in-process and nothing here crosses replicas.
func serviceUnderTest(t *testing.T) *Service {
	t.Helper()
	pool := testutil.DB(t)

	t.Setenv("APP_CATALOG_URL", "")
	service, err := New(Deps{
		DB: pool, Bus: cache.NewBus(context.Background(), nil),
		Settings:    settings.NewStore(pool),
		Flags:       flags.NewStore(pool),
		CatalogPath: filepath.FromSlash("../../../../catalog/apps.json"),
	})
	if err != nil {
		t.Fatalf("build the plane: %v", err)
	}
	return service
}
