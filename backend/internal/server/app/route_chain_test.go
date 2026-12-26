/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Which middleware stands in front of which handler, written down.
 *
 * internal/server/testdata/routes.txt records the methods and patterns this plane
 * serves, and nothing else. It cannot see that /auth/eid/poll is on the poll
 * budget rather than the sign-in one, that a guard runs before a
 * rate limiter or after it, or that a route moved out of the authenticated
 * group — every one of which is a security property, and every one of which is
 * a line that can be dropped or reordered while the route table stays
 * byte-for-byte the same.
 *
 * So this is the same idea one level down: every route, the names of the
 * middleware in the order a request meets them, and the handler they lead to.
 *
 * Two things a name cannot say are found by asking the middleware instead:
 *
 *   - which budget a rate limiter spends. Every SharedRateLimitMiddleware is
 *     the same closure; one request is sent through it and each of the
 *     plane's limiters is asked whether it noticed.
 *   - which routes share a limiter the plane does not hold (the OAuth2
 *     endpoints build their own). One bucket is drained and every other such
 *     route is asked whether it now refuses the same caller.
 *
 * Closure names are reduced to the function that made them. The compiler
 * names an inlined closure after the function it was inlined into, so the
 * raw name would change the moment a line moved to another package — which is
 * exactly the change this file exists to show is not a change.
 *
 * It needs no database. Routes only reads the handlers it is given, and every
 * constructor below promises no I/O, so the plane is assembled by hand rather
 * than through New.
 *
 *	go test ./internal/server/app -run TestTheMiddlewareChains -update
 */

package app

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/access"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/apps"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/emailverify"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/profile"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

var updateChains = flag.Bool("update", false, "rewrite testdata/route_chains.txt from the current router")

func TestTheMiddlewareChainsAreTheOnesOnRecord(t *testing.T) {
	s := serviceWithoutDatabase(t)
	router := chi.NewRouter()
	s.Routes(router)
	got := renderChains(t, s, router)

	// The record stays beside the plane rather than beside its composition
	// root: it is the plane's surface, whichever package assembles it.
	golden := filepath.Join("testdata", "route_chains.txt")
	if *updateChains {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Log("wrote", golden)
		return
	}
	want, err := os.ReadFile(golden) // #nosec G304 -- a fixed path beside the test
	if err != nil {
		t.Fatalf("read the recorded middleware chains: %v", err)
	}
	if got != string(want) {
		t.Errorf(`the middleware in front of this plane's routes is not what is on record.

A changed line here is a changed guard: a rate limiter, an authentication check,
a permission, or the order they run in. If it is deliberate, re-record with

    go test ./internal/server/app -run TestTheMiddlewareChains -update

and say in the commit message which guard moved and why.

%s`, diffLines(string(want), got))
	}
}

// serviceWithoutDatabase is the plane with everything Routes reads, and no pool.
func serviceWithoutDatabase(t *testing.T) *Service {
	// Every part a platform can have, so that the record is of all the routes.
	t.Setenv("PLATFORM_PLACES", "assistant,apps,developer")
	t.Helper()
	t.Setenv("SSO_ISSUER", "http://route-chains.test")
	// nexus.RateLimit and nexus.QuotaGate resolve a process-wide capability at
	// the moment a route is declared. Any test in this binary that runs New
	// publishes the real ones, and the chains would then name whichever was
	// there first. Absent is the state this file records; the previous value
	// is put back for the tests after it.
	withoutCapability[nexus.RateLimiter](t)
	withoutCapability[nexus.Quota](t)
	bus := cache.NewBus(context.Background(), nil)
	sessions := auth.NewSessionStore(nil, auth.DefaultSessionTTL)
	s := &Service{
		sessions:        sessions,
		loginLimiter:    auth.NewLoginLimiter(),
		pollLimiter:     auth.NewPollLimiter(),
		eidStartLimiter: auth.NewEIDStartLimiter(),
		eidQRLimiter:    auth.NewEIDQRLimiter(),
		emailVerify:     emailverify.NewService(nil),
		ssoProvider:     oauthserver.NewSSOProvider(nil),
		aiSvc:           ai.NewService(nil),
		permissions:     access.NewSQLPermissionStore(nil),
		appGate:         memo.New[bool](appGateTTL),
		suspended:       memo.New[bool](auth.SuspendedTTL),
		bus:             bus,
	}
	s.authn = auth.New(auth.Deps{Sessions: sessions, Suspended: s.suspended, Bus: bus, Permissions: s.permissions})
	s.identity = identity.New(identity.Deps{Sessions: sessions, Authn: s.authn})
	s.profile = profile.New(nil, sessions, s.identity)
	s.access = access.New(nil, bus, s.authn)
	s.appinstall = apps.New(apps.Deps{Permissions: s.permissions, Gate: s.appGate, Bus: bus, Authn: s.authn})
	return s
}

// withoutCapability removes one published capability for the rest of the test
// and puts back whatever was there before.
func withoutCapability[T any](t *testing.T) {
	t.Helper()
	previous, err := nexus.Capability[T]()
	var zero T
	nexus.Provide[T](zero)
	t.Cleanup(func() {
		if err == nil {
			nexus.Provide[T](previous)
		}
	})
}

type chainEntry struct {
	method, route string
	middlewares   []func(http.Handler) http.Handler
	handler       http.Handler
}

// renderChains is one line per route: method, pattern, middleware, handler.
func renderChains(t *testing.T, s *Service, router chi.Routes) string {
	t.Helper()
	var entries []chainEntry
	err := chi.Walk(router, func(method, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		// A module's routes are not this plane's surface, and which modules
		// are registered depends on which other tests in this binary ran
		// first. They are gate_e2e_test.go's subject and the "[app] " lines of
		// internal/server/testdata/routes.txt.
		for _, mw := range middlewares {
			if funcName(mw) == "(*Handlers).GateMiddleware" {
				return nil
			}
		}
		entries = append(entries, chainEntry{method, route, middlewares, handler})
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	// chi hands the methods of one pattern over in map order; the probes below
	// number what they find, so they have to meet the routes in one order.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].route != entries[j].route {
			return entries[i].route < entries[j].route
		}
		return entries[i].method < entries[j].method
	})

	budgets := []struct {
		name    string
		limiter *security.IPRateLimiter
	}{
		{"login", s.loginLimiter},
		{"poll", s.pollLimiter},
		{"eid-start", s.eidStartLimiter},
		{"eid-qr", s.eidQRLimiter},
	}
	var own []func(http.Handler) http.Handler // one representative per limiter the plane does not hold
	probe := 0
	nextIP := func() string {
		probe++
		return fmt.Sprintf("198.18.%d.%d", probe/250, probe%250+1)
	}

	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		names := make([]string, 0, len(e.middlewares))
		for _, mw := range e.middlewares {
			name := funcName(mw)
			if name == "SharedRateLimitMiddleware" {
				label := ""
				ip := nextIP()
				passes(mw, ip)
				for _, b := range budgets {
					// A bucket nobody has drawn from is full; the one this
					// request went through is a token short.
					if l := b.limiter.GetLimiter(ip); l.Tokens() < float64(l.Burst())-0.5 {
						label = b.name
					}
				}
				if label == "" {
					label = fmt.Sprintf("own#%d", ownLimiterIndex(&own, mw, nextIP()))
				}
				name += "[" + label + "]"
			}
			names = append(names, name)
		}
		lines = append(lines, fmt.Sprintf("%s %s | %s | %s", e.method, e.route, strings.Join(names, " > "), handlerName(e.handler)))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// ownLimiterIndex says which of the limiters seen so far this one is, by
// draining its bucket for one caller and asking each earlier one whether it now
// refuses that caller too. A limiter nobody shares is appended.
func ownLimiterIndex(own *[]func(http.Handler) http.Handler, mw func(http.Handler) http.Handler, ip string) int {
	for i := 0; i < 10000 && passes(mw, ip); i++ {
	}
	for i, earlier := range *own {
		if !passes(earlier, ip) {
			return i + 1
		}
	}
	*own = append(*own, mw)
	return len(*own)
}

func passes(mw func(http.Handler) http.Handler, ip string) bool {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = ip + ":1"
	rec := httptest.NewRecorder()
	mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })).ServeHTTP(rec, req)
	return rec.Code == http.StatusNoContent
}

func handlerName(h http.Handler) string {
	if f, ok := h.(http.HandlerFunc); ok {
		return funcName(f)
	}
	return fmt.Sprintf("%T", h)
}

// closureSuffix is the numbering the compiler gives a closure: ".func1", or a
// bare ".2" when it has been inlined into somebody else.
var closureSuffix = regexp.MustCompile(`(\.func\d+|\.\d+)+$`)

// funcName is a method value's full name, or for a closure the name of the
// function that returned it — "(*Handlers).RequireLocalLogin", not
// "(*Service).Routes.func1.(*Handlers).RequireLocalLogin.26".
func funcName(f any) string {
	name := strings.TrimPrefix(runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name(), modulePath+"/")
	if strings.HasSuffix(name, "-fm") || !closureSuffix.MatchString(name) {
		return name
	}
	name = closureSuffix.ReplaceAllString(name, "")
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	parts := strings.Split(name, ".")
	last := parts[len(parts)-1]
	if len(parts) >= 2 && strings.HasPrefix(parts[len(parts)-2], "(*") {
		return parts[len(parts)-2] + "." + last
	}
	return last
}

const modulePath = "github.com/govstack-mn/nexus-govstack/backend"

// diffLines lists the lines each side has and the other does not.
func diffLines(want, got string) string {
	inWant, inGot := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(want, "\n") {
		inWant[line] = true
	}
	for _, line := range strings.Split(got, "\n") {
		inGot[line] = true
	}
	var b strings.Builder
	for _, line := range strings.Split(got, "\n") {
		if line != "" && !inWant[line] {
			fmt.Fprintf(&b, "+ %s\n", line)
		}
	}
	for _, line := range strings.Split(want, "\n") {
		if line != "" && !inGot[line] {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}
	return b.String()
}

// A platform that is not made for developers has none of their routes, rather
// than hiding the page in front of them.
func TestOnlyADeveloperPlatformRegistersApps(t *testing.T) {
	s := serviceWithoutDatabase(t)
	t.Setenv("PLATFORM_PLACES", "")
	router := chi.NewRouter()
	s.Routes(router)
	for _, path := range []string{"/api/v1/oauth-clients/", "/api/v1/sandbox-keys"} {
		if router.Match(chi.NewRouteContext(), http.MethodGet, path) {
			t.Errorf("GET %s is served by a platform without that part", path)
		}
	}
	if !router.Match(chi.NewRouteContext(), http.MethodGet, "/api/v1/oauth2/grants") {
		t.Error("people must still see, and take back, what they allowed")
	}
}
