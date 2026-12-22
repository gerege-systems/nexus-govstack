/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import "context"

// Who belongs to a workspace, as a module sees it.
//
// This is the platform's own model — users, memberships, the roles a membership
// holds — and no module may query those tables. They are where a mistake is
// least recoverable: a query that forgets a workspace clause on `memberships`
// hands one workspace the names of another's staff.
//
// It exists because an app was doing exactly that. internal/apps/workspace
// read six platform tables directly, which made it unmovable in the way no
// contract had yet described: not a Go import that a compiler could catch, but
// SQL naming somebody else's schema. Migration 00076 is the other half of the
// same change — `memberships` carried `job_title` and `department_id`, two
// columns belonging to that app, one of them a foreign key pointing *into* it.
//
// What is here is what a screen needs to draw a staff list. What is not here is
// anything that changes who somebody is: adding a member, granting a role and
// removing an account are acts of the platform, done in Access control, and a
// module that could do them from a contract would be a module that could grant
// itself a permission.
type DirectoryUser struct {
	MemberID string `json:"member_id"`
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	// Active is the membership's state, not the account's. A person deactivated
	// in one workspace still signs in and still belongs to the others.
	Active bool `json:"active"`
	// IsAdmin is the account's, and is the one field here that is not scoped to
	// the workspace: a platform administrator is one everywhere.
	IsAdmin  bool     `json:"is_admin"`
	Roles    []string `json:"roles"`
	JoinedAt string   `json:"joined_at"`
	// WorkspaceID and WorkspaceName say which workspace this membership is in.
	// Only meaningful when the session reads across more than one, which is
	// when a screen has to show it.
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
}

// DirectoryMember is the smallest answer about one membership: who it is
// and whether they administer the platform.
type DirectoryMember struct {
	UserID  string
	IsAdmin bool
	// Active is the membership's state, as DirectoryUser.Active: a
	// deactivated membership is still found, and an act that needs a current
	// member has to check this.
	Active bool
}

// DirectoryPeopleLimit caps Directory.People. The roster is one query with no
// paging, and a session reading across many workspaces would otherwise pull
// every membership they hold into one response; a staff screen with more rows
// than this is a search box's job, not a list's.
const DirectoryPeopleLimit = 2000

// Directory reads and — in one narrow respect — writes the platform's record of
// who belongs where.
type Directory interface {
	// People lists the memberships of the named workspaces, with the roles
	// each holds. Ordered by workspace, then active first, then by name:
	// a staff list is read by a person looking for somebody.
	//
	// At most DirectoryPeopleLimit rows come back. A result of exactly that
	// length may have been cut, and a screen should say so rather than
	// present it as everybody.
	People(ctx context.Context, workspaceIDs []string) ([]DirectoryUser, error)

	// Member is one membership, or an error if this workspace has no
	// such row. Used before an act on somebody, to establish that they are
	// somebody this workspace may act on at all.
	Member(ctx context.Context, workspaceID, memberID string) (DirectoryMember, error)

	// CountAdmins is how many active platform administrators this workspace
	// has, not counting one membership.
	//
	// The exception is the point: it answers "if I deactivate this person, is
	// anybody left who can undo it", which is the check that stops an
	// workspace locking itself out. A count without the exception would be
	// the wrong number by exactly one at the only moment it matters.
	CountAdmins(ctx context.Context, workspaceID, exceptMemberID string) (int, error)

	// SetActive turns a membership on or off, reporting whether a row moved.
	//
	// The one write here, and the narrowest one that is still useful: a staff
	// screen has to be able to say somebody has left. It cannot add a member,
	// grant a role or delete an account — those are Access control's, and a
	// module that could do them could grant itself a permission.
	SetActive(ctx context.Context, workspaceID, memberID string, active bool) (bool, error)
}

// People returns the directory this deployment provides.
func People() (Directory, error) { return Capability[Directory]() }

// MemberCheck answers whether one person is a current member of an
// workspace, which Directory cannot answer for everybody: People stops at
// DirectoryPeopleLimit, and Member is keyed on a membership id an app
// holding only a user id does not have.
//
// A separate capability rather than a fifth method on Directory, so that a
// distribution that implements Directory keeps compiling.
type MemberCheck interface {
	// IsActiveMember reports whether userID holds an active membership in
	// workspaceID. One indexed lookup, with no cap. False — not an error — for
	// no membership, a deactivated one, an id that is not a user id, and an
	// workspace the caller's session is not bound to: the row-level policy
	// leaves another workspace's memberships unread.
	IsActiveMember(ctx context.Context, workspaceID, userID string) (bool, error)
}

// Members returns the membership check this deployment provides.
func Members() (MemberCheck, error) { return Capability[MemberCheck]() }
