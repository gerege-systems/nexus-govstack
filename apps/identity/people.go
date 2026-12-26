package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// secret is a value nobody can guess, for a page, a wallet or a client.
func secret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	return base64.RawURLEncoding.EncodeToString(raw)
}

// hashed is how a secret is kept. It is long and random, so its hash needs no key.
func hashed(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func (i *identity) print(kind, value string) []byte {
	return i.Fingerprint([]byte(kind + "\x00" + value))
}

// subject is who a person is to one relying party of one system. Another gets
// another, so that the two cannot put together what they know.
func (i *identity) subject(person, system, relyingParty string) string {
	return base64.RawURLEncoding.EncodeToString(i.print("subject", system+"\x00"+relyingParty+"\x00"+person))
}

// resolve turns what a person is known by (a virtual id, an alias, or the
// provider's own number) into the provider's number. ok is false for one that is
// unknown, ended, or of a person who was disabled; whoever asked is not told which.
func (i *identity) resolve(ctx context.Context, individual string) (national string, ok bool, err error) {
	individual = strings.TrimSpace(individual)
	var id string
	var sealed []byte
	switch {
	case strings.HasPrefix(individual, virtualPrefix):
		err = i.DB().QueryRow(ctx, `SELECT p.id::text, p.national_sealed FROM virtual_ids v JOIN people p ON p.id = v.person_id
			WHERE v.print = $1 AND v.revoked_at IS NULL AND (v.expires_at IS NULL OR v.expires_at > now()) AND p.disabled_at IS NULL`,
			i.print("virtual", individual)).Scan(&id, &sealed)
	case isAlias(individual):
		err = i.DB().QueryRow(ctx, `SELECT p.id::text, p.national_sealed FROM aliases a JOIN people p ON p.id = a.person_id
			WHERE a.print = $1 AND a.revoked_at IS NULL AND p.disabled_at IS NULL`, i.print("alias", tidyAlias(individual))).Scan(&id, &sealed)
	case i.provider.knows(individual):
		var disabled bool
		err = i.DB().QueryRow(ctx, `SELECT EXISTS (SELECT FROM people WHERE national_print = $1 AND disabled_at IS NOT NULL)`,
			i.print("national", individual)).Scan(&disabled)
		return individual, err == nil && !disabled, err
	default:
		return "", false, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	plain, err := i.Open(sealed, "person:"+id)
	return string(plain), err == nil, err
}

// remember finds or makes the person the evidence is of, and tells the systems
// that know them when something about them changed. From here on the system that
// asked is one of those. ok is false when the identity was disabled.
func (i *identity) remember(ctx context.Context, tx pgx.Tx, who *evidence, system, relyingParty string) (person string, ok bool, err error) {
	seen := map[string]string{}
	for claim, value := range who.attributes {
		seen[claim] = hex.EncodeToString(i.print("attribute", who.id+"\x00"+claim+"\x00"+value))
	}
	now, err := json.Marshal(seen)
	if err != nil {
		return "", false, err
	}
	print := i.print("national", who.id)
	var register []byte // by which the person may name themselves too
	if who.register != "" {
		register = i.print("national", who.register)
	}
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&person); err != nil {
		return "", false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO people (id, national_print, national_sealed, seen, register_print) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (national_print) DO NOTHING`,
		person, print, i.Seal([]byte(who.id), "person:"+person), now, register)
	if err != nil {
		return "", false, err
	}
	if tag.RowsAffected() == 1 {
		if err := i.relate(ctx, tx, person, system, relyingParty); err != nil {
			return "", false, err
		}
		return person, true, i.note(ctx, tx, person, "provider", eventCreated, nil)
	}
	var disabled bool
	var before map[string]string
	if err := tx.QueryRow(ctx, `SELECT id::text, disabled_at IS NOT NULL, seen FROM people WHERE national_print = $1 FOR UPDATE`, print).
		Scan(&person, &disabled, &before); err != nil {
		return "", false, err
	}
	if disabled {
		return "", false, nil
	}
	if err := i.relate(ctx, tx, person, system, relyingParty); err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE people SET register_print = $2 WHERE id = $1 AND $2::bytea IS NOT NULL AND register_print IS DISTINCT FROM $2`, person, register); err != nil {
		return "", false, err
	}
	var changed []string
	for claim, mark := range seen {
		if before[claim] != mark {
			changed = append(changed, claim)
		}
	}
	for claim := range before {
		if _, still := seen[claim]; !still {
			changed = append(changed, claim)
		}
	}
	if len(changed) == 0 {
		return person, true, nil
	}
	slices.Sort(changed)
	if _, err := tx.Exec(ctx, `UPDATE people SET seen = $2 WHERE id = $1`, person, now); err != nil {
		return "", false, err
	}
	return person, true, i.note(ctx, tx, person, "provider", eventUpdated, map[string]any{"attributes": changed})
}

// relate keeps that a system knows a person.
func (i *identity) relate(ctx context.Context, tx pgx.Tx, person, system, relyingParty string) error {
	if system == uuid.Nil.String() {
		return nil // the block itself
	}
	_, err := tx.Exec(ctx, `INSERT INTO relations (person_id, system_id, relying_party) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		person, system, relyingParty)
	return err
}

// note writes a line of a person's history. If its action is an event, the
// systems that know the person get its id, and nothing about who it is.
func (i *identity) note(ctx context.Context, tx pgx.Tx, person, actor, action string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO history (person_id, actor, action, detail) VALUES ($1, $2, $3, $4) RETURNING id::text`,
		person, actor, action, detail).Scan(&id); err != nil {
		return err
	}
	if !slices.Contains(options().Events, action) {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT system_id::text FROM relations WHERE person_id = $1`, person)
	if err != nil {
		return err
	}
	systems, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, system := range systems {
		if err := i.Publish(ctx, tx, system, action, map[string]string{"id": id}); err != nil {
			return err
		}
	}
	return nil
}

type historyLine struct {
	ID     string         `json:"id"`
	At     time.Time      `json:"at"`
	Actor  string         `json:"actor"`
	Action string         `json:"action"`
	Detail map[string]any `json:"detail"`
}

func (i *identity) historyOf(ctx context.Context, person string) ([]historyLine, error) {
	rows, err := i.DB().Query(ctx, `SELECT id::text, at, actor, action, detail FROM history WHERE person_id = $1 ORDER BY at DESC, id LIMIT 500`, person)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[historyLine])
}

// chosen is the part of the attributes that go to a client, in the languages it
// asked for, as OpenID Connect names them.
func chosen(all map[string]string, claims, locales []string) map[string]string {
	out := map[string]string{}
	for _, claim := range claims {
		if v, ok := all[claim]; ok {
			out[claim] = v
		}
		for _, tag := range locales {
			language, _, _ := strings.Cut(tag, "-")
			if v, ok := all[claim+"#"+language]; ok {
				out[claim+"#"+tag] = v
			}
		}
	}
	return out
}

func (i *identity) sealJSON(value any, about string) ([]byte, error) {
	raw, err := json.Marshal(value)
	return i.Seal(raw, about), err
}

func (i *identity) openJSON(sealed []byte, about string, dst any) error {
	raw, err := i.Open(sealed, about)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

var knownClaims = []string{"name", "given_name", "family_name", "middle_name", "preferred_username", "nickname", "gender", "birthdate",
	"email", "email_verified", "phone_number", "phone_number_verified", "picture", "address", "locale", "zoneinfo", claimNumber, claimGerege}

// claimNumber is the person's own number, which the provider knows them by. Only
// a system that may introspect tokens can register a client for it: it is for
// the platform itself, which has to find the account a person already has.
const claimNumber = "individual_id"

// claimGerege is the person's number in the Gerege register, which e-ID Mongolia
// gives for those it has matched there. It is the same for every service, so it
// takes the same right as claimNumber.
const claimGerege = "gerege_id"

// ownNumbers reports whether claims has a number that is the same everywhere.
func ownNumbers(claims []string) bool {
	return slices.Contains(claims, claimNumber) || slices.Contains(claims, claimGerege)
}

// scopeClaims are what a scope asks for, as OpenID Connect has it.
var scopeClaims = map[string][]string{
	"openid": nil, "offline_access": nil,
	"profile": {"name", "given_name", "family_name", "middle_name", "preferred_username", "nickname", "gender", "birthdate", "picture", "locale", "zoneinfo"},
	"email":   {"email", "email_verified"},
	"address": {"address"},
	"phone":   {"phone_number", "phone_number_verified"},
	scopeSign: nil, scopeRegisters: nil,
}

// These let another block learn the person's own number from the token, by
// introspection: E-Signature to ask them for signatures, Registries to show them
// their own records. The block has to check that the scope is its own.
const (
	scopeSign      = "esignature"
	scopeRegisters = "registries"
)

func subset(some, all []string) bool {
	return !slices.ContainsFunc(some, func(s string) bool { return !slices.Contains(all, s) })
}

func scopes() []string { return slices.Sorted(maps.Keys(scopeClaims)) }

// ignoreNone is err, or nil for no rows.
func ignoreNone(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}
