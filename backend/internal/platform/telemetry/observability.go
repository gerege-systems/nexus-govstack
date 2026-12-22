/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * OpenTelemetry tracing: off by default, and genuinely off.
 */

package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

type ShutdownFunc func(context.Context) error

// TracerName is what every span this platform creates is attributed to.
const TracerName = "github.com/gerege-systems/nexus-govstack/backend"

// tracer is what the rest of the platform reaches for. It starts as a no-op and
// stays one unless SetupTracing installs a real provider, so a call site does
// not have to ask whether tracing is on before starting a span.
var tracer trace.Tracer = noop.NewTracerProvider().Tracer(TracerName)

// Tracer returns the tracer to start spans with. It is never nil.
func Tracer() trace.Tracer { return tracer }

// SetupTracing installs the OTLP exporter, or does nothing at all.
//
// Nothing at all is the default, and it is a real nothing: with
// OTEL_EXPORTER_OTLP_ENDPOINT unset there is no exporter, no batch processor,
// no background goroutine and no sampler decision — every span started through
// Tracer() is a no-op span whose methods compile down to almost nothing. A
// deployment that does not run Tempo pays no measurable cost for the tracing
// code being in the binary, which is the condition for putting it in the
// default path at all.
//
// This replaced a stub that logged "opentelemetry tracing initialized" and
// initialized nothing. That line was worse than no tracing: an operator reading
// the startup log had every reason to believe traces existed somewhere.
func SetupTracing(ctx context.Context, serviceName, env string) (ShutdownFunc, error) {
	endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	if endpoint == "" {
		slog.Info("tracing is off; set OTEL_EXPORTER_OTLP_ENDPOINT to enable it")
		return func(context.Context) error { return nil }, nil
	}

	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("tracing: could not build the OTLP exporter: %w", err)
	}

	// See describeService for the semconv-version trap it is written to avoid.
	res, err := describeService(serviceName, env)
	if err != nil {
		return nil, err
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		// No WithSampler: the SDK reads OTEL_TRACES_SAMPLER and
		// OTEL_TRACES_SAMPLER_ARG, which the compose files set to
		// parentbased_traceidratio at 0.1. Upstream decisions are honoured (a
		// trace that starts at the frontend must not be half recorded) and one
		// root trace in ten is kept — everything would be a span per query per
		// request for as long as Tempo's retention.
		sdktrace.WithBatcher(exporter,
			// Spans leave in batches, on a timer, from one background
			// goroutine. Exporting per span would put a network round trip on
			// the request path — which is how tracing earns the reputation for
			// costing more than it explains.
			sdktrace.WithBatchTimeout(5*time.Second),
			sdktrace.WithMaxExportBatchSize(512),
		),
	)

	otel.SetTracerProvider(provider)
	// W3C traceparent, not the older B3. It is what otelhttp sends by default
	// and what the browser SDKs emit.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))
	tracer = provider.Tracer(TracerName)

	slog.Info("tracing is on",
		"endpoint", endpoint, "service", serviceName,
		"environment", env, "sampler", os.Getenv("OTEL_TRACES_SAMPLER"),
		"sampler_arg", os.Getenv("OTEL_TRACES_SAMPLER_ARG"))

	return func(shutdownCtx context.Context) error {
		// Flushes what is still in the batch. Without it, the spans describing
		// a shutdown — including the ones from whatever went wrong just before
		// it — are dropped with the process.
		if err := provider.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("tracing: shutdown: %w", err)
		}
		slog.Info("tracing shut down cleanly")
		return nil
	}, nil
}

// describeService is the OpenTelemetry resource — what the spans are about.
//
// The semconv version has to be the one resource.Default() was built against or
// Merge refuses with "conflicting Schema URL", and the failure is a logged
// error that leaves the process running. When the otel SDK is upgraded, the
// semconv import moves with it.
func describeService(serviceName, env string) (*resource.Resource, error) {
	res, err := resource.Merge(resource.Default(), resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
		semconv.ServiceVersion(config.PlatformVersion),
		semconv.DeploymentEnvironmentNameKey.String(env),
	))
	if err != nil {
		return nil, fmt.Errorf("telemetry: could not describe this service: %w", err)
	}
	return res, nil
}

// ExternalSpanAttributes describes one outbound call, for a span.
func ExternalSpanAttributes(system, operation string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("peer.service", ExternalSystem(system)),
		attribute.String("rpc.method", operation),
	}
}

// TracingMiddleware opens a server span per request, continuing whatever trace
// the caller arrived with.
//
// The span is named after the route pattern for the same reason the metrics
// middleware labels by it: a span per distinct URL is unbounded, and Tempo's
// service graph would show one operation per document id.
//
// /health, /ready and /metrics are excluded. They are called every ten to
// fifteen seconds by Docker and by Prometheus, they do nothing worth a trace,
// and at 10% sampling they would still be a steady majority of everything
// stored.
func TracingMiddleware(next http.Handler) http.Handler {
	instrumented := otelhttp.NewHandler(next, "http",
		// Spans only: no OpenTelemetry meter provider is ever installed, so
		// otelhttp's own http.server.request.duration goes to the global no-op
		// and cannot double-count what MetricsMiddleware records.
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + routePattern(r)
		}),
	)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health", "/ready", "/metrics":
			next.ServeHTTP(w, r)
		default:
			instrumented.ServeHTTP(w, r)
		}
	})
}

// InstrumentPool attaches the pgx tracer, so a slow request shows which query
// it was waiting on rather than an unexplained gap between two spans.
//
// Called on the pool configuration before the pool exists, like dbguard's own
// hook. With tracing off, otelpgx starts no-op spans.
func InstrumentPool(cfg *pgxpool.Config) {
	cfg.ConnConfig.Tracer = otelpgx.NewTracer(
		otelpgx.WithTracerProvider(otel.GetTracerProvider()),
		// The span is named after the statement, trimmed to its first line —
		// otelpgx's default since v0.12, so a trace of eleven database calls is
		// not eleven rows all called "query". WithFullSQLInSpanName would undo it.
	)

	// Query *parameters* are deliberately left off, which is otelpgx's default
	// and must stay that way: the arguments are the row the query is about — an
	// e-mail address, a national identifier, a password hash on the way in. A
	// span is kept for as long as Tempo's retention and is readable by anyone
	// who can open Grafana, so WithIncludeQueryParameters must never be added
	// here. The SQL text itself carries no values; it is all placeholders.
}
