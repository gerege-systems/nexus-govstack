/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"log/slog"
	"net/http"
)

// ---------------------------------------------------------------- state rails

// StateRail is one of the state's systems, as this deployment is wired to it.
//
// Published here because a module has to be able to say what it is connected
// to, without being pinned into this repository by a type declaration it
// could have carried itself.
//
// The clients stay where they are. What travels is the shape of the answer:
// which rail, what it is called, whether it is live or mocked, and where it
// points. A module renders that; it does not dial it.
type StateRail struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Mode is "live" or "mock" — a deployment wired to the real registry and
	// one answering from fixtures look identical to a screen otherwise, which
	// is the difference an operator most needs to see.
	Mode     string `json:"mode"`
	Endpoint string `json:"endpoint,omitempty"`
}

// StateRails is read per call rather than captured: what this deployment is
// wired to can change while it is running, and a snapshot would be wrong from
// the moment it was taken.
type StateRails func() []StateRail

// ------------------------------------------------------------- rate limiting

// RateLimit is a per-caller rate limit, as middleware.
//
// Published because every module that exposes something expensive needs one and
// none of them should write it: a limiter written per app is a limiter that
// counts per app, so five apps behind one gateway enforce five separate budgets
// and the deployment has none.
//
// The platform's own implementation is installed by the platform;
// a deployment that installs none gets middleware that limits nothing rather
// than a nil panic, because a missing limiter must not take the route down.
func RateLimit(perMinute float64, burst int) func(http.Handler) http.Handler {
	limiter, err := Capability[RateLimiter]()
	if err != nil {
		slog.Warn("nexus: this deployment provides no rate limiter; the route is unlimited",
			"per_minute", perMinute, "burst", burst)
		return func(next http.Handler) http.Handler { return next }
	}
	return limiter.Limit(perMinute, burst)
}

// RateLimiter is what the platform installs for RateLimit to use.
type RateLimiter interface {
	// Limit returns middleware admitting perMinute requests per caller, with
	// burst allowed above the average.
	Limit(perMinute float64, burst int) func(http.Handler) http.Handler
}

// ------------------------------------------------------------------- quotas

// QuotaGate holds a route to the workspace's allowance for a metered act.
//
// Published for the same reason RateLimit is, and it is not the same thing: a
// rate limit is about the next second and is enforced per caller; a quota is
// about the month and is enforced per workspace, from what the control
// plane sold it. A module that enforced its own would be enforcing a number
// nobody sold.
//
// kind names the metered act — "ai" is the one this platform meters today. A
// deployment that meters nothing, or a kind nothing meters, gets middleware
// that admits everything rather than a nil panic: a missing meter must not take
// the route down, the same rule the rate limiter follows.
func QuotaGate(kind string) func(http.Handler) http.Handler {
	quota, err := Capability[Quota]()
	if err != nil {
		slog.Warn("nexus: this deployment enforces no quotas; the route is ungated", "kind", kind)
		return func(next http.Handler) http.Handler { return next }
	}
	return quota.Gate(kind)
}

// Quota is what the platform installs for QuotaGate to use.
type Quota interface {
	// Gate returns middleware that refuses a request once the workspace has
	// spent its allowance for kind this month, and admits everything for a kind
	// this deployment does not meter.
	Gate(kind string) func(http.Handler) http.Handler
}

// ------------------------------------------------------------------- metrics

// SignatureCounter counts signatures for the deployment's metrics.
//
// A module cannot import the platform's Prometheus registry — it is under
// internal/, and a module that could would be able to declare a metric with a
// workspace label, which is the one thing observability refuses. So the platform
// keeps the collector and publishes the act.
type SignatureCounter interface {
	// Signed records one signature attempt on a named rail.
	Signed(rail string, ok bool)
}

// RecordSigned counts one signature attempt, if this deployment is counting.
// Silent when nothing is: a metric that cannot be recorded must not fail the
// signature it is describing.
func RecordSigned(rail string, ok bool) {
	if counter, err := Capability[SignatureCounter](); err == nil {
		counter.Signed(rail, ok)
	}
}

// ---------------------------------------------------------- installed apps

// InstalledApps answers which apps a workspace has.
//
// The gate every module that lists something across apps needs: a report
// belonging to an app nobody installed is not listed and cannot be run, and the
// answer to "which apps" has to be the platform's one answer rather than a
// second, differently-stale copy.
//
// Published as an exported type on 2026-08-23 because it had been published as
// an internal one — internal/apps.InstalledApps — which a distribution cannot
// name and therefore cannot ask for. That is the same mistake the PDF signing
// rails made and it surfaced the same way: an app that had left this repository
// could not fetch the capability the platform was providing.
type InstalledApps func(ctx context.Context, workspaceID string) (map[string]bool, error)

// AppsOf returns which apps a workspace has, from whatever the platform
// provides.
func AppsOf(ctx context.Context, workspaceID string) (map[string]bool, error) {
	installed, err := Capability[InstalledApps]()
	if err != nil {
		return nil, err
	}
	return installed(ctx, workspaceID)
}
