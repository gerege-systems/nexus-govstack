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

// ----------------------------------------------------------- audit, reading

// AuditEntry is one line of the trail Audit writes.
type AuditEntry struct {
	Action  string         `json:"action"`
	UserID  string         `json:"user_id"`
	Details map[string]any `json:"details,omitempty"`
	At      time.Time      `json:"at"`
}

// AuditReader reads back what this workspace did.
//
// Audit has been writable from a module since the SDK existed and readable from
// one never, which left an app that shows "what have we looked up" reaching
// into workspace.audit_events with its own SQL — a cross-repository dependency on a
// platform table, invisible to any compiler. This is the read half.
//
// Scoped by action prefix rather than by app id: an app that was renamed still
// has to find the acts it recorded under its old name, and the workspace's own
// rows are the only ones any caller can see regardless.
type AuditReader interface {
	RecentByPrefix(ctx context.Context, workspaceID string, prefixes []string, limit int) ([]AuditEntry, error)
}

// AuditHistory returns the audit reader, or an error naming the contract.
func AuditHistory() (AuditReader, error) { return Capability[AuditReader]() }
