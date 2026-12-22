/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The password e-ID accounts used to be opened with, and how it stops working.
 *
 * Until 2026-09-13 ResolveOrProvisionEIDUser filled password_hash with
 * HashPassword(eidLinkingDigest(EID_RP_SECRET, subject)). The digest is
 * reproducible by design — it is how a second sign-in finds the same account —
 * which made the password reproducible too: anybody holding EID_RP_SECRET, a
 * key the e-ID CA issues and every replica keeps in its environment, could
 * compute any citizen's password from their civil ID. While /auth/login was
 * closed that was a credential nobody could present. Commit 87bd249f made it a
 * switch in /admin (auth.username_login), and switching it on would have opened
 * every e-ID account to whoever held the key.
 *
 * New accounts no longer get that preimage. The accounts that already have it
 * are handled twice, because either alone leaves a gap:
 *
 *   - At sign-in, HandleLogin refuses the derived value even when the stored
 *     hash accepts it, and rotates the hash. This is what closes the hole on
 *     the first request after deployment, sweep finished or not.
 *   - Once at start-up, a sweep rotates the hashes nobody has presented yet,
 *     so for every account it can recompute the credential stops existing
 *     rather than merely being refused by one code path.
 *
 * What neither does is look at password_set_at alone. Migration 00122 filled
 * it only for administrators and for accounts with a password session on
 * record, so NULL there also describes real people who know a real password.
 * The signal used instead is exact: the stored hash verifies against the
 * derived digest of the identity linked to that account. A person's own
 * password cannot be that value unless they held EID_RP_SECRET.
 *
 * What the sweep cannot reach is an account with no identity row whose
 * address is not the synthesised one — LinkEIDIdentity is best effort, and an
 * account opened under a Gerege-number address whose link failed has nothing
 * stored to recompute from. The sign-in refusal cannot see those either. They
 * should be counted on a deployment before username sign-in is switched on.
 */

package accounts

import (
	"context"
	"crypto/hmac"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// legacyEIDPasswordSweepAction is the audit event the sweep leaves behind when
// it has walked every candidate, and the marker it looks for before starting.
//
// An audit row rather than a new table or a setting (/admin): the fact that a
// deployment's derivable e-ID passwords were retired, and how many, is a thing
// an auditor should be able to find, and idx_audit_events_action_time makes
// asking for it one index probe. If the row were ever lost the sweep would
// simply run again — it is idempotent, only slower than doing nothing.
const legacyEIDPasswordSweepAction = "auth.legacy_eid_passwords_retired" // #nosec G101 -- an audit action name, not a credential

// legacyEIDPasswordSweepLock is the advisory lock the sweep runs under, so a
// deployment that starts several replicas at once pays for the derivations
// once rather than once per replica. Any constant no other lock uses.
const legacyEIDPasswordSweepLock int64 = 0x4e58_4549_4450_5731 // "NXEIDPW1"

// legacyEIDPasswordSweepPage bounds how many accounts one query reads.
const legacyEIDPasswordSweepPage = 200

// eidDigestLength is the hex length of eidLinkingDigest: SHA-256, 32 bytes.
const eidDigestLength = 64

// LegacyPasswords recognises and retires the derivable passwords e-ID accounts
// used to be opened with. It is auth.LegacyPasswordGuard for HandleLogin, and
// the start-up sweep. It needs only the pool, so auth can be handed it before
// the rest of this package, which stands on auth, is built.
type LegacyPasswords struct{ db *pgxpool.Pool }

// NewLegacyPasswords builds the guard. It performs no I/O.
func NewLegacyPasswords(db *pgxpool.Pool) *LegacyPasswords { return &LegacyPasswords{db: db} }

// isLegacyEIDPassword reports whether password is a value the old e-ID
// provisioning could have written for this account.
//
// Two ways to know, both exact:
//
//   - the digest recomputed from a subject linked to the account. The subject
//     was the civil ID when e-ID gave one and the registration number when it
//     did not; both are stored, and either may be the one used, so both are
//     tried.
//   - the synthesised address, eid+<first 32 hex of the digest>@identity.invalid,
//     for an account whose identity row was never written (LinkEIDIdentity is
//     best effort). Half a digest is enough to recognise the whole one, and it
//     needs no key — which also covers an account opened under an
//     EID_RP_SECRET the deployment has since replaced.
//
// It only ever turns a yes into a no, so a false positive would cost a person
// their sign-in: that would need them to have chosen a 64-character hex string
// that is also an HMAC under a key they do not hold.
func isLegacyEIDPassword(password, linkingKey, email string, subjects ...string) bool {
	if !looksLikeEIDDigest(password) {
		return false
	}
	if handle, ok := syntheticEIDHandle(email); ok &&
		subtle.ConstantTimeCompare([]byte(password[:len(handle)]), []byte(handle)) == 1 {
		return true
	}
	if linkingKey == "" {
		return false
	}
	for _, subject := range subjects {
		subject = strings.TrimSpace(subject)
		if subject == "" {
			continue
		}
		if hmac.Equal([]byte(password), []byte(eidLinkingDigest(linkingKey, subject))) {
			return true
		}
	}
	return false
}

// looksLikeEIDDigest is the cheap filter in front of every other check: the
// digest is exactly 64 lower-case hex characters, and a password that is not
// costs a sign-in nothing more than this loop.
func looksLikeEIDDigest(password string) bool {
	if len(password) != eidDigestLength {
		return false
	}
	for i := 0; i < len(password); i++ {
		c := password[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// syntheticEIDHandle returns the 32 hex characters inside an address of the
// form ResolveOrProvisionEIDUser synthesises, and false for any other address.
func syntheticEIDHandle(email string) (string, bool) {
	const prefix, suffix = "eid+", "@identity.invalid"
	email = strings.ToLower(strings.TrimSpace(email))
	if !strings.HasPrefix(email, prefix) || !strings.HasSuffix(email, suffix) {
		return "", false
	}
	handle := email[len(prefix) : len(email)-len(suffix)]
	if len(handle) != eidDigestLength/2 || !looksLikeEIDDigest(handle+handle) {
		return "", false
	}
	return handle, true
}

// RefuseLegacyEIDPassword is HandleLogin's question: is the password that just
// verified the derived one for this account?
//
// The identity row is read only once the password has the digest's shape, so
// the people this is not about pay no query for it. An error is returned
// rather than guessed at — a failed read must not quietly let the derived value
// through.
func (l *LegacyPasswords) RefuseLegacyEIDPassword(ctx context.Context, userID, email, password string) (bool, error) {
	if !looksLikeEIDDigest(password) {
		return false, nil
	}
	var civilID, regNumber string
	err := l.db.QueryRow(ctx,
		`SELECT COALESCE(civil_id, ''), COALESCE(reg_number, '')
		   FROM registry.user_eid_identities WHERE user_id = $1::uuid`, userID).Scan(&civilID, &regNumber)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return isLegacyEIDPassword(password, eidAccountKey(), email, civilID, regNumber), nil
}

// RetireLegacyEIDPassword replaces a derivable hash with an unusable one.
//
// The UPDATE names the hash it replaces, as rehashIfStale's does, so a person
// who set a real password in the meantime keeps it. password_set_at is left
// alone: nobody chose this value, and the profile screen should go on offering
// the citizen a first password without asking for a current one.
func (l *LegacyPasswords) RetireLegacyEIDPassword(ctx context.Context, userID, storedHash string) (bool, error) {
	fresh, err := security.UnusablePasswordHash()
	if err != nil {
		return false, err
	}
	tag, err := l.db.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2 WHERE id = $1::uuid AND password_hash = $3`,
		userID, fresh, storedHash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// sweepKeyFingerprint names the account key (eidAccountKey) a finished sweep ran with,
// without writing the key into the audit trail.
//
// The marker is per key, not per deployment: a start with a staging key or a
// since-replaced one would otherwise find nothing, record itself as done, and
// the right key would never be tried. Sixteen hex characters of a
// domain-separated SHA-256 tell two keys apart and say nothing usable about a
// secret with the entropy the CA issues.
func sweepKeyFingerprint(linkingKey string) string {
	return secrethash.Hex("legacy-eid-password-sweep\x00" + linkingKey)[:16]
}

// StartLegacyEIDPasswordSweep runs RetireLegacyEIDPasswords once, in the
// background, unless a previous run with this key already finished.
//
// Background because it is slow on purpose: each candidate costs one or two
// argon2id verifications (19 MiB, two passes — tens of milliseconds), and a
// deployment with many thousand e-ID citizens must not hold its start-up for
// minutes. The sign-in refusal covers the window until it is done.
//
// locks is the pool the lock's connection is pinned from — the process's job
// pool, so a sweep that lasts minutes does not hold a request connection for
// all of them. The sweep's own queries still use l.db.
func (l *LegacyPasswords) StartLegacyEIDPasswordSweep(ctx context.Context, locks *pgxpool.Pool) {
	async.Go("legacy-eid-password-sweep", func() {
		linkingKey := eidAccountKey()
		if linkingKey == "" || l.db == nil || locks == nil {
			// Nothing can be recomputed, so nothing is recorded as done: the
			// sweep runs on the first start that has the key.
			return
		}
		fingerprint := sweepKeyFingerprint(linkingKey)

		// A pinned connection, because pg_try_advisory_lock is session-scoped:
		// taken on one connection and released on another it does nothing.
		// A replica that cannot take it leaves the work to the one that did.
		conn, err := locks.Acquire(ctx)
		if err != nil {
			slog.Warn("auth: could not take a connection for the legacy e-ID password sweep", "error", err)
			return
		}
		defer conn.Release()
		var locked bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, legacyEIDPasswordSweepLock).Scan(&locked); err != nil {
			slog.Warn("auth: could not take the legacy e-ID password sweep lock", "error", err)
			return
		}
		if !locked {
			return
		}
		defer func() {
			if err := dbguard.ReleaseSessionLock(context.WithoutCancel(ctx), conn, legacyEIDPasswordSweepLock); err != nil {
				// The connection was closed, so the lock went with it rather
				// than back to the pool, where it would skip the sweep elsewhere.
				slog.Warn("auth: could not release the legacy e-ID password sweep lock", "error", err)
			}
		}()

		// Asked under the lock, so a replica that waited behind a finished
		// sweep sees its marker rather than starting a second one.
		var done bool
		if err := conn.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM workspace.audit_events
			                 WHERE action = $1 AND details->>'key_fingerprint' = $2)`,
			legacyEIDPasswordSweepAction, fingerprint).Scan(&done); err != nil {
			slog.Warn("auth: could not tell whether legacy e-ID passwords were retired", "error", err)
			return
		}
		if done {
			return
		}
		checked, retired, err := l.RetireLegacyEIDPasswords(ctx)
		if err != nil {
			// Not recorded: a sweep that stopped part way runs again on the
			// next start, and the rows it already rotated no longer match.
			slog.Error("auth: retiring legacy e-ID passwords stopped part way",
				"checked", checked, "retired", retired, "error", err)
			return
		}
		slog.Info("auth: retired legacy e-ID passwords", "checked", checked, "retired", retired)
		audit.Record(ctx, audit.NoWorkspace, audit.Anonymous, legacyEIDPasswordSweepAction, "user",
			map[string]any{"checked": checked, "retired": retired, "key_fingerprint": fingerprint})
	})
}

// RetireLegacyEIDPasswords rotates every stored hash that still verifies
// against its account's derived e-ID digest, and reports how many accounts it
// looked at and how many it changed.
//
// The candidates are accounts with a linked e-ID identity whose password was
// never chosen after the account existed:
//
//   - password_set_at IS NULL — nobody set one;
//   - password_set_at = created_at — migration 00122's backfill, which wrote
//     exactly created_at for administrators and for anybody with a password
//     session on record. An e-ID citizen who became an administrator, or who
//     already signed in with the derived value, is in this group, and they are
//     the accounts most worth the derivation.
//
// A password set through the profile or a recovery link stamps NOW(), later
// than created_at, so it is a hash written from a choice and is skipped.
// Every candidate's hash is actually verified before it is touched: both
// groups also contain people who know their password, and they keep it.
//
// Idempotent. A rotated hash no longer verifies, so a second run changes
// nothing, and the UPDATE names the hash it replaces.
func (l *LegacyPasswords) RetireLegacyEIDPasswords(ctx context.Context) (checked, retired int, err error) {
	linkingKey := eidAccountKey()
	if linkingKey == "" {
		return 0, 0, errors.New("EID_ACCOUNT_KEY and EID_RP_SECRET are unset, so no e-ID digest can be recomputed")
	}
	type candidate struct {
		userID, hash, civilID, regNumber string
	}
	after := "00000000-0000-0000-0000-000000000000"
	for {
		rows, err := l.db.Query(ctx,
			`SELECT u.id::text, u.password_hash, COALESCE(i.civil_id, ''), COALESCE(i.reg_number, '')
			   FROM registry.users u
			   JOIN registry.user_eid_identities i ON i.user_id = u.id
			  WHERE (u.password_set_at IS NULL OR u.password_set_at = u.created_at)
			    AND u.id > $1::uuid
			  ORDER BY u.id
			  LIMIT $2`, after, legacyEIDPasswordSweepPage)
		if err != nil {
			return checked, retired, err
		}
		page, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
			var c candidate
			return c, row.Scan(&c.userID, &c.hash, &c.civilID, &c.regNumber)
		})
		if err != nil {
			return checked, retired, err
		}
		for _, c := range page {
			if err := ctx.Err(); err != nil {
				return checked, retired, err
			}
			checked++
			if !hashIsDerivedEIDPassword(c.hash, linkingKey, c.civilID, c.regNumber) {
				continue
			}
			ok, err := l.RetireLegacyEIDPassword(ctx, c.userID, c.hash)
			if err != nil {
				return checked, retired, err
			}
			if ok {
				retired++
			}
		}
		if len(page) < legacyEIDPasswordSweepPage {
			return checked, retired, nil
		}
		after = page[len(page)-1].userID
	}
}

// hashIsDerivedEIDPassword verifies a stored hash against the digests its
// account's subjects produce. The same subject twice is verified once: each
// verification is a full argon2id derivation.
func hashIsDerivedEIDPassword(hash, linkingKey string, subjects ...string) bool {
	tried := make(map[string]bool, len(subjects))
	for _, subject := range subjects {
		subject = strings.TrimSpace(subject)
		if subject == "" || tried[subject] {
			continue
		}
		tried[subject] = true
		if security.CheckPasswordHash(eidLinkingDigest(linkingKey, subject), hash) {
			return true
		}
	}
	return false
}
