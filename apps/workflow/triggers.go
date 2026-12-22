package main

import (
	"context"
	"errors"
	"slices"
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
func (g *workflow) changeTrigger(r request) (any, error) { return g.saveTrigger(r, r.Param("id")) }

func (g *workflow) saveTrigger(r request, id string) (any, error) {
	var in triggerIn
	if err := r.Read(&in); err != nil {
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
	err := g.InTx(r.Context(), func(tx pgx.Tx) error {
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
		tag, err := tx.Exec(r.Context(), sql, id, in.Process, kind, name, spec, enabled, next, r.By.Actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("trigger that was not made by a diagram")
		}
		return g.note(r.Context(), tx, r.By, nil, in.Process, "", "trigger.saved", map[string]any{"trigger": id, "kind": kind, "enabled": enabled})
	})
	if err != nil {
		return nil, err
	}
	if create {
		return created(map[string]any{"id": id, "nextAt": next}), nil
	}
	return map[string]any{"id": id, "nextAt": next}, nil
}

func (g *workflow) deleteTrigger(r request) (any, error) {
	return gone(), g.InTx(r.Context(), func(tx pgx.Tx) error {
		var process string
		err := tx.QueryRow(r.Context(), `DELETE FROM triggers WHERE id::text = $1 AND element IS NULL RETURNING process_key`, r.Param("id")).Scan(&process)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("trigger that was not made by a diagram")
		}
		if err != nil {
			return err
		}
		return g.note(r.Context(), tx, r.By, nil, process, "", "trigger.deleted", map[string]any{"trigger": r.Param("id")})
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
