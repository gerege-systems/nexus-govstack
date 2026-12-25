package main

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// property is how GovStack's API has values.
type property struct {
	Code  string `json:"code"`
	Value any    `json:"value"`
}

// definition is GovStack's ProcessDefinition.
type definition struct {
	Name         string     `json:"name"`
	Type         string     `json:"type"`
	Version      string     `json:"version"`
	IsExecutable bool       `json:"isExecutable"`
	IsClosed     bool       `json:"isClosed"`
	Description  string     `json:"description"`
	ProcessBody  []property `json:"processBody"`
}

// processAnswer has the definition twice: where the document puts it, and
// around it, where GovStack's tests look for it.
type processAnswer struct {
	ID  string `json:"id"`
	Key string `json:"key"`
	definition
	Definition definition `json:"processDefinition"`
}

func describe(v *version, whole bool) processAnswer {
	d := definition{Name: v.Model.Name, Type: v.Model.Type, Version: strconv.Itoa(v.Version), IsExecutable: v.Model.Executable, IsClosed: v.Model.Closed, Description: v.Model.Description, ProcessBody: []property{}}
	if d.Type == "" {
		d.Type = "None"
	}
	if start := v.Model.plainStart(""); start != nil && !whole {
		for _, f := range start.Fields {
			d.ProcessBody = append(d.ProcessBody, property{f.Name, f.Type})
		}
	}
	if whole {
		d.ProcessBody = append(d.ProcessBody, property{"bpmn", string(v.Model.writeBPMN())})
	}
	return processAnswer{v.ID, v.Process, d, d}
}

// discover lists the processes that are turned on, for whoever may start them.
func (g *workflow) discover(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), `SELECT DISTINCT ON (p.key) v.id FROM processes p JOIN versions v ON v.process_key = p.key WHERE p.enabled ORDER BY p.key, v.version DESC`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := []processAnswer{}
	for _, id := range ids {
		v, err := g.version(r.Context(), g.DB(), id)
		if err != nil {
			return nil, err
		}
		out = append(out, describe(v, false))
	}
	return out, nil
}

// published finds a version by its id, or the newest of a process by its key.
func (g *workflow) published(r request, ref string) (*version, error) {
	if _, err := uuid.Parse(ref); err == nil {
		var on bool
		err := g.DB().QueryRow(r.Context(), `SELECT p.enabled FROM versions v JOIN processes p ON p.key = v.process_key WHERE v.id = $1`, ref).Scan(&on)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !on {
			return nil, missing("process")
		}
		if err != nil {
			return nil, err
		}
		return g.version(r.Context(), g.DB(), ref)
	}
	v, err := g.latest(r.Context(), g.DB(), ref)
	if err == nil && v == nil {
		err = missing("process")
	}
	return v, err
}

func (g *workflow) readProcess(r request) (any, error) {
	v, err := g.published(r, r.Param("processId"))
	if err != nil {
		return nil, err
	}
	return describe(v, true), nil
}

// modelOf reads what somebody sent as a process: BPMN, or the designer's JSON.
func modelOf(r request) (*Model, error) {
	if kind := r.Header.Get("Content-Type"); strings.Contains(kind, "xml") {
		m, err := readBPMN(r.Body)
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, badBody(err)
		}
		if err != nil {
			return nil, invalid(err.Error())
		}
		return m, nil
	}
	m := &Model{}
	if err := r.Read(m); err != nil {
		return nil, err
	}
	if m.Nodes == nil {
		m.Nodes = []*Node{}
	}
	if m.Flows == nil {
		m.Flows = []*Flow{}
	}
	if slices.Contains(m.Nodes, nil) || slices.Contains(m.Flows, nil) {
		return nil, invalid("null is not an element")
	}
	return m, nil
}

// fromDefinition reads GovStack's body: the BPMN is a property of it.
func fromDefinition(r request) (*Model, error) {
	var d definition
	if err := r.ReadLoose(&d); err != nil {
		return nil, err
	}
	for _, p := range d.ProcessBody {
		if p.Code != "bpmn" {
			continue
		}
		text, _ := p.Value.(string)
		m, err := readBPMN(strings.NewReader(text))
		if err != nil {
			return nil, invalid("processBody: " + err.Error())
		}
		if d.Name != "" {
			m.Name = d.Name
		}
		if d.Type != "" {
			m.Type = d.Type
		}
		if d.Description != "" {
			m.Description = d.Description
		}
		m.Closed = m.Closed || d.IsClosed
		return m, nil
	}
	return nil, invalid(`processBody has {"code": "bpmn", "value": "<the BPMN 2.0 file>"}`)
}

// addProcess publishes a process at once, as GovStack's API does.
func (g *workflow) addProcess(r request) (any, error) {
	m, err := fromDefinition(r)
	if err != nil {
		return nil, err
	}
	var v *version
	err = g.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := g.saveDraft(r, tx, m, true); err != nil {
			return err
		}
		v, err = g.publish(r, tx, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	return created(describe(v, true)), nil
}

func (g *workflow) updateProcess(r request) (any, error) {
	old, err := g.published(r, r.Param("processId"))
	if err != nil {
		return nil, err
	}
	m, err := fromDefinition(r)
	if err != nil {
		return nil, err
	}
	if m.Key != old.Process {
		return nil, invalid("the BPMN is of the process " + m.Key + " and not of " + old.Process)
	}
	err = g.InTx(r.Context(), func(tx pgx.Tx) error {
		if err := g.saveDraft(r, tx, m, false); err != nil {
			return err
		}
		_, err := g.publish(r, tx, m)
		return err
	})
	return gone(), err
}

func (g *workflow) deleteByID(r request) (any, error) {
	v, err := g.published(r, r.Param("processId"))
	if err != nil {
		return nil, err
	}
	if err := g.dropProcess(r, v.Process); err != nil {
		return nil, err
	}
	return map[string]any{"id": v.ID}, nil
}

func (g *workflow) saveDraft(r request, tx pgx.Tx, m *Model, create bool) error {
	if !processKey.MatchString(m.Key) {
		return invalid("the key of a process is Latin letters, digits, dots, hyphens and underscores")
	}
	if strings.TrimSpace(m.Name) == "" || len(m.Name) > 300 {
		return invalid("a process has a name, of at most 300 bytes")
	}
	if len(m.Nodes)+len(m.Flows) > maxElements {
		return invalid("a process has at most 1000 elements")
	}
	var there bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM processes WHERE key = $1)`, m.Key).Scan(&there); err != nil {
		return err
	}
	if there && create {
		return conflict("KEY_TAKEN", "there is a process "+m.Key+" already")
	}
	if !there && !create {
		return missing("process")
	}
	_, err := tx.Exec(r.Context(), `INSERT INTO processes (key, name, draft, created_by, changed_by) VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (key) DO UPDATE SET name = $2, draft = $3, changed_by = $4, changed_at = now()`, m.Key, m.Name, encode(m), r.By.Actor)
	if err != nil {
		return err
	}
	return g.note(r.Context(), tx, r.By, nil, m.Key, "", "process.saved", nil)
}

// publish makes a version of a draft, turns the process on, and sets what in
// the diagram starts it by itself.
func (g *workflow) publish(r request, tx pgx.Tx, m *Model) (*version, error) {
	ctx := r.Context()
	if faults := m.check(); len(faults) > 0 {
		return nil, problem{Status: http.StatusUnprocessableEntity, Code: "FAULTS", Message: "the process cannot be run as it is: " + faults[0].Message, Details: faults}
	}
	if _, err := tx.Exec(ctx, `SELECT FROM processes WHERE key = $1 FOR UPDATE`, m.Key); err != nil {
		return nil, err
	}
	v := &version{Process: m.Key, Model: m}
	if err := tx.QueryRow(ctx, `INSERT INTO versions (process_key, version, model, published_by) SELECT $1, coalesce(max(version), 0) + 1, $2, $3 FROM versions WHERE process_key = $1 RETURNING id, version`,
		m.Key, encode(m), r.By.Actor).Scan(&v.ID, &v.Version); err != nil {
		return nil, err
	}
	if v.Version == 1 {
		if _, err := tx.Exec(ctx, `UPDATE processes SET enabled = true WHERE key = $1`, m.Key); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM triggers WHERE process_key = $1 AND element IS NOT NULL`, m.Key); err != nil {
		return nil, err
	}
	for _, n := range m.starts("") {
		if n.Event == nil {
			continue
		}
		spec := triggerSpec{At: n.Event.At, Every: n.Event.Every}
		var next *time.Time
		if n.event(kindTimer) {
			at, left, err := spec.first(time.Now())
			if err != nil {
				return nil, invalid(n.title() + ": " + err.Error())
			}
			if spec.Left = left; at.After(time.Now()) { // a moment that was is not made up for
				next = &at
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO triggers (process_key, kind, element, name, spec, next_at, created_by) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			m.Key, n.Event.Kind, n.ID, n.Event.Name, spec, next, r.By.Actor); err != nil {
			return nil, err
		}
	}
	return v, g.note(ctx, tx, r.By, nil, m.Key, "", "process.published", map[string]any{"version": v.Version})
}

type processRow struct {
	Key       string     `json:"key"`
	Name      string     `json:"name"`
	Enabled   bool       `json:"enabled"`
	Starters  []string   `json:"starters"`
	KeepDays  int        `json:"keepDays"`
	Version   int        `json:"version"` // 0 is a draft only
	Published *time.Time `json:"publishedAt"`
	Changed   time.Time  `json:"changedAt"`
	ChangedBy string     `json:"changedBy"`
	Running   int        `json:"running"`
	Failed    int        `json:"failed"`
	Ended     int        `json:"ended"`
	Unsaved   bool       `json:"draftIsNewer"`
}

const processColumns = `SELECT p.key, p.name, p.enabled, p.starters, p.keep_days, coalesce(v.version, 0), v.published_at, p.changed_at, p.changed_by,
	(SELECT count(*) FROM instances i WHERE i.process_key = p.key AND i.state = 'running'), (SELECT count(*) FROM instances i WHERE i.process_key = p.key AND i.state = 'failed'),
	(SELECT count(*) FROM instances i WHERE i.process_key = p.key AND i.state IN ('completed', 'stopped')), v.model IS NULL OR v.model <> p.draft
	FROM processes p LEFT JOIN LATERAL (SELECT version, published_at, model FROM versions WHERE process_key = p.key ORDER BY version DESC LIMIT 1) v ON true`

func (g *workflow) listProcesses(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), processColumns+` ORDER BY p.name, p.key`)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[processRow])
	return map[string]any{"processes": all}, err
}

func (g *workflow) showProcess(r request) (any, error) {
	rows, err := g.DB().Query(r.Context(), processColumns+` WHERE p.key = $1`, r.Param("key"))
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[processRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("process")
	}
	if err != nil {
		return nil, err
	}
	draft := &Model{}
	if err := g.DB().QueryRow(r.Context(), `SELECT draft FROM processes WHERE key = $1`, p.Key).Scan(draft); err != nil {
		return nil, err
	}
	type versionRow struct {
		ID          string    `json:"id"`
		Version     int       `json:"version"`
		PublishedBy string    `json:"publishedBy"`
		PublishedAt time.Time `json:"publishedAt"`
	}
	rows, err = g.DB().Query(r.Context(), `SELECT id, version, published_by, published_at FROM versions WHERE process_key = $1 ORDER BY version DESC`, p.Key)
	if err != nil {
		return nil, err
	}
	versions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[versionRow])
	return struct {
		processRow
		Draft    *Model       `json:"draft"`
		Faults   []Fault      `json:"faults"`
		Versions []versionRow `json:"versions"`
	}{p, draft, draft.check(), versions}, err
}

func (g *workflow) createProcess(r request) (any, error) {
	m, err := modelOf(r)
	if err != nil {
		return nil, err
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error { return g.saveDraft(r, tx, m, true) }); err != nil {
		return nil, err
	}
	return created(map[string]any{"key": m.Key, "faults": m.check()}), nil
}

func (g *workflow) changeDraft(r request) (any, error) {
	m, err := modelOf(r)
	if err != nil {
		return nil, err
	}
	if m.Key != r.Param("key") {
		return nil, invalid("the process is " + m.Key + " and not " + r.Param("key"))
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error { return g.saveDraft(r, tx, m, false) }); err != nil {
		return nil, err
	}
	return map[string]any{"key": m.Key, "faults": m.check()}, nil
}

func (g *workflow) publishDraft(r request) (any, error) {
	var v *version
	err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		m := &Model{}
		err := tx.QueryRow(r.Context(), `SELECT draft FROM processes WHERE key = $1 FOR UPDATE`, r.Param("key")).Scan(m)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("process")
		}
		if err != nil {
			return err
		}
		v, err = g.publish(r, tx, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": v.ID, "version": v.Version}, nil
}

func (g *workflow) configureProcess(r request) (any, error) {
	var body struct {
		Enabled  bool     `json:"enabled"`
		Starters []string `json:"starters"`
		KeepDays int      `json:"keepDays"`
	}
	if err := r.Read(&body); err != nil {
		return nil, err
	}
	if body.KeepDays < 0 || body.KeepDays > 36500 || len(body.Starters) > 100 {
		return nil, invalid("keepDays is 0 to 36500, and there are at most 100 starters")
	}
	if body.Starters == nil {
		body.Starters = []string{}
	}
	err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE processes SET enabled = $2, starters = $3, keep_days = $4, changed_by = $5, changed_at = now() WHERE key = $1`,
			r.Param("key"), body.Enabled, body.Starters, body.KeepDays, r.By.Actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("process")
		}
		if err := g.renew(r.Context(), tx, r.Param("key")); err != nil {
			return err
		}
		return g.note(r.Context(), tx, r.By, nil, r.Param("key"), "", "process.configured", map[string]any{"enabled": body.Enabled, "starters": body.Starters, "keepDays": body.KeepDays})
	})
	if err != nil {
		return nil, err
	}
	return g.showProcess(r)
}

func (g *workflow) deleteProcess(r request) (any, error) {
	return gone(), g.dropProcess(r, r.Param("key"))
}

func (g *workflow) dropProcess(r request, key string) error {
	return g.InTx(r.Context(), func(tx pgx.Tx) error {
		var used bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM instances WHERE process_key = $1)`, key).Scan(&used); err != nil {
			return err
		}
		if used {
			return conflict("USED", "the process was run, and what was done stays: turn it off instead")
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM processes WHERE key = $1`, key)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("process")
		}
		return g.note(r.Context(), tx, r.By, nil, key, "", "process.deleted", nil)
	})
}

// exportProcess is the draft, or a version, as a BPMN file.
func (g *workflow) exportProcess(r request) (any, error) {
	m, name := &Model{}, r.Param("key")
	var err error
	if v := r.URL.Query().Get("version"); v != "" {
		n, bad := strconv.Atoi(v)
		if bad != nil {
			return nil, missing("version")
		}
		err = g.DB().QueryRow(r.Context(), `SELECT model FROM versions WHERE process_key = $1 AND version = $2`, name, n).Scan(m)
		name += "-" + strconv.Itoa(n)
	} else {
		err = g.DB().QueryRow(r.Context(), `SELECT draft FROM processes WHERE key = $1`, name).Scan(m)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("process")
	}
	if err != nil {
		return nil, err
	}
	if faults := m.checkIDs(); len(faults) > 0 { // what is inside what goes by them
		return nil, problem{Status: http.StatusUnprocessableEntity, Code: "FAULTS", Message: "the process cannot be written as a file: " + faults[0].Message, Details: faults}
	}
	return blockapi.File("application/xml; charset=utf-8", name+".bpmn", m.writeBPMN()), nil
}

// checkModel says what is wrong with a process, and gives it back as the
// designer has it: so BPMN becomes JSON.
func (g *workflow) checkModel(r request) (any, error) {
	m, err := modelOf(r)
	if err != nil {
		return nil, err
	}
	return map[string]any{"model": m, "faults": m.check()}, nil
}
