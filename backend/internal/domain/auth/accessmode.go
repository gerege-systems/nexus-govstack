/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Whether strangers may become users of this platform, and what a platform in
 * Maintenance still allows.
 */

package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/jackc/pgx/v5"
)

// Access mode (§C of the plan; CP-3 item 0).
//
// Until this existed, whether a first-time visitor became a user of this
// platform was decided by which environment variables happened to be set:
// EID_JIT_TENANT_SLUG made e-ID provision accounts, SSO_CLIENT_TENANT made a
// federated provider do the same. Two variables in two files, read by two
// packages, and no single place that answered "can a stranger get in".
//
// The first of those is gone (migration 00085): it was answering a second
// question as well — *where* the new account lives — by making the citizen a
// member of whichever workspace it named. A person's own home is the answer
// to that one, and it leaves this check with only the question it was written
// for.
//
// This is that place. One check, at the one thing all of those paths do —
// create an account. Open by default; closed once a deployment says so.
//
// What it does NOT close:
//
//   - Signing in as somebody who already has an account. The mode is about
//     provisioning, not authentication; a person who was invited last week
//     signs in exactly as before.
//   - The invitation flow. An operator or a workspace administrator inviting
//     somebody *is* the pre-registration, so an account created that way is
//     not just-in-time provisioning and is unaffected. A workspace's
//     open member invitation for the register number e-ID answers with is
//     such a pre-registration (accounts/invitations.go).

// ErrProvisioningClosed is what the account-creating paths get in private mode.
var ErrProvisioningClosed = errors.New("this platform is closed: only people who have already been registered may sign in")

// AccessMode returns the current mode.
func AccessMode() string { return settings.Get(settings.AccessMode) }

// PlatformIsPublic reports whether strangers may be provisioned. Exported for
// the handful of screens that ask before offering to sign somebody up.
func PlatformIsPublic() bool { return AccessMode() == settings.AccessPublic }

// MayProvisionAccount is the one check.
//
// It returns a SignInError, so every caller that already knows how to show a
// reason to somebody signing in shows this one — in their own language, on the
// sign-in screen, rather than as a 500 they cannot act on.
func MayProvisionAccount(method string) error {
	if PlatformIsPublic() {
		return nil
	}
	// Logged at info rather than warn: in private mode this is the platform
	// working correctly, and it will happen every time somebody outside the
	// workspace tries the front door. What makes it worth a line at all is
	// the support call that follows — "it says I have no access" — which is
	// answered by this line naming the method they used.
	slog.Info("refused to provision an account: the platform is private", "method", method)
	return SignInError{ProvisioningClosedMessage}
}

// firstAdministratorKey marks the sign-in of the setup page (admin/setup.go):
// shown the setup code while nobody administers the deployment. The person
// opening the deployment is not a stranger at its front door, and in private
// mode, the default, they would otherwise have no way to an account at all.
type firstAdministratorKey struct{}

// WithFirstAdministrator lets an account be opened for the setup page's sign-in.
// Only the caller that checked the setup code (SetupAdmits) sets it.
func WithFirstAdministrator(ctx context.Context) context.Context {
	return context.WithValue(ctx, firstAdministratorKey{}, true)
}

// FirstAdministrator reports whether ctx is the setup page's sign-in.
func FirstAdministrator(ctx context.Context) bool {
	return ctx.Value(firstAdministratorKey{}) != nil
}

// ProvisioningClosedMessage is what a person refused by the mode reads: what
// to do, not only that they may not. A team's administrator invites them by
// e-mail (access/invitations.go), and signing in with that verified address
// opens the account.
const ProvisioningClosedMessage = "Энэ платформ хаалттай горимд байна: шинэ хүн зөвхөн багийн урилгаар нэвтэрнэ. " +
	"Багийнхаа админаас таны и-мэйл хаяг руу урилга илгээхийг хүсээд, тэр хаягаараа дахин нэвтэрнэ үү."

// Maintenance.
//
// Two levels, and they mean the same thing to the person using the platform:
// you may look, you may not change. The platform-wide one is a setting; a
// single workspace's is a column on its row.
//
// Reads are deliberately still allowed. A Maintenance mode that refuses
// everything is an outage with a nicer message, and the reason to have one at
// all is to keep people able to see what they need while something underneath
// is being moved.

// maintenanceNotice is what a request is refused with, and what the shell shows
// in its banner.
type maintenanceNotice struct {
	Active  bool   `json:"active"`
	Message string `json:"message"`
	// Scope is "platform" or "workspace", so the banner can say whether this is
	// everybody's afternoon or only theirs.
	Scope string `json:"scope,omitempty"`
}

// Maintenance reports whether writing is closed for this workspace.
func (h *Handlers) Maintenance(ctx context.Context, workspaceID string) maintenanceNotice {
	if settings.Bool(settings.Maintenance) {
		return maintenanceNotice{
			Active:  true,
			Scope:   "platform",
			Message: settings.Get(settings.MaintenanceMessage),
		}
	}
	if workspaceID == "" {
		return maintenanceNotice{}
	}

	var at *time.Time
	var message string
	if err := h.db.QueryRow(ctx,
		`SELECT maintenance_at, maintenance_message FROM registry.workspaces WHERE id = $1::uuid`,
		workspaceID).Scan(&at, &message); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("could not check whether the workspace is in Maintenance",
				"workspace_id", workspaceID, "error", err)
		}
		return maintenanceNotice{}
	}
	if at == nil {
		return maintenanceNotice{}
	}
	return maintenanceNotice{Active: true, Scope: "workspace", Message: message}
}

// RefuseIfReadOnly answers 503 to a write while Maintenance is on.
//
// Safe methods pass, and so do the two ways out: signing out, and moving to
// another workspace. Somebody who wants to leave should always be able to,
// and a Maintenance mode that traps people in a session is one nobody will
// turn on again.
//
// Switching was missing from that list until 2026-08-29, and the omission was
// invisible until an operator turned Maintenance on: every member of that
// workspace — including the administrator who had just turned it on — could
// read, could sign out, and could not reach any of their other workspaces.
// The switch is a POST, so the gate refused it; what it writes is a session
// row, not a single thing inside the workspace being maintained.
func (h *Handlers) RefuseIfReadOnly(w http.ResponseWriter, r *http.Request, workspaceID string) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	switch r.URL.Path {
	case "/api/v1/auth/logout", "/api/v1/auth/workspace":
		return false
	}

	notice := h.Maintenance(r.Context(), workspaceID)
	if !notice.Active {
		return false
	}

	message := notice.Message
	if message == "" {
		message = "Платформ засварын горимд байна. Түр хугацаанд зөвхөн унших боломжтой."
	}
	// 503 with Retry-After, because that is what this is: a temporary
	// unavailability of writing, and a client that retries later is behaving
	// correctly.
	w.Header().Set("Retry-After", "600")
	httpx.JSON(w, http.StatusServiceUnavailable, readOnlyRefusal{Error: message, Maintenance: notice})
	return true
}

// readOnlyRefusal is the body of that 503. "maintenance" is how a client tells
// it from every other 5xx and shows Error, the operator's own words, instead of
// its line about a server fault (frontends/modern/src/shared/api/error.ts). The key
// used to go out as "Maintenance", which no client read.
// testdata/maintenance_refusal.json is this struct as it crosses the wire.
type readOnlyRefusal struct {
	Error       string            `json:"error"`
	Maintenance maintenanceNotice `json:"maintenance"`
}

// noticeKindMaintenance is the kind of the notice a Maintenance window puts on
// /me: the word registry.announcements.kind already allows beside "info" and
// "warning" (announcements_kind_check), and the one the shell draws its
// read-only banner for. It used to be sent capitalised, which the shell would
// have drawn as an ordinary announcement.
const noticeKindMaintenance = "maintenance"

// Notice is one thing the platform wants to tell somebody: a Maintenance
// window, or an announcement an operator broadcast.
type Notice struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Notices assembles what the shell should show this person.
//
// One query and one settings read, on /me, which the shell asks for on every
// page load anyway — rather than a second endpoint the shell would have to
// remember to poll.
func (h *Handlers) Notices(ctx context.Context, workspaceID string) []Notice {
	Notices := make([]Notice, 0, 2)

	if notice := h.Maintenance(ctx, workspaceID); notice.Active {
		message := notice.Message
		if message == "" {
			message = "Платформ засварын горимд байна: одоогоор зөвхөн унших боломжтой."
		}
		Notices = append(Notices, Notice{Kind: noticeKindMaintenance, Title: message})
	}

	rows, err := h.db.Query(ctx,
		`SELECT kind, title, body FROM registry.announcements
		  WHERE starts_at <= NOW() AND (ends_at IS NULL OR ends_at > NOW())
		  ORDER BY starts_at DESC
		  LIMIT 5`)
	if err != nil {
		slog.Warn("could not read the announcements", "error", err)
		return Notices
	}
	defer rows.Close()
	for rows.Next() {
		var notice Notice
		if err := rows.Scan(&notice.Kind, &notice.Title, &notice.Body); err != nil {
			slog.Warn("could not read an announcement", "error", err)
			return Notices
		}
		Notices = append(Notices, notice)
	}
	// A read cut short is a short list, and the screen shows it as "no
	// announcements", the same as none written. So it is checked, and the
	// previous value is kept instead of a wrong complete-looking one.
	if err := rows.Err(); err != nil {
		slog.Warn("could not read the announcements", "error", err)
		return Notices
	}
	return Notices
}

// WarnAboutConflictingConfiguration says so when the demo seeder and a private
// platform are both asked for.
//
// The seeder creates accounts, which is precisely what private mode exists to
// prevent, so a deployment with both is one where somebody's intent is not
// what the configuration says. Neither is overridden — guessing which one was
// meant is worse than saying so — and ConfigurationWarnings repeats the same
// warning, because a line in a boot log is seen by nobody after the first
// morning.
func WarnAboutConflictingConfiguration() {
	if !config.SeedingEnabled() {
		return
	}
	if PlatformIsPublic() {
		return
	}
	slog.Warn("the demo seeder is enabled while the platform is private; "+
		"the seeded accounts exist but nobody else will be provisioned",
		"access_mode", AccessMode(), "remedy",
		"switch the platform to public at /admin, or unset SEED_DEMO_DATA")
}

// ConfigurationWarnings is this package's part of the deployment's
// configuration warnings (internal/server/warnings.go). A slice rather than a
// boolean so more can be added without changing the shape.
func ConfigurationWarnings() []string {
	warnings := make([]string, 0, 1)
	if config.SeedingEnabled() && !PlatformIsPublic() {
		warnings = append(warnings,
			"Demo seeder асаалттай атлаа платформ хаалттай горимд байна: "+
				"seed хийсэн бүртгэлүүд ажиллах ч өөр хэн ч бүртгүүлж чадахгүй.")
	}
	return warnings
}
