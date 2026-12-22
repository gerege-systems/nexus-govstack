/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

// loginRoleGuard is the part of dbguard.Guard the configuration warnings need.
type loginRoleGuard interface{ LoginPrivileged() bool }

// privilegedLoginWarning is the configuration warning while the API
// signs in to the database as a role row-level security does not hold.
const privilegedLoginWarning = "API өгөгдлийн санд эрх ихтэй role-оор (superuser, BYPASSRLS эсвэл хамгаалагдсан " +
	"хүснэгтийн эзэмшигч) холбогдож байна: row-level security энэ процесст зөвхөн зөвлөмж. " +
	"DATABASE_URL-ийг gerege_nexus_api руу заана уу (docs/OPERATIONS.md). / " +
	"The API connects to the database as a privileged role (superuser, BYPASSRLS or the owner of a " +
	"protected table); row-level security is advisory for this process. Point DATABASE_URL at gerege_nexus_api."

// deploymentWarnings is the deployment's configuration-warnings list: the workspace
// plane's own complaints about the configuration, and the one only Run can
// know — the database login role dbguard found at its probe.
//
// The verdict is also an ERROR line at start and a gauge. It does not stop the platform: a deployment still on the owner role keeps
// serving, as dbguard.checkLoginRole explains.
type deploymentWarnings struct {
	base func() []string
	// guard is set by Run before the listener starts, as readiness's is. Nil —
	// a test that builds a server directly — adds nothing.
	guard loginRoleGuard
}

func (w *deploymentWarnings) list() []string {
	warnings := w.base()
	if w.guard != nil && w.guard.LoginPrivileged() {
		warnings = append(warnings, privilegedLoginWarning)
	}
	return warnings
}
