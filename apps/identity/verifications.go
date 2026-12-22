package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// check is a question about a person that is answered with yes or no, so that
// whoever asks does not get the attribute itself.
type check struct {
	Attribute string `json:"attribute"`
	Equals    string `json:"equals,omitempty"`
	AtLeast   *int   `json:"atLeast,omitempty"` // years
	Below     *int   `json:"below,omitempty"`   // years
}

func (c check) valid(claims []string) bool {
	if c.Attribute == "age" {
		n := c.AtLeast
		if n == nil {
			n = c.Below
		}
		return c.Equals == "" && (c.AtLeast == nil) != (c.Below == nil) && *n > 0 && *n < 150 && slices.Contains(claims, "birthdate")
	}
	return slices.Contains(claims, c.Attribute) && c.Equals != "" && len(c.Equals) <= 1000 && c.AtLeast == nil && c.Below == nil
}

// answer is nil when the provider does not say.
func (c check) answer(attributes map[string]string, now time.Time) *bool {
	var yes bool
	if c.Attribute == "age" {
		born, err := time.Parse(time.DateOnly, attributes["birthdate"])
		if err != nil {
			return nil
		}
		// Whoever is born on 29 February comes of age on 1 March.
		if c.AtLeast != nil {
			yes = !born.AddDate(*c.AtLeast, 0, 0).After(now)
		} else {
			yes = born.AddDate(*c.Below, 0, 0).After(now)
		}
		return &yes
	}
	value, ok := attributes[c.Attribute]
	if !ok {
		return nil
	}
	yes = same(value, c.Equals)
	if other, ok := attributes[c.Attribute+"#en"]; ok {
		yes = yes || same(other, c.Equals)
	}
	return &yes
}

func same(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

func answerAll(checks []check, attributes map[string]string, now time.Time) []*bool {
	out := make([]*bool, len(checks))
	for n, c := range checks {
		out[n] = c.answer(attributes, now)
	}
	return out
}

type verification struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expiresAt"`
	// While it waits.
	VerificationCode string `json:"verificationCode,omitempty"`
	QRLink           string `json:"qrLink,omitempty"`
	// When the person approved.
	Subject    string          `json:"subject,omitempty"`
	ACR        string          `json:"acr,omitempty"`
	VerifiedAt *time.Time      `json:"verifiedAt,omitempty"`
	Answers    json.RawMessage `json:"answers,omitempty"`
}

func invalid(w http.ResponseWriter, why string) {
	blocksdk.Fail(w, http.StatusBadRequest, "INVALID", why)
}

// startVerification asks a person, on their phone, to prove who they are to a
// system, and to let its questions be answered.
func (i *identity) startVerification(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		IndividualID string  `json:"individualId"`
		Purpose      string  `json:"purpose"`
		Checks       []check `json:"checks"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	body.Purpose = strings.TrimSpace(body.Purpose)
	text := c.Name + ": " + body.Purpose
	switch {
	case body.Purpose == "" || utf8.RuneCountInString(text) > maxText:
		invalid(w, "purpose is what the person reads on their phone after your system's name; the two together have at most 60 characters")
		return
	case len(body.Checks) > 10 || slices.ContainsFunc(body.Checks, func(q check) bool { return !q.valid(i.provider.claims()) }):
		invalid(w, "checks has at most 10 questions: an attribute with equals, or age with atLeast or below")
		return
	}
	id, err := i.ask(r.Context(), request{system: c.ID, purpose: body.Purpose, checks: append([]check{}, body.Checks...), individual: body.IndividualID, text: text})
	if errors.Is(err, errAskedTooOften) {
		blocksdk.Fail(w, http.StatusTooManyRequests, "ASKED_TOO_OFTEN", err.Error())
		return
	}
	var v *verification
	if err == nil {
		err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "verification.start", Target: "verification:" + id})
		})
	}
	if err == nil {
		v, err = i.verificationOf(r.Context(), c, id, false)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, v)
}

func (i *identity) readVerification(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	v, err := i.verificationOf(r.Context(), c, chi.URLParam(r, "id"), true)
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case v == nil:
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such verification of yours")
	default:
		blocksdk.Answer(w, http.StatusOK, v)
	}
}

func (i *identity) verificationOf(ctx context.Context, c blocksdk.Client, id string, follow bool) (*verification, error) {
	a, err := i.attemptBy(ctx, `id::text = $1 AND system_id = $2`, id, c.ID)
	if err == nil && a != nil && follow {
		a, err = i.follow(ctx, a)
	}
	if err != nil || a == nil {
		return nil, err
	}
	v := &verification{ID: a.id, Status: a.status, ExpiresAt: a.expires}
	switch a.status {
	case "approved":
		v.Subject, v.ACR, v.VerifiedAt = i.subject(a.person, c.ID, ""), i.provider.acr(), &a.at
		err = i.DB().QueryRow(ctx, `SELECT answers FROM attempts WHERE id = $1`, a.id).Scan(&v.Answers)
	case "waiting":
		v.VerificationCode = a.code
		if a.state != nil {
			var state []byte
			if state, err = i.Open(a.state, "state:"+a.id); err == nil {
				v.QRLink, _ = i.provider.link(state) // a request to a phone has none
			}
		}
	}
	return v, err
}

// here is a person who has just approved, before the system that asked.
type here struct {
	blocksdk.Client
	person string
}

const presentFor = 10 * time.Minute

// present lets through a request about a person who is there: the verification in
// the address is the caller's own and was approved within ten minutes. It is how
// people manage their identity, through a system they trust.
func (i *identity) present(next func(http.ResponseWriter, *http.Request, here)) http.HandlerFunc {
	return i.For(permLink, func(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
		a, err := i.attemptBy(r.Context(), `id::text = $1 AND system_id = $2 AND status = 'approved' AND authenticated_at > $3
			AND EXISTS (SELECT FROM people WHERE id = person_id AND disabled_at IS NULL)`, chi.URLParam(r, "id"), c.ID, time.Now().Add(-presentFor))
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if a == nil {
			blocksdk.Fail(w, http.StatusForbidden, "NOT_PRESENT", "the person has to approve a verification of yours first; it counts for ten minutes")
			return
		}
		next(w, r, here{c, a.person})
	})
}

// change does something to a person's identity, and writes it in its history.
func (i *identity) change(ctx context.Context, h here, action string, detail map[string]any, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if err := do(tx); err != nil {
			return err
		}
		return i.note(ctx, tx, h.person, h.Actor(), action, detail)
	})
}

const (
	virtualPrefix = "VID-"
	mostOfEach    = 20
)

var errTooMany = errors.New("a person has at most 20 of these at a time")

// limited fails when the person has as many as there may be. The row of the
// person is locked, so that two at once do not both fit.
func limited(ctx context.Context, tx pgx.Tx, person, count string) error {
	if _, err := tx.Exec(ctx, `SELECT FROM people WHERE id = $1 FOR UPDATE`, person); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, count, person).Scan(&n); err != nil {
		return err
	}
	if n >= mostOfEach {
		return errTooMany
	}
	return nil
}

func ended(w http.ResponseWriter, r *http.Request, err error) {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, pgx.ErrNoRows):
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "this person has no such thing")
	case errors.Is(err, errTooMany):
		blocksdk.Fail(w, http.StatusConflict, "TOO_MANY", err.Error())
	case errors.As(err, &pg) && pg.Code == "23505":
		blocksdk.Fail(w, http.StatusConflict, "TAKEN", "it belongs to an identity already")
	default:
		blocksdk.Broken(w, r, err)
	}
}

// end marks one of the person's things as over, by a query that takes its id
// and the person's.
func (i *identity) end(w http.ResponseWriter, r *http.Request, h here, action, query string) {
	id := chi.URLParam(r, "item")
	ended(w, r, i.change(r.Context(), h, action, map[string]any{"id": id}, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), query, id, h.person)
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
		return err
	}))
}

type virtualID struct {
	ID        string     `json:"id"`
	VirtualID string     `json:"virtualId"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

// makeVirtualID gives the person a number to use in place of their own.
func (i *identity) makeVirtualID(w http.ResponseWriter, r *http.Request, h here) {
	var body struct {
		Days int `json:"days"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	if body.Days < 0 || body.Days > 3650 {
		invalid(w, "days is up to 3650; without it the virtual id has no end")
		return
	}
	made := virtualID{ID: uuid.NewString(), VirtualID: virtualPrefix + secret()[:16], CreatedAt: time.Now().UTC().Truncate(time.Second)}
	if body.Days > 0 {
		end := made.CreatedAt.AddDate(0, 0, body.Days)
		made.ExpiresAt = &end
	}
	err := i.change(r.Context(), h, "virtual-id.created", map[string]any{"id": made.ID}, func(tx pgx.Tx) error {
		if err := limited(r.Context(), tx, h.person, `SELECT count(*) FROM virtual_ids WHERE person_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO virtual_ids (id, person_id, print, sealed, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			made.ID, h.person, i.print("virtual", made.VirtualID), i.Seal([]byte(made.VirtualID), "virtual:"+made.ID), made.CreatedAt, made.ExpiresAt)
		return err
	})
	if err != nil {
		ended(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, made)
}

func (i *identity) listVirtualIDs(w http.ResponseWriter, r *http.Request, h here) {
	rows, err := i.DB().Query(r.Context(), `SELECT id::text, sealed, created_at, expires_at FROM virtual_ids
		WHERE person_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now()) ORDER BY created_at`, h.person)
	var all []virtualID
	if err == nil {
		all, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (v virtualID, err error) {
			var sealed []byte
			if err = row.Scan(&v.ID, &sealed, &v.CreatedAt, &v.ExpiresAt); err == nil {
				v.VirtualID, err = i.text(sealed, "virtual:"+v.ID)
			}
			return v, err
		})
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"virtualIds": all})
}

func (i *identity) text(sealed []byte, about string) (string, error) {
	plain, err := i.Open(sealed, about)
	return string(plain), err
}

func (i *identity) revokeVirtualID(w http.ResponseWriter, r *http.Request, h here) {
	i.end(w, r, h, "virtual-id.revoked", `UPDATE virtual_ids SET revoked_at = now() WHERE id::text = $1 AND person_id = $2 AND revoked_at IS NULL`)
}

// An alias is something the person is already known by: phone:99112233,
// email:a@example.mn, document:AA1234567.
var aliasForm = regexp.MustCompile(`^(phone:\+?[0-9]{6,15}|email:[^\s@]{1,64}@[^\s@]{1,190}|document:[\p{L}0-9-]{4,40})$`)

func isAlias(s string) bool { return aliasForm.MatchString(tidyAlias(s)) }

func tidyAlias(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

type alias struct {
	ID        string    `json:"id"`
	Alias     string    `json:"alias"`
	CreatedAt time.Time `json:"createdAt"`
}

// attachAlias takes the calling system's word that the alias is this person's:
// that is what its permission is for.
func (i *identity) attachAlias(w http.ResponseWriter, r *http.Request, h here) {
	var body struct {
		Alias string `json:"alias"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	made := alias{ID: uuid.NewString(), Alias: tidyAlias(body.Alias), CreatedAt: time.Now().UTC().Truncate(time.Second)}
	if !isAlias(made.Alias) {
		invalid(w, "alias is phone:, email: or document: and what follows")
		return
	}
	kind, _, _ := strings.Cut(made.Alias, ":")
	err := i.change(r.Context(), h, "alias.attached", map[string]any{"id": made.ID, "kind": kind}, func(tx pgx.Tx) error {
		if err := limited(r.Context(), tx, h.person, `SELECT count(*) FROM aliases WHERE person_id = $1 AND revoked_at IS NULL`); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO aliases (id, person_id, print, sealed, created_at) VALUES ($1, $2, $3, $4, $5)`,
			made.ID, h.person, i.print("alias", made.Alias), i.Seal([]byte(made.Alias), "alias:"+made.ID), made.CreatedAt)
		return err
	})
	if err != nil {
		ended(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, made)
}

func (i *identity) listAliases(w http.ResponseWriter, r *http.Request, h here) {
	rows, err := i.DB().Query(r.Context(), `SELECT id::text, sealed, created_at FROM aliases WHERE person_id = $1 AND revoked_at IS NULL ORDER BY created_at`, h.person)
	var all []alias
	if err == nil {
		all, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (a alias, err error) {
			var sealed []byte
			if err = row.Scan(&a.ID, &sealed, &a.CreatedAt); err == nil {
				a.Alias, err = i.text(sealed, "alias:"+a.ID)
			}
			return a, err
		})
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"aliases": all})
}

func (i *identity) revokeAlias(w http.ResponseWriter, r *http.Request, h here) {
	i.end(w, r, h, "alias.revoked", `UPDATE aliases SET revoked_at = now() WHERE id::text = $1 AND person_id = $2 AND revoked_at IS NULL`)
}

type external struct {
	ID        string    `json:"id"`
	Issuer    string    `json:"issuer"`
	Subject   string    `json:"subject"`
	Assurance string    `json:"assurance"`
	Weaker    bool      `json:"weaker"`
	LinkedBy  string    `json:"linkedBy"`
	CreatedAt time.Time `json:"createdAt"`
}

// linkExternal keeps that the person is also subject at issuer. It is never a
// way to sign in here, so one that is weakly proven weakens nothing; whoever
// reads the list is told that it is weaker.
func (i *identity) linkExternal(w http.ResponseWriter, r *http.Request, h here) {
	var body struct {
		Issuer    string `json:"issuer"`
		Subject   string `json:"subject"`
		Assurance string `json:"assurance"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	if !length(body.Subject, 255) || !length(body.Issuer, 255) || !i.address(body.Issuer) || !slices.Contains([]string{"low", "substantial", "high"}, body.Assurance) {
		invalid(w, "issuer is an https address, subject has up to 255 characters, assurance is low, substantial or high")
		return
	}
	made := external{ID: uuid.NewString(), Issuer: body.Issuer, Subject: body.Subject, Assurance: body.Assurance, Weaker: body.Assurance != "high",
		LinkedBy: h.Name, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	err := i.change(r.Context(), h, "external-identity.linked", map[string]any{"id": made.ID, "issuer": made.Issuer, "assurance": made.Assurance}, func(tx pgx.Tx) error {
		if err := limited(r.Context(), tx, h.person, `SELECT count(*) FROM external_identities WHERE person_id = $1 AND unlinked_at IS NULL`); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO external_identities (id, person_id, issuer, print, sealed, assurance, linked_by, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			made.ID, h.person, made.Issuer, i.print("external", made.Subject), i.Seal([]byte(made.Subject), "external:"+made.ID), made.Assurance, made.LinkedBy, made.CreatedAt)
		return err
	})
	if err != nil {
		ended(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, made)
}

func (i *identity) listExternal(w http.ResponseWriter, r *http.Request, h here) {
	rows, err := i.DB().Query(r.Context(), `SELECT id::text, issuer, sealed, assurance, linked_by, created_at FROM external_identities
		WHERE person_id = $1 AND unlinked_at IS NULL ORDER BY created_at`, h.person)
	var all []external
	if err == nil {
		all, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (e external, err error) {
			var sealed []byte
			if err = row.Scan(&e.ID, &e.Issuer, &sealed, &e.Assurance, &e.LinkedBy, &e.CreatedAt); err == nil {
				e.Weaker = e.Assurance != "high"
				e.Subject, err = i.text(sealed, "external:"+e.ID)
			}
			return e, err
		})
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"externalIdentities": all})
}

func (i *identity) unlinkExternal(w http.ResponseWriter, r *http.Request, h here) {
	i.end(w, r, h, "external-identity.unlinked", `UPDATE external_identities SET unlinked_at = now() WHERE id::text = $1 AND person_id = $2 AND unlinked_at IS NULL`)
}

// ownHistory shows people who used their identity, and for what.
func (i *identity) ownHistory(w http.ResponseWriter, r *http.Request, h here) {
	lines, err := i.historyOf(r.Context(), h.person)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"history": lines})
}
