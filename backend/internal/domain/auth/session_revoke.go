package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
)

// RevokeAllForUser ends every session a person holds, on every device.
//
// It is what somebody needs after leaving a session open on a machine they no
// longer have, and what an operator needs when an account is suspected. The
// caller's own session goes with the rest: "sign out everywhere" that leaves
// the browser it was pressed in signed in is not what it says.
func (s *SessionStore) RevokeAllForUser(ctx context.Context, userID string) (int64, error) {
	return s.revokeForUser(ctx, userID, "")
}

// RevokeOthersForUser ends every session a person holds except the one making
// the request — the shape a password change wants: whoever just proved they
// know the new password stays signed in, and every other device that only
// knew the old one is signed out.
//
// keepTokenHash is the plaintext token's digest, the same hash Resolve looks
// sessions up by, never the token itself.
func (s *SessionStore) RevokeOthersForUser(ctx context.Context, userID, keepTokenHash string) (int64, error) {
	if keepTokenHash == "" {
		// An empty digest would keep nothing and quietly become "revoke all";
		// the caller asked to keep a session, so not having one is its bug.
		return 0, errors.New("revoke other sessions: no session to keep")
	}
	return s.revokeForUser(ctx, userID, keepTokenHash)
}

// revokeForUser ends a person's sessions — all of them, or all but the one
// whose digest is keepTokenHash — and every OAuth2 token this platform issued
// on their behalf, in one transaction.
//
// The tokens go with the sessions because they are the same authority carried
// further. A relying party holding a 30-day refresh chain for this person could
// otherwise go on minting access tokens after the password it was obtained
// under has been changed, or after "sign out everywhere" was pressed precisely
// because something was stolen — the one moment revocation exists for. The
// caller's own session surviving a password change does not extend to its
// tokens: nothing records which session a token was minted from, and a relying
// party whose grant ends can ask again, silently, while that session is live.
//
// It runs on the platform path. Both tables are under the workspace policies, and
// a request is bound to the workspace it is acting in: sessions and tokens
// the same person holds in their other workspaces were invisible to the
// UPDATE, so "everywhere" meant "here". The rows are selected by the user id the
// caller resolved from its own session, which is the authorisation.
func (s *SessionStore) revokeForUser(ctx context.Context, userID, keepTokenHash string) (int64, error) {
	ctx = nexus.WithoutWorkspace(ctx)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	revoked, err := revokeIn(ctx, tx, userID, keepTokenHash)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return revoked, nil
}

// RevokeAllForUserIn is RevokeAllForUser inside the caller's transaction, for
// a change that must not commit without it — a password set from a reset link
// (access.HandleCredentialRedeem). The transaction must be on the platform
// path, for the reason revokeForUser gives.
func RevokeAllForUserIn(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := revokeIn(ctx, tx, userID, "")
	return err
}

// revokeIn is revokeForUser's statements: sessions, then the OAuth2 codes not
// yet exchanged and the tokens. A code goes first, as one exchanged a moment
// later would open the refresh chain this is ending.
func revokeIn(ctx context.Context, tx pgx.Tx, userID, keepTokenHash string) (int64, error) {
	tag, err := tx.Exec(ctx,
		`UPDATE workspace.sessions SET revoked_at = NOW()
		  WHERE user_id = $1 AND ($2::text = '' OR token_hash <> $2::text)
		    AND revoked_at IS NULL AND expires_at > NOW()`,
		userID, keepTokenHash)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM workspace.oauth2_authorization_codes
		  WHERE user_id = $1 AND consumed_at IS NULL`, userID); err != nil {
		return 0, fmt.Errorf("end oauth2 authorization codes: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
		  WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return 0, fmt.Errorf("revoke oauth2 tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}

// SignedInRecently reports whether the session behind token was opened, within
// the last `within`, by one of methods — the workspace plane's step-up.
//
// A step-up could ask for an authenticator code again; not every account has
// a second factor to ask for, but every session has the sign-in itself.
// A session that was created a few minutes ago by e-ID is somebody who just
// proved who they are; one that is hours old is only a cookie, and a cookie is
// what gets stolen. The time is the database's, compared with the database's
// NOW(), so no replica's clock decides it. A session a switch of workspace
// produced counts from the original sign-in: SwitchTenant copies created_at.
//
// On the platform path because the lookup is by the digest of the caller's own
// token, which is its whole authority.
func (s *SessionStore) SignedInRecently(ctx context.Context, token string, within time.Duration, methods []string) (bool, error) {
	if token == "" {
		return false, nil
	}
	var fresh bool
	if err := s.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT EXISTS (
		    SELECT 1 FROM workspace.sessions
		     WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()
		       AND auth_method = ANY($2::varchar[])
		       AND created_at > NOW() - make_interval(secs => $3::float8))`,
		secrethash.Hex(token), methods, within.Seconds()).Scan(&fresh); err != nil {
		return false, fmt.Errorf("read how recently the session signed in: %w", err)
	}
	return fresh, nil
}

// SignedInWithin is SignedInRecently that also says when: the session's
// sign-in time and whether it is within `within` by a strong method
// (StrongSignInMethods), by the person themselves. at is zero when no live
// session answers to token. The comparison is the database's NOW(), as above.
//
// It is what nexus.FreshSignIn asks (AsFreshSignInChecker), so a module's
// step-up and the core's own are one rule.
func (s *SessionStore) SignedInWithin(ctx context.Context, token string, within time.Duration) (time.Time, bool, error) {
	if token == "" {
		return time.Time{}, false, nil
	}
	var (
		at    time.Time
		fresh bool
	)
	err := s.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT created_at,
		        auth_method = ANY($2::varchar[])
		        AND created_at > NOW() - make_interval(secs => $3::float8)
		   FROM workspace.sessions
		  WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`,
		secrethash.Hex(token), StrongSignInMethods, within.Seconds()).Scan(&at, &fresh)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read when the session signed in: %w", err)
	}
	return at, fresh, nil
}

// AsFreshSignInChecker presents the session store as nexus.FreshSignInChecker.
func AsFreshSignInChecker(s *SessionStore) nexus.FreshSignInChecker { return s }

// PossessionSignInMethods are the sign-ins that by themselves prove the
// person holds something besides a password: a passkey, or the e-ID card or
// app. A password counts with them only when the account had a confirmed
// second factor before the session was opened, so the login asked for it.
var PossessionSignInMethods = []string{"passkey", "eid", "eid-app", "bind-eid", MethodSSOWithEID}

// MethodSSOWithEID is a sign-in at a provider that asked the person's e-ID
// application and said so.
const MethodSSOWithEID = "sso-eid"

// SignedInAt moves back when a new session's person proved who they are, to
// when they did at the provider. It never makes a session newer.
func (h *Handlers) SignedInAt(ctx context.Context, token string, at time.Time) error {
	_, err := h.sessions.db.Exec(nexus.WithoutWorkspace(ctx),
		`UPDATE workspace.sessions SET created_at = LEAST(created_at, $2) WHERE token_hash = $1`, secrethash.Hex(token), at)
	return err
}

// OpenedAtProvider keeps which session at the SSO provider a new session is of.
func (h *Handlers) OpenedAtProvider(ctx context.Context, token, providerSession string) error {
	_, err := h.sessions.db.Exec(nexus.WithoutWorkspace(ctx),
		`UPDATE workspace.sessions SET sso_session = $2 WHERE token_hash = $1`, secrethash.Hex(token), providerSession)
	return err
}

// EndProviderSession ends the sessions here that are of one at the SSO provider.
// The caller has checked the provider's word that it ended.
func (h *Handlers) EndProviderSession(ctx context.Context, providerSession string) (int64, error) {
	tag, err := h.sessions.db.Exec(nexus.WithoutWorkspace(ctx),
		`UPDATE workspace.sessions SET revoked_at = NOW() WHERE sso_session = $1 AND $1 <> '' AND revoked_at IS NULL`, providerSession)
	return tag.RowsAffected(), err
}

// Standing is how a session was opened, for a guard stricter than a person's
// own pages: the deployment's administration.
type Standing struct {
	// Found is false when no live session answers to the token.
	Found bool
	// Age is how long ago the session was signed in, by the database's clock.
	// A session a switch of workspace produced counts from the original sign-in.
	Age time.Duration
	// SecondFactor is true when the sign-in proved more than a password.
	SecondFactor bool
}

// callerTokenKey carries the caller's session token inside this package, so
// StandingOfCaller can answer for it without the token leaving auth.
type callerTokenKey struct{}

// StandingOfCaller is StandingOf for the session the request arrived with
// (Middleware). Found is false when there is none.
func (s *SessionStore) StandingOfCaller(ctx context.Context) (Standing, error) {
	token, _ := ctx.Value(callerTokenKey{}).(string)
	return s.StandingOf(ctx, token)
}

// StandingOf answers Standing for the session behind token.
func (s *SessionStore) StandingOf(ctx context.Context, token string) (Standing, error) {
	if token == "" {
		return Standing{}, nil
	}
	var (
		seconds float64
		second  bool
	)
	err := s.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT EXTRACT(EPOCH FROM NOW() - s.created_at)::float8,
		        s.auth_method = ANY($2::varchar[])
		        OR (s.auth_method = 'password' AND EXISTS (
		              SELECT 1 FROM registry.user_totp t
		               WHERE t.user_id = s.user_id AND t.confirmed_at IS NOT NULL
		                 AND t.confirmed_at <= s.created_at))
		   FROM workspace.sessions s
		  WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > NOW()`,
		secrethash.Hex(token), PossessionSignInMethods).Scan(&seconds, &second)
	if errors.Is(err, pgx.ErrNoRows) {
		return Standing{}, nil
	}
	if err != nil {
		return Standing{}, fmt.Errorf("read how the session signed in: %w", err)
	}
	return Standing{Found: true, Age: time.Duration(seconds * float64(time.Second)), SecondFactor: second}, nil
}

// MayAddFactor answers whether the session behind token may add a way in
// that proves possession (a passkey, an authenticator app): only one signed
// in with such a factor, once the account has one. Otherwise a phished
// password, or a hijacked social account, could enrol the attacker's own
// passkey and from then on pass every second-factor gate (the deployment's
// administration among them). An account with none yet may add its first
// from any fresh sign-in, which is how it gets one at all.
func (s *SessionStore) MayAddFactor(ctx context.Context, token, userID string) (bool, error) {
	standing, err := s.StandingOf(ctx, token)
	if err != nil || !standing.Found {
		return false, err
	}
	if standing.SecondFactor {
		return true, nil
	}
	var has bool
	err = s.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT EXISTS (SELECT 1 FROM registry.user_passkeys WHERE user_id = $1)
		     OR EXISTS (SELECT 1 FROM registry.user_totp WHERE user_id = $1 AND confirmed_at IS NOT NULL)
		     OR EXISTS (SELECT 1 FROM registry.user_eid_identities WHERE user_id = $1)`,
		userID).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("read the account's second factors: %w", err)
	}
	return !has, nil
}
