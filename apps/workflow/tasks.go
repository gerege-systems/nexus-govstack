package main

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// somebody is a person who was provisioned here, with their groups.
type somebody struct {
	id, name string
	groups   []string
}

// person is whoever the calling system says is there. That system answers for
// having the right one; the block knows what they may do.
func (g *workflow) person(r request) (somebody, error) {
	if r.by.person == "" {
		return somebody{}, invalid(headerPerson + " says which person this is for")
	}
	var p somebody
	err := g.DB().QueryRow(r.Context(), `SELECT p.id, p.user_name, coalesce(array_agg(g.name ORDER BY g.name) FILTER (WHERE g.id IS NOT NULL), '{}') FROM people p
		LEFT JOIN members m ON m.person_id = p.id LEFT JOIN groups g ON g.id = m.group_id WHERE lower(p.user_name) = lower($1) AND p.active GROUP BY p.id`, r.by.person).Scan(&p.id, &p.name, &p.groups)
	if errors.Is(err, pgx.ErrNoRows) {
		err = forbidden("nobody was provisioned here as " + r.by.person)
	}
	return p, err
}

type taskAnswer struct {
	ID        string     `json:"id"`
	Instance  string     `json:"instance"`
	Process   string     `json:"process"`
	Element   string     `json:"element"`
	Name      string     `json:"name"`
	Assignee  string     `json:"assignee"`
	Groups    []string   `json:"groups"`
	DueAt     *time.Time `json:"dueAt"`
	CreatedAt time.Time  `json:"createdAt"`
	ClosedAt  *time.Time `json:"closedAt"`
	ClosedBy  *string    `json:"closedBy"`
	Outcome   *string    `json:"outcome"`
}

type wholeTask struct {
	taskAnswer
	Fields []Field        `json:"fields"`
	Values map[string]any `json:"values"` // of the fields, as far as they are known
	Shows  map[string]any `json:"shows"`  // what the process gives to look at

	given string // who the process gave it to
}

const taskColumns = `SELECT t.id, t.instance_id, t.process_key, t.element, t.name, t.assignee, t.groups, t.due_at, t.created_at, t.closed_at, t.closed_by, t.outcome FROM tasks t JOIN instances i ON i.id = t.instance_id `

// theirs is whether a task is for a person: theirs, or their group's and
// nobody else's, or for anybody.
func theirs(t taskAnswer, p somebody) bool {
	if t.Assignee != "" {
		return strings.EqualFold(t.Assignee, p.name)
	}
	return len(t.Groups) == 0 || slices.ContainsFunc(t.Groups, func(name string) bool { return slices.Contains(p.groups, name) })
}

func (g *workflow) listTasks(r request) (any, error) {
	where, args := []string{"NOT i.suspended"}, []any{}
	if r.URL.Query().Get("closed") == "true" {
		where = append(where, "t.closed_at IS NOT NULL")
	} else {
		where = append(where, "t.closed_at IS NULL")
	}
	if key := r.URL.Query().Get("process"); key != "" {
		args = append(args, key)
		where = append(where, "t.process_key = $"+strconv.Itoa(len(args)))
	}
	if !r.admin {
		p, err := g.person(r)
		if err != nil {
			return nil, err
		}
		args = append(args, p.name, p.groups)
		a, b := "$"+strconv.Itoa(len(args)-1), "$"+strconv.Itoa(len(args))
		where = append(where, `(lower(t.assignee) = lower(`+a+`) OR t.assignee = '' AND (t.groups = '{}' OR t.groups && `+b+`))`)
	}
	rows, err := g.DB().Query(r.Context(), taskColumns+`WHERE `+strings.Join(where, " AND ")+` ORDER BY t.due_at NULLS LAST, t.created_at LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[taskAnswer])
	return map[string]any{"tasks": all}, err
}

// task is one that the caller may see, locked when lock is " FOR UPDATE OF t".
func (g *workflow) task(r request, db querier, lock string) (*wholeTask, error) {
	rows, err := db.Query(r.Context(), taskColumns+`WHERE t.id::text = $1`+lock, r.param("id"))
	if err != nil {
		return nil, err
	}
	a, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[taskAnswer])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("task")
	}
	if err != nil {
		return nil, err
	}
	if !r.admin {
		p, err := g.person(r)
		if err != nil {
			return nil, err
		}
		if !theirs(a, p) {
			return nil, missing("task")
		}
	}
	var data []byte
	if err := db.QueryRow(r.Context(), `SELECT data FROM tasks WHERE id = $1`, a.ID).Scan(&data); err != nil {
		return nil, err
	}
	var t taskJob
	if err := g.unseal(data, "task:"+a.ID, &t); err != nil {
		return nil, err
	}
	if t.Fields == nil {
		t.Fields = []Field{}
	}
	return &wholeTask{a, t.Fields, t.Values, t.Shows, t.Assignee}, nil
}

func (g *workflow) readTask(r request) (any, error) { return g.task(r, g.DB(), "") }

// claim takes a group's task for one person, or gives it back.
func (g *workflow) claim(take bool) handler {
	return func(r request) (any, error) {
		err := g.inTx(r.Context(), func(tx pgx.Tx) error {
			t, err := g.task(r, tx, " FOR UPDATE OF t")
			if err != nil {
				return err
			}
			if t.ClosedAt != nil {
				return errGone
			}
			assignee, action := t.given, "released"
			if take {
				p, err := g.person(r)
				if err != nil {
					return err
				}
				assignee, action = p.name, "claimed"
			} else if t.given != "" {
				return conflict("NOT_CLAIMED", "the process gave the task to one person")
			}
			if _, err := tx.Exec(r.Context(), `UPDATE tasks SET assignee = $2 WHERE id = $1`, t.ID, assignee); err != nil {
				return err
			}
			return g.note(r.Context(), tx, r.by, &t.Instance, t.Process, t.Element, action, map[string]any{"task": t.ID})
		})
		if err != nil {
			return nil, err
		}
		return g.readTask(r)
	}
}

func (g *workflow) completeTask(r request) (any, error) {
	var in struct {
		Values map[string]any `json:"values"`
	}
	if err := r.read(&in); err != nil {
		return nil, err
	}
	var t *wholeTask
	err := g.inTx(r.Context(), func(tx pgx.Tx) error {
		var err error
		if t, err = g.task(r, tx, ""); err != nil {
			return err
		}
		if t.ClosedAt != nil {
			return errGone
		}
		var suspended bool
		if err := tx.QueryRow(r.Context(), `SELECT suspended FROM instances WHERE id = $1`, t.Instance).Scan(&suspended); err != nil {
			return err
		}
		if suspended {
			return conflict("SUSPENDED", "the process is suspended")
		}
		values := map[string]any{}
		for name, v := range in.Values {
			if !slices.ContainsFunc(t.Fields, func(f Field) bool { return f.Name == name }) {
				return invalid(name + " is not a field of the task")
			}
			values[name] = v
		}
		for _, f := range t.Fields {
			if _, there := values[f.Name]; !there && t.Values[f.Name] != nil {
				values[f.Name] = t.Values[f.Name]
			}
		}
		if err := fill(t.Fields, values); err != nil {
			return err
		}
		by := r.by
		if by.person == "" {
			by.person = r.by.actor
		}
		_, err = g.move(r.Context(), tx, t.Instance, r.by, func(x *running) error {
			at := standing(x.st, t.ID)
			if at == nil {
				return errGone
			}
			tag, err := tx.Exec(r.Context(), `UPDATE tasks SET closed_at = now(), closed_by = $2, outcome = 'done' WHERE id = $1 AND closed_at IS NULL`, t.ID, by.person)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errGone
			}
			x.log(t.Element, "done", map[string]any{"task": t.ID})
			return x.answered(at, map[string]any{"form": values, "doneBy": by.person}, values)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return g.readTask(r)
}
