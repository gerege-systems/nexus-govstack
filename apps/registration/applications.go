package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// The states of an application.
const (
	stateDraft    = "draft"
	statePending  = "pending"
	statePayment  = "payment"
	stateSentBack = "sentBack"
	stateApproved = "approved"
	stateRejected = "rejected"
)

// application is one that somebody fills in, or that is processed.
type application struct {
	ID        string
	Number    *string
	ServiceID string
	VersionID string
	State     string
	Trial     bool
	Client    string
	CreatedAt time.Time
	ChangedAt time.Time
	SentAt    *time.Time
	DueAt     *time.Time
	EndedAt   *time.Time

	file

	service *Service
	version int
}

// file is what of an application is kept sealed.
type file struct {
	Applicant string            `json:"applicant"`
	Name      string            `json:"name,omitempty"`
	Claims    map[string]any    `json:"claims,omitempty"`
	Created   *time.Time        `json:"created,omitempty"` // as the calling system says
	Values    map[string]any    `json:"values"`            // as they were filled in
	Chosen    []string          `json:"chosen,omitempty"`
	Links     []string          `json:"links,omitempty"`   // documents that are kept elsewhere
	Seen      map[string]string `json:"seen,omitempty"`    // originals that were shown at the desk, and to whom
	Changed   map[string]change `json:"changed,omitempty"` // by operators
	Marks     []Mark            `json:"marks,omitempty"`   // what an operator wants corrected
	Flow      flow              `json:"flow"`
}

type change struct {
	From any       `json:"from"`
	By   string    `json:"by"`
	At   time.Time `json:"at"`
}

// Mark is something that is wrong with an application.
type Mark struct {
	Field    string `json:"field,omitempty"`
	Document string `json:"document,omitempty"`
	Note     string `json:"note"`
}

func (a *application) ended() bool { return a.State == stateApproved || a.State == stateRejected }

// open is whether its applicant may change it.
func (a *application) open() bool { return a.State == stateDraft || a.State == stateSentBack }

func fileAbout(id string) string { return "application:" + id }

// fingerprint is how the applications of a person are found, without having the
// person's id.
func (g *registration) fingerprint(applicant string) []byte {
	return g.Fingerprint([]byte("applicant\x00" + applicant))
}

// models are the published versions, which never change.
type models struct {
	mu  sync.Mutex
	all map[string]*Service
}

func (g *registration) model(ctx context.Context, db querier, version string) (*Service, error) {
	g.models.mu.Lock()
	s := g.models.all[version]
	g.models.mu.Unlock()
	if s != nil {
		return s, nil
	}
	var body []byte
	if err := db.QueryRow(ctx, `SELECT model FROM versions WHERE id = $1`, version).Scan(&body); err != nil {
		return nil, err
	}
	s = &Service{}
	if err := json.Unmarshal(body, s); err != nil {
		return nil, fmt.Errorf("version %s: %w", version, err)
	}
	g.models.mu.Lock()
	defer g.models.mu.Unlock()
	if len(g.models.all) > 500 {
		clear(g.models.all)
	}
	g.models.all[version] = s
	return s, nil
}

const applicationColumns = `SELECT a.id, a.number, a.service_id, a.version_id, a.state, a.trial, a.client, a.created_at, a.changed_at, a.sent_at, a.due_at, a.ended_at, a.data, v.version
	FROM applications a JOIN versions v ON v.id = a.version_id `

func (g *registration) scanApplication(ctx context.Context, db querier, row pgx.CollectableRow) (*application, error) {
	var a application
	var sealed []byte
	if err := row.Scan(&a.ID, &a.Number, &a.ServiceID, &a.VersionID, &a.State, &a.Trial, &a.Client, &a.CreatedAt, &a.ChangedAt, &a.SentAt, &a.DueAt, &a.EndedAt, &sealed, &a.version); err != nil {
		return nil, err
	}
	if err := g.Unseal(sealed, fileAbout(a.ID), &a.file); err != nil {
		return nil, err
	}
	if a.Values == nil {
		a.Values = map[string]any{}
	}
	return &a, nil
}

// applications reads those that a condition finds, the newest first unless it
// says otherwise.
func (g *registration) applications(ctx context.Context, db querier, where string, args ...any) ([]*application, error) {
	rows, err := db.Query(ctx, applicationColumns+where, args...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*application, error) { return g.scanApplication(ctx, db, row) })
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if a.service, err = g.model(ctx, db, a.VersionID); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// application reads one. lock is " FOR UPDATE OF a" to change it.
func (g *registration) application(ctx context.Context, db querier, id, lock string) (*application, error) {
	all, err := g.applications(ctx, db, `WHERE a.id::text = $1`+lock, strings.ToLower(id))
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, missing("application")
	}
	return all[0], nil
}

const forUpdate = " FOR UPDATE OF a"

const maxApplication = 1 << 20

func (g *registration) save(ctx context.Context, tx pgx.Tx, a *application) error {
	body := encode(a.file)
	if len(body) > maxApplication {
		return problem{Status: 413, Code: "TOO_LARGE", Message: "the answers of an application are at most 1 MB"}
	}
	_, err := tx.Exec(ctx, `UPDATE applications SET number = $2, state = $3, sent_at = $4, due_at = $5, ended_at = $6, data = $7, changed_at = now() WHERE id = $1`,
		a.ID, a.Number, a.State, a.SentAt, a.DueAt, a.EndedAt, g.Seal(body, fileAbout(a.ID)))
	return err
}

// live is the published version of a service that takes applications.
func (g *registration) live(ctx context.Context, db querier, key string) (id, version string, s *Service, err error) {
	err = db.QueryRow(ctx, `SELECT s.id, v.id FROM services s JOIN versions v ON v.service_id = s.id WHERE lower($1) IN (s.id::text, s.key) AND s.enabled
		AND v.version > 0 ORDER BY v.version DESC LIMIT 1`, key).Scan(&id, &version)
	if none(err) {
		return "", "", nil, missing("service")
	}
	if err != nil {
		return "", "", nil, err
	}
	s, err = g.model(ctx, db, version)
	return id, version, s, err
}

// begin makes a draft.
func (g *registration) begin(ctx context.Context, tx pgx.Tx, by who, service, version string, trial bool, f file) (*application, error) {
	if f.Applicant == "" || len(f.Applicant) > 500 {
		return nil, invalid("an application is somebody's: say whose")
	}
	if f.Values == nil {
		f.Values = map[string]any{}
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO applications (service_id, version_id, applicant, state, trial, client, data) VALUES ($1, $2, $3, 'draft', $4, $5, '') RETURNING id`,
		service, version, g.fingerprint(f.Applicant), trial, by.Actor).Scan(&id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE applications SET data = $2 WHERE id = $1`, id, g.Seal(encode(f), fileAbout(id))); err != nil {
		return nil, err
	}
	a, err := g.application(ctx, tx, id, "")
	if err != nil {
		return nil, err
	}
	return a, g.note(ctx, tx, by, &a.ID, a.service.Key, "begun", nil)
}

// situation gathers what an application is judged by.
func (g *registration) situation(ctx context.Context, db querier, a *application, lang string) (*situation, error) {
	in := &situation{service: a.service, lang: lang, today: today(), values: a.Values, chosen: a.Chosen, claims: a.claims(), ownPortal: a.Client == ownPortal, application: a.facts(),
		documents: map[string]bool{}, paid: map[string]float64{}, been: map[string]bool{}}
	var err error
	if in.catalogs, err = g.catalogs(ctx, db, a.service); err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT document FROM documents WHERE application_id = $1 AND document <> '' AND NOT result`, a.ID)
	if err != nil {
		return nil, err
	}
	there, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, d := range there {
		in.documents[d] = !slices.ContainsFunc(a.Marks, func(m Mark) bool { return m.Document == d })
	}
	if rows, err = db.Query(ctx, `SELECT DISTINCT role FROM tasks WHERE application_id = $1`, a.ID); err != nil {
		return nil, err
	}
	been, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, role := range been {
		in.been[role] = true
	}
	paid, err := g.payments(ctx, db, a.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range paid {
		if p.State == "paid" {
			for _, f := range p.Fees {
				in.paid[f.Fee] += f.Amount
			}
		}
	}
	return in, nil
}

// claims are what formulas know of the applicant.
func (a *application) claims() map[string]any {
	out := map[string]any{}
	for k, v := range a.Claims {
		out[k] = v
	}
	out["id"] = a.Applicant
	return out
}

func (a *application) facts() map[string]any {
	out := map[string]any{"id": a.ID, "name": a.Name, "created": a.CreatedAt.In(zone).Format(dateLayout)}
	if a.Number != nil {
		out["number"] = *a.Number
	}
	if a.SentAt != nil {
		out["sent"] = a.SentAt.In(zone).Format(dateLayout)
	}
	return out
}

func (g *registration) judge(ctx context.Context, db querier, a *application, lang string) (*situation, *State, error) {
	in, err := g.situation(ctx, db, a, lang)
	if err != nil {
		return nil, nil, err
	}
	return in, in.judge(), nil
}

// catalogs are the lists that a service's fields choose from.
func (g *registration) catalogs(ctx context.Context, db querier, s *Service) (map[string][]Option, error) {
	names := []string{}
	add := func(e *Element) {
		for _, one := range append([]*Element{e}, e.Elements...) {
			if one.Catalog != "" && !slices.Contains(names, one.Catalog) {
				names = append(names, one.Catalog)
			}
		}
	}
	for _, c := range s.Screens {
		each(c.Elements, add)
	}
	for _, r := range s.Roles {
		each(r.Elements, add)
	}
	out := map[string][]Option{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := db.Query(ctx, `SELECT name, options FROM catalogs WHERE name = ANY ($1)`, names)
	if err != nil {
		return nil, err
	}
	var name string
	var options []Option
	_, err = pgx.ForEachRow(rows, []any{&name, &options}, func() error {
		out[name], options = options, nil
		return nil
	})
	return out, err
}

// nextNumber counts on, one after the other.
func nextNumber(ctx context.Context, tx pgx.Tx, name string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `INSERT INTO counters (name, value) VALUES ($1, 1) ON CONFLICT (name) DO UPDATE SET value = counters.value + 1 RETURNING value`, name).Scan(&n)
	return n, err
}

// ownPortal is the client of what was begun at the block's own portal. There the
// block has seen the sign-in itself: what did not come from it is not known, and
// nobody types it.
const ownPortal = "portal"

// signedIn takes from a later sign-in what did not come with the first, and
// takes away what was typed in its place.
func (a *application) signedIn(claims map[string]any) {
	filled := map[string]bool{}
	for _, act := range a.service.Actions {
		for _, t := range act.Steps {
			for _, p := range t.Save {
				filled[p.Name] = true
			}
		}
	}
	each(a.service.screenElements(), func(e *Element) {
		if e.Claim == "" || !isEmpty(a.Claims[e.Claim]) {
			return
		}
		if v := claims[e.Claim]; !isEmpty(v) {
			if a.Claims == nil {
				a.Claims = map[string]any{}
			}
			a.Claims[e.Claim] = v
		} else if _, corrected := a.Changed[e.ID]; !corrected && !filled[e.ID] {
			delete(a.Values, e.ID)
		}
	})
}

// fillable are the fields that are the applicant's to fill in.
func (a *application) fillable() map[string]bool {
	may := map[string]bool{}
	each(a.service.screenElements(), func(e *Element) {
		_, claimed := a.Claims[e.Claim]
		may[e.ID] = e.isField() && !e.ReadOnly && e.Formula == "" && (e.Claim == "" || !claimed && a.Client != ownPortal)
	})
	return may
}

// stale are the fields that an action filled in, and the applicant could not,
// when what the action goes by is not what it was. Only actions that the
// applicant can set off again are looked at.
func (a *application) stale(values map[string]any, chosen []string) []string {
	s, changed := a.service, map[string]bool{"registrations": !slices.Equal(chosen, a.Chosen)}
	for _, all := range []map[string]any{values, a.Values} {
		for name := range all {
			changed[name] = !reflect.DeepEqual(values[name], a.Values[name])
		}
	}
	acts := map[string]*Action{}
	each(s.screenElements(), func(e *Element) {
		if act := s.action(e.Action); act != nil {
			acts[act.ID] = act
		}
	})
	may, fields, out := a.fillable(), s.fields(), []string{}
	for more := true; more; {
		more = false
		for name, f := range fields {
			from := []string{f.Formula}
			if _, there := a.Values[name]; !there {
				from = append(from, f.Default)
			}
			for _, col := range f.Elements {
				from = append(from, col.Formula, col.Default)
			}
			if !changed[name] && readAny(changed, from...) {
				changed[name], more = true, true
			}
		}
		for _, act := range acts {
			if !act.reads(s, changed) {
				continue
			}
			for _, t := range act.Steps {
				for _, p := range t.Save {
					if !may[p.Name] && !slices.Contains(out, p.Name) {
						out = append(out, p.Name)
						changed[p.Name], more = true, true
					}
				}
			}
		}
	}
	return out
}

// mostRows is how long a table can be. A form is judged at every change, and a
// column's formula may go over all rows for each of them.
const mostRows = 500

// notTooLong refuses a table that is too long, or gets longer when it was already.
func notTooLong(name string, v, was any) error {
	now, _ := v.([]any)
	had, _ := was.([]any)
	if len(now) > max(mostRows, len(had)) {
		return problem{Status: 400, Code: "TOO_MANY_ROWS", Message: name + " has at most " + strconv.Itoa(mostRows) + " rows"}
	}
	return nil
}

// fillIn takes the answers that were sent. Those that are not sent stay, and
// null takes one away. Only names that are the applicant's to fill in are
// looked at when strict; GovStack's API keeps others as they came.
func (a *application) fillIn(values map[string]any, strict bool) error {
	may := a.fillable()
	known := a.service.fields()
	for name, v := range values {
		if !may[name] {
			if strict || known[name] != nil {
				return invalid(name + " is not for the applicant to fill in")
			}
			if !identifier.MatchString(name) {
				return invalid(name + " is not a name")
			}
		}
		if known[name] != nil {
			if err := notTooLong(name, v, a.Values[name]); err != nil {
				return err
			}
		}
		if v == nil {
			delete(a.Values, name)
		} else {
			a.Values[name] = v
		}
	}
	return nil
}

// choose takes the registrations that were ticked.
func (a *application) choose(ids []string) error {
	for _, id := range ids {
		if a.service.registration(id) == nil {
			return invalid("the service has no registration " + id)
		}
	}
	a.Chosen = slices.Compact(slices.Sorted(slices.Values(ids)))
	return nil
}
