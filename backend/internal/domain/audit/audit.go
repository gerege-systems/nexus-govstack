// Package audit records what was done, by whom, to what.
//
// A record goes two places. The log line is what it has always been: structured
// output that a collector ships to Loki, and the only trace left when the
// database is the thing that is broken. The row in audit_events is the one that
// can be searched a month later, filtered to a workspace, and shown to the
// people whose data was read — which is what §3.5 of the monitoring proposal
// requires before one workspace may see anything of another's.
//
// There are two ways in, and the difference is what happens when the row cannot
// be written.
//
//   - RecordTx writes the row inside the caller's transaction, so the act and
//     its row commit together or not at all. For the acts that change who may
//     do what or how somebody proves who they are — roles, administrators,
//     passwords, second factors, passkeys, the link between two workspaces
//     — each made in one transaction its handler holds. A
//     row that cannot be written undoes the change and the caller answers 500;
//     a change nobody can trace is worse than one that has to be retried.
//   - Record writes after the act, on the pool, best effort. For everything
//     else, and for acts that are not one transaction of ours (a sign-in that
//     issues a session, an install). An audit row failing there must not fail
//     the act it records; the log line has already been written by then, and
//     the loss is logged at ERROR and counted (audit_record_failures_total).
//
// Either way the chain itself — sequence, previous hash, timestamp — is the
// database's: the BEFORE INSERT trigger computes it under a per-organisation
// advisory lock (00169_baseline, workspace.audit_events_chain).
package audit

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

type AuditEvent struct {
	WorkspaceID string         `json:"workspace_id"`
	UserID      string         `json:"user_id"`
	Action      string         `json:"action"`
	Resource    string         `json:"resource"`
	Details     map[string]any `json:"details"`
	Timestamp   time.Time      `json:"timestamp"`
}

// writeTimeout bounds one best-effort insert (Record). It runs on the request
// path, so it is bounded; it is no longer a second, because the insert waits
// for the workspace's chain lock (for tenant-less events, one lock for the
// whole platform), and a second is a short wait for it under a burst. Below the
// pool's lock_timeout and statement_timeout, so a wait that long is ended here
// and counted rather than ended by the server.
const writeTimeout = 5 * time.Second

// insertEvent is the one statement both paths write with. workspace_id is cast
// through NULLIF so that NoWorkspace stores as NULL (see NoWorkspace).
const insertEvent = `INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource, details)
	 VALUES (NULLIF($1, '')::uuid, NULLIF($2, ''), $3, $4, $5)`

// db is the pool the rows go to. Package level rather than a parameter because
// Record has sixty-eight call sites across every module, all of which pass a
// context and none of which hold a pool — threading one through would have been
// a change to sixty-eight signatures to add a side effect none of them care
// about. Nil until UseDatabase is called, and nil simply means the log line is
// the whole record, which is what this package did before the table existed.
var db *pgxpool.Pool

// UseDatabase gives the package somewhere to persist to. Called once, from
// server construction, before any request is served.
//
// Process-global by design (see db above), which means one process holds one
// audit destination: two servers built in one test binary share it, and the
// last UseDatabase wins. A test that needs isolation calls UseDatabase(nil) in
// t.Cleanup, which restores "log line only".
func UseDatabase(pool *pgxpool.Pool) { db = pool }

// NoWorkspace is the workspaceID for an act that belongs to no workspace.
//
// The empty string and not a word, because persist casts this column to uuid
// and NULLIF turns only the empty string into NULL. "unknown" reads perfectly
// well in a log line and cannot be stored: it sat in two call sites from
// 2026-08-08, and the effect was that **no failed sign-in was ever written to
// the audit table** on any deployment. The row went to the log and the insert
// was refused, once per attempt, under a WARN nobody reads.
//
// A named constant rather than a bare "" at the call sites so that the next
// person writing this has something to reach for that is right, and so that the
// wrong value has a greppable opposite.
const NoWorkspace = ""

// Anonymous is the userID for somebody who has not been identified yet — the
// failed sign-in, the consent screen before the account is known.
//
// A word rather than empty, and it stores: user_id is text precisely so it can
// say this. The asymmetry with NoWorkspace is the schema's, not a preference.
const Anonymous = "anonymous"

// Record logs the event and stores it after the act, best effort: a row that
// cannot be stored is logged at ERROR and counted, and the caller carries on.
// An act made in a transaction the caller holds is recorded with RecordTx.
func Record(ctx context.Context, workspaceID, userID, action, resource string, details map[string]any) {
	logEvent(ctx, workspaceID, userID, action, resource, details)
	persist(ctx, workspaceID, userID, action, resource, details)
}

// RecordTx stores the event inside tx, the transaction that makes the change it
// describes, so that the two commit together or neither does. It returns the
// error rather than logging it: the caller rolls back and answers 500, and
// nothing has been lost — the change did not happen either.
//
// Call it as the last statement before the commit. The insert takes the
// workspace's chain lock (see the package comment), and taken last it is
// held only for the commit, and never while waiting on a row lock of the
// change — so no two transactions can each hold one of the pair and wait for
// the other.
//
// The row is written as whatever role tx's connection is bound to, which is
// the binding the caller began tx with; workspaceID must be one that binding may
// write (its own workspace, or NoWorkspace for the person themselves).
//
// The log line goes out once the row is in, before the commit: a commit that
// then fails is the caller's 500, logged by httpx.ServerError beside it.
func RecordTx(ctx context.Context, tx pgx.Tx, workspaceID, userID, action, resource string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	if _, err := tx.Exec(ctx, insertEvent, workspaceID, userID, action, resource, details); err != nil {
		return fmt.Errorf("audit: record %s: %w", action, err)
	}
	logEvent(ctx, workspaceID, userID, action, resource, details)
	return nil
}

// logEvent writes the event to the log.
//
// log_type is what a collector routes security events by, apart from the
// functional log (GovStack govstack-cfr-security#req-7). The context puts the
// request and trace ids on the line. The details are redacted: they may name a
// person, and the row in audit_events is where that is kept.
func logEvent(ctx context.Context, workspaceID, userID, action, resource string, details map[string]any) {
	slog.InfoContext(ctx, "AUDIT_EVENT",
		"log_type", telemetry.LogTypeSecurity,
		"workspace_id", workspaceID,
		"user_id", userID,
		"action", action,
		"resource", resource,
		"details", telemetry.Redact(details),
		"timestamp", time.Now().UTC().Format(time.RFC3339),
	)
}

// persist writes the row, or says why it could not.
//
// The context keeps its values and loses its cancellation: the workspace binding
// dbguard reads lives in those values, so a bare context.Background() would
// write the row as the login role and skip the row-level check that proves the
// workspace is the one the caller is acting for. A client that has hung up, on the
// other hand, must not take the audit row with it — the act it describes
// already happened.
func persist(ctx context.Context, workspaceID, userID, action, resource string, details map[string]any) {
	if db == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()

	if _, err := db.Exec(writeCtx, insertEvent, workspaceID, userID, action, resource, details); err != nil {
		// Error, not Warn: the log line above still has the event, but the row
		// is missing from the workspace's trail and the hash chain does not
		// show the gap — the chain is over the rows that exist. The counter is
		// what makes that loss visible. The event name and the workspace
		// only: the details can carry an address or a name.
		telemetry.RecordAuditFailure(action)
		slog.Error("audit: could not persist the event",
			"action", action, "workspace_id", workspaceID, "error", err)
	}
}
