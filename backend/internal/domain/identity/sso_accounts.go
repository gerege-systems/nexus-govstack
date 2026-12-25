/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	kerneleid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

// resolveOrProvisionSSOUser maps a verified provider identity onto a local
// account, creating one if the deployment is configured to.
//
// The subject is what the account is keyed on, never the email address. An
// email is a label the provider may change, and treating one as an identity
// means that whoever is given a departed colleague's address inherits their
// account. The subject is the one claim a provider guarantees to be stable and
// never to reassign.
func (h *Handlers) resolveOrProvisionSSOUser(ctx context.Context, cfg federation.Config, identity *federation.Identity) (userID, workspaceID string, err error) {
	issuer := cfg.Issuer

	// Two questions, asked separately. Whether this provider account is known
	// here is one; which workspace the person it belongs to works in is
	// another, and answering them in a single join makes the second silently
	// decide the first.
	//
	// It joined memberships once, so somebody with a linked identity and no
	// membership read as somebody with no linked identity — and was sent
	// through the first-time flow again, and again, while their profile went on
	// listing the provider as connected. Being in no workspace is a real
	// state: an administrator removes the last one, or an account is created
	// ahead of the membership.
	userID, err = h.ssoIdentityOwner(ctx, issuer, identity.Subject)
	if err == nil {
		h.touchSSOIdentity(ctx, issuer, identity)
		workspaceID, err = h.authn.LandingWorkspaceFor(ctx, userID)
		if err != nil {
			return "", "", err
		}
		return userID, workspaceID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}

	// The provider is in front of the same national e-ID that this deployment's
	// own sign-in asks, and says the civil number: the account is the one that
	// sign-in would find, or open.
	if cfg.EID {
		if identity.CivilNumber == "" {
			return "", "", auth.NewSignInError("the provider did not say who this is")
		}
		said, _ := identity.Claims["userinfo"].(map[string]any)
		text := func(name string) string { s, _ := said[name].(string); return s }
		userID, workspaceID, err = h.accounts.ResolveOrProvisionEIDUser(ctx, &kerneleid.EIDIdentity{
			CivilID: identity.CivilNumber, FirstName: text("given_name"), LastName: text("family_name"),
			VerifiedStatus: true, AuthenticatedAt: identity.AuthenticatedAt,
		})
		if err != nil {
			return "", "", err
		}
		h.linkSSOIdentity(ctx, userID, issuer, identity)
		return userID, workspaceID, nil
	}

	// The provider is this deployment itself (developer.gerege.mn signs in
	// through gerege.mn): the subject is our own user id, so the person is
	// found by it rather than provisioned a second time.
	if cfg.SelfIssued {
		if err = h.db.QueryRow(ctx,
			`SELECT id::text FROM registry.users WHERE id::text = $1`, identity.Subject).Scan(&userID); err == nil {
			h.linkSSOIdentity(ctx, userID, issuer, identity)
			workspaceID, err = h.authn.LandingWorkspaceFor(ctx, userID)
			if err != nil {
				return "", "", err
			}
			return userID, workspaceID, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", err
		}
	}

	// The Gerege number. e-ID accounts carry a synthetic <ge_id>@gemail.com,
	// which the address match below passes over, so it never finds the person
	// a federated Nexus deployment is vouching for — they were refused
	// (private) or opened a second time (public). ge_id is the citizen's
	// number in the Gerege register, written only from e-ID on both sides, so
	// it names the same person here as at the configured issuer. An account
	// already linked to another subject of this issuer is not adopted: that
	// link is somebody else's decision about who this account is.
	if geID := claimGeID(identity.Claims); geID != 0 {
		err = h.db.QueryRow(ctx,
			`SELECT u.id::text FROM registry.users u
			  WHERE u.ge_id = $1
			    AND NOT EXISTS (SELECT 1 FROM registry.user_sso_identities i
			                     WHERE i.user_id = u.id AND i.issuer = $2)`, geID, issuer).Scan(&userID)
		if err == nil {
			h.linkSSOIdentity(ctx, userID, issuer, identity)
			workspaceID, err = h.authn.LandingWorkspaceFor(ctx, userID)
			if err != nil {
				return "", "", err
			}
			return userID, workspaceID, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", err
		}
	}

	// Nobody has signed in as this subject here before. An account with the
	// same address may still exist — somebody who used to sign in locally, or
	// who was created by an administrator ahead of time — and adopting it is
	// what makes federating an existing deployment possible at all. The address
	// has to be one the provider says it verified: a provider that lets people
	// set an unverified email would otherwise let anyone claim any account by
	// typing its address into their profile. And it has to be the account's own:
	// one this platform made up for it (identity.invalid, the Gerege number at
	// gemail.com, a real domain) names whoever holds that mailbox, not the
	// person.
	//
	// The lookup does not join memberships. It did, and the join answered "who
	// is this" with "where do they work": an account belonging to no
	// workspace matched no row, was read as somebody this deployment had
	// never seen, and went to provisioning — which refuses without
	// SSO_CLIENT_TENANT. The same shape was in HandleLogin and twice in
	// ResolveOrProvisionEIDUser. Identity is answered by identity; where they
	// stand is LandingWorkspaceFor's single answer.
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	if email != "" && identity.EmailVerified {
		if err = h.db.QueryRow(ctx,
			`SELECT id::text FROM registry.users
			  WHERE lower(email) = $1 AND lower(email) NOT LIKE '%.invalid'
			    AND (ge_id IS NULL OR lower(email) <> ge_id::text || '@gemail.com')
			  ORDER BY created_at LIMIT 1`, email).Scan(&userID); err == nil {
			h.linkSSOIdentity(ctx, userID, issuer, identity)
			workspaceID, err = h.authn.LandingWorkspaceFor(ctx, userID)
			if err != nil {
				return "", "", err
			}
			return userID, workspaceID, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", err
		}
	}

	return h.provisionSSOUser(ctx, cfg, identity)
}

// provisionSSOUser creates the local account for a provider identity nothing
// here has seen before.
//
// It only happens on a public platform, or for an address a team has invited
// (accounts.Invited): a federated provider vouching for somebody is not the
// same as this platform having decided to admit them, and in private mode the
// invitation is that decision.
//
// Where they land is SSO_CLIENT_TENANT's to say. Named, it is the workspace
// they become a member of on the spot. Empty, they get a home of their own —
// the same landing e-ID gives a stranger since 00085 — and from there ask an
// workspace to let them in (internal/domain/me), which is what a platform
// whose membership is decided by the workspaces wants: the door is open,
// and somebody still answers it.
func (h *Handlers) provisionSSOUser(ctx context.Context, cfg federation.Config, identity *federation.Identity) (userID, workspaceID string, err error) {
	issuer, slug := cfg.Issuer, cfg.WorkspaceSlug
	invited := false
	if identity.EmailVerified && identity.Email != "" && !auth.PlatformIsPublic() && h.accounts != nil {
		if invited, err = h.accounts.Invited(ctx, identity.Email); err != nil {
			return "", "", err
		}
	}
	if !invited {
		if err = auth.MayProvisionAccount("sso"); err != nil {
			return "", "", err
		}
	}
	if slug != "" {
		if err = h.db.QueryRow(ctx, `SELECT id::text FROM registry.workspaces WHERE slug = $1`, slug).Scan(&workspaceID); err != nil {
			return "", "", err
		}
	}

	// A synthetic, non-routable address when the provider sent none, or one it
	// does not say it verified: the address is what blocks and invitations know a
	// person by, so one that somebody only typed must not become the account's.
	// Once it is vouched for, adoptProvidedEmail puts it in place. The column
	// is unique and NOT NULL, and a shared placeholder would collide on the
	// second person; keying it on the subject makes it as unique as the subject
	// is. It is deliberately at .invalid (RFC 2606) so nothing ever tries to
	// deliver to it.
	synthetic := "sso+" + ssoSubjectHandle(issuer, identity.Subject) + "@identity.invalid"
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	if email != "" && !identity.EmailVerified {
		slog.Info("the provider did not verify a federated identity's address; opening the account under a synthetic one",
			"issuer", issuer)
		email = ""
	}
	if email == "" {
		email = synthetic
	}
	name := identity.Name
	if name == "" {
		name = email
	}

	// This account has no password login path, and the column is NOT NULL, so
	// what fills it is the hash of a value nobody — including this process a
	// moment later — knows. Deriving it from the subject instead would have
	// been stable and reproducible, which is the problem: the synthetic address
	// above is derived from the same two public strings, so anybody who could
	// recompute the password would hold a working local credential for a
	// federated account.
	passwordHash, err := security.UnusablePasswordHash()
	if err != nil {
		return "", "", err
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Provisioning opens a NEW account and never hands out an existing one.
	//
	// This was ON CONFLICT (email) DO UPDATE ... RETURNING id, and on a
	// collision RETURNING answered with the row that was already there: a
	// provider identity whose address matched somebody's account was signed in
	// as that person, and their name was overwritten on the way. Adopting an account by address is
	// resolveOrProvisionSSOUser's decision, made only on email_verified; this
	// function must not make it a second time by accident.
	//
	// So a taken address is left with whoever holds it and the account is
	// opened under the synthetic one instead, the way e-ID's provisioning falls
	// back when the address it was given is taken. The sign-in still works for
	// the person who just authenticated; they simply do not get somebody
	// else's address. If even the synthetic address is taken — only an account
	// opened earlier for this same issuer and subject whose link has since been
	// removed — it is refused rather than adopted, because removing a link is
	// somebody deciding this identity should no longer reach that account.
	insert := func(address string) error {
		return tx.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name, is_admin) VALUES ($1,$2,$3,FALSE)
			 ON CONFLICT (email) DO NOTHING
			 RETURNING id::text`, address, passwordHash, name).Scan(&userID)
	}
	err = insert(email)
	if errors.Is(err, pgx.ErrNoRows) && email != synthetic {
		slog.Info("a federated identity's address belongs to another account; opening it under a synthetic address",
			"issuer", issuer)
		err = insert(synthetic)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", auth.NewSignInError("an account already exists for this identity")
	}
	if err != nil {
		return "", "", err
	}
	if workspaceID != "" {
		// The workspace's limit, checked before it grows. A provider that
		// authenticates the whole of a company would otherwise walk an
		// workspace past whatever an administrator set for it, one sign-in at a
		// time, with nobody deciding to.
		if err = h.authn.CheckUserQuota(ctx, tx, workspaceID); errors.Is(err, auth.ErrQuotaExceeded) {
			return "", "", auth.NewSignInError("this workspace has reached the number of people it may have")
		}
		if err != nil {
			return "", "", err
		}
		if _, err = tx.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1,$2)
			 ON CONFLICT (workspace_id, user_id) DO NOTHING`, workspaceID, userID); err != nil {
			return "", "", err
		}
	}
	// RETURNING user_id, because the link may already be somebody's: two first
	// sign-ins of the same subject arriving together both reach this function,
	// and the second one's address insert waits for the first to commit, finds
	// the address taken and opens a synthetic account. Its upsert here then
	// meets the first one's link, which it does not move. Committing anyway
	// would leave an empty account behind and sign this request into it; the
	// linked account is the one this subject is, so the transaction is dropped
	// and that account is answered instead.
	var linkedTo string
	if err = tx.QueryRow(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email, name, claims, last_seen_at)
		 VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),$6,NOW())
		 ON CONFLICT (issuer, subject) DO UPDATE SET
		     email = EXCLUDED.email, name = EXCLUDED.name,
		     claims = EXCLUDED.claims, last_seen_at = NOW()
		 RETURNING user_id::text`,
		userID, issuer, identity.Subject, identity.Email, identity.Name,
		claimsJSON(claimsOf(identity))).Scan(&linkedTo); err != nil {
		return "", "", err
	}
	if linkedTo != userID {
		_ = tx.Rollback(ctx)
		slog.Info("a concurrent first sign-in already provisioned this federated identity",
			"issuer", issuer, "user_id", linkedTo)
		if workspaceID, err = h.authn.LandingWorkspaceFor(ctx, linkedTo); err != nil {
			return "", "", err
		}
		return linkedTo, workspaceID, nil
	}
	if err = tx.Commit(ctx); err != nil {
		return "", "", err
	}
	if workspaceID == "" {
		// Nobody's member: a home of their own, made on first use.
		if workspaceID, err = h.authn.LandingWorkspaceFor(ctx, userID); err != nil {
			return "", "", err
		}
	}

	slog.Info("provisioned an account for a federated identity",
		"issuer", issuer, "workspace_slug", slug, "user_id", userID)
	return userID, workspaceID, nil
}

// claimsJSON renders a provider's claims for the jsonb column.
//
// An unmarshallable payload becomes an empty object rather than failing the
// sign-in: the claims are a record to read later, and losing them is not worth
// refusing somebody who has just proved who they are.
func claimsJSON(claims map[string]any) []byte {
	if len(claims) == 0 {
		return []byte("{}")
	}
	encoded, err := json.Marshal(claims)
	if err != nil {
		slog.Warn("could not record the claims a provider returned", "error", err)
		return []byte("{}")
	}
	return encoded
}

// linkSSOIdentity records that a local account is this provider subject.
//
// Best effort, like the e-ID linking next door: the sign-in has already
// succeeded, and failing it because a bookkeeping row could not be written
// would trade a working session for none. The cost of a missed write is that
// the next sign-in matches on the address again.
func (h *Handlers) linkSSOIdentity(ctx context.Context, userID, issuer string, identity *federation.Identity) {
	if _, err := h.db.Exec(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email, name, claims, last_seen_at)
		 VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),$6,NOW())
		 ON CONFLICT (issuer, subject) DO UPDATE SET
		     user_id = EXCLUDED.user_id, email = EXCLUDED.email,
		     name = EXCLUDED.name, claims = EXCLUDED.claims, last_seen_at = NOW()`,
		userID, issuer, identity.Subject, identity.Email, identity.Name,
		claimsJSON(claimsOf(identity))); err != nil {
		slog.Warn("could not link a federated identity to the platform account",
			"user_id", userID, "issuer", issuer, "error", err)
		return
	}
	h.adoptProvidedEmail(ctx, userID, identity)
}

// claimGeID reads the ge_id claim, which a Nexus provider sends as a JSON
// number (ssoprovider/claims.go). Zero when absent or not a positive integer.
func claimGeID(claims map[string]any) int64 {
	var n int64
	switch v := claims["ge_id"].(type) {
	case float64:
		if v == float64(int64(v)) {
			n = int64(v)
		}
	case json.Number:
		n, _ = v.Int64()
	case string:
		n, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	}
	if n < 0 {
		return 0
	}
	return n
}

// touchSSOIdentity keeps the recorded profile and the last-seen stamp current
// for somebody who already has a link.
func (h *Handlers) touchSSOIdentity(ctx context.Context, issuer string, identity *federation.Identity) {
	if _, err := h.db.Exec(ctx,
		`UPDATE registry.user_sso_identities
		    SET email = COALESCE(NULLIF($3,''), email),
		        name = COALESCE(NULLIF($4,''), name),
		        claims = $5,
		        last_seen_at = NOW()
		  WHERE issuer = $1 AND subject = $2`,
		issuer, identity.Subject, identity.Email, identity.Name,
		claimsJSON(claimsOf(identity))); err != nil {
		slog.Warn("could not record a federated sign-in", "issuer", issuer, "error", err)
		return
	}
	var userID string
	if err := h.db.QueryRow(ctx, `SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		issuer, identity.Subject).Scan(&userID); err == nil {
		h.adoptProvidedEmail(ctx, userID, identity)
	}
}

// claimsOf is what a provider said, with whether it vouched for the address
// written down as email_verified: a social provider's word comes as
// EmailVerified, not always as a claim, and the profile reads it from here
// (profile/email.go, ssoVouched).
func claimsOf(identity *federation.Identity) map[string]any {
	if strings.TrimSpace(identity.Email) == "" {
		return identity.Claims
	}
	out := make(map[string]any, len(identity.Claims)+1)
	for k, v := range identity.Claims {
		out[k] = v
	}
	out["email_verified"] = identity.EmailVerified
	return out
}

// adoptProvidedEmail gives an account whose address this platform invented the
// address a provider has just vouched for: signing in with Google proves the
// mailbox as a mailed code would, so it is the account's address from now on,
// with no code. An account with a real address keeps it (changing one is the
// person's own, profile/email.go); an address another account holds stays
// theirs; and an e-ID account still found by its eid+…@identity.invalid
// address (no Gerege number yet) keeps that address, or its next e-ID sign-in
// would open a second account.
func (h *Handlers) adoptProvidedEmail(ctx context.Context, userID string, identity *federation.Identity) {
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	if userID == "" || email == "" || !identity.EmailVerified || !strings.Contains(email, "@") ||
		strings.HasSuffix(email, ".invalid") || strings.HasSuffix(email, "@gemail.com") {
		return
	}
	tag, err := h.db.Exec(ctx, `
		UPDATE registry.users u SET email = $2
		 WHERE u.id = $1::uuid
		   AND (lower(u.email) LIKE '%.invalid' OR (u.ge_id IS NOT NULL AND lower(u.email) = u.ge_id::text || '@gemail.com'))
		   AND NOT (u.ge_id IS NULL AND lower(u.email) LIKE 'eid+%@identity.invalid')
		   AND NOT EXISTS (SELECT 1 FROM registry.users o WHERE lower(o.email) = $2 AND o.id <> u.id)`, userID, email)
	if err != nil {
		slog.Warn("could not take a provider's verified address", "user_id", userID, "error", err)
		return
	}
	if tag.RowsAffected() > 0 {
		slog.Info("an account took the address its provider verified", "user_id", userID)
	}
}

// ssoSubjectHandle is a stable, unique, non-reversible handle for a provider
// subject, for the local part of a synthetic address.
//
// Hashed rather than used directly because a subject can be a national
// identifier at some providers, and an address is the one column of a user row
// that gets read aloud, pasted into tickets and shown in lists.
func ssoSubjectHandle(issuer, subject string) string {
	return secrethash.Hex("sso-identity:" + issuer + "\x00" + subject)[:32]
}

// ssoIdentityOwner is the account a provider's (issuer, subject) is linked to,
// or pgx.ErrNoRows when it is linked to none. Google, the federated provider
// and embedding hosts all store their identities here.
func (h *Handlers) ssoIdentityOwner(ctx context.Context, issuer, subject string) (string, error) {
	var userID string
	err := h.db.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		issuer, subject).Scan(&userID)
	return userID, err
}
