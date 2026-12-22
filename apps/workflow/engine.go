package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	stateRunning   = "running"
	stateFailed    = "failed"
	stateCompleted = "completed"
	stateStopped   = "stopped"

	maxData  = 4 << 20
	maxDepth = 50
	// kept is how long a message from one process waits for another to want it.
	kept  = 7 * 24 * time.Hour
	lease = 2 * time.Minute // longer than any call may take
)

// The jobs: what is done to other systems, or to other instances.
type (
	callJob struct {
		Connection string            `json:"connection"`
		Method     string            `json:"method"`
		Path       string            `json:"path"`
		Headers    map[string]string `json:"headers,omitempty"`
		Body       any               `json:"body,omitempty"`
		HasBody    bool              `json:"hasBody,omitempty"`
		Retries    int               `json:"retries"`
		Timeout    int               `json:"timeout"`
	}
	messageJob struct {
		Name   string         `json:"name"`
		Key    string         `json:"key"`
		Values map[string]any `json:"values"`
	}
	signalJob struct {
		Name   string         `json:"name"`
		Values map[string]any `json:"values"`
	}
	// startJob begins a process: for a call activity, or after another process.
	startJob struct {
		Process string         `json:"process"`
		Values  map[string]any `json:"values"`
		Parent  string         `json:"parent,omitempty"`
		Depth   int            `json:"depth"`
		Reason  string         `json:"reason,omitempty"`
	}
	// returnJob tells the instance that called a process how that ended.
	returnJob struct {
		Work   string         `json:"work"`
		Values map[string]any `json:"values,omitempty"`
		Code   string         `json:"code,omitempty"`
		Error  string         `json:"error,omitempty"`
	}
	stopJob struct{}
	taskJob struct {
		Name     string         `json:"name"`
		Assignee string         `json:"assignee"`
		Groups   []string       `json:"groups"`
		Due      *time.Time     `json:"due"`
		Fields   []Field        `json:"fields"`
		Values   map[string]any `json:"values"`
		Shows    map[string]any `json:"shows"`
	}
)

func jobKind(job any) string {
	switch job.(type) {
	case callJob:
		return "call"
	case messageJob:
		return "message"
	case signalJob:
		return "signal"
	case startJob:
		return "start"
	case returnJob:
		return "return"
	case stopJob:
		return "stop"
	}
	panic("no such job")
}

// who does something: a system by its key, the person there and where they are
// from, or the engine itself.
type who struct{ actor, person, affiliation string }

var engine = who{actor: "engine"}

func (g *workflow) note(ctx context.Context, db execer, by who, instance *string, process, element, action string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := db.Exec(ctx, `INSERT INTO log (instance_id, process_key, element, action, actor, person, affiliation, detail) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		instance, process, element, action, by.actor, by.person, by.affiliation, detail)
	return err
}

type version struct {
	ID      string
	Process string
	Version int
	Model   *Model
}

// models are published versions, which do not change.
type models struct {
	sync.Mutex
	all map[string]*version
}

func (g *workflow) version(ctx context.Context, db querier, id string) (*version, error) {
	g.models.Lock()
	v := g.models.all[id]
	g.models.Unlock()
	if v != nil {
		return v, nil
	}
	v = &version{Model: &Model{}}
	if err := db.QueryRow(ctx, `SELECT id, process_key, version, model FROM versions WHERE id = $1`, id).Scan(&v.ID, &v.Process, &v.Version, v.Model); err != nil {
		return nil, err
	}
	v.Model.index()
	g.models.Lock()
	defer g.models.Unlock()
	if len(g.models.all) > 500 {
		clear(g.models.all)
	}
	g.models.all[id] = v
	return v, nil
}

type instance struct {
	ID, Process   string
	Version       *version
	Parent, Token *string
	Depth         int
	StartedBy     string
	State         string
	Suspended     bool
	CreatedAt     time.Time
	st            *state
}

func (i *instance) ended() bool { return i.State == stateCompleted || i.State == stateStopped }

func about(id string) string { return "instance:" + id }

// lock takes an instance for this transaction.
func (g *workflow) lock(ctx context.Context, tx pgx.Tx, id string) (*instance, error) {
	var i instance
	var version string
	var data []byte
	var ended *time.Time
	err := tx.QueryRow(ctx, `SELECT id, process_key, version_id, parent_id, parent_token, depth, started_by, state, suspended, created_at, ended_at, data FROM instances WHERE id = $1 FOR UPDATE`, id).
		Scan(&i.ID, &i.Process, &version, &i.Parent, &i.Token, &i.Depth, &i.StartedBy, &i.State, &i.Suspended, &i.CreatedAt, &ended, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("instance")
	}
	if err != nil {
		return nil, err
	}
	if ended != nil && i.State == stateFailed {
		i.State = stateStopped // for whoever asks whether it goes on
	}
	if i.Version, err = g.version(ctx, tx, version); err != nil {
		return nil, err
	}
	i.st, err = g.openState(i.ID, data)
	return &i, err
}

func (g *workflow) openState(id string, data []byte) (*state, error) {
	plain, err := g.Open(data, about(id))
	if err != nil {
		return nil, err
	}
	var st state
	return &st, json.Unmarshal(plain, &st)
}

// errGone is that what somebody wanted to do something with is not there any
// more, which among several copies of a block is nobody's fault.
var errGone = errors.New("it is over")

var errTooLarge = problem{status: http.StatusRequestEntityTooLarge, code: "TOO_LARGE", message: "the values of an instance are at most 4 MB"}

func (g *workflow) running(i *instance) *running {
	return &running{m: i.Version.Model, st: i.st, now: time.Now(), newID: uuid.NewString,
		started: map[string]any{"id": i.ID, "process": i.Process, "startedBy": i.StartedBy, "startedAt": i.CreatedAt.UTC().Format(time.RFC3339)}}
}

// move changes an instance: do says how, and then it runs as far as it can.
func (g *workflow) move(ctx context.Context, tx pgx.Tx, id string, by who, do func(*running) error) (*instance, error) {
	i, err := g.lock(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if i.ended() {
		return i, errGone
	}
	x := g.running(i)
	before := slices.Collect(func(yield func(wait) bool) {
		for _, w := range i.st.Waits {
			if !yield(*w) {
				return
			}
		}
	})
	if err := do(x); err != nil {
		return i, err
	}
	return i, g.settle(ctx, tx, i, x, before, by)
}

// settle runs an instance and writes down what came of it.
func (g *workflow) settle(ctx context.Context, tx pgx.Tx, i *instance, x *running, before []wait, by who) error {
	had := map[string]bool{}
	for _, w := range before {
		had[w.ID] = true
	}
	for {
		if err := x.run(); err != nil {
			return err
		}
		came, err := g.waiting(ctx, tx, x, had)
		if err != nil {
			return err
		}
		if !came || x.ended != "" {
			break
		}
	}
	for _, s := range x.steps {
		if err := g.note(ctx, tx, by, &i.ID, i.Process, s.element, s.action, s.detail); err != nil {
			return err
		}
	}
	for _, e := range x.effects {
		if err := g.effect(ctx, tx, i, e); err != nil {
			return err
		}
	}
	was := i.State
	i.State = stateRunning
	failed := x.error
	places := []string{}
	for _, t := range i.st.Tokens {
		if !slices.Contains(places, t.Node) {
			places = append(places, t.Node)
		}
		if t.For == forRepair {
			i.State = stateFailed
			if failed == "" {
				failed = t.Error
			}
		}
	}
	if x.ended != "" {
		i.State = x.ended
	}
	data := encode(i.st)
	if len(data) > maxData {
		return errTooLarge
	}
	if _, err := tx.Exec(ctx, `UPDATE instances SET state = $2, error = $3, at_elements = $4, data = $5, changed_at = now(), ended_at = CASE WHEN $6 THEN now() END WHERE id = $1`,
		i.ID, i.State, failed, places, g.Seal(data, about(i.ID)), x.ended != ""); err != nil {
		return err
	}
	if err := g.keepWaits(ctx, tx, i, before); err != nil {
		return err
	}
	if x.ended == "" && (i.State != stateFailed || was == stateFailed) {
		return nil
	}
	return g.over(ctx, tx, i, x, by)
}

// waiting looks whether a message that a new wait is for has come before it.
func (g *workflow) waiting(ctx context.Context, tx pgx.Tx, x *running, had map[string]bool) (bool, error) {
	for _, w := range slices.Clone(x.st.Waits) {
		if had[w.ID] || w.Kind != kindMessage {
			continue
		}
		had[w.ID] = true
		if x.st.wait(w.ID) == nil {
			continue
		}
		key := g.messageKey(w.Name, w.Key)
		// Whoever delivers such a message now looks for waits after this one is
		// committed.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))`, key); err != nil {
			return false, err
		}
		var id string
		var body []byte
		err := tx.QueryRow(ctx, `DELETE FROM messages WHERE id = (SELECT id FROM messages WHERE name = $1 AND key = $2 AND expires_at > now() ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, body`, w.Name, key).Scan(&id, &body)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		values := map[string]any{}
		if err := g.unseal(body, "message:"+id, &values); err != nil {
			return false, err
		}
		return true, x.happened(w, values)
	}
	return false, nil
}

func (g *workflow) messageKey(name, key string) []byte {
	return g.Fingerprint([]byte("message\x00" + name + "\x00" + key))
}

func (g *workflow) unseal(data []byte, about string, dst any) error {
	plain, err := g.Open(data, about)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, dst)
}

func (g *workflow) keepWaits(ctx context.Context, tx pgx.Tx, i *instance, before []wait) error {
	after := []wait{}
	for _, w := range i.st.Waits {
		after = append(after, *w)
	}
	if reflect.DeepEqual(before, after) {
		return nil
	}
	b := &pgx.Batch{}
	b.Queue(`DELETE FROM waits WHERE instance_id = $1`, i.ID)
	for _, w := range after {
		var due *time.Time
		var key []byte
		if w.Kind == kindTimer {
			due = &w.Due
		}
		if w.Kind == kindMessage {
			key = g.messageKey(w.Name, w.Key)
		}
		b.Queue(`INSERT INTO waits (instance_id, id, kind, name, key, due_at) VALUES ($1, $2, $3, $4, $5, $6)`, i.ID, w.ID, w.Kind, w.Name, key, due)
	}
	return tx.SendBatch(ctx, b).Close()
}

func (g *workflow) addJob(ctx context.Context, tx pgx.Tx, id string, instance, token *string, job any) error {
	_, err := tx.Exec(ctx, `INSERT INTO jobs (id, kind, instance_id, token, payload) VALUES ($1, $2, $3, $4, $5)`, id, jobKind(job), instance, token, g.Seal(encode(job), "job:"+id))
	return err
}

func (g *workflow) effect(ctx context.Context, tx pgx.Tx, i *instance, e effect) error {
	switch e.kind {
	case "job":
		if s, is := e.job.(startJob); is {
			s.Parent, s.Depth = i.ID, i.Depth+1
			e.job = s
		}
		return g.addJob(ctx, tx, e.work, &i.ID, &e.token, e.job)
	case "task":
		t := e.job.(taskJob)
		groups := t.Groups
		if groups == nil {
			groups = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tasks (id, instance_id, token, process_key, element, name, assignee, groups, due_at, data) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			e.work, i.ID, e.token, i.Process, e.node.ID, t.Name, t.Assignee, groups, t.Due, g.Seal(encode(t), "task:"+e.work)); err != nil {
			return err
		}
		return g.Broadcast(ctx, tx, permTasks, eventTask, map[string]any{"task": e.work, "instance": i.ID, "process": i.Process, "element": e.node.ID, "groups": groups})
	case "drop":
		if _, err := tx.Exec(ctx, `UPDATE tasks SET closed_at = now(), closed_by = 'engine', outcome = 'cancelled' WHERE id = $1 AND closed_at IS NULL`, e.work); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, e.work); err != nil {
			return err
		}
		// A process that it called has the job's id.
		var there bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM instances WHERE id = $1 AND ended_at IS NULL)`, e.work).Scan(&there); err != nil || !there {
			return err
		}
		return g.addJob(ctx, tx, uuid.NewString(), &e.work, nil, stopJob{})
	}
	return fmt.Errorf("no effect %s", e.kind)
}

// over tells everybody whom it concerns that an instance ended or got stuck.
func (g *workflow) over(ctx context.Context, tx pgx.Tx, i *instance, x *running, by who) error {
	ended := x.ended != "" || i.State == stateStopped
	action := i.State
	if !ended {
		action = "stuck"
	}
	if err := g.note(ctx, tx, by, &i.ID, i.Process, "", action, nil); err != nil {
		return err
	}
	if err := g.Broadcast(ctx, tx, permRun, eventInstance, map[string]any{"instance": i.ID, "process": i.Process, "state": i.State, "ended": ended}); err != nil {
		return err
	}
	values := i.st.Scopes[root].Vars
	if i.Parent != nil && ended {
		back := returnJob{Work: i.ID, Values: values}
		switch i.State {
		case stateFailed:
			back = returnJob{Work: i.ID, Code: x.code, Error: x.error}
		case stateStopped:
			back = returnJob{Work: i.ID, Code: "STOPPED", Error: "the process it called was stopped"}
		}
		if err := g.addJob(ctx, tx, uuid.NewString(), i.Parent, i.Token, back); err != nil {
			return err
		}
	}
	return g.after(ctx, tx, i, values)
}

// after starts the processes that somebody said come after this one.
func (g *workflow) after(ctx context.Context, tx pgx.Tx, i *instance, values map[string]any) error {
	if i.State == stateStopped {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT t.id, t.process_key, t.spec FROM triggers t WHERE t.kind = 'after' AND t.name = $1 AND t.enabled ORDER BY t.created_at`, i.Process)
	if err != nil {
		return err
	}
	type next struct {
		ID, Process string
		Spec        triggerSpec
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[next])
	if err != nil {
		return err
	}
	for _, n := range all {
		if n.Spec.On != i.State && n.Spec.On != "both" {
			continue
		}
		given := map[string]any{}
		failed := error(nil)
		if i.Depth >= maxDepth {
			failed = thrown{"TOO_DEEP", "processes start each other without end"}
		}
		for _, v := range n.Spec.Values {
			if failed == nil {
				given[v.Name], failed = evaluate(v.Value, values, map[string]any{"instance": map[string]any{"id": i.ID, "process": i.Process, "state": i.State}})
			}
		}
		said := ""
		if failed != nil {
			said = failed.Error()
		} else if err := g.addJob(ctx, tx, uuid.NewString(), nil, nil, startJob{Process: n.Process, Values: given, Depth: i.Depth + 1, Reason: "after " + i.Process}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE triggers SET last_at = now(), last_error = $2 WHERE id = $1`, n.ID, said); err != nil {
			return err
		}
	}
	return nil
}

// starting is a new instance.
type starting struct {
	ID      string
	Version *version
	Node    *Node // the start event
	Values  map[string]any
	Parent  *string
	Token   *string
	Depth   int
	By      who
}

func (g *workflow) start(ctx context.Context, tx pgx.Tx, s starting) (*instance, error) {
	i := &instance{ID: s.ID, Process: s.Version.Process, Version: s.Version, Parent: s.Parent, Token: s.Token, Depth: s.Depth, StartedBy: s.By.actor, State: stateRunning, CreatedAt: time.Now(), st: begin(s.Version.Model)}
	if i.ID == "" {
		i.ID = uuid.NewString()
	}
	if s.By.person != "" {
		i.StartedBy = s.By.person
	}
	tag, err := tx.Exec(ctx, `INSERT INTO instances (id, version_id, process_key, parent_id, parent_token, depth, started_by, started_as, data) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '') ON CONFLICT DO NOTHING`,
		i.ID, s.Version.ID, i.Process, i.Parent, i.Token, i.Depth, s.By.actor, s.By.person)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return i, errGone // it was started already
	}
	if err := g.note(ctx, tx, s.By, &i.ID, i.Process, "", "started", map[string]any{"version": s.Version.Version}); err != nil {
		return nil, err
	}
	x := g.running(i)
	if s.Values != nil {
		i.st.Scopes[root].Vars = s.Values
	}
	if len(s.Node.Outputs) > 0 {
		values, err := x.values(s.Node.Outputs, root, map[string]any{"message": s.Values})
		if err != nil {
			return nil, err
		}
		i.st.Scopes[root].Vars = values
	}
	x.spawn(s.Node.ID, root)
	return i, g.settle(ctx, tx, i, x, nil, s.By)
}

// latest is the version of a process that is started now, nil when there is
// none or it is turned off.
func (g *workflow) latest(ctx context.Context, db querier, key string) (*version, error) {
	var id string
	err := db.QueryRow(ctx, `SELECT v.id FROM versions v JOIN processes p ON p.key = v.process_key WHERE p.key = $1 AND p.enabled ORDER BY v.version DESC LIMIT 1`, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return g.version(ctx, db, id)
}

// deliver gives a message to the one instance that waits for it, or starts the
// process that begins with it. do is done in the same transaction. It reports
// what took it, "" when nothing did.
func (g *workflow) deliver(ctx context.Context, m messageJob, by who, wait time.Duration, do func(pgx.Tx) error) (string, error) {
	key := g.messageKey(m.Name, m.Key)
	for range 20 {
		took, instance, waits := "", "", ""
		err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))`, key); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, `SELECT w.instance_id, w.id FROM waits w JOIN instances i ON i.id = w.instance_id WHERE w.kind = 'message' AND w.name = $1 AND w.key = $2 AND NOT i.suspended
				ORDER BY i.created_at LIMIT 1`, m.Name, key).Scan(&instance, &waits)
			if err == nil {
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			started, err := g.startBy(ctx, tx, kindMessage, m.Name, m.Values, by)
			if err != nil {
				return err
			}
			if len(started) > 0 {
				took = started[0]
			} else if wait > 0 {
				id := uuid.NewString()
				if _, err := tx.Exec(ctx, `INSERT INTO messages (id, name, key, body, expires_at) VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
					id, m.Name, key, g.Seal(encode(m.Values), "message:"+id), wait.Seconds()); err != nil {
					return err
				}
			}
			return do(tx)
		})
		if err != nil || instance == "" {
			return took, err
		}
		err = pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			if _, err := g.move(ctx, tx, instance, by, func(x *running) error {
				w := x.st.wait(waits)
				if w == nil {
					return errGone
				}
				return x.happened(w, m.Values)
			}); err != nil {
				return err
			}
			return do(tx)
		})
		if !errors.Is(err, errGone) {
			return instance, err
		}
	}
	return "", errors.New("whoever waited for the message was gone each time")
}

// startBy starts the processes that begin with a message or a signal.
func (g *workflow) startBy(ctx context.Context, tx pgx.Tx, kind, name string, values map[string]any, by who) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT t.process_key, t.element FROM triggers t JOIN processes p ON p.key = t.process_key WHERE t.kind = $1 AND t.name = $2 AND t.element IS NOT NULL AND p.enabled ORDER BY t.created_at`, kind, name)
	if err != nil {
		return nil, err
	}
	type found struct{ Process, Element string }
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	if err != nil {
		return nil, err
	}
	if kind == kindMessage && len(all) > 1 {
		all = all[:1]
	}
	out := []string{}
	for _, f := range all {
		v, err := g.latest(ctx, tx, f.Process)
		if err != nil {
			return nil, err
		}
		if v == nil || v.Model.byID[f.Element] == nil {
			continue
		}
		given := clone(values)
		if err := fill(v.Model.byID[f.Element].Fields, given); err != nil {
			return nil, err
		}
		i, err := g.start(ctx, tx, starting{Version: v, Node: v.Model.byID[f.Element], Values: given, By: by})
		if err != nil {
			return nil, err
		}
		out = append(out, i.ID)
	}
	return out, nil
}

// signal tells everybody who waits for it, and starts what begins with it.
func (g *workflow) signal(ctx context.Context, s signalJob, by who, do func(pgx.Tx) error) (int, error) {
	rows, err := g.DB().Query(ctx, `SELECT w.instance_id, w.id FROM waits w JOIN instances i ON i.id = w.instance_id WHERE w.kind = 'signal' AND w.name = $1 AND NOT i.suspended`, s.Name)
	if err != nil {
		return 0, err
	}
	type found struct{ Instance, Wait string }
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	if err != nil {
		return 0, err
	}
	told := 0
	for _, f := range all {
		err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			_, err := g.move(ctx, tx, f.Instance, by, func(x *running) error {
				w := x.st.wait(f.Wait)
				if w == nil {
					return errGone
				}
				return x.happened(w, s.Values)
			})
			return err
		})
		if err != nil && !errors.Is(err, errGone) {
			return told, err
		}
		if err == nil {
			told++
		}
	}
	err = pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		started, err := g.startBy(ctx, tx, kindSignal, s.Name, s.Values, by)
		if err != nil {
			return err
		}
		told += len(started)
		return do(tx)
	})
	return told, err
}

// work does what is due until there is nothing left: timers, then jobs. Any
// number of copies of the block do so at once, and none does what another has
// taken.
func (g *workflow) work(ctx context.Context) error {
	for ctx.Err() == nil {
		rang, err := g.ring(ctx)
		if err != nil {
			return err
		}
		began, err := g.schedule(ctx)
		if err != nil {
			return err
		}
		did, err := g.job(ctx)
		if err != nil {
			return err
		}
		if !rang && !began && !did {
			return nil
		}
	}
	return ctx.Err()
}

// ring lets one timer that is due make its token go on.
func (g *workflow) ring(ctx context.Context) (bool, error) {
	var instance, id string
	err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT i.id, w.id FROM waits w JOIN instances i ON i.id = w.instance_id WHERE w.kind = 'timer' AND w.due_at <= now() AND NOT i.suspended
				ORDER BY w.due_at LIMIT 1 FOR UPDATE OF i SKIP LOCKED`).Scan(&instance, &id)
		if err != nil {
			return err
		}
		// Another copy may have let it ring between the look and the lock.
		var still bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM waits WHERE instance_id = $1 AND id = $2 AND due_at <= now())`, instance, id).Scan(&still); err != nil || !still {
			return err
		}
		_, err = g.move(ctx, tx, instance, engine, func(x *running) error {
			w := x.st.wait(id)
			if w == nil {
				return errGone
			}
			return x.happened(w, map[string]any{})
		})
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err == nil || errors.Is(err, errGone):
		return true, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	case instance == "":
		return false, err
	}
	// One that cannot go on must not keep the others from it.
	slog.ErrorContext(ctx, "a timer failed inside the block", "instance", instance, "error", err)
	_, err = g.DB().Exec(ctx, `UPDATE waits SET due_at = now() + interval '1 minute' WHERE instance_id = $1 AND id = $2`, instance, id)
	return true, err
}

// schedule starts one process whose time has come.
func (g *workflow) schedule(ctx context.Context) (bool, error) {
	began := false
	err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		var id, process string
		var element *string
		var spec triggerSpec
		var due time.Time
		err := tx.QueryRow(ctx, `SELECT t.id, t.process_key, t.element, t.spec, t.next_at FROM triggers t JOIN processes p ON p.key = t.process_key
			WHERE t.kind = 'timer' AND t.enabled AND p.enabled AND t.next_at <= now() ORDER BY t.next_at LIMIT 1 FOR UPDATE OF t SKIP LOCKED`).Scan(&id, &process, &element, &spec, &due)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		began = true
		// What is wrong with the start is noted, and does not stop the next one.
		failed := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			v, err := g.latest(ctx, tx, process)
			if err != nil {
				return err
			}
			if v == nil {
				return thrown{"NO_PROCESS", "the process has no published version"}
			}
			from := v.Model.plainStart("")
			if element != nil {
				from = v.Model.byID[*element]
			}
			if from == nil {
				return thrown{"NO_START", "the process has no start event for this"}
			}
			values := map[string]any{}
			for _, value := range spec.Values {
				if values[value.Name], err = evaluate(value.Value, nil, map[string]any{"now": time.Now().UTC().Format(time.RFC3339)}); err != nil {
					return err
				}
			}
			if err := fill(from.Fields, values); err != nil {
				return err
			}
			_, err = g.start(ctx, tx, starting{Version: v, Node: from, Values: values, By: who{actor: "timer"}})
			return err
		})
		said := ""
		if failed != nil {
			said = told(failed)
			slog.WarnContext(ctx, "a scheduled process did not start", "process", process, "error", said)
		}
		var next *time.Time
		if spec.Every != "" && spec.Left != 1 {
			at, _, err := cycle(spec.Every, due, 1)
			if err == nil && at.Before(time.Now()) {
				at, _, err = cycle(spec.Every, time.Now(), 1)
			}
			if err == nil {
				next = &at
			}
			if spec.Left > 0 {
				spec.Left--
			}
		}
		_, err = tx.Exec(ctx, `UPDATE triggers SET next_at = $2, spec = $3, last_at = now(), last_error = $4 WHERE id = $1`, id, next, spec, said)
		return err
	})
	return began, err
}

type job struct {
	id, kind        string
	instance, token *string
	payload         []byte
	attempts        int
}

func (g *workflow) job(ctx context.Context) (bool, error) {
	var j job
	err := g.DB().QueryRow(ctx, `UPDATE jobs SET leased_until = now() + make_interval(secs => $1), attempts = attempts + 1 WHERE id = (
			SELECT j.id FROM jobs j LEFT JOIN instances i ON i.id = j.instance_id WHERE j.due_at <= now() AND (j.leased_until IS NULL OR j.leased_until < now()) AND (i.id IS NULL OR NOT i.suspended OR j.kind = 'stop')
			ORDER BY j.due_at LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
		RETURNING id, kind, instance_id, token, payload, attempts`, lease.Seconds()).Scan(&j.id, &j.kind, &j.instance, &j.token, &j.payload, &j.attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = g.perform(ctx, j)
	if errors.Is(err, errGone) {
		_, err = g.DB().Exec(ctx, `DELETE FROM jobs WHERE id = $1`, j.id)
		return true, err
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		slog.ErrorContext(ctx, "a job failed inside the block", "job", j.id, "kind", j.kind, "error", err)
		return true, g.later(ctx, j, time.Minute)
	}
	return true, nil
}

func (g *workflow) later(ctx context.Context, j job, wait time.Duration) error {
	_, err := g.DB().Exec(ctx, `UPDATE jobs SET leased_until = NULL, due_at = now() + make_interval(secs => $2) WHERE id = $1`, j.id, wait.Seconds())
	return err
}

func (g *workflow) perform(ctx context.Context, j job) error {
	done := func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, j.id)
		if err == nil && tag.RowsAffected() == 0 {
			err = errGone // another copy was faster
		}
		return err
	}
	read := func(dst any) error { return g.unseal(j.payload, "job:"+j.id, dst) }
	switch j.kind {
	case "call":
		var c callJob
		if err := read(&c); err != nil {
			return err
		}
		return g.performCall(ctx, j, c, done)
	case "message":
		var m messageJob
		if err := read(&m); err != nil {
			return err
		}
		_, err := g.deliver(ctx, m, engine, kept, done)
		return g.refused(ctx, err, done)
	case "signal":
		var s signalJob
		if err := read(&s); err != nil {
			return err
		}
		_, err := g.signal(ctx, s, engine, done)
		return g.refused(ctx, err, done)
	case "start":
		var s startJob
		if err := read(&s); err != nil {
			return err
		}
		return g.performStart(ctx, j, s, done)
	case "return":
		var b returnJob
		if err := read(&b); err != nil {
			return err
		}
		return g.tell(ctx, *j.instance, b.Work, done, func(x *running, at *token) error {
			if b.Code != "" {
				return x.trouble(at, thrown{b.Code, b.Error})
			}
			return x.answered(at, map[string]any{"result": b.Values}, nil)
		})
	case "stop":
		return pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			if err := g.halt(ctx, tx, *j.instance, engine); err != nil {
				return err
			}
			return done(tx)
		})
	}
	return fmt.Errorf("no job %s", j.kind)
}

// refused drops a job whose values nobody can take, as a message that starts a
// process without what it needs.
func (g *workflow) refused(ctx context.Context, err error, done func(pgx.Tx) error) error {
	var p problem
	var t thrown
	if !errors.As(err, &p) && !errors.As(err, &t) {
		return err
	}
	slog.WarnContext(ctx, "what a process sent was refused", "error", err)
	return pgx.BeginFunc(ctx, g.DB(), done)
}

func standing(st *state, work string) *token {
	for _, t := range st.Tokens {
		if t.Work == work {
			return t
		}
	}
	return nil
}

func (g *workflow) performStart(ctx context.Context, j job, s startJob, done func(pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		v, err := g.latest(ctx, tx, s.Process)
		if err != nil {
			return err
		}
		if v == nil {
			return thrown{"NO_PROCESS", "there is no process " + s.Process + ", or it is turned off"}
		}
		from := v.Model.plainStart("")
		if from == nil {
			return thrown{"NO_START", s.Process + " begins only with a message or at a time"}
		}
		if s.Depth > maxDepth {
			return thrown{"TOO_DEEP", "processes call each other without end"}
		}
		if err := fill(from.Fields, s.Values); err != nil {
			return thrown{"VALUES", err.Error()}
		}
		by := who{actor: "process"}
		n := starting{Version: v, Node: from, Values: s.Values, Depth: s.Depth, By: by}
		if s.Parent != "" {
			n.ID, n.Parent, n.Token = j.id, &s.Parent, j.token
		}
		if _, err := g.start(ctx, tx, n); err != nil && !errors.Is(err, errGone) {
			return err
		}
		return done(tx)
	})
	var t thrown
	if errors.Is(err, errTooLarge) {
		t = thrown{errTooLarge.code, errTooLarge.message}
	} else if !errors.As(err, &t) {
		return err
	}
	if s.Parent == "" {
		slog.WarnContext(ctx, "a process did not start after another", "process", s.Process, "error", t.Error())
		return pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			if err := g.note(ctx, tx, engine, nil, s.Process, "", "not started", map[string]any{"code": t.Code, "reason": s.Reason}); err != nil {
				return err
			}
			return done(tx)
		})
	}
	return g.tell(ctx, *j.instance, j.id, done, func(x *running, at *token) error { return x.trouble(at, t) })
}

// tell moves the token that stands for a job.
func (g *workflow) tell(ctx context.Context, instance, work string, done func(pgx.Tx) error, do func(*running, *token) error) error {
	try := func(do func(*running, *token) error) error {
		return pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
			if _, err := g.move(ctx, tx, instance, engine, func(x *running) error {
				t := standing(x.st, work)
				if t == nil {
					return errGone
				}
				t.Work = "" // it is done, and need not be dropped
				return do(x, t)
			}); err != nil {
				return err
			}
			return done(tx)
		})
	}
	err := try(do)
	if errors.Is(err, errTooLarge) { // what came back is not kept
		return try(func(x *running, t *token) error { return x.trouble(t, thrown{errTooLarge.code, errTooLarge.message}) })
	}
	return err
}

func (g *workflow) performCall(ctx context.Context, j job, c callJob, done func(pgx.Tx) error) error {
	answer, err := g.request(ctx, j.id, c)
	var t thrown
	if err != nil {
		if !errors.As(err, &t) {
			return err
		}
		if (t.Code == "CALL_FAILED" || t.Code == "HTTP_429" || strings.HasPrefix(t.Code, "HTTP_5")) && j.attempts <= c.Retries {
			return g.later(ctx, j, min(10*time.Second<<min(j.attempts-1, 10), time.Hour))
		}
		return g.tell(ctx, *j.instance, j.id, done, func(x *running, at *token) error { return x.trouble(at, t) })
	}
	return g.tell(ctx, *j.instance, j.id, done, func(x *running, at *token) error {
		return x.answered(at, map[string]any{"response": answer}, nil)
	})
}

const maxAnswer = 1 << 20

// request calls a connection. The job's id goes along, so that a system which
// is called twice can tell.
func (g *workflow) request(ctx context.Context, id string, c callJob) (map[string]any, error) {
	to, err := g.connection(ctx, c.Connection)
	if err != nil {
		return nil, err
	}
	if to == nil {
		return nil, thrown{"NO_CONNECTION", "there is no connection " + c.Connection}
	}
	if !strings.HasPrefix(c.Path, "/") {
		return nil, thrown{"CALL", "the path does not begin with /"}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	defer cancel()
	var body io.Reader
	if c.HasBody {
		body = bytes.NewReader(encode(c.Body))
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, to.URL+c.Path, body)
	if err != nil {
		return nil, thrown{"CALL", "the address is not valid"}
	}
	for name, v := range c.Headers {
		req.Header.Set(name, v)
	}
	for name, v := range to.Headers { // these are not for a process to change
		req.Header.Set(name, v)
	}
	if c.HasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Idempotency-Key", id)
	client := *g.HTTP()
	client.Timeout = 0 // the context has the call's own
	res, err := client.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "a call of a process failed", "connection", c.Connection, "error", err)
		return nil, thrown{"CALL_FAILED", c.Connection + " does not answer"}
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, thrown{"CALL_FAILED", c.Connection + " did not finish its answer"}
	}
	if len(raw) > maxAnswer {
		return nil, thrown{"CALL", c.Connection + " answered more than 1 MB"}
	}
	var answer any
	if len(raw) > 0 && json.Unmarshal(raw, &answer) != nil {
		answer = strings.ToValidUTF8(string(raw), "")
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, thrown{fmt.Sprintf("HTTP_%d", res.StatusCode), fmt.Sprintf("%s answered %d", c.Connection, res.StatusCode)}
	}
	return map[string]any{"status": res.StatusCode, "body": answer}, nil
}

// halt stops an instance, and what it called.
func (g *workflow) halt(ctx context.Context, tx pgx.Tx, id string, by who) error {
	i, err := g.lock(ctx, tx, id)
	if err != nil {
		return err
	}
	if i.ended() {
		return errGone
	}
	x := g.running(i)
	x.clear(root)
	for _, e := range x.effects {
		if err := g.effect(ctx, tx, i, e); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE instances SET state = 'stopped', suspended = false, at_elements = '{}', data = $2, changed_at = now(), ended_at = now() WHERE id = $1`,
		id, g.Seal(encode(i.st), about(id))); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM waits WHERE instance_id = $1`, id); err != nil {
		return err
	}
	i.State = stateStopped
	return g.over(ctx, tx, i, x, by)
}

// clean takes away what is not kept any longer.
func (g *workflow) clean(ctx context.Context) error {
	if _, err := g.DB().Exec(ctx, `DELETE FROM messages WHERE expires_at < now()`); err != nil {
		return err
	}
	_, err := g.DB().Exec(ctx, `DELETE FROM instances i USING processes p WHERE p.key = i.process_key AND p.keep_days > 0 AND i.ended_at < now() - make_interval(days => p.keep_days)`)
	return err
}

// told is what is noted of an error: what is wrong with a request in full, and
// of anything else only that it went wrong.
func told(err error) string {
	var p problem
	var t thrown
	if errors.As(err, &p) || errors.As(err, &t) {
		return err.Error()
	}
	return "it failed inside the block"
}

func encode(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // everything that is kept was JSON before
	}
	return b
}
