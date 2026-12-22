/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The inbound HTTP metric, by the OpenTelemetry HTTP semantic conventions.
 */

package telemetry

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/trace"
)

// Every metric in this package is a client_golang collector on the default
// registry, which is what MetricsHandler serves next to client_golang's own
// `go_*` and `process_*` collectors.
//
// The names and labels are the ones the OpenTelemetry Prometheus exporter used
// to produce from the semantic-convention instruments — `http.server.request.duration`
// in seconds became `http_server_request_duration_seconds`, a counter `logins`
// became `logins_total` — written out here directly. Every alert rule,
// dashboard panel and console query reads these names; metrics_test.go pins
// them.

// httpServerDuration is the one metric a server has to have.
//
// There is deliberately no separate request *counter*. The histogram's `_count`
// series is the request count — same numbers, one instrument, and it is what
// the conventions say.
var httpServerDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name: "http_server_request_duration_seconds",
	Help: "Duration of inbound HTTP requests",
	// The boundaries the HTTP semantic conventions recommend.
	Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10},
}, []string{"http_request_method", "http_route", "http_response_status_code"})

// knownMethods is what may become an `http_request_method` label.
//
// Anything else is folded into `_OTHER`, which is what the conventions ask for
// and closes a hole: net/http accepts any token as a method, so a client could
// otherwise mint an unbounded number of time series by sending requests with
// invented verbs.
var knownMethods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true,
	http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
	http.MethodConnect: true, http.MethodOptions: true, http.MethodTrace: true,
}

func requestMethod(method string) string {
	if knownMethods[method] {
		return method
	}
	return "_OTHER"
}

// routePattern is what a request is named by in metrics, logs and span names.
//
// Only routed patterns, never r.URL.Path: a path can carry a single-use token,
// and every 404 for a random URL would mint a new time series — unbounded
// cardinality that an unauthenticated client could drive.
func routePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil && rctx.RoutePattern() != "" {
		return rctx.RoutePattern()
	}
	return "unmatched"
}

// observe records into a histogram, attaching the trace as an exemplar when the
// context is inside a sampled span. That is how the slow point on a latency
// graph becomes a link to the trace that made it slow; the Grafana datasource
// looks for the `trace_id` exemplar label.
func observe(ctx context.Context, h prometheus.Observer, seconds float64) {
	if span := trace.SpanContextFromContext(ctx); span.IsSampled() {
		h.(prometheus.ExemplarObserver).ObserveWithExemplar(seconds, prometheus.Labels{
			"trace_id": span.TraceID().String(),
			"span_id":  span.SpanID().String(),
		})
		return
	}
	h.Observe(seconds)
}

// statusClientClosedRequest is nginx's 499: the client went away before the
// answer. Not a 5xx — a citizen closing the tab during an e-ID long-poll is not
// this server failing, and counting it as one burned the error budget.
const statusClientClosedRequest = 499

// responseStatus is the status a request is recorded under, by both the access
// log and the metrics. The request context is only cancelled before ServeHTTP
// returns when the client disconnected, so a cancelled context means whatever
// status the handler wrote never reached anyone.
func responseStatus(r *http.Request, ww middleware.WrapResponseWriter) int {
	if errors.Is(r.Context().Err(), context.Canceled) {
		return statusClientClosedRequest
	}
	if status := ww.Status(); status != 0 {
		return status
	}
	return http.StatusOK
}

// MetricsMiddleware records one observation per request.
func MetricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(ww, r)

		status := responseStatus(r, ww)
		observe(r.Context(), httpServerDuration.WithLabelValues(
			requestMethod(r.Method), routePattern(r), strconv.Itoa(status),
		), time.Since(start).Seconds())
	})
}

// MetricsHandler serves the exposition.
//
// OpenMetrics is enabled because exemplars are only ever sent in that format.
// Prometheus asks for it when started with `--enable-feature=exemplar-storage`
// and gets the ordinary text format otherwise; nothing breaks either way.
//
// The numbers say which Go this is and how every route performs, which is a
// list of what to try for a stranger: with METRICS_TOKEN set, a scrape must
// carry it (Authorization: Bearer); in production without it the page is not
// served at all.
func MetricsHandler() http.Handler {
	inner := promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
	token := strings.TrimSpace(os.Getenv("METRICS_TOKEN"))
	production := config.IsProduction()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" {
			if production {
				http.NotFound(w, r)
				return
			}
			inner.ServeHTTP(w, r)
			return
		}
		given, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		inner.ServeHTTP(w, r)
	})
}
