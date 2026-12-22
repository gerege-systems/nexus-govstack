/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Saturation collectors: the database pool. client_golang registers the Go
 * runtime and process collectors on the default registry by itself. And the
 * platform's periodic jobs, read the same way.
 */

package telemetry

import (
	"log/slog"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

// RegisterPoolCollector exports pgxpool.Stat.
//
// Read at scrape time: the same numbers a sampler on a ticker would give,
// without a goroutine and without a lag between the spike and the scrape that
// shows it. pgxpool.Stat is a cheap snapshot of counters the pool already
// maintains.
//
// A nil pool registers nothing rather than panicking: a test server may have no
// database at all. Registering twice is reported rather than fatal — the
// process has one pool and calls this once, a second call is a wiring mistake
// in a test, and taking the server down over a metric would be a worse outcome
// than a log line.
func RegisterPoolCollector(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	gauge := func(name, help string, read func(*pgxpool.Stat) float64) prometheus.Collector {
		return prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help},
			func() float64 { return read(pool.Stat()) })
	}
	counter := func(name, help string, read func(*pgxpool.Stat) float64) prometheus.Collector {
		return prometheus.NewCounterFunc(prometheus.CounterOpts{Name: name, Help: help},
			func() float64 { return read(pool.Stat()) })
	}
	for _, c := range []prometheus.Collector{
		gauge("pgxpool_acquired_conns", "Connections currently held by a caller",
			func(s *pgxpool.Stat) float64 { return float64(s.AcquiredConns()) }),
		gauge("pgxpool_idle_conns", "Connections open and waiting to be handed out",
			func(s *pgxpool.Stat) float64 { return float64(s.IdleConns()) }),
		gauge("pgxpool_total_conns", "Connections the pool is holding, idle and acquired together",
			func(s *pgxpool.Stat) float64 { return float64(s.TotalConns()) }),
		gauge("pgxpool_max_conns", "Ceiling the pool was configured with",
			func(s *pgxpool.Stat) float64 { return float64(s.MaxConns()) }),
		counter("pgxpool_empty_acquire_total", "Acquisitions that had to wait because the pool was empty",
			func(s *pgxpool.Stat) float64 { return float64(s.EmptyAcquireCount()) }),
		counter("pgxpool_canceled_acquire_total", "Acquisitions abandoned because the caller's context ended first",
			func(s *pgxpool.Stat) float64 { return float64(s.CanceledAcquireCount()) }),
		counter("pgxpool_acquire_duration_seconds_total", "Time callers have spent waiting for a connection",
			func(s *pgxpool.Stat) float64 { return s.AcquireDuration().Seconds() }),
	} {
		if err := prometheus.Register(c); err != nil {
			slog.Warn("telemetry: could not export database pool statistics", "error", err)
			return
		}
	}
}

// periodicJobs exports what async.Every's jobs have done, read at scrape time
// like the pool above.
//
// The counts are kept in async and only read here because the import runs this
// way round: this package is built on config, config on the settings store, and
// the settings store on async for its refresh.
type periodicJobs struct{}

var (
	// periodicJobRuns counts finished runs. job is the name the job was started
	// under, a set fixed by the binary. result: ok|error|panic — error is the
	// job returning one, so a job that only logs its failures counts them as ok.
	periodicJobRuns = prometheus.NewDesc("periodic_job_runs_total",
		"Runs of the platform's periodic jobs by job and outcome", []string{"job", "result"}, nil)

	// periodicJobLastSuccess is what an alert on a job that has stopped reads:
	// a job whose every run panics or fails keeps counting, and this stops
	// moving. Zero until the first success of this process.
	periodicJobLastSuccess = prometheus.NewDesc("periodic_job_last_success_timestamp_seconds",
		"When a periodic job last finished a run without an error, as Unix time; 0 before the first",
		[]string{"job"}, nil)
)

func init() { prometheus.MustRegister(periodicJobs{}) }

func (periodicJobs) Describe(ch chan<- *prometheus.Desc) {
	ch <- periodicJobRuns
	ch <- periodicJobLastSuccess
}

func (periodicJobs) Collect(ch chan<- prometheus.Metric) {
	for _, job := range async.Jobs() {
		ch <- prometheus.MustNewConstMetric(periodicJobRuns, prometheus.CounterValue, float64(job.OK), job.Name, "ok")
		ch <- prometheus.MustNewConstMetric(periodicJobRuns, prometheus.CounterValue, float64(job.Errors), job.Name, "error")
		ch <- prometheus.MustNewConstMetric(periodicJobRuns, prometheus.CounterValue, float64(job.Panics), job.Name, "panic")
		last := 0.0
		if !job.LastSuccess.IsZero() {
			last = float64(job.LastSuccess.UnixNano()) / 1e9
		}
		ch <- prometheus.MustNewConstMetric(periodicJobLastSuccess, prometheus.GaugeValue, last, job.Name)
	}
}
