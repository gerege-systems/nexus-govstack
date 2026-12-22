/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

// EnsureDefaultClient registers the platform's own first-party client from
// SSO_DEFAULT_CLIENT_SECRET.
//
// Clients are tenant-owned now, so this one needs an owner: the workspace named by
// SSO_DEFAULT_CLIENT_TENANT (slug, default "demo"). If that workspace does not
// exist the client is skipped rather than created ownerless — an ownerless row
// would be invisible to every developer portal and impossible to rotate.
func (s *SSOProvider) EnsureDefaultClient(ctx context.Context) {
	secret := os.Getenv("SSO_DEFAULT_CLIENT_SECRET")
	if secret == "" {
		slog.Info("SSO_DEFAULT_CLIENT_SECRET is not set; skipping the built-in client")
		return
	}

	slug := os.Getenv("SSO_DEFAULT_CLIENT_TENANT")
	if slug == "" {
		slug = "demo"
	}

	var workspaceID string
	if err := s.store.db.QueryRow(ctx,
		`SELECT id::text FROM registry.workspaces WHERE slug = $1`, slug).Scan(&workspaceID); err != nil {
		slog.Info("skipping the built-in SSO client: its owning workspace does not exist",
			"workspace_slug", slug)
		return
	}

	const clientID = "gerege-dev-portal"
	if existing, err := s.store.GetClient(ctx, clientID); err == nil {
		// Keep the secret in step with the environment so rotating the
		// deployment secret actually rotates the credential.
		if err := s.store.RotateClientSecret(ctx, existing.WorkspaceID, clientID, secrethash.Hex(secret)); err != nil {
			slog.Error("failed to sync the built-in SSO client secret", "error", err)
		}
		return
	}

	_, err := s.store.CreateClient(ctx, &Client{
		WorkspaceID:  workspaceID,
		ClientID:     clientID,
		ClientName:   "Gerege Developer Portal",
		ClientType:   clientTypeConfidential,
		RedirectURIs: []string{s.issuer + "/oauth/callback"},
		// Where a sign-out started by this client returns the person. Without a
		// registered address the logout endpoint refuses to forward them, which
		// for the platform's own client would mean its own logout dead-ends.
		PostLogoutRedirectURIs: []string{s.issuer + "/"},
		GrantTypes:             SupportedGrantTypes,
		// offline_access belongs here because the grant list above includes
		// refresh_token, and offline_access is the only scope that produces a
		// refresh token — registering one without the other left the client
		// holding a grant it could never exercise.
		Scopes: []string{"openid", "profile", "email", "offline_access"},
	}, secrethash.Hex(secret), "")
	if err != nil {
		slog.Error("failed to register the built-in SSO client", "error", err)
		return
	}
	slog.Info("registered the built-in SSO client", "client_id", clientID, "workspace_slug", slug)
}

// EnsureConsoleClient registers the developer console at developer.gerege.mn.
//
// The console is a public client with PKCE: it ships no secret, because a
// secret baked into a container image anybody can pull is not a secret. That is
// exactly the case PKCE exists for, and this provider requires PKCE of every
// client anyway.
//
// It is registered from configuration rather than by hand for the same reason
// the built-in client is: a client that has to exist for a deployment to work
// should not depend on somebody remembering to create it, and a redirect URI
// typed into a form is a redirect URI that can be typed wrongly.
//
// Nothing happens unless DEVELOPER_CONSOLE_ORIGIN is set, so a deployment
// without a console is untouched.
func (s *SSOProvider) EnsureConsoleClient(ctx context.Context) {
	origin := strings.TrimSuffix(strings.TrimSpace(os.Getenv("DEVELOPER_CONSOLE_ORIGIN")), "/")
	if origin == "" {
		return
	}
	clientID := strings.TrimSpace(os.Getenv("DEVELOPER_CONSOLE_CLIENT_ID"))
	if clientID == "" {
		clientID = "gerege-developer-console"
	}

	slug := os.Getenv("SSO_DEFAULT_CLIENT_TENANT")
	if slug == "" {
		slug = "demo"
	}
	var workspaceID string
	if err := s.store.db.QueryRow(ctx,
		`SELECT id::text FROM registry.workspaces WHERE slug = $1`, slug).Scan(&workspaceID); err != nil {
		slog.Info("skipping the developer console client: its owning workspace does not exist",
			"workspace_slug", slug)
		return
	}

	redirect := origin + "/auth/callback"
	postLogout := origin + "/"
	if existing, err := s.store.GetClient(ctx, clientID); err == nil {
		// The origin can move — a deployment renames a host, a staging console
		// appears — and the redirect URI has to follow it or every sign-in
		// fails with a mismatch nobody can fix from the console itself. The
		// post-logout address moves with it for the same reason.
		if !slices.Contains(existing.RedirectURIs, redirect) ||
			!slices.Contains(existing.PostLogoutRedirectURIs, postLogout) {
			updated := *existing
			updated.ClientURI = origin
			updated.RedirectURIs = []string{redirect}
			updated.PostLogoutRedirectURIs = []string{postLogout}
			if _, err := s.store.UpdateClient(ctx, existing.WorkspaceID, &updated); err != nil {
				slog.Error("could not point the developer console client at its origin",
					"error", err, "redirect_uri", redirect)
				return
			}
			slog.Info("updated the developer console redirect URI", "redirect_uri", redirect)
		}
		return
	}

	if _, err := s.store.CreateClient(ctx, &Client{
		WorkspaceID:            workspaceID,
		ClientID:               clientID,
		ClientName:             "Gerege Developer Console",
		ClientURI:              origin,
		ClientType:             clientTypePublic,
		RedirectURIs:           []string{redirect},
		PostLogoutRedirectURIs: []string{postLogout},
		// No refresh_token: the console holds an identity for an hour and asks
		// the person to sign in again, which for something opened a few times a
		// week is a better trade than storing a long-lived credential.
		GrantTypes: []string{"authorization_code"},
		Scopes:     []string{"openid", "profile", "email"},
	}, "", ""); err != nil {
		slog.Error("failed to register the developer console client", "error", err)
		return
	}
	slog.Info("registered the developer console client", "client_id", clientID, "origin", origin)
}
