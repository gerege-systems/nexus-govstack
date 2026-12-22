package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// triggerSpec is when or after what a process starts by itself.
type triggerSpec struct {
	At     string  `json:"at,omitempty"`
	Every  string  `json:"every,omitempty"`
	Left   int     `json:"left,omitempty"` // how often it still does; -1 and 0 are without end
	On     string  `json:"on,omitempty"`   // completed, failed or both
	Values []Value `json:"values,omitempty"`
}

// first is when a timer is due for the first time.
func (s triggerSpec) first(now time.Time) (time.Time, int, error) {
	if s.Every != "" {
		return cycle(s.Every, now, -1)
	}
	at, err := moment(s.At, now)
	return at, 0, err
}

type trigger struct {
	ID        string     `json:"id"`
	Process   string     `json:"process"`
	Kind      string     `json:"kind"`
	Element   *string    `json:"element"` // of the diagram that it comes from
	Name      string     `json:"name"`
	Enabled   bool       `json:"enabled"`
	At        string     `json:"at"`
	Every     string     `json:"every"`
	On        string     `json:"on"`
	Values    []Value    `json:"values"`
	NextAt    *time.Time `json:"nextAt"`
	LastAt    *time.Time `json:"lastAt"`
	LastError string     `json:"lastError"`
	CreatedBy string     `json:"createdBy"`
}

func (g *workflow) listTriggers(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT id, process_key, kind, element, name, enabled, spec, next_at, last_at, last_error, created_by FROM triggers ORDER BY process_key, created_at`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (trigger, error) {
		var t trigger
		var s triggerSpec
		err := row.Scan(&t.ID, &t.Process, &t.Kind, &t.Element, &t.Name, &t.Enabled, &s, &t.NextAt, &t.LastAt, &t.LastError, &t.CreatedBy)
		t.At, t.Every, t.On, t.Values = s.At, s.Every, s.On, s.Values
		if t.Values == nil {
			t.Values = []Value{}
		}
		return t, err
	})
	return map[string]any{"triggers": all}, err
}

type triggerIn struct {
	Process string  `json:"process"`
	Enabled *bool   `json:"enabled"`
	At      string  `json:"at"`
	Every   string  `json:"every"`
	After   string  `json:"after"` // another process
	On      string  `json:"on"`
	Values  []Value `json:"values"`
}

func (g *workflow) addTrigger(r request) (any, error)    { return g.saveTrigger(r, "") }
func (g *workflow) changeTrigger(r request) (any, error) { return g.saveTrigger(r, r.param("id")) }

func (g *workflow) saveTrigger(r request, id string) (any, error) {
	var in triggerIn
	if err := r.read(&in); err != nil {
		return nil, err
	}
	spec := triggerSpec{At: in.At, Every: in.Every, On: in.On, Values: in.Values}
	kind, name := kindTimer, ""
	var next *time.Time
	given := 0
	for _, text := range []string{in.At, in.Every, in.After} {
		if text != "" {
			given++
		}
	}
	switch {
	case given != 1:
		return nil, invalid("a trigger has one of at, every and after")
	case in.After != "":
		kind, name = "after", in.After
		if !slices.Contains([]string{stateCompleted, stateFailed, "both"}, in.On) {
			return nil, invalid("on is completed, failed or both")
		}
	default:
		if in.On != "" {
			return nil, invalid("on is for a trigger that comes after another process")
		}
		at, left, err := spec.first(time.Now())
		if err != nil {
			return nil, invalid(err.Error())
		}
		if at.Before(time.Now()) {
			return nil, invalid("the moment is over")
		}
		next, spec.Left = &at, left
	}
	for _, v := range in.Values {
		if !valueName.MatchString(v.Name) {
			return nil, invalid(v.Name + " is not a name for a value")
		}
		if err := compiles(v.Value); err != nil {
			return nil, invalid(v.Name + ": " + err.Error())
		}
	}
	enabled := in.Enabled == nil || *in.Enabled
	create := id == ""
	if create {
		id = uuid.NewString()
	} else if _, err := uuid.Parse(id); err != nil {
		return nil, missing("trigger")
	}
	err := g.inTx(r.Context(), func(tx pgx.Tx) error {
		for _, key := range []string{in.Process, name} {
			var there bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM processes WHERE key = $1)`, key).Scan(&there); err != nil {
				return err
			}
			if !there && key != "" {
				return invalid("there is no process " + key)
			}
		}
		sql := `UPDATE triggers SET process_key = $2, kind = $3, name = $4, spec = $5, enabled = $6, next_at = $7, last_error = '' WHERE id = $1 AND element IS NULL AND $8 <> ''`
		if create {
			sql = `INSERT INTO triggers (id, process_key, kind, name, spec, enabled, next_at, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
		}
		tag, err := tx.Exec(r.Context(), sql, id, in.Process, kind, name, spec, enabled, next, r.by.actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("trigger that was not made by a diagram")
		}
		return g.note(r.Context(), tx, r.by, nil, in.Process, "", "trigger.saved", map[string]any{"trigger": id, "kind": kind, "enabled": enabled})
	})
	if err != nil {
		return nil, err
	}
	if create {
		return status{http.StatusCreated, map[string]any{"id": id, "nextAt": next}}, nil
	}
	return map[string]any{"id": id, "nextAt": next}, nil
}

func (g *workflow) deleteTrigger(r request) (any, error) {
	return status{code: http.StatusNoContent}, g.inTx(r.Context(), func(tx pgx.Tx) error {
		var process string
		err := tx.QueryRow(r.Context(), `DELETE FROM triggers WHERE id::text = $1 AND element IS NULL RETURNING process_key`, r.param("id")).Scan(&process)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("trigger that was not made by a diagram")
		}
		if err != nil {
			return err
		}
		return g.note(r.Context(), tx, r.by, nil, process, "", "trigger.deleted", map[string]any{"trigger": r.param("id")})
	})
}

// renew sets the next time of what a process missed while it was off: that is
// not caught up with.
func (g *workflow) renew(ctx context.Context, tx pgx.Tx, process string) error {
	rows, err := tx.Query(ctx, `SELECT id, spec FROM triggers WHERE process_key = $1 AND kind = 'timer' AND next_at < now() AND spec->>'every' <> ''`, process)
	if err != nil {
		return err
	}
	type late struct {
		ID   string
		Spec triggerSpec
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[late])
	if err != nil {
		return err
	}
	for _, l := range all {
		next, _, err := cycle(l.Spec.Every, time.Now(), 1)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE triggers SET next_at = $2 WHERE id = $1`, l.ID, next); err != nil {
			return err
		}
	}
	return nil
}

// connection is another system that processes may call. Its headers have the
// keys, and are shown to nobody.
type connection struct {
	Name, URL string
	Headers   map[string]string
}

func (g *workflow) connection(ctx context.Context, name string) (*connection, error) {
	c := connection{Name: name}
	var sealed []byte
	err := g.DB().QueryRow(ctx, `SELECT url, headers FROM connections WHERE name = $1`, name).Scan(&c.URL, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, g.unseal(sealed, "connection:"+name, &c.Headers)
}

func (g *workflow) listConnections(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT name, description, url, headers, changed_by, changed_at FROM connections ORDER BY name`)
	if err != nil {
		return nil, err
	}
	type answer struct {
		Name        string    `json:"name"`
		Description string    `json:"description"`
		URL         string    `json:"url"`
		Headers     []string  `json:"headers"` // only their names
		ChangedBy   string    `json:"changedBy"`
		ChangedAt   time.Time `json:"changedAt"`
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (answer, error) {
		a := answer{Headers: []string{}}
		var sealed []byte
		if err := row.Scan(&a.Name, &a.Description, &a.URL, &sealed, &a.ChangedBy, &a.ChangedAt); err != nil {
			return a, err
		}
		headers := map[string]string{}
		err := g.unseal(sealed, "connection:"+a.Name, &headers)
		for name := range headers {
			a.Headers = append(a.Headers, name)
		}
		slices.Sort(a.Headers)
		return a, err
	})
	return map[string]any{"connections": all}, err
}

// forTests reports whether plain HTTP will do. Unset means production.
func forTests() bool {
	e := os.Getenv("ENVIRONMENT")
	return e == "test" || e == "development"
}

func (g *workflow) saveConnection(r request) (any, error) {
	name := r.param("name")
	var in struct {
		Description string            `json:"description"`
		URL         string            `json:"url"`
		Headers     map[string]string `json:"headers"` // those from before stay, when it is left out
	}
	if err := r.read(&in); err != nil {
		return nil, err
	}
	u, err := url.Parse(in.URL)
	switch {
	case !processKey.MatchString(name):
		return nil, invalid("the name is Latin letters, digits, dots, hyphens and underscores")
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && (u.Scheme != "http" || !forTests()):
		return nil, invalid("url is an https address, without a user or a query")
	case len(in.Headers) > 30:
		return nil, invalid("there are at most 30 headers")
	}
	for h, v := range in.Headers {
		if !headerName.MatchString(h) || len(v) > 8000 || strings.ContainsAny(v, "\r\n\x00") {
			return nil, invalid(h + " is not a header, or its value is not valid")
		}
	}
	err = g.inTx(r.Context(), func(tx pgx.Tx) error {
		sealed := g.Seal([]byte(`{}`), "connection:"+name)
		if in.Headers != nil {
			sealed = g.Seal(encode(in.Headers), "connection:"+name)
		}
		var old string
		err := tx.QueryRow(r.Context(), `SELECT url FROM connections WHERE name = $1 FOR UPDATE`, name).Scan(&old)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Keys go to the address that they were given for.
		if err == nil && in.Headers == nil {
			if o, _ := url.Parse(old); o == nil || o.Host != u.Host {
				return invalid("the address is of another system: give its headers too")
			}
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO connections (name, description, url, headers, changed_by) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (name) DO UPDATE SET description = $2, url = $3, headers = CASE WHEN $6 THEN $4 ELSE connections.headers END, changed_by = $5, changed_at = now()`,
			name, in.Description, strings.TrimRight(in.URL, "/"), sealed, r.by.actor, in.Headers != nil); err != nil {
			return err
		}
		return g.note(r.Context(), tx, r.by, nil, "", "", "connection.saved", map[string]any{"connection": name})
	})
	return map[string]any{"name": name}, err
}

func (g *workflow) deleteConnection(r request) (any, error) {
	return status{code: http.StatusNoContent}, g.inTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM connections WHERE name = $1`, r.param("name"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("connection")
		}
		return g.note(r.Context(), tx, r.by, nil, "", "", "connection.deleted", map[string]any{"connection": r.param("name")})
	})
}
