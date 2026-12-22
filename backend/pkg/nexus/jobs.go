/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"time"
)

// JobRunner is how a module asks the platform to run work on a timer.
//
// Optional, like AccessPolicy: a module with no periodic work does not
// implement it. Jobs is called once, after the module's migrations have been
// applied, and the platform owns everything around each Run — one replica at a
// time, once per period across the deployment, the timeout, the kill switch,
// panic recovery, the log line, the metrics and the row in /cp/ops/jobs.
//
// StartHousekeeping keeps working for a module that already has one; a job
// declared here is the one that does not run on every replica at once.
type JobRunner interface {
	Jobs() []Job
}

// Job is one piece of periodic work.
//
// Name is unique within the module, lowercase letters, digits, '-' and '_',
// at most 64 characters; the platform keys it as "<app id>/<name>", which is
// what the metrics, the admin screens and the per-job switch
// "job.<app id>.<name>.disabled" call it. Every is at least a minute. Timeout
// defaults to a minute and is held under nine tenths of Every.
//
// Run is given a platform-path context (no workspace, outside the row-level
// policies): a job that works per workspace loops over them itself and
// scopes each one with WithWorkspaceID. It must return when ctx is done. A
// returned error is logged and shown as the job's last status; the job runs
// again next period either way.
type Job struct {
	Name    string
	Every   time.Duration
	Timeout time.Duration
	Run     func(ctx context.Context) error
}
