/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * One histogram for every call this platform makes to somebody else's system.
 */

package telemetry

import (
	"context"
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// The systems this platform calls out to. A closed list, because `system` is a
// Prometheus label: an open one would let a typo in a call site mint a time
// series that never goes away, and a caller that passed a hostname would mint
// one per host.
const (
	SystemEID         = "eid"         // e-ID Mongolia
	SystemESign       = "esign"       // Gerege eSign HSM
	SystemGemini      = "gemini"      // the AI copilot's model, whichever provider serves it
	SystemEmailVerify = "emailverify" // the hosted address-verification service
	SystemGeregeAPI   = "gerege_api"  // the Gerege API Gateway: outgoing mail and SMS
	SystemRegistry    = "registry"    // the app registry: the catalogue and the core release list
	SystemAPNs        = "apns"        // Apple's push service
	SystemFCM         = "fcm"         // Firebase Cloud Messaging: Android push
	SystemWNS         = "wns"         // Windows Push Notification Services: Windows desktop push
)

// Outcomes. Two values, deliberately: an error string, an HTTP status or a
// provider's own code would each multiply the series count by however many
// distinct failures the far end can invent.
const (
	statusOK    = "ok"
	statusError = "error"
)

// knownSystems is what ExternalSystem accepts. Anything else is folded into
// "other" rather than being trusted, so a call site added later without a
// constant cannot widen the label set.
var knownSystems = map[string]bool{
	SystemEID:         true,
	SystemESign:       true,
	SystemGemini:      true,
	SystemEmailVerify: true,
	SystemGeregeAPI:   true,
	SystemRegistry:    true,
	SystemAPNs:        true,
	SystemFCM:         true,
	SystemWNS:         true,
}

// externalRequestDuration times outbound calls, by system, operation and
// outcome.
//
// `operation` is a constant chosen at the call site — "citizen_query", "poll",
// "sign_pdf" — never anything taken from a request.
var externalRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name: "external_request_duration_seconds",
	Help: "Latency of calls to systems outside this platform",
	// Calls to somebody else's system run long: e-ID waits on a citizen
	// reaching for their phone and the HSM client allows ninety seconds, so a
	// top bucket of 10s would put every interesting call in +Inf.
	Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 60, 120},
}, []string{"system", "operation", "status"})

// ExternalSystem folds an unrecognised name into "other".
func ExternalSystem(name string) string {
	if knownSystems[name] {
		return name
	}
	return "other"
}

// ObserveExternal times one outbound call and records how it ended.
//
// It wraps the call rather than the HTTP transport underneath it. That began as
// a constraint — half the systems were reached through clients this repository
// did not own, which kept their http.Client private — and outlived it: what
// these measurements are for is the operation the caller meant, and a
// RoundTripper can only see a URL. Two systems reached through one client would
// then be one line on the chart.
func ObserveExternal(ctx context.Context, system, operation string,
	call func(context.Context) error) error {

	_, err := ObserveExternalValue(ctx, system, operation,
		func(callCtx context.Context) (struct{}, error) {
			return struct{}{}, call(callCtx)
		})
	return err
}

// ObserveExternalValue is ObserveExternal for a call that returns something.
//
// It also opens a span, so a trace of a slow sign-in shows the e-ID call as a
// segment of it rather than as an unexplained gap. With tracing off the tracer
// is a no-op and the two extra lines cost an interface call.
func ObserveExternalValue[T any](ctx context.Context, system, operation string,
	call func(context.Context) (T, error)) (T, error) {

	// The call is handed the span's context rather than the caller's, so that
	// anything instrumented further down — an otelhttp transport, a nested
	// call — hangs off this span instead of off the request.
	ctx, span := Tracer().Start(ctx, ExternalSystem(system)+"."+operation,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(ExternalSpanAttributes(system, operation)...))
	defer span.End()

	start := time.Now()
	result, err := call(ctx)
	// The caller gave up (the browser closed a long-poll): the far end did
	// not fail, it was not waited for. Recording that as an error is what
	// fired NexusExternalSystemFailing for e-ID. A deadline is still an error.
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return result, err
	}
	status := statusOK
	if err != nil {
		status = statusError
		// The message, not the error value: an error from an identity provider
		// can carry a subject or a token fragment, and a span is stored for as
		// long as Tempo keeps it. RecordError would attach the full string.
		span.SetStatus(codes.Error, "the call failed")
	}
	// Recorded with the span's context, so a slow observation carries the
	// trace id of the call that produced it as an exemplar.
	observe(ctx, externalRequestDuration.WithLabelValues(ExternalSystem(system), operation, status),
		time.Since(start).Seconds())
	return result, err
}
