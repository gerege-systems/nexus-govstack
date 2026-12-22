/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"log/slog"
)

// --------------------------------------------------------------------- audit

// AuditSink is where recorded events go. The platform installs one at startup;
// see UseAuditSink.
type AuditSink func(ctx context.Context, workspaceID, userID, action, resource string, details map[string]any)

// UseAuditSink installs the platform's audit recorder.
//
// It is a sink rather than an interface a module holds because an audit row is
// not a service a module may decline to use: everything that records one should
// reach the same table, and a module that was handed a recorder could be
// constructed without one.
//
// Deprecated: use Provide[AuditSink] instead. This is a wrapper over it and
// behaves identically, including UseAuditSink(nil) to withdraw. It stays for
// one major version so a distribution pinned to v1 keeps compiling, and goes in
// v2 — see docs/MODULES.md.
func UseAuditSink(sink AuditSink) { Provide[AuditSink](sink) }

// Audit records that something happened, for the log that answers "who read my
// data".
//
// Best-effort by design: an audit write must not fail the operation it is
// describing. With no sink installed the event is logged and dropped, which is
// what happens in a test that constructs a module without a platform.
func Audit(ctx context.Context, workspaceID, userID, action, resource string, details map[string]any) {
	sink, err := Capability[AuditSink]()
	if err != nil {
		slog.Info("AUDIT_EVENT_UNSUNK", "workspace_id", workspaceID, "user_id", userID,
			"action", action, "resource", resource)
		return
	}
	sink(ctx, workspaceID, userID, action, resource, details)
}
