/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package accounts is who an e-ID citizen is on this platform: the account a
// verified identity resolves to or opens, the link between the two, the
// Gerege number written onto it, and the retirement of the passwords e-ID
// accounts used to be opened with.
//
// It was the e-ID half of internal/domain/auth until the workspace refactor.
// auth is the session layer every feature stands on; with this inside it, auth
// imported the e-ID sign-in packages while identity imported auth, which was a
// sandwich held apart only by the subpackage boundary. accounts stands on auth
// (for where a person's session opens) and on kernel/eid (for who they are);
// auth reaches back only through the LegacyPasswordGuard port.
package accounts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/pgerr"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// Accounts resolves, opens and links e-ID accounts.
type Accounts struct {
	db    *pgxpool.Pool
	authn *auth.Handlers
	// forgetGrants drops a workspace's cached grants everywhere once an
	// invitation has changed who holds what there (invitations.go); nil until
	// the composition root hands it over (UseGrantInvalidation).
	forgetGrants func(workspaceID string)
}

// New builds them. authn answers which workspace a resolved account opens in.
// It performs no I/O.
func New(db *pgxpool.Pool, authn *auth.Handlers) *Accounts {
	return &Accounts{db: db, authn: authn}
}

// eidLinkingDigest derives the stable, non-PII handle for an e-ID subject.
//
// It is a handle and nothing else. It used to double as the synthetic
// account's password preimage, and anything reproducible from a key the
// deployment holds is a password for whoever holds the key — see
// eid_password.go for what that left behind and how it is retired.
func eidLinkingDigest(linkingKey, subject string) string {
	mac := hmac.New(sha256.New, []byte(linkingKey))
	_, _ = mac.Write([]byte("eid-mn:" + subject))
	return fmt.Sprintf("%x", mac.Sum(nil))
}

// EIDAccountKeyEnv names the key eidLinkingDigest is taken under.
//
// The digest used to be keyed by EID_RP_SECRET alone, and that tied every
// account to the relying-party credential: rotate the secret the CA issued and
// each account found by its synthesised address (an e-ID link row missing, the
// address still eid+<digest>@identity.invalid) stops being found — the next
// sign-in provisions a second, empty account. The digest is this platform's,
// not the CA's, so it has its own key. Unset, it falls back to EID_RP_SECRET,
// which is exactly what every existing digest was computed with; before
// rotating the RP secret, set this to the current one (docs/OPERATIONS.md).
const EIDAccountKeyEnv = "EID_ACCOUNT_KEY"

// eidAccountKey is the key e-ID account digests are computed under, "" when
// none is set. The environment's secret comes before a stored one: a
// deployment that has always run on EID_RP_SECRET keeps the key its digests
// were made with when somebody later types a secret into /admin. One
// connected from /admin alone is keyed by that secret, with the same
// caveat as the variable — set EID_ACCOUNT_KEY before rotating it.
func eidAccountKey() string {
	if key := os.Getenv(EIDAccountKeyEnv); key != "" {
		return key
	}
	if key := os.Getenv("EID_RP_SECRET"); key != "" {
		return key
	}
	_, secret := credentials.EIDRelyingParty()
	return secret
}

// LinkEIDIdentity records who a signed-in user is to Gerege ID.
//
// Qualified remote signing addresses the citizen by their ETSI semantics
// identifier, and until this row exists nothing on the platform knows how to
// reach the phone of the person who just authenticated. Without it every
// signature would make the citizen retype the registration number they had
// just proved — and a typo there would push a PIN2 prompt at somebody else.
//
// It is best effort on purpose. Sign-in has already succeeded by this point,
// and failing the login because a convenience row could not be written would
// trade a working session for a missing one.
func (a *Accounts) LinkEIDIdentity(ctx context.Context, userID string, identity *kerneleid.EIDIdentity) {
	if err := a.LinkEIDIdentityStrict(ctx, userID, identity); err != nil {
		slog.Warn("could not link the e-ID identity to the platform account",
			"user_id", userID, "error", err)
	}
}

// ErrEIDBelongsToSomebodyElse is this citizen's e-ID already being an account
// here, and not this one.
//
// One e-ID is one person. The unique index on person_etsi says so, and this is
// what that refusal reads as by the time somebody sees it: not "database
// error" but "this identity is already somebody's here", which is a thing they
// can act on — by signing in as that account instead.
var ErrEIDBelongsToSomebodyElse = errors.New("that e-ID identity is already linked to another account")

// ErrEIDAlreadyLinkedToAnotherCitizen is this account already being somebody
// else's e-ID — the mirror of the refusal above.
//
// The profile's "link e-ID" used to be a rebind: whoever approved the session
// became the account's citizen, and rememberGeID then wrote their Gerege
// number onto it. Somebody holding an account could show the QR code — drawn
// with the generic sign-in prompt — to a citizen with no account here, and
// that citizen's next e-ID sign-in landed in the holder's account while the
// holder's OIDC tokens carried the citizen's number. A link is written once;
// changing whose account this is goes through unlink, on purpose.
var ErrEIDAlreadyLinkedToAnotherCitizen = errors.New("this account is already linked to a different e-ID; unlink it first")

// LinkEIDIdentityStrict is the same write, for a caller who needs to know.
//
// The wrapper above is deliberately best-effort: it runs after a sign-in has
// already succeeded, and failing the login because a convenience row could not
// be written would trade a working session for a missing one. Somebody who
// pressed "link my e-ID" on their profile is in the opposite position — the
// write is the entire point of what they asked for, and silence would leave
// them looking at a screen that never changes.
func (a *Accounts) LinkEIDIdentityStrict(ctx context.Context, userID string, identity *kerneleid.EIDIdentity) error {
	if err := writeEIDLink(ctx, a.db, userID, identity); err != nil {
		return err
	}
	// The Gerege number goes on the account itself, not only into the claims
	// blob beside it: it is what the OIDC provider hands downstream and what a
	// second sign-in finds this citizen by, and neither can read a JSON column.
	a.rememberGeID(ctx, userID, identity)
	return nil
}

// eidLinkWriter is the pool, or the transaction that opens the account.
type eidLinkWriter interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// writeEIDLink is the user_eid_identities row itself, on whichever of the two
// it is handed.
func writeEIDLink(ctx context.Context, db eidLinkWriter, userID string, identity *kerneleid.EIDIdentity) error {
	if identity == nil {
		return errors.New("no e-ID identity to link")
	}
	subject := strings.TrimSpace(identity.CivilID)
	if subject == "" {
		subject = strings.TrimSpace(identity.RegNumber)
	}
	if subject == "" {
		return errors.New("the e-ID identity carries neither a civil ID nor a registration number")
	}
	userEtsi := kerneleid.UserEtsi(subject)

	// The conflict target is person_etsi as well as user_id: one e-ID citizen
	// resolves to one platform account, and a second account claiming the same
	// identifier would silently split that person's signing history in two.
	// The whole identity as e-ID returned it, beside the columns the sign-in
	// path reads. A person is entitled to see what was handed over about them,
	// and e-ID adds fields faster than this schema would follow.
	claims, err := json.Marshal(identity)
	if err != nil {
		slog.Warn("could not record what e-ID returned", "error", err)
		claims = []byte("{}")
	}
	// The conflict arm refreshes a row; it never re-points one. Its WHERE is
	// the same-citizen rule ResolveOrProvisionEIDUser applies to a Gerege
	// number: the same person_etsi, or — when the old row was keyed by the
	// registration number because e-ID sent no civil id that day — the same
	// civil id or registration number. A civil id on both sides that differs
	// is never the same citizen, whatever else matches; the last conjunct
	// says so on its own, so that a shared registration number cannot argue
	// otherwise.
	//
	// One rule for every caller, not a strict mode for the profile. The
	// sign-in paths hand this the account they resolved FROM the identity —
	// by person_etsi, by a Gerege number already checked with the same rule,
	// or by the address derived from the same subject — so the guard never
	// fires on them; where it would (an account adopted by address that
	// somehow carries another citizen's row) refusing the sign-in is the
	// right answer, and silently rebinding was the bug.
	//
	// The statement itself is registry.link_eid_identity (00134). Both the
	// COALESCEs and the WHERE read the stored civil_id and reg_number, which
	// the workspace role no longer holds SELECT on, so a person linking an e-ID
	// from their profile would be refused outright; the function runs as the
	// owner, admits only the session's own person when a session is bound, and
	// trusts the platform path as the table does. It returns the row count.
	var written int
	err = db.QueryRow(ctx,
		`SELECT registry.link_eid_identity($1::uuid, $2::varchar, $3::varchar, $4::varchar,
		                                   $5::varchar, $6::varchar, $7::jsonb)`,
		userID, identity.CivilID, identity.RegNumber, userEtsi,
		identity.FirstName, identity.LastName, claims).Scan(&written)
	if err != nil {
		// The unique index on person_etsi, arriving as words. ON CONFLICT
		// names user_id, so a row held by a different account is not updated —
		// it collides, which is the schema refusing to split one citizen's
		// history across two accounts.
		if pgerr.IsUniqueViolation(err) {
			return ErrEIDBelongsToSomebodyElse
		}
		return fmt.Errorf("link the e-ID identity: %w", err)
	}
	// The row exists and the WHERE above declined it: this account is a
	// different citizen's.
	if written == 0 {
		return ErrEIDAlreadyLinkedToAnotherCitizen
	}
	return nil
}

// ErrEIDAddressTaken is a first e-ID sign-in whose address is held by a
// different account. The account is not adopted; the sign-in fails.
var ErrEIDAddressTaken = errors.New("provision e-ID account: the address belongs to another account")

// ErrEIDGeIDBelongsToSomebodyElse is an e-ID sign-in whose Gerege number leads
// to an account already linked to a different citizen's e-ID.
var ErrEIDGeIDBelongsToSomebodyElse = errors.New("resolve e-ID account: the Gerege number's account is linked to another e-ID identity")

// ResolveOrProvisionEIDUser links an e-ID subject to a stable, non-PII local
// identifier. JIT provisioning is opt-in per workspace and always receives the
// standard user role through the membership_default_role database trigger.
//
// The workspaces that invited a person this sign-in admits (invitations.go)
// have taken them in before the workspace they land in is chosen, so that a
// deployment landing people in their workspace lands them in that one.
func (a *Accounts) ResolveOrProvisionEIDUser(ctx context.Context, identity *kerneleid.EIDIdentity) (userID, workspaceID string, err error) {
	if userID, err = a.resolveOrProvision(ctx, identity); err != nil {
		return "", "", err
	}
	if workspaceID, err = a.authn.LandingWorkspaceFor(ctx, userID); err != nil {
		return "", "", err
	}
	return userID, workspaceID, nil
}

// resolveOrProvision is the account behind an e-ID identity: found, or opened
// when this deployment opens accounts to it.
func (a *Accounts) resolveOrProvision(ctx context.Context, identity *kerneleid.EIDIdentity) (userID string, err error) {
	subject := strings.TrimSpace(identity.CivilID)
	if subject == "" {
		subject = strings.TrimSpace(identity.RegNumber)
	}
	if subject == "" {
		return "", errors.New("e-ID identity carries neither a civil ID nor a registration number")
	}
	userEtsi := kerneleid.UserEtsi(subject)
	// Asked without joining memberships, for the reason firstTenantFor
	// explains: a citizen whose e-ID is linked here is the same citizen whether
	// or not they currently belong to a workspace, and letting the
	// membership decide made a linked identity read as an unknown one.
	err = a.db.QueryRow(ctx,
		`SELECT user_id::text FROM registry.user_eid_identities WHERE user_etsi=$1`, userEtsi).Scan(&userID)
	if err == nil {
		return userID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	// Somebody an administrator filed by register number before they
	// signed in (preregister.go). The caller's e-ID link then fills the row in.
	if userID, err = a.preRegistered(ctx, identity); err == nil {
		return userID, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	linkingKey := eidAccountKey()
	if linkingKey == "" {
		return "", errors.New("EID_ACCOUNT_KEY and EID_RP_SECRET are unset, so no account-linking key is available")
	}
	digest := eidLinkingDigest(linkingKey, subject)
	// The address this account is known by.
	//
	// It used to be `eid+<32 hex>@identity.invalid` — correct, unique, and
	// meaningless to everybody who ever read it, including the relying parties
	// this platform hands it to over OIDC. When e-ID gives us the citizen's
	// Gerege number the address is that number instead, which is the same
	// person written in a way somebody can recognise.
	//
	// The old form is still computed, because accounts created under it exist
	// and are found by it below.
	syntheticEmail := "eid+" + digest[:32] + "@identity.invalid"
	email := syntheticEmail
	if identity.GeID != 0 {
		email = GeIDEmail(identity.GeID)
	}

	// Neither lookup below joins memberships, and that is the whole of this
	// paragraph. Both did, and it made "who is this person" depend on where
	// they happen to work: an account with no membership matched no row, was
	// read as a stranger, and fell through to the provisioning branch — which
	// on a private deployment refuses, so the citizen could not sign in at all.
	//
	// It is the third time this repository has made this mistake. HandleLogin
	// carried an inner join onto memberships and told people with none
	// "invalid email or password"; the same shape appeared here twice, in two
	// copies that had to be found separately. Identity is answered by identity;
	// where somebody stands is a second question with one answer, and
	// LandingWorkspaceFor is it.

	// By the Gerege number first: it is the identifier the ecosystem shares, so
	// an account that already carries it is this citizen whatever address it
	// was opened under.
	//
	// Unless that account is already another citizen's e-ID. The Gerege number
	// rides in e-ID's person block, which no key signs — only the civil id is
	// bound to the certificate (eidrp/verify.go) — so a number that leads to
	// an account linked to a different citizen is refused rather than
	// adopted, and LinkEIDIdentity never gets to overwrite that link. The
	// same citizen can sit under another person_etsi — a link written from
	// the registration number when e-ID sent no civil id, so its civil_id is
	// NULL and its person_etsi is PNOMN-<registration number> — so a stored
	// civil id, a stored registration number, or a person_etsi formed from
	// the registration number e-ID sends today is also this citizen.
	if identity.GeID != 0 {
		var linkedEtsi, linkedCivil, linkedReg *string
		if err = a.db.QueryRow(ctx,
			`SELECT u.id::text, i.user_etsi, i.civil_id, i.reg_number
			   FROM registry.users u
			   LEFT JOIN registry.user_eid_identities i ON i.user_id = u.id
			  WHERE u.ge_id=$1`,
			identity.GeID).Scan(&userID, &linkedEtsi, &linkedCivil, &linkedReg); err == nil {
			civil := strings.TrimSpace(identity.CivilID)
			reg := strings.TrimSpace(identity.RegNumber)
			// A civil id present on both sides and different is never the
			// same citizen, whatever else matches: the civil id is the one
			// value the certificate binds, the registration number and the
			// Gerege number are not, so a signed C2 arriving with somebody
			// else's registration number must not open their account. The
			// same conjunct sits in registry.link_eid_identity (00134).
			civilConflict := civil != "" && linkedCivil != nil && *linkedCivil != civil
			sameCitizen := !civilConflict && (linkedEtsi == nil || *linkedEtsi == userEtsi ||
				(civil != "" && linkedCivil != nil && *linkedCivil == civil) ||
				(reg != "" && (*linkedEtsi == kerneleid.UserEtsi(reg) ||
					(linkedReg != nil && *linkedReg == reg))))
			if !sameCitizen {
				return "", ErrEIDGeIDBelongsToSomebodyElse
			}
			return userID, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}

	// Then by the address invented before the Gerege number existed. That
	// account keeps its row and is upgraded in place by rememberGeID, rather
	// than being left behind as a second copy of the same citizen.
	//
	// Only that address, and not `<number>@gemail.com`. gemail.com is a real
	// public domain: anybody can type that address into an invitation or a
	// sign-up, and a lookup by it would hand the citizen with that number an
	// account somebody else opened — and link their e-ID to it. Every account
	// this platform opened under that form carries ge_id (the INSERT below
	// writes both), so the ge_id lookup above already finds them all.
	if err = a.db.QueryRow(ctx,
		`SELECT id::text FROM registry.users WHERE email = $1`,
		syntheticEmail).Scan(&userID); err == nil {
		return userID, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	// Whether this deployment opens accounts to strangers at all. It is the
	// only question left here: where the account then lives used to be the
	// second one, answered by EID_JIT_TENANT_SLUG, and migration 00085 removed
	// the need to ask it.
	// The setup page's sign-in is the deployment's first person, not a
	// stranger (auth.WithFirstAdministrator).
	if ctx.Value(preRegistrationKey{}) == nil && !auth.FirstAdministrator(ctx) {
		if err := auth.MayProvisionAccount("eid"); err != nil {
			return "", err
		}
	}
	name := strings.TrimSpace(identity.LastName + " " + identity.FirstName)
	if name == "" {
		name = config.EID().Name + " хэрэглэгч"
	}

	// The address the new account is opened under.
	//
	// e-ID hands over an email and a telephone number along with the name, and
	// until now both were thrown away: the account was opened under a
	// synthesised address and the citizen's own details survived only inside
	// the claims blob, where no screen and no query can reach them. Somebody
	// signing in for the first time landed on a profile that knew their name
	// and nothing else they had just been asked to share.
	//
	// The address e-ID gives is used only to OPEN an account, never to FIND
	// one. That distinction is the whole of the safety here: the lookups above
	// stay on the Gerege number and the synthesised address, both of which
	// this platform derives itself. e-ID's email is what the citizen told the
	// civil registry, not proof they control that mailbox today — matching on
	// it would let anybody holding an e-ID walk into an account opened by
	// somebody who once used the same address.
	//
	// And only when it is free. registry.users.email is unique, so a collision
	// would fail the insert; falling back keeps the sign-in working and leaves
	// the address with whoever already had it.
	accountEmail := email
	if candidate := strings.ToLower(strings.TrimSpace(identity.Email)); candidate != "" {
		var taken bool
		if err := a.db.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM registry.users WHERE lower(email) = $1)`, candidate).Scan(&taken); err == nil && !taken {
			accountEmail = candidate
		}
	}
	// The account has no password anybody chose, and what fills the column is
	// the hash of a value nobody knows.
	//
	// It was HashPassword(digest) until 2026-09-13. The digest is an HMAC under
	// EID_RP_SECRET — a key issued by the e-ID CA and sitting in this process's
	// environment — over the citizen's civil ID, so whoever held that key could
	// compute every e-ID citizen's password and, the moment an administrator switched
	// username sign-in on, walk into their account through /auth/login without
	// ever touching e-ID. The digest stays what it is good for, the stable
	// linking handle and the synthesised address above; it is no longer a
	// password. Accounts opened under the old preimage are refused at sign-in
	// and swept once at start-up — see eid_password.go.
	passwordHash, err := security.UnusablePasswordHash()
	if err != nil {
		return "", err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The conflict arm exists for two first sign-ins of the same citizen
	// racing each other. Its WHERE keeps it to that: a row holding this address
	// is adopted only when it is the same citizen by Gerege number, or when the
	// address is this citizen's invented identity.invalid one, which nobody
	// else can hold. A different account that happens to own the address —
	// somebody's real `<number>@gemail.com` mailbox, or the address e-ID handed
	// over, registered by somebody else a moment ago — matches nothing and the
	// sign-in fails, rather than signing this citizen into it.
	if err = tx.QueryRow(ctx,
		`INSERT INTO registry.users(email,password_hash,name,phone,is_admin,ge_id)
		 VALUES($1,$2,$3,COALESCE(NULLIF($4,''),''),FALSE,NULLIF($5::bigint,0))
		 ON CONFLICT(email) DO UPDATE SET
		     name  = EXCLUDED.name,
		     -- Байгаа дугаарыг хоосноор дарахгүй: e-ID энэ удаа утас
		     -- буцаагаагүй нь хүн түүнийгээ устгасан гэсэн үг биш.
		     phone = COALESCE(NULLIF(EXCLUDED.phone,''), registry.users.phone)
		   WHERE registry.users.ge_id = EXCLUDED.ge_id OR registry.users.email = $6
		 -- $5 is cast before NULLIF: cast after it, the literal 0 makes
		 -- Postgres infer int4 and a Gerege number above 2^31 fails to encode.
		 RETURNING id::text`,
		accountEmail, passwordHash, name, identity.Phone, identity.GeID, syntheticEmail).Scan(&userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Not the address itself: ReportSignInFailure logs this error.
			return "", ErrEIDAddressTaken
		}
		return "", err
	}
	// The link goes in with the account, not after it. Written after the
	// commit by the caller's best-effort LinkEIDIdentity, a failure there
	// left an account nothing pointed at: the next sign-in, finding no link
	// by person_etsi, opened this citizen a second one. Now either both rows
	// exist or neither does, and a failure is this sign-in failing — which
	// the citizen can retry — rather than a duplicate that has to be merged
	// by hand. A new row carries ge_id from the INSERT; a row adopted by the
	// conflict arm does not, and the callers' LinkEIDIdentity (rememberGeID)
	// is still what writes it there.
	if err = writeEIDLink(ctx, tx, userID, identity); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}

	// The citizen lands in a workspace of their own, and there is no
	// workspace's quota to check because no workspace gained a member.
	// That check used to be here with a comment saying what was wrong with the
	// thing it was guarding:
	//
	//	provisioning somebody on their first e-ID sign-in is exactly the path by
	//	which a workspace grows without anybody choosing to add a person.
	//
	// The path is gone rather than guarded. A personal workspace is one person
	// by construction — registry.workspaces.owner_user_id, one row per person — so
	// there is nothing there for it to grow.
	return userID, nil
}
