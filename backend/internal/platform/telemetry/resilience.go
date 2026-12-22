/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The resilience machinery, seen from outside.
 */

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// There is no breaker metric here.
//
// The design document asked for resilience_breaker_state alongside these, but
// the adaptive breaker it referred to was deliberately removed from
// internal/platform/resilience — see that package's header for why. A gauge
// that never leaves zero because nothing writes to it is worse than no gauge:
// it makes a dashboard panel that says "all breakers closed" on a platform that
// has no breakers at all. When one arrives attached to the call it guards, the
// gauge belongs next to it in this file.
var (
	// loadShedTotal counts requests refused because the in-flight ceiling was
	// already reached. Exported as `resilience_load_shed_total`.
	loadShedTotal = promauto.NewCounter(prometheus.CounterOpts{Name: "resilience_load_shed_total",
		Help: "Requests refused with 503 because the in-flight ceiling was reached"})

	// inFlightRequests is what the load shedder is comparing against its
	// ceiling. Without it, a shed count says something went wrong but not how
	// close to the edge the normal state is.
	//
	// Inc/Dec rather than Set: a Set() of a value read from an atomic a moment
	// earlier lets two requests finishing at once write their snapshots in
	// either order and leave the number stale — reading high while the
	// platform is idle, which is the one moment it is looked at.
	inFlightRequests = promauto.NewGauge(prometheus.GaugeOpts{Name: "resilience_in_flight_requests",
		Help: "Requests currently being served"})
)

// RecordLoadShed counts one refused request.
func RecordLoadShed() { loadShedTotal.Inc() }

// EnterFlight and LeaveFlight bracket one request being served. They are a pair
// and the second belongs in a defer, because a handler that panics still has to
// be counted out — the recovery middleware turns the panic into a 500 and the
// process carries on, so a missed decrement would be permanent.
func EnterFlight() { inFlightRequests.Inc() }
func LeaveFlight() { inFlightRequests.Dec() }
