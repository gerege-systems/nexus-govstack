/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// userProfile is the subset of the user record the identity scopes expose.
type userProfile struct {
	Email string
	// EmailVerified is the email_verified claim; see loadUser.
	EmailVerified bool
	Name          string
	// GeID is the citizen's number in the Gerege register, for an account that
	// signed in with e-ID. Zero for everybody else, and omitted from the claims
	// rather than sent as a zero — a relying party must be able to tell "this
	// person has no Gerege number" from "this person is number nought".
	GeID int64
	// Phone is registry.users.phone (e-ID or the Gerege core sync put it
	// there), the `phone` scope's phone_number. Empty means no claim.
	Phone string
}

// phoneClaims adds the `phone` scope's claims. phone_number_verified is false
// for the reason email_verified is for most accounts: nothing here proved the
// person holds that line.
func phoneClaims(claims map[string]any, scopes []string, p userProfile) {
	if slices.Contains(scopes, "phone") && p.Phone != "" {
		claims["phone_number"] = p.Phone
		claims["phone_number_verified"] = false
	}
}

func (s *SSOProvider) loadUser(ctx context.Context, userID string) (userProfile, error) {
	var p userProfile
	var geID *int64
	// An address is verified when a provider that verifies addresses said so
	// of this one: a linked identity (Google) whose own claims carry
	// email_verified. Nothing else here proves a mailbox — a password account's
	// address was typed by somebody, an e-ID account's is derived — and a relying
	// party that adopts accounts by verified address must not be told otherwise.
	err := s.store.db.QueryRow(ctx,
		`SELECT u.email, u.name, u.ge_id, coalesce(u.phone, ''),
		        EXISTS (SELECT 1 FROM registry.user_sso_identities i
		                 WHERE i.user_id = u.id AND lower(i.email) = lower(u.email)
		                   AND i.claims->>'email_verified' = 'true')
		   FROM registry.users u WHERE u.id = $1`, userID).
		Scan(&p.Email, &p.Name, &geID, &p.Phone, &p.EmailVerified)
	if geID != nil {
		p.GeID = *geID
	}
	return p, err
}

// userIsActive reports whether the account behind a token may still be acted
// for. A read failure answers false: the endpoints that ask are handing out a
// person's identity, and "could not check" is not a reason to hand it out.
func (s *SSOProvider) userIsActive(ctx context.Context, userID, workspaceID string) bool {
	active, err := s.store.UserIsActive(ctx, userID, workspaceID)
	if err != nil {
		slog.Error("could not read the account behind a token", "error", err)
		return false
	}
	return active
}

// workspaceSlug is the human-readable name of the workspace a token was issued
// for.
//
// workspace_id has always been in the token and it is the identifier that matters,
// but it is a UUID: a third-party platform receiving a sign-in has to map it to
// the customer it knows, and every one of them would otherwise keep a table of
// UUIDs to workspace names that this platform already has. A lookup failure
// is not an error worth failing a sign-in over — the claim is simply absent.
func (s *SSOProvider) workspaceSlug(ctx context.Context, workspaceID string) string {
	var slug string
	if err := s.store.db.QueryRow(ctx, `SELECT slug FROM registry.workspaces WHERE id = $1`, workspaceID).Scan(&slug); err != nil {
		slog.Warn("could not resolve the workspace slug for a token", "error", err, "workspace_id", workspaceID)
		return ""
	}
	return slug
}

// grantedRoles is what the `roles` scope adds to a token: the codes of the
// roles this person holds in the workspace the token was issued for, and
// whether they are the administrator this whole deployment was set up by.
//
// platform_admin is deliberately narrow. It is not "an admin somewhere" — every
// workspace on a deployment has an `admin` role, and a relying party that
// treated all of them as operators of the platform would be handing the keys to
// whoever signed up most recently. It is `admin` **of the developer
// workspace**: the root workspace migration 00195 built into every deployment,
// exactly one per deployment (`tenants_one_root`).
//
// Neither is worth failing a sign-in over. A lookup that errors returns no
// roles and no claim, the same as a person who holds none — a relying party
// then sees an ordinary user, which is the safe direction to fail in.
func (s *SSOProvider) grantedRoles(ctx context.Context, workspaceID, userID string) ([]string, bool) {
	rows, err := s.store.db.Query(ctx,
		`SELECT r.code
		   FROM workspace.members m
		   JOIN workspace.member_roles mr ON mr.member_id = m.id
		   JOIN workspace.roles r ON r.id = mr.role_id
		  WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid AND m.active AND r.active
		  ORDER BY r.code`, workspaceID, userID)
	if err != nil {
		slog.Warn("could not read the roles for a token", "error", err, "workspace_id", workspaceID)
		return nil, false
	}
	roles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		slog.Warn("could not read the roles for a token", "error", err)
		return nil, false
	}

	// platform_admin asks about the *person*, not about the token.
	//
	// The first version asked whether the token's own workspace was the
	// founding one, which meant the answer moved with whichever workspace the
	// browser happened to be in: the founder signing in from their personal
	// workspace — which is where a Nexus session often starts — was not the
	// platform administrator that minute, and was again the next. Authority
	// that flickers is worse than authority that is absent, because the person
	// holding it cannot tell which state they are in.
	var platformAdmin bool
	if err := s.store.db.QueryRow(ctx,
		`SELECT EXISTS (
		    SELECT 1
		      FROM workspace.members m
		      JOIN workspace.member_roles mr ON mr.member_id = m.id
		      JOIN workspace.roles r ON r.id = mr.role_id
		     WHERE m.user_id = $1::uuid AND m.active AND r.active
		       AND r.code = 'admin'
		       AND m.workspace_id = (SELECT id FROM registry.workspaces WHERE root))`,
		userID).Scan(&platformAdmin); err != nil {
		slog.Warn("could not decide whether this person administers the developer workspace",
			"error", err)
		return roles, false
	}
	return roles, platformAdmin
}

// mintIDToken builds the OIDC identity assertion. Claims follow the granted
// scopes: no email scope, no email claim.
func (s *SSOProvider) mintIDToken(ctx context.Context, client *Client, workspaceID, userID string,
	scopes []string, nonce string, now time.Time, authTime *time.Time) (string, error) {
	return s.mintIDTokenFor(ctx, client, workspaceID, userID, scopes, nonce, now, authTime, accessTokenTTL)
}

// mintIDTokenFor is mintIDToken with the lifetime spelled out: a launch token
// (launch.go) lives minutes, not the hour an id_token from /oauth2/token does.
func (s *SSOProvider) mintIDTokenFor(ctx context.Context, client *Client, workspaceID, userID string,
	scopes []string, nonce string, now time.Time, authTime *time.Time, ttl time.Duration) (string, error) {

	key, err := s.signingKey(ctx)
	if err != nil {
		return "", err
	}
	claims, err := s.idTokenClaims(ctx, client, workspaceID, userID, scopes, nonce, now, authTime, ttl)
	if err != nil {
		return "", err
	}
	return signJWT(key.KID, key.Private, claims)
}

// idTokenClaims is everything mintIDTokenFor signs, for a caller that adds
// one more thing before signing (MintPackageToken).
func (s *SSOProvider) idTokenClaims(ctx context.Context, client *Client, workspaceID, userID string,
	scopes []string, nonce string, now time.Time, authTime *time.Time, ttl time.Duration) (map[string]any, error) {

	claims := map[string]any{
		"iss":          s.issuer,
		"sub":          userID,
		"aud":          client.ClientID,
		"iat":          now.Unix(),
		"exp":          now.Add(ttl).Unix(),
		"workspace_id": workspaceID,
	}
	if authTime != nil {
		claims["auth_time"] = authTime.Unix()
	}
	// Which workspace this person is acting for, by name. An external app
	// signs in a user on behalf of a workspace, and needs to know which.
	if slug := s.workspaceSlug(ctx, workspaceID); slug != "" {
		claims["workspace_slug"] = slug
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}

	if slices.Contains(scopes, "email") || slices.Contains(scopes, "profile") || slices.Contains(scopes, "phone") {
		profile, err := s.loadUser(ctx, userID)
		if err != nil {
			return nil, err
		}
		if slices.Contains(scopes, "email") {
			claims["email"] = profile.Email
			claims["email_verified"] = profile.EmailVerified
		}
		if slices.Contains(scopes, "profile") {
			claims["name"] = profile.Name
		}
		// Both, and deliberately both. The address of an e-ID account is derived
		// from this number, so a relying party could parse one out of the
		// other — and would then be parsing an address, which is the kind of
		// thing that survives until the day the address form changes. The
		// number is stated.
		if profile.GeID != 0 && (slices.Contains(scopes, "email") || slices.Contains(scopes, "profile")) {
			claims["ge_id"] = profile.GeID
		}
		phoneClaims(claims, scopes, profile)
	}

	if slices.Contains(scopes, "roles") {
		roles, platformAdmin := s.grantedRoles(ctx, workspaceID, userID)
		// An empty array rather than an absent claim: a relying party writing
		// `contains(roles, 'admin')` against a missing key gets an error in
		// some expression languages and silence in others, and neither is
		// "this person holds no roles".
		if roles == nil {
			roles = []string{}
		}
		claims["roles"] = roles
		claims["platform_admin"] = platformAdmin
	}

	return claims, nil
}
