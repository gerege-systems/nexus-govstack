/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// appRoleTemplates is the roles an app suggests (nexus.RoleTemplate), checked
// against its own permissions. A module's come from the compiled module, an
// external or package app's from its manifest — as its permissions do.
func appRoleTemplates(app catalog.CatalogApp) ([]nexus.RoleTemplate, error) {
	templates := app.Manifest.Roles
	if app.Manifest.IsCompiled() {
		mod, ok := nexus.Get(app.ID)
		if !ok {
			return nil, fmt.Errorf("compile-time module missing for %s", app.ID)
		}
		templates = nexus.RoleTemplatesOf(mod)
	}
	if len(templates) == 0 {
		return nil, nil
	}
	permissions, err := appPermissions(app)
	if err != nil {
		return nil, err
	}
	if err := nexus.ValidateRoleTemplates(templates, permissions); err != nil {
		return nil, fmt.Errorf("app %s: %w", app.ID, err)
	}
	return templates, nil
}

// roleTemplateCodes is the codes of templates, sorted: what an install or
// upgrade event records (role_codes). Never nil, so an app with none is
// recorded as [] rather than as no record.
func roleTemplateCodes(templates []nexus.RoleTemplate) []string {
	codes := make([]string, 0, len(templates))
	for _, t := range templates {
		codes = append(codes, t.Code)
	}
	slices.Sort(codes)
	return codes
}

// seedAppRoles puts an app's suggested roles into the workspace, in the
// installation's transaction, after grantAppPermissions.
//
// A template is placed once per workspace and installation: the codes the
// installation's previous install or upgrade recorded (had) were placed
// before, and whatever the workspace did with them since — renamed,
// narrowed, deleted — stands. A template the installation has not had yet is
// created if no role holds its code (ON CONFLICT DO NOTHING: a role of that
// code, made by another app's template or by hand, is kept as it is) and
// handed every permission it names. For a template placed before, an upgrade
// hands only the codes new to this installation (only, newPermissionCodes) —
// the rule the default roles follow.
//
// Every grant names an active role of this workspace and a code that is not
// root-only; the templates were checked to name the app's own permissions.
func seedAppRoles(ctx context.Context, tx pgx.Tx, workspaceID string, templates []nexus.RoleTemplate, had, only map[string]bool) error {
	for _, t := range templates {
		grant := t.Permissions
		if had[t.Code] {
			if only == nil {
				continue
			}
			grant = slices.DeleteFunc(slices.Clone(t.Permissions), func(code string) bool { return !only[code] })
		} else if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.roles (workspace_id, code, name, description)
			 VALUES ($1::uuid, $2, $3, $4)
			 ON CONFLICT (workspace_id, code) DO NOTHING`,
			workspaceID, t.Code, strings.TrimSpace(t.Name), strings.TrimSpace(t.Description)); err != nil {
			return fmt.Errorf("create the suggested role %s: %w", t.Code, err)
		}
		if len(grant) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.role_permissions (role_id, permission_id)
			 SELECT r.id, p.id FROM workspace.roles r
			   JOIN registry.permissions p ON p.code = ANY($3::text[]) AND NOT p.root_only
			  WHERE r.workspace_id = $1::uuid AND r.code = $2 AND r.active
			 ON CONFLICT DO NOTHING`, workspaceID, t.Code, grant); err != nil {
			return fmt.Errorf("grant the suggested role %s its permissions: %w", t.Code, err)
		}
	}
	return nil
}

// recordedRoleCodes is the role_codes the installation's latest install or
// upgrade event recorded; an empty set when there is none or it predates the
// record, since no template was placed before role_codes was.
func recordedRoleCodes(ctx context.Context, tx pgx.Tx, installID string) (map[string]bool, error) {
	var encoded []byte
	err := tx.QueryRow(ctx,
		`SELECT details -> 'role_codes'
		   FROM workspace.installation_events
		  WHERE installation_id = $1::uuid AND event_type IN ('installed', 'upgraded')
		  ORDER BY created_at DESC, id DESC
		  LIMIT 1`, installID).Scan(&encoded)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && encoded == nil) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the role codes recorded for installation %s: %w", installID, err)
	}
	var recorded []string
	if err := json.Unmarshal(encoded, &recorded); err != nil {
		return nil, fmt.Errorf("decode the role codes recorded for installation %s: %w", installID, err)
	}
	set := make(map[string]bool, len(recorded))
	for _, code := range recorded {
		set[code] = true
	}
	return set, nil
}
