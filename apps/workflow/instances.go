package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// fill checks values against the fields that ask for them. More values than the
// fields name are left for the process to use or not.
func fill(fields []Field, values map[string]any) error {
	for _, f := range fields {
		v, there := values[f.Name]
		if !there || v == nil || v == "" {
			if f.Required {
				return invalid(f.Name + " is required")
			}
			continue
		}
		text, isText := v.(string)
		ok := false
		switch f.Type {
		case "text":
			ok = isText
		case "number":
			if isText { // as GovStack's properties are
				if n, err := strconv.ParseFloat(text, 64); err == nil {
					values[f.Name], v = n, n
				}
			}
			_, ok = v.(float64)
		case "yes-no":
			if isText && (text == "true" || text == "false") {
				values[f.Name], v = text == "true", text == "true"
			}
			_, ok = v.(bool)
		case "date":
			_, err := time.Parse("2006-01-02", text)
			ok = err == nil
		case "choice":
			ok = slices.Contains(f.Options, text)
		}
		if !ok {
			return invalid(f.Name + " is not a " + f.Type)
		}
	}
	return nil
}

// instanceAnswer is GovStack's, with what its other answers call the same.
type instanceAnswer struct {
	ID             string     `json:"id"`
	ProcessRef     string     `json:"processRef"`
	Process        string     `json:"process"`
	Version        int        `json:"version"`
	InitTime       time.Time  `json:"initTime"`
	LastChangeTime time.Time  `json:"lastChangeTime"`
	EndTime        *time.Time `json:"endTime"`
	State          string     `json:"state"`
	Suspended      bool       `json:"suspended"`
	Ended          bool       `json:"ended"`
	Error          string     `json:"error,omitempty"`
	Values         any        `json:"values,omitempty"`

	by string // the system that started it
}

const instanceColumns = `SELECT i.id, i.version_id, i.process_key, v.version, i.created_at, i.changed_at, i.ended_at, i.state, i.suspended, i.error, i.started_by FROM instances i JOIN versions v ON v.id = i.version_id `

func scanInstance(row pgx.CollectableRow) (instanceAnswer, error) {
	var a instanceAnswer
	err := row.Scan(&a.ID, &a.ProcessRef, &a.Process, &a.Version, &a.InitTime, &a.LastChangeTime, &a.EndTime, &a.State, &a.Suspended, &a.Error, &a.by)
	a.Ended = a.EndTime != nil
	if a.Suspended && !a.Ended {
		a.State = "suspended"
	}
	return a, err
}

func (g *workflow) oneInstance(r request, id string) (instanceAnswer, error) {
	rows, err := g.DB().Query(r.Context(), instanceColumns+`WHERE i.id::text = $1`, id)
	if err != nil {
		return instanceAnswer{}, err
	}
	a, err := pgx.CollectExactlyOneRow(rows, scanInstance)
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("instance")
	}
	return a, err
}

// readInstance tells what went wrong only to whoever started the instance: an
// error may have a value in it.
func (g *workflow) readInstance(r request) (any, error) {
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if a.by != r.By.Actor && !r.Admin {
		a.Error = ""
	}
	return a, err
}

// listInstances answers the newest first. GovStack's list is all there is of
// one process or of every one, so there is a most, and before goes on from it.
func (g *workflow) listInstances(r request) (any, error) {
	all, _, err := g.findInstances(r, 1000)
	for i := range all {
		all[i].Error = ""
	}
	return all, err
}

func (g *workflow) findInstances(r request, most int) ([]instanceAnswer, int, error) {
	q := r.URL.Query()
	where, args := []string{"true"}, []any{}
	add := func(sql string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(sql, len(args)))
	}
	if ref := q.Get("processId"); ref != "" {
		if _, err := uuid.Parse(ref); err == nil {
			add("i.version_id = $%d", ref)
		} else {
			add("i.process_key = $%d", ref)
		}
	}
	switch s := q.Get("state"); s {
	case "":
	case "suspended":
		where = append(where, "i.suspended AND i.ended_at IS NULL")
	case stateRunning, stateFailed, stateCompleted, stateStopped:
		add("i.state = $%d AND NOT i.suspended", s)
	default:
		return nil, 0, invalid("state is running, suspended, failed, completed or stopped")
	}
	if text := q.Get("before"); text != "" {
		at, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return nil, 0, invalid("before is the initTime of an instance")
		}
		add("i.created_at < $%d", at)
	}
	limit := most
	if text := q.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 || n > most {
			return nil, 0, invalid(fmt.Sprintf("limit is 1 to %d", most))
		}
		limit = n
	}
	var count int
	if err := g.DB().QueryRow(r.Context(), `SELECT count(*) FROM instances i WHERE `+strings.Join(where, " AND "), args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := g.DB().Query(r.Context(), instanceColumns+`WHERE `+strings.Join(where, " AND ")+` ORDER BY i.created_at DESC, i.id LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, 0, err
	}
	all, err := pgx.CollectRows(rows, scanInstance)
	return all, count, err
}

type payload struct {
	StartedBy string         `json:"processStartedBy"`
	Listed    []property     `json:"InstanceValues"`
	Values    map[string]any `json:"values"`
}

const maxWait = 50 // the server gives up an answer after a minute

// startProcess answers 201 as soon as the instance is there. With ?wait=30 it
// answers 200 when the instance has ended, or 202 when it has not by then.
func (g *workflow) startProcess(r request) (any, error) {
	v, err := g.published(r, r.Param("processId"))
	if err != nil {
		return nil, err
	}
	var in payload
	if err := r.ReadLoose(&in); err != nil {
		return nil, err
	}
	wait := 0
	if text := r.URL.Query().Get("wait"); text != "" {
		if wait, err = strconv.Atoi(text); err != nil || wait < 1 || wait > maxWait {
			return nil, invalid("wait is 1 to 50 seconds")
		}
	}
	by := r.By
	if by.Person == "" {
		by.Person = strings.TrimSpace(in.StartedBy)
	}
	// An administrator at the block's own page is signed in, and is that person.
	if by.Person == "" && r.Admin {
		by.Person = by.Actor
	}
	if by.Person == "" || len(by.Person) > 200 {
		return nil, invalid("processStartedBy says who starts the process")
	}
	r.By = by
	if err := g.mayStart(r, v.Process); err != nil {
		return nil, err
	}
	from := v.Model.plainStart("")
	if from == nil {
		return nil, conflict("NO_START", "the process begins only with a message or at a time")
	}
	values := in.Values
	if values == nil {
		values = map[string]any{}
	}
	for _, p := range in.Listed {
		values[p.Code] = p.Value
	}
	for name := range values {
		if !valueName.MatchString(name) {
			return nil, invalid(name + " is not a name for a value")
		}
	}
	if err := fill(from.Fields, values); err != nil {
		return nil, err
	}
	// A caller that did not hear the answer asks again with the same key, and
	// gets the instance that it started.
	id := uuid.New()
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		id = uuid.NewSHA1(uuid.Nil, g.Fingerprint([]byte("start\x00"+by.Actor+"\x00"+v.Process+"\x00"+key)))
	}
	var i *instance
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		i, err = g.start(r.Context(), tx, starting{ID: id.String(), Version: v, Node: from, Values: values, By: by})
		return err
	}); err != nil && !errors.Is(err, errGone) {
		return nil, err
	}
	if wait == 0 {
		a, err := g.oneInstance(r, i.ID)
		return created(a), err
	}
	for end := time.Now().Add(time.Duration(wait) * time.Second); ; {
		a, err := g.oneInstance(r, i.ID)
		if err != nil {
			return nil, err
		}
		if a.Ended {
			a.Values, err = g.valuesOf(r, i.ID)
			return a, err
		}
		if time.Now().After(end) || a.State == stateFailed {
			return accepted(a), nil
		}
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// mayStart holds a person to the groups of whoever may start the process. A
// system that names nobody answers for that itself.
func (g *workflow) mayStart(r request, process string) error {
	var starters []string
	if err := g.DB().QueryRow(r.Context(), `SELECT starters FROM processes WHERE key = $1`, process).Scan(&starters); err != nil {
		return err
	}
	if len(starters) == 0 || r.Admin {
		return nil
	}
	p, err := g.Person(r, g.DB())
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(p.Groups, func(name string) bool { return slices.Contains(starters, name) }) {
		return forbidden(p.UserName + " is in no group that may start this process")
	}
	return nil
}

func (g *workflow) valuesOf(r request, id string) (map[string]any, error) {
	var data []byte
	if err := g.DB().QueryRow(r.Context(), `SELECT data FROM instances WHERE id = $1`, id).Scan(&data); err != nil {
		return nil, err
	}
	st, err := g.openState(id, data)
	if err != nil {
		return nil, err
	}
	return st.Scopes[root].Vars, nil
}

// instanceValues are for whoever started the instance.
func (g *workflow) instanceValues(r request) (any, error) {
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if err != nil {
		return nil, err
	}
	if a.by != r.By.Actor && !r.Admin {
		return nil, forbidden("only the system that started the instance sees its values")
	}
	values, err := g.valuesOf(r, a.ID)
	return map[string]any{"values": values}, err
}

func (g *workflow) stopInstance(r request) (any, error) {
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if err != nil {
		return nil, err
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error { return g.halt(r.Context(), tx, a.ID, r.By) }); err != nil {
		return nil, err
	}
	a, err = g.oneInstance(r, a.ID)
	if a.by != r.By.Actor && !r.Admin { // as in readInstance
		a.Error = ""
	}
	return created(a), err
}

func (g *workflow) manageInstances(r request) (any, error) {
	all, count, err := g.findInstances(r, 200)
	return map[string]any{"count": count, "instances": all}, err
}

// inspect is everything about an instance, for whoever looks after it.
func (g *workflow) inspect(r request) (any, error) {
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if err != nil {
		return nil, err
	}
	var data []byte
	var parent *string
	var startedAs string
	if err := g.DB().QueryRow(r.Context(), `SELECT data, parent_id, started_as FROM instances WHERE id = $1`, a.ID).Scan(&data, &parent, &startedAs); err != nil {
		return nil, err
	}
	st, err := g.openState(a.ID, data)
	if err != nil {
		return nil, err
	}
	v, err := g.version(r.Context(), g.DB(), a.ProcessRef)
	if err != nil {
		return nil, err
	}
	type place struct {
		Token   string     `json:"token"`
		Element string     `json:"element"`
		For     string     `json:"for"`
		Error   string     `json:"error,omitempty"`
		Due     *time.Time `json:"due,omitempty"`
		Waits   []string   `json:"waits,omitempty"`
	}
	places := []place{}
	for _, t := range st.Tokens {
		p := place{Token: t.ID, Element: t.Node, For: t.For, Error: t.Error}
		for _, w := range st.Waits {
			if w.Token != t.ID {
				continue
			}
			if w.Kind == kindTimer && (p.Due == nil || w.Due.Before(*p.Due)) {
				p.Due = &w.Due
			}
			p.Waits = append(p.Waits, strings.TrimSpace(w.Kind+" "+w.Name))
		}
		places = append(places, p)
	}
	lines, err := g.lines(r, `instance_id = $1 ORDER BY id LIMIT 2000`, a.ID)
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), instanceColumns+`WHERE i.parent_id = $1 ORDER BY i.created_at LIMIT 200`, a.ID)
	if err != nil {
		return nil, err
	}
	children, err := pgx.CollectRows(rows, scanInstance)
	if err != nil {
		return nil, err
	}
	// That the values were looked at is in the log as well.
	if err := g.note(r.Context(), g.DB(), r.By, &a.ID, a.Process, "", "looked at", nil); err != nil {
		return nil, err
	}
	a.Values = st.Scopes[root].Vars
	return map[string]any{"instance": a, "parent": parent, "startedBy": a.by, "startedAs": startedAs, "model": v.Model, "places": places, "log": lines, "children": children}, nil
}

type line struct {
	ID          int64          `json:"id"`
	At          time.Time      `json:"at"`
	Instance    *string        `json:"instance"`
	Process     string         `json:"process"`
	Element     string         `json:"element"`
	Action      string         `json:"action"`
	Actor       string         `json:"actor"`
	Person      string         `json:"person"`
	Affiliation string         `json:"affiliation"`
	Detail      map[string]any `json:"detail"`
}

func (g *workflow) lines(r request, where string, args ...any) ([]line, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT id, at, instance_id, process_key, element, action, actor, person, affiliation, detail FROM log WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[line])
}

func (g *workflow) readLog(r request) (any, error) {
	q := r.URL.Query()
	where, args := []string{"true"}, []any{}
	for name, column := range map[string]string{"process": "process_key", "instance": "instance_id::text", "action": "action", "actor": "actor", "person": "person"} {
		if v := q.Get(name); v != "" {
			args = append(args, v)
			where = append(where, fmt.Sprintf("%s = $%d", column, len(args)))
		}
	}
	if text := q.Get("before"); text != "" {
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, invalid("before is the id of a line")
		}
		args = append(args, id)
		where = append(where, fmt.Sprintf("id < $%d", len(args)))
	}
	all, err := g.lines(r, strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT 100`, args...)
	return map[string]any{"log": all}, err
}

func (g *workflow) suspend(on bool) handler {
	return func(r request) (any, error) {
		a, err := g.oneInstance(r, r.Param("instanceId"))
		if err != nil {
			return nil, err
		}
		if a.Ended {
			return nil, errGone
		}
		action := "resumed"
		if on {
			action = "suspended"
		}
		err = g.InTx(r.Context(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), `UPDATE instances SET suspended = $2, changed_at = now() WHERE id = $1 AND ended_at IS NULL`, a.ID, on); err != nil {
				return err
			}
			return g.note(r.Context(), tx, r.By, &a.ID, a.Process, "", action, nil)
		})
		if err != nil {
			return nil, err
		}
		return g.oneInstance(r, a.ID)
	}
}

// retry tries again what went wrong. With skip the element is left as if it had
// been done.
func (g *workflow) retry(r request) (any, error) {
	var in struct {
		Token string `json:"token"` // of one place; every one that is stuck, when it is left out
		Skip  bool   `json:"skip"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if err != nil {
		return nil, err
	}
	err = g.InTx(r.Context(), func(tx pgx.Tx) error {
		_, err := g.move(r.Context(), tx, a.ID, r.By, func(x *running) error {
			found := false
			for _, t := range slices.Clone(x.st.Tokens) {
				if t.For != forRepair || in.Token != "" && in.Token != t.ID {
					continue
				}
				found = true
				if !in.Skip {
					x.log(t.Node, "retried", nil)
					x.again(t)
					continue
				}
				x.log(t.Node, "skipped", nil)
				n := x.m.byID[t.Node]
				if n.Type == "endEvent" {
					if err := x.consume(t); err != nil {
						return err
					}
				} else if err := x.leave(t); err != nil {
					return err
				}
			}
			if !found {
				return conflict("NOT_STUCK", "nothing in the instance is stuck")
			}
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return g.oneInstance(r, a.ID)
}

// changeValues lets whoever looks after an instance put right what made it fail.
func (g *workflow) changeValues(r request) (any, error) {
	var in struct {
		Values map[string]any `json:"values"` // null takes one away
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	names := []string{}
	for name := range in.Values {
		if !valueName.MatchString(name) {
			return nil, invalid(name + " is not a name for a value")
		}
		names = append(names, name)
	}
	slices.Sort(names)
	a, err := g.oneInstance(r, r.Param("instanceId"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"changed": names}, g.InTx(r.Context(), func(tx pgx.Tx) error {
		_, err := g.move(r.Context(), tx, a.ID, r.By, func(x *running) error {
			x.st.changed = true
			for _, w := range x.st.Waits {
				w.Over = false // it may be what made a condition go past a limit
			}
			for name, v := range in.Values {
				if v == nil {
					delete(x.st.Scopes[root].Vars, name)
				} else {
					x.st.Scopes[root].Vars[name] = v
				}
			}
			x.log("", "values changed", map[string]any{"names": names})
			return nil
		})
		return err
	})
}

func (g *workflow) receiveMessage(r request) (any, error) {
	var in struct {
		Name   string         `json:"name"`
		Key    string         `json:"key"`
		Values map[string]any `json:"values"`
		Keep   int            `json:"keepSeconds"` // for a process that does not wait for it yet
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	if in.Name == "" || in.Keep < 0 || time.Duration(in.Keep)*time.Second > kept {
		return nil, invalid("a message has a name, and is kept for at most 604800 seconds")
	}
	if in.Values == nil {
		in.Values = map[string]any{}
	}
	took, err := g.deliver(r.Context(), messageJob{Name: in.Name, Key: in.Key, Values: in.Values}, r.By, time.Duration(in.Keep)*time.Second, func(pgx.Tx) error { return nil })
	if err != nil {
		return nil, err
	}
	if took == "" && in.Keep == 0 {
		return nil, problem{Status: http.StatusNotFound, Code: "NOT_AWAITED", Message: "no process waits for this message"}
	}
	return accepted(map[string]any{"instance": took, "kept": took == ""}), nil
}

func (g *workflow) receiveSignal(r request) (any, error) {
	var in struct {
		Name   string         `json:"name"`
		Values map[string]any `json:"values"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, invalid("a signal has a name")
	}
	if in.Values == nil {
		in.Values = map[string]any{}
	}
	n, err := g.signal(r.Context(), signalJob{Name: in.Name, Values: in.Values}, r.By, func(pgx.Tx) error { return nil })
	return accepted(map[string]any{"instances": n}), err
}

// overview is how everything is doing.
func (g *workflow) overview(r request) (any, error) {
	type day struct {
		Day       string `json:"day"`
		Started   int    `json:"started"`
		Completed int    `json:"completed"`
		Failed    int    `json:"failed"`
	}
	var o struct {
		Running    int    `json:"running"`
		Suspended  int    `json:"suspended"`
		Failed     int    `json:"failed"`
		Completed  int    `json:"completed"`
		Stopped    int    `json:"stopped"`
		OpenTasks  int    `json:"openTasks"`
		LateTasks  int    `json:"lateTasks"`
		Jobs       int    `json:"jobs"`
		LateJobs   int    `json:"lateJobs"` // that should have been done five minutes ago
		LateTimers int    `json:"lateTimers"`
		Triggers   int    `json:"failedTriggers"`
		Healthy    bool   `json:"healthy"`
		Days       []day  `json:"days"`
		Processes  []tops `json:"processes"`
	}
	err := g.DB().QueryRow(r.Context(), `SELECT
		(SELECT count(*) FROM instances WHERE state = 'running' AND NOT suspended), (SELECT count(*) FROM instances WHERE suspended AND ended_at IS NULL),
		(SELECT count(*) FROM instances WHERE state = 'failed' AND NOT suspended), (SELECT count(*) FROM instances WHERE state = 'completed'), (SELECT count(*) FROM instances WHERE state = 'stopped'),
		(SELECT count(*) FROM tasks WHERE closed_at IS NULL), (SELECT count(*) FROM tasks WHERE closed_at IS NULL AND due_at < now()),
		(SELECT count(*) FROM jobs), (SELECT count(*) FROM jobs j LEFT JOIN instances i ON i.id = j.instance_id WHERE j.due_at < now() - interval '5 minutes' AND i.suspended IS NOT true),
		(SELECT count(*) FROM waits w JOIN instances i ON i.id = w.instance_id WHERE w.due_at < now() - interval '5 minutes' AND NOT i.suspended),
		(SELECT count(*) FROM triggers WHERE enabled AND last_error <> '')`).
		Scan(&o.Running, &o.Suspended, &o.Failed, &o.Completed, &o.Stopped, &o.OpenTasks, &o.LateTasks, &o.Jobs, &o.LateJobs, &o.LateTimers, &o.Triggers)
	if err != nil {
		return nil, err
	}
	o.Healthy = o.LateJobs == 0 && o.LateTimers == 0
	rows, err := g.DB().Query(r.Context(), `SELECT to_char(d, 'YYYY-MM-DD'), (SELECT count(*) FROM instances WHERE created_at >= d AND created_at < d + interval '1 day'),
		(SELECT count(*) FROM instances WHERE state = 'completed' AND ended_at >= d AND ended_at < d + interval '1 day'),
		(SELECT count(*) FROM instances WHERE state = 'failed' AND changed_at >= d AND changed_at < d + interval '1 day')
		FROM generate_series(date_trunc('day', now()) - interval '13 days', date_trunc('day', now()), interval '1 day') d ORDER BY d`)
	if err != nil {
		return nil, err
	}
	if o.Days, err = pgx.CollectRows(rows, pgx.RowToStructByPos[day]); err != nil {
		return nil, err
	}
	rows, err = g.DB().Query(r.Context(), `SELECT p.key, p.name, count(i.id), count(i.id) FILTER (WHERE i.ended_at IS NULL), count(i.id) FILTER (WHERE i.state = 'failed'),
		coalesce(avg(extract(epoch FROM i.ended_at - i.created_at)) FILTER (WHERE i.state = 'completed'), 0)::float8
		FROM processes p LEFT JOIN instances i ON i.process_key = p.key GROUP BY p.key, p.name ORDER BY count(i.id) DESC, p.key LIMIT 50`)
	if err != nil {
		return nil, err
	}
	o.Processes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[tops])
	return o, err
}

type tops struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	All     int     `json:"all"`
	Open    int     `json:"open"`
	Failed  int     `json:"failed"`
	Seconds float64 `json:"averageSeconds"` // of those that were completed
}
