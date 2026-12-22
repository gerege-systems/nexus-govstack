/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import "context"

// What a citizen sees of a request they made to somebody else's workspace.
//
// A person who asks four suppliers for four things has four rows in four
// workspaces' tables, and no way to see them together: each one is behind
// that workspace's row-level policy, which is the policy working. The answer
// is not a session that reads across a hundred workspaces — that is a great
// deal of access to grant for a list of four things. It is a projection: the
// supplier publishes the state of the request into the citizen's own workspace,
// and the citizen reads their own workspace, which they could always do.
//
// The direction matters and is the whole design. The module pushes; the
// platform never pulls. A platform that read a module's tables would have to
// know their shape, which is the coupling pkg/nexus exists to prevent — and it
// would be reading them without the module's transaction, so it would see
// states the module had not finished writing.
//
// # What belongs in an item
//
// State, not content. A code, a status, a time, an answer somebody can read.
// The documents, the evidence and the personal details stay in the supplier's
// workspace, where the work is done and where the audit trail is.
//
// That line is drawn in the database as well as here: registry.person_items
// caps the answer's length, so the projection cannot grow into a document
// store one field at a time. Migration 00086 says why at length — briefly, a
// table holding every citizen's every request across every supplier is a step
// toward the central "superdatabase" this platform is built to avoid, and it is only safe
// while it stays a summary.
//
// The rows belong to the person and not to a workspace (migration 00093), so
// what a module publishes follows the reader into whatever workspace they
// join and out again. A module needs to know nothing about that: it names the
// person, and where the person stands is not its question.
//
// # Idempotent by construction
//
// A module calls Publish every time the request changes state, in the same
// transaction as its own write and its own audit row. The pair
// (SourceApp, SourceRef) identifies the request, so the second call updates the
// first row rather than adding one. There is no Delete: a citizen's record of
// having asked is not the supplier's to remove.
type UserFeed interface {
	// Publish names the person by their Gerege number, which is the identifier
	// a supplier's record of them carries.
	Publish(ctx context.Context, geID int64, item UserItem) error

	// PublishTo names them by their account on this deployment.
	//
	// Two ways in because there are two kinds of caller and neither one's
	// identifier is the other's. A module knows a Gerege number: it came in on
	// the request and the person may never have signed in here. The platform
	// itself knows an account — it is answering about somebody who is signed
	// in — and cannot use the first form at all, because ge_id is null on every
	// account opened with a password rather than an e-ID.
	//
	// The platform is the first caller of this one: internal/domain/access
	// publishes the answer to a request to join. That is deliberate rather than
	// incidental. A capability this repository declares and never calls is the
	// mistake capability.go was written about — see the MeetingBooker note
	// there — and it is not one to make twice on the same page.
	PublishTo(ctx context.Context, accountID string, item UserItem) error
}

// UserItem is one request, as the person who made it sees it.
type UserItem struct {
	// SourceApp is the module publishing this, by module id. SourceRef is that
	// module's own identifier for the request. Together they are the key: the
	// workspace half is not here because the caller does not choose it — the
	// Gerege number does, inside the function that writes the row.
	SourceApp string
	SourceRef string

	// ProviderWorkspaceID is the workspace doing the work, so the citizen
	// can see who has it. Optional: a request nobody has picked up yet has
	// nowhere to point.
	ProviderWorkspaceID string

	// Code is the service asked for — the shared vocabulary, not free text.
	Code string
	// Status is where the request is: one of the Request* states, which both
	// sides read the same way and the screen draws by name (docs/REQUESTS.md).
	// Another word is shown as it is.
	Status string
	// Answer is what the citizen is told, when there is something to tell.
	// Long values are refused rather than truncated: see the note above.
	Answer string

	// Screen is the app's own page for this one request ("/me/<app>?id=…"):
	// where both sides read it and where it is decided. Decide is the app's
	// API that takes a simple decision — POST {"status", "answer"} — so the
	// workspace can finish the request from its «Хүсэлт» list; empty when it
	// is decided on its screen only. Both are paths on this site
	// (docs/REQUESTS.md, migration 00178).
	Screen string
	Decide string
}

// The states a request moves through, the same word for the citizen who asked
// and the workspace that serves it (UserItem.Status, docs/REQUESTS.md).
const (
	// RequestPending is sent and not yet picked up.
	RequestPending = "PENDING"
	// RequestInProgress is being worked on.
	RequestInProgress = "IN_PROGRESS"
	// RequestAccepted is granted — a membership, a booking.
	RequestAccepted = "ACCEPTED"
	// RequestDeclined is refused.
	RequestDeclined = "DECLINED"
	// RequestDone is the service delivered.
	RequestDone = "DONE"
	// RequestCancelled is withdrawn by the citizen.
	RequestCancelled = "CANCELLED"
)
