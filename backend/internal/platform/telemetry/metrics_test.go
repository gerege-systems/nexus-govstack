package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// The names, types and label names that the alert rules, Grafana dashboards,
// and docs query. A rename here blanks them with nothing
// else failing.
func TestReferencedMetricsAreExported(t *testing.T) {
	telemetry.MetricsMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	telemetry.RecordLogin(telemetry.LoginPassword, true)
	telemetry.RecordDocumentSigned("EID", true)
	telemetry.RecordAIRequest("chat")
	telemetry.RecordLoadShed()
	telemetry.RecordIsolationViolation("package_public_path")
	_ = telemetry.ObserveExternal(context.Background(), telemetry.SystemEID, "unit_test",
		func(context.Context) error { return nil })
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/db")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	telemetry.RegisterPoolCollector(pool)
	runPeriodicJobOnce(t, "unit-test-exported")

	want := map[string]struct {
		typ    dto.MetricType
		labels []string
	}{
		"http_server_request_duration_seconds":        {dto.MetricType_HISTOGRAM, []string{"http_request_method", "http_response_status_code", "http_route"}},
		"external_request_duration_seconds":           {dto.MetricType_HISTOGRAM, []string{"operation", "status", "system"}},
		"logins_total":                                {dto.MetricType_COUNTER, []string{"method", "result"}},
		"documents_signed_total":                      {dto.MetricType_COUNTER, []string{"rail", "result"}},
		"ai_requests_total":                           {dto.MetricType_COUNTER, []string{"kind"}},
		"resilience_load_shed_total":                  {dto.MetricType_COUNTER, nil},
		"app_isolation_violations_total":              {dto.MetricType_COUNTER, []string{"rule"}},
		"resilience_in_flight_requests":               {dto.MetricType_GAUGE, nil},
		"periodic_job_runs_total":                     {dto.MetricType_COUNTER, []string{"job", "result"}},
		"periodic_job_last_success_timestamp_seconds": {dto.MetricType_GAUGE, []string{"job"}},
		"pgxpool_acquired_conns":                      {dto.MetricType_GAUGE, nil},
		"pgxpool_idle_conns":                          {dto.MetricType_GAUGE, nil},
		"pgxpool_total_conns":                         {dto.MetricType_GAUGE, nil},
		"pgxpool_max_conns":                           {dto.MetricType_GAUGE, nil},
		"pgxpool_empty_acquire_total":                 {dto.MetricType_COUNTER, nil},
		"pgxpool_acquire_duration_seconds_total":      {dto.MetricType_COUNTER, nil},
		"go_goroutines":                               {dto.MetricType_GAUGE, nil},
		"process_start_time_seconds":                  {dto.MetricType_GAUGE, nil},
	}

	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		w, ok := want[family.GetName()]
		if !ok {
			continue
		}
		delete(want, family.GetName())
		if family.GetType() != w.typ {
			t.Errorf("%s is a %v, want %v", family.GetName(), family.GetType(), w.typ)
		}
		var got []string
		for _, pair := range family.GetMetric()[0].GetLabel() {
			got = append(got, pair.GetName())
		}
		if !slices.Equal(got, w.labels) {
			t.Errorf("%s has labels %v, want %v", family.GetName(), got, w.labels)
		}
	}
	for name := range want {
		t.Errorf("%s is not exported", name)
	}
}

// runPeriodicJobOnce starts a job with async.Every that runs once, ends itself,
// and has been counted by the time this returns.
func runPeriodicJobOnce(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	async.Every(ctx, name, time.Hour, func(context.Context) error {
		cancel()
		return nil
	}, async.RunFirst())
	// The drain is what says the run is over; the bound is a failure's, not a
	// wait the test depends on.
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelDrain()
	if err := async.Wait(drainCtx); err != nil {
		t.Fatalf("the job did not stop: %v", err)
	}
}

// A job that stops is found by its last success no longer moving, so that has
// to move when a run succeeds — and the run has to be counted under its name.
func TestAPeriodicJobsRunReachesItsMetrics(t *testing.T) {
	const name = "unit-test-moves"
	read := func() (ok, lastSuccess float64) {
		families, err := prometheus.DefaultGatherer.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, family := range families {
			for _, metric := range family.GetMetric() {
				labels := map[string]string{}
				for _, pair := range metric.GetLabel() {
					labels[pair.GetName()] = pair.GetValue()
				}
				switch {
				case labels["job"] != name:
				case family.GetName() == "periodic_job_runs_total" && labels["result"] == "ok":
					ok = metric.GetCounter().GetValue()
				case family.GetName() == "periodic_job_last_success_timestamp_seconds":
					lastSuccess = metric.GetGauge().GetValue()
				}
			}
		}
		return ok, lastSuccess
	}

	started := float64(time.Now().UnixNano()) / 1e9
	before, _ := read()
	runPeriodicJobOnce(t, name)
	after, lastSuccess := read()
	if after-before != 1 {
		t.Errorf("periodic_job_runs_total{result=\"ok\"} moved by %v for one run, want 1", after-before)
	}
	if lastSuccess < started {
		t.Errorf("periodic_job_last_success_timestamp_seconds is %v, before the run at %v", lastSuccess, started)
	}
}

func TestMetricsHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	telemetry.MetricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /metrics, got %d", rec.Code)
	}
}

// With METRICS_TOKEN set, a scrape must carry it; without it in production
// the page is not served.
func TestMetricsAskForTheirToken(t *testing.T) {
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("METRICS_TOKEN", "scrape-secret")
	h := telemetry.MetricsHandler()
	for auth, want := range map[string]int{"": http.StatusUnauthorized, "Bearer wrong": http.StatusUnauthorized, "Bearer scrape-secret": http.StatusOK} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		h.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Errorf("Authorization %q: %d, want %d", auth, rec.Code, want)
		}
	}
	t.Setenv("METRICS_TOKEN", "")
	t.Setenv("ENVIRONMENT", "production")
	rec := httptest.NewRecorder()
	telemetry.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("production without a token served metrics: %d", rec.Code)
	}
}
