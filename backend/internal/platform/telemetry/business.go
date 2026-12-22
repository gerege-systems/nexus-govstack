/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * What the platform is being used for, as opposed to how it is holding up.
 */

package telemetry

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// No workspace on any of these.
//
// A workspace id or slug in a label multiplies every series by the number of
// workspaces on the deployment, and it never shrinks — a workspace that
// leaves keeps its series until the retention window expires. The per-workspace
// breakdown is a reporting question, and it is answered by the reports module
// against the database, where a row can be deleted.
var (
	// loginsTotal counts sign-in attempts by how they were made and how they
	// ended. method: password|eid|dan|google|sso. result: success|failure.
	loginsTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "logins_total",
		Help: "Sign-in attempts by method and outcome"}, []string{"method", "result"})

	// invoices_created_total is not here. It counts a billing event, and
	// billing is a distribution module — a platform that ships a counter named
	// after somebody else's domain has to be edited every time that domain
	// moves. The metric keeps its name and is registered by the module that
	// knows when an invoice happens; a deployment without billing simply does
	// not export it, which is the truth rather than a permanent zero.

	// documentsSignedTotal counts completed signature ceremonies.
	// rail: EID|DAN|HSM. result: success|failure.
	documentsSignedTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "documents_signed_total",
		Help: "Signature ceremonies by rail and outcome"}, []string{"rail", "result"})

	// aiRequestsTotal counts calls into the copilot, by what was asked of it.
	// kind: copilot|chat|stt|tts|translate|forecast.
	aiRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ai_requests_total",
		Help: "Requests handled by the AI endpoints, by kind"}, []string{"kind"})

	// moduleJobRunsTotal counts the runs of a module's scheduled jobs
	// (nexus.JobRunner). job is "<app id>/<name>", a set fixed by the binary.
	// result: ok|error|timeout|panic|skipped.
	moduleJobRunsTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "module_job_runs_total",
		Help: "Module scheduled job runs by job and outcome"}, []string{"job", "result"})

	moduleJobDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "module_job_duration_seconds",
		Help:    "How long a module scheduled job ran",
		Buckets: []float64{.1, .5, 1, 5, 15, 30, 60, 300, 900}}, []string{"job"})

	// auditRecordFailuresTotal counts workspace audit rows that were written to
	// the log but not to workspace.audit_events (audit.Record's best-effort
	// path). event is the audit action, a set fixed by the code that records
	// it. A row lost here is missing from the hash chain without breaking it,
	// so this counter is the only place the loss shows.
	auditRecordFailuresTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "audit_record_failures_total",
		Help: "Workspace audit events that could not be stored, by event"}, []string{"event"})

	// appIsolationViolationsTotal counts what apps.isolation = enforce would
	// have refused and warn let through (appinstall's isolation rules). rule is
	// a set fixed by the code; the app is in the log line and the configuration
	// warnings, not in a label.
	appIsolationViolationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "app_isolation_violations_total",
		Help: "Requests and deploys an app isolation rule would refuse under enforce, by rule"}, []string{"rule"})
)

// Login methods and outcomes, as label values rather than strings typed at
// each call site.
const (
	LoginPassword = "password"
	LoginEID      = "eid"
	LoginGoogle   = "google"
	LoginSSO      = "sso"
	LoginPasskey  = "passkey"

	ResultSuccess = "success"
	ResultFailure = "failure"
)

// RecordLogin counts one sign-in attempt.
func RecordLogin(method string, ok bool) {
	loginsTotal.WithLabelValues(method, resultLabel(ok)).Inc()
}

// RecordDocumentSigned counts one signature ceremony reaching its end.
func RecordDocumentSigned(rail string, ok bool) {
	documentsSignedTotal.WithLabelValues(rail, resultLabel(ok)).Inc()
}

// RecordAIRequest counts one call into the AI endpoints.
func RecordAIRequest(kind string) { aiRequestsTotal.WithLabelValues(kind).Inc() }

// RecordModuleJob counts one tick of a module job. A skipped tick has no
// duration worth a bucket.
func RecordModuleJob(job, result string, seconds float64) {
	moduleJobRunsTotal.WithLabelValues(job, result).Inc()
	if result != "skipped" {
		moduleJobDuration.WithLabelValues(job).Observe(seconds)
	}
}

// RecordAuditFailure counts one audit event that did not reach the table.
func RecordAuditFailure(event string) { auditRecordFailuresTotal.WithLabelValues(event).Inc() }

// RecordIsolationViolation counts one thing an app isolation rule let through
// because the deployment only warns.
func RecordIsolationViolation(rule string) { appIsolationViolationsTotal.WithLabelValues(rule).Inc() }

func resultLabel(ok bool) string {
	if ok {
		return ResultSuccess
	}
	return ResultFailure
}
