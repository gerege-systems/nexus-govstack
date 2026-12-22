/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Idempotent demo data seeder for local development environments.
 */

package server

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/admin"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// resolveCatalogPath locates catalog/apps.json.
//
// The documented quick start is `cd backend && go run ./cmd/api`, but the
// catalog lives at the repository root, so the relative default resolved to
// backend/catalog/apps.json and the server refused to start. The parent
// directory is therefore tried as a fallback before giving up.
func resolveCatalogPath(configured string) string {
	if configured != "" {
		return configured
	}

	const defaultPath = "catalog/apps.json"
	if _, err := os.Stat(defaultPath); err == nil {
		return defaultPath
	}
	if parent := filepath.Join("..", defaultPath); fileExists(parent) {
		slog.Info("using app catalog from parent directory", "path", parent)
		return parent
	}
	return defaultPath
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

const (
	demoWorkspaceID = "00000000-0000-0000-0000-000000000001"
	demoUserID      = "00000000-0000-0000-0000-000000000002"
	demoRoleID      = "00000000-0000-0000-0000-000000000003"
	demoEmail       = "admin@example.com"
	demoPassword    = "Password123!"

	// A second workspace for the same person, because one is not enough to
	// exercise anything: the workspace switcher, the row-level isolation and the
	// per-workspace permission set all behave identically on a single-workspace
	// deployment and identically wrongly if they are broken. Its ids are fixed
	// for the same reason the demo workspace's are — a seeder that ran twice must
	// not leave two of it.
	secondWorkspaceID = "00000000-0000-0000-0000-000000000004"
	secondRoleID      = "00000000-0000-0000-0000-000000000005"
)

// demoWorkspaces are seeded in order, and the first is the one a demo sign-in
// lands in: login picks the oldest membership.
var demoWorkspaces = []struct {
	id     string
	slug   string
	name   string
	roleID string
	// The apps installed for this workspace. They differ deliberately — after
	// switching, the sidebar and the app rail must visibly be somebody else's.
	//
	// Only apps this binary compiles. The list used to name products,
	// inventory and billing, which left for the commerce distribution; seeding
	// went on asking for them and logged a warning per app per boot. A seed
	// that routinely fails is a seed nobody reads, and the day it fails for a
	// real reason nobody will notice either.
	apps []string
}{
	// "documents" was here until 2026-08-23, when it left for
	// client-gerege-nexus and its slug stopped naming anything this binary
	// carries — the same failure the note above describes, for the third time.
	// There is no default app to fall back on any more either, so a seed that
	// names nothing real leaves both workspaces with an empty sidebar rather than
	// merely a shorter one.
	// "reports" left this list on 2026-08-23 with its app —
	// it is client-gerege-nexus's now and the slug names nothing this
	// binary carries. The same failure the note above describes, arriving for
	// the fifth time in one day, which is what a list of app slugs in the
	// platform is for.
	// "integrations" left this list on 2026-08-27 with the connectors app, for
	// the sixth time and the same reason: a slug here that names nothing this
	// binary carries is a warning per app per boot, and a seed that routinely
	// fails is a seed nobody reads.
	// "ai" was left here after the assistant app went the same way, and
	// "api-gateway" on 2026-10-25, when the gateway was removed and the shipped
	// catalogue became empty (seed_test.go pins the list to it). Both workspaces
	// start with no app until one is installed from the App Store.
	{demoWorkspaceID, "demo", "Demo Corporation", demoRoleID, nil},
	{secondWorkspaceID, "demo-trade", "Demo Trade LLC", secondRoleID, nil},
}

// seedingEnabled reports whether the documented demo account should be
// created. The account has a published password, so it is never seeded unless
// SEED_DEMO_DATA asks for it explicitly, and never in production
// (config.SeedingEnabled).
func seedingEnabled() bool { return config.SeedingEnabled() }

// appIntaller is what the seeder needs from the platform server: the catalogue
// has to be in the apps table before an installation row can reference it, and
// that is done while the server is built.
type appInstaller interface {
	InstallAppForWorkspace(ctx context.Context, workspaceID, appSlug, userID string) error
}

// seedInitialData creates the demo workspaces, the admin user, their admin roles
// and the apps each workspace runs, if they are missing. Every statement is
// idempotent, so it is safe on every boot.
func seedInitialData(ctx context.Context, db *pgxpool.Pool, installer appInstaller) {
	if !seedingEnabled() {
		return
	}

	userID, err := ensureDemoUser(ctx, db)
	if err != nil {
		slog.Error("failed to seed the demo account", "error", err)
		return
	}

	for _, want := range demoWorkspaces {
		workspaceID, err := ensureWorkspace(ctx, db, want.id, want.slug, want.name)
		if err != nil {
			slog.Error("failed to seed workspace", "slug", want.slug, "error", err)
			continue
		}
		ensureDemoMember(ctx, db, workspaceID, userID, want.roleID)
		for _, slug := range want.apps {
			// An app already installed is updated in place by the installer, so
			// this stays idempotent; a failure is logged and the rest continue,
			// because a demo missing one app is better than a boot that stops.
			if err := installer.InstallAppForWorkspace(ctx, workspaceID, slug, userID); err != nil {
				slog.Warn("failed to install demo app", "workspace", want.slug, "app", slug, "error", err)
			}
		}
	}
	slog.Info("seeded demo account", "email", demoEmail, "workspaces", len(demoWorkspaces))
}

// ensureWorkspace returns the id of the workspace with this slug, creating it at the
// fixed id when it is not there. The slug is what identifies it, not the id: a
// deployment that once created the workspace by hand keeps the row it has.
func ensureWorkspace(ctx context.Context, db *pgxpool.Pool, id, slug, name string) (string, error) {
	var existing string
	if err := db.QueryRow(ctx, `SELECT id::text FROM registry.workspaces WHERE slug = $1`, slug).Scan(&existing); err == nil {
		return existing, nil
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO registry.workspaces (id, slug, name) VALUES ($1, $2, $3) ON CONFLICT (slug) DO NOTHING`,
		id, slug, name); err != nil {
		return "", err
	}
	var created string
	if err := db.QueryRow(ctx, `SELECT id::text FROM registry.workspaces WHERE slug = $1`, slug).Scan(&created); err != nil {
		return "", err
	}
	return created, nil
}

func ensureDemoUser(ctx context.Context, db *pgxpool.Pool) (string, error) {
	var userID string
	if err := db.QueryRow(ctx, `SELECT id::text FROM registry.users WHERE email = $1`, demoEmail).Scan(&userID); err == nil {
		return userID, nil
	}

	passHash, err := auth.HashPassword(demoPassword)
	if err != nil {
		return "", err
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO registry.users (id, email, password_hash, name, is_admin)
		 VALUES ($1, $2, $3, 'System Admin', FALSE)
		 ON CONFLICT (email) DO NOTHING`, demoUserID, demoEmail, passHash); err != nil {
		return "", err
	}
	if err := db.QueryRow(ctx, `SELECT id::text FROM registry.users WHERE email = $1`, demoEmail).Scan(&userID); err != nil {
		return "", err
	}
	return userID, nil
}

// ensureDemoMember puts the user in the workspace and makes them its
// administrator. roleID is a parameter rather than a constant because roles are
// per-workspace rows: seeding a second workspace with the first one's role id fails
// on the primary key, which is not the conflict the ON CONFLICT below covers.
func ensureDemoMember(ctx context.Context, db *pgxpool.Pool, workspaceID, userID, roleID string) {
	if _, err := db.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)
		 ON CONFLICT (workspace_id, user_id) DO NOTHING`, workspaceID, userID); err != nil {
		slog.Error("failed to seed membership", "error", err)
		return
	}

	if _, err := db.Exec(ctx,
		`INSERT INTO workspace.roles (id, workspace_id, code, name) VALUES ($1, $2, 'admin', 'Tenant Admin')
		 ON CONFLICT (workspace_id, code) DO NOTHING`, roleID, workspaceID); err != nil {
		slog.Error("failed to seed admin role", "error", err)
		return
	}

	var memberID, adminRoleID string
	if err := db.QueryRow(ctx,
		`SELECT id::text FROM workspace.members WHERE workspace_id = $1 AND user_id = $2`,
		workspaceID, userID).Scan(&memberID); err != nil {
		return
	}
	if err := db.QueryRow(ctx,
		`SELECT id::text FROM workspace.roles WHERE workspace_id = $1 AND code = 'admin'`, workspaceID).Scan(&adminRoleID); err != nil {
		return
	}

	if _, err := db.Exec(ctx,
		`INSERT INTO workspace.member_roles (member_id, role_id) VALUES ($1, $2)
		 ON CONFLICT DO NOTHING`, memberID, adminRoleID); err != nil {
		slog.Error("failed to grant admin role", "error", err)
	}

	// The demo user also founded it, so local development has a root (00194).
	// Not on a workspace some other founder already holds.
	if _, err := db.Exec(ctx, `UPDATE registry.workspaces SET founded_by = $2 WHERE id = $1 AND founded_by IS NULL`,
		workspaceID, userID); err != nil {
		slog.Error("failed to seed the founder", "error", err)
		return
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO workspace.roles (workspace_id, code, name, description, is_system)
		 VALUES ($1, 'root', 'Root', 'The director who founded this workspace through e-ID; held by one person', TRUE)
		 ON CONFLICT (workspace_id, code) DO NOTHING`, workspaceID); err != nil {
		slog.Error("failed to seed the root role", "error", err)
		return
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO workspace.member_roles (member_id, role_id)
		 SELECT $1, r.id FROM workspace.roles r JOIN registry.workspaces t ON t.id = r.workspace_id
		  WHERE r.workspace_id = $2 AND r.code = 'root' AND t.founded_by = $3
		 ON CONFLICT DO NOTHING`, memberID, workspaceID, userID); err != nil {
		slog.Error("failed to grant the root role", "error", err)
	}
}

// warnIfNoAdministrator logs, on a deployment nobody administers yet, the two
// ways to make the first administrator: the setup page's link with its code
// (admin/setup.go), and the command beside the database (cmd/bootstrap).
func warnIfNoAdministrator(ctx context.Context, db *pgxpool.Pool) {
	found, err := admin.Exists(ctx, db)
	if err != nil {
		slog.Warn("could not tell whether this deployment has an administrator", "error", err)
		return
	}
	if found {
		return
	}
	slog.Warn("this deployment has no administrator yet: open the setup page and sign in with e-ID, or promote an account from the server's shell",
		"setup", config.WebOrigin()+"/setup#"+auth.SetupCode(),
		"command", `docker exec -it <backend container> /app/bootstrap -email you@example.mn`)
}
