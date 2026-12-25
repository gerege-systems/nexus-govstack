package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// automation sends the records that a condition holds for somewhere else: to
// another database here, or to an address outside. A record is sent once for
// every state it was in when the automation came by.
type automation struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// EverySeconds is how often it looks, 10 at least.
	EverySeconds int `json:"everySeconds"`
	automationSpec

	LastAt    *time.Time `json:"lastAt"`
	LastError string     `json:"lastError"`
	Done      int64      `json:"done"`
	Failed    int64      `json:"failed"`
	HasHeader bool       `json:"hasAuthorization"`
}

type automationSpec struct {
	When *Filter `json:"when,omitempty"`
	// Database is another one here; URL an address that takes JSON by POST.
	Database string `json:"database,omitempty"`
	URL      string `json:"url,omitempty"`
	// Map says what is sent: for each name there, a text with {Field} in it. When
	// the text is only that, the value goes as it is.
	Map map[string]string `json:"map"`
	// Back says which fields here are then given a value of the answer, or of the
	// other record.
	Back map[string]string `json:"back,omitempty"`
	// By is who saved it: it may do what they still may.
	By string `json:"by,omitempty"`
}

const (
	maxTries  = 10
	perRound  = 100
	lease     = 10 * time.Minute
	maxAnswer = 1 << 20
)

// maxRound is how long one automation goes on while others wait. With an
// address that takes its 20 seconds for the last record it is far below the
// lease, after which another copy of the block would send the same records.
var maxRound = time.Minute

func headerAbout(database int64, name string) string {
	return fmt.Sprintf("automation:%d:%s", database, name)
}

func (g *registries) listAutomations(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), `SELECT a.name, a.enabled, a.every_seconds, a.spec, a.last_at, a.last_error, a.header_sealed IS NOT NULL,
			(SELECT count(*) FROM automation_done x WHERE x.automation_id = a.id AND x.error = ''), (SELECT count(*) FROM automation_done x WHERE x.automation_id = a.id AND x.error <> '')
		FROM automations a WHERE a.database_id = $1 ORDER BY a.name`, d.ID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (automation, error) {
		var a automation
		return a, row.Scan(&a.Name, &a.Enabled, &a.EverySeconds, &a.automationSpec, &a.LastAt, &a.LastError, &a.HasHeader, &a.Done, &a.Failed)
	})
	return map[string]any{"automations": all}, err
}

func (g *registries) saveAutomation(r request) (any, error) {
	name := r.param("name")
	var body struct {
		Enabled      bool `json:"enabled"`
		EverySeconds int  `json:"everySeconds"`
		automationSpec
		// Authorization is the header for the address outside. Without it the one
		// from before stays, if the address does too.
		Authorization *string `json:"authorization"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	switch {
	case !serviceName.MatchString(name):
		return nil, invalid("an automation's name is lower-case Latin letters, digits and hyphens")
	case body.EverySeconds < 10 || body.EverySeconds > 7*24*3600:
		return nil, invalid("everySeconds is between 10 and a week")
	case (body.Database == "") == (body.URL == ""):
		return nil, invalid("an automation is for a database, or for a url")
	case body.URL != "" && !isAddress(body.URL):
		return nil, invalid("url is an https address")
	case len(body.Map) == 0:
		return nil, invalid("map says what is sent")
	case body.Authorization != nil && (body.URL == "" || len(*body.Authorization) > 5000 || strings.ContainsAny(*body.Authorization, "\r\n")):
		return nil, invalid("authorization is a header for a url")
	}
	body.By = r.subject
	err := g.change(r, "automation.save", map[string]any{"automation": name, "enabled": body.Enabled}, func(tx pgx.Tx, d *database) error {
		if d.latest() == nil {
			return conflict("NOT_PUBLISHED", "the database is not published yet")
		}
		if err := body.check(d); err != nil {
			return err
		}
		if body.Database != "" {
			to, err := g.byCode(r.Context(), tx, body.Database, lockNone)
			if err == nil {
				err = g.manages(r, tx, to)
			}
			if err != nil {
				return err
			}
			if to.ID == d.ID {
				return invalid("an automation is for another database")
			}
			if to.latest() == nil {
				return conflict("NOT_PUBLISHED", body.Database+" is not published yet")
			}
			for name := range body.Map {
				if a, f := to.latest().Schema.find(name); f == nil || a.listed || f.isGroup() {
					return invalid(body.Database + " has no field " + name)
				}
			}
		}
		var header []byte
		if body.Authorization != nil && *body.Authorization != "" {
			header = g.Seal([]byte(*body.Authorization), headerAbout(d.ID, name))
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO automations (database_id, name, enabled, every_seconds, spec, header_sealed) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (database_id, name) DO UPDATE SET enabled = $3, every_seconds = $4, spec = $5, next_at = now(), last_error = '',
				header_sealed = CASE WHEN $7 AND automations.spec->>'url' = $5::jsonb->>'url' THEN automations.header_sealed ELSE $6 END`,
			d.ID, name, body.Enabled, body.EverySeconds, encode(body.automationSpec), header, body.Authorization == nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return g.listAutomations(r)
}

func (a *automationSpec) check(d *database) error {
	s := d.latest().Schema
	if a.When != nil {
		if err := a.When.bind(d.fields, 0); err != nil {
			return invalid("when: " + err.Error())
		}
	}
	for to, from := range a.Map {
		for _, m := range token.FindAllStringSubmatch(from, -1) {
			if m[1] == keyRecord {
				continue
			}
			if at, f := s.find(m[1]); f == nil || at.listed || f.Secret || f.Format == formatFile {
				return invalid(fmt.Sprintf("map: %s is from %s, which is no field that can be sent", to, m[0]))
			}
		}
	}
	for to := range a.Back {
		if at, f := s.find(to); f == nil || at.listed || !f.single() || f.ReadOnly {
			return invalid("back: " + to + " is no field that can be written")
		}
	}
	return nil
}

func (g *registries) deleteAutomation(r request) (any, error) {
	name := r.param("name")
	err := g.change(r, "automation.delete", map[string]any{"automation": name}, func(tx pgx.Tx, d *database) error {
		tag, err := tx.Exec(r.Context(), `DELETE FROM automations WHERE database_id = $1 AND name = $2`, d.ID, name)
		if err == nil && tag.RowsAffected() == 0 {
			err = missing("automation")
		}
		return err
	})
	return status{code: http.StatusNoContent}, err
}

// due is an automation that is to run now.
type due struct {
	id, database int64
	name         string
	every        int
	spec         automationSpec
	header       []byte
}

// automate runs what is due, one after another. Another copy of the block does
// not touch what this one has taken.
func (g *registries) automate(ctx context.Context) error {
	for {
		var a due
		err := g.DB().QueryRow(ctx, `UPDATE automations SET next_at = now() + make_interval(secs => $1) WHERE id = (
				SELECT a.id FROM automations a JOIN databases d ON d.id = a.database_id WHERE a.enabled AND a.next_at <= now() AND d.deleted_at IS NULL AND d.archived_at IS NULL
				ORDER BY a.next_at LIMIT 1 FOR UPDATE OF a SKIP LOCKED)
			RETURNING id, database_id, name, every_seconds, spec, header_sealed`, lease.Seconds()).Scan(&a.id, &a.database, &a.name, &a.every, &a.spec, &a.header)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		more, failed := g.runAutomation(ctx, a)
		said := ""
		if failed != nil {
			said = told(failed)
		}
		if _, err := g.DB().Exec(ctx, `UPDATE automations SET next_at = now() + make_interval(secs => CASE WHEN $3 THEN 0 ELSE every_seconds END), last_at = now(), last_error = $2 WHERE id = $1`, a.id, said, more); err != nil {
			return err
		}
	}
}

// told is what is noted of an error: what is wrong with a request in full, and
// of anything else only that it went wrong.
func told(err error) string {
	var p problem
	var v errValue
	if errors.As(err, &p) {
		return p.message
	}
	if errors.As(err, &v) {
		return v.Error()
	}
	return "it failed inside the block: " + strings.ToValidUTF8(err.Error()[:min(len(err.Error()), 300)], "")
}

// runAutomation sends what is there to send. When its time is over and there is
// more, it says so, and goes on after the others that are due.
func (g *registries) runAutomation(ctx context.Context, a due) (more bool, err error) {
	started := time.Now()
	d, err := g.load(ctx, g.DB(), "id", a.database, lockNone)
	if err != nil || d == nil || d.latest() == nil {
		return false, err
	}
	r := background(ctx, "automation:"+d.Code+"/"+a.name, "Automation "+a.name)
	if a.spec.By != "" {
		as := r
		as.admin, as.subject = false, a.spec.By
		// The grants of a key stay when it is revoked.
		var revoked bool
		if err := g.DB().QueryRow(ctx, `SELECT EXISTS (SELECT FROM block_clients WHERE 'client:' || id::text = $1 AND revoked_at IS NOT NULL)`, a.spec.By).Scan(&revoked); err != nil {
			return false, err
		}
		if revoked {
			return false, forbidden("the key that saved the automation was revoked: somebody else has to save it again")
		}
		if err := g.manages(as, g.DB(), d); err != nil {
			return false, forbidden("whoever saved the automation does not manage the database any more")
		}
	}
	var q args
	where := []string{`r.database_id = ` + q.add(d.ID), live}
	if a.spec.When != nil {
		where = append(where, a.spec.When.sql(d.fields, &q))
	}
	id := q.add(a.id)
	rows, err := g.DB().Query(ctx, `SELECT `+recordColumns+` FROM records r LEFT JOIN automation_done x ON x.record_id = r.id AND x.automation_id = `+id+`
		WHERE `+strings.Join(where, " AND ")+` AND (x.rev IS NULL OR x.rev < r.rev OR x.error <> '' AND x.retry_at <= now()) ORDER BY r.seq LIMIT `+fmt.Sprint(perRound), q...)
	if err != nil {
		return false, err
	}
	all, err := pgx.CollectRows(rows, scanStored)
	if err != nil {
		return false, err
	}
	var last error
	for i, s := range all {
		if i > 0 && time.Since(started) > maxRound {
			return true, last
		}
		if err := g.sendOne(r, a, d, s); err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			last = err
			if _, err := g.DB().Exec(ctx, `INSERT INTO automation_done (automation_id, record_id, rev, tries, error, retry_at) VALUES ($1, $2, $3, 1, $4, now() + interval '1 minute')
				ON CONFLICT (automation_id, record_id) DO UPDATE SET rev = $3, error = $4,
					tries = CASE WHEN automation_done.rev = $3 THEN automation_done.tries + 1 ELSE 1 END,
					retry_at = CASE WHEN automation_done.rev <> $3 THEN now() + interval '1 minute'
						WHEN automation_done.tries + 1 < $5 THEN now() + interval '1 minute' * power(2, automation_done.tries) END`,
				a.id, s.ID, s.Rev, told(err), maxTries); err != nil {
				return false, err
			}
		}
	}
	return false, last
}

func background(ctx context.Context, actor, name string) request {
	return request{Request: (&http.Request{Method: http.MethodPost, URL: &url.URL{}, Header: http.Header{}}).WithContext(ctx), caller: caller{admin: true, actor: actor, name: name}}
}

// mapped is what is sent of a record: of its values, as much as a file may be.
func (a *automationSpec) mapped(s *Schema, record stored) (map[string]any, error) {
	field := func(name string) any {
		if name == keyRecord {
			return record.ID
		}
		at, f := s.find(name)
		if f == nil {
			return nil
		}
		v := value(record.Data, at.ids)
		if v == nil || isSealed(v) { // the field became a secret since
			return nil
		}
		shown, err := f.render(v, nil)
		if err != nil {
			return nil
		}
		return shown
	}
	out := map[string]any{}
	left := maxFile
	for to, from := range a.Map {
		if m := token.FindStringSubmatch(from); m != nil && m[0] == from {
			out[to] = field(m[1])
			left -= len(encode(out[to]))
		} else {
			made, _ := filled(from, left, func(name string) string { return text(field(name)) })
			out[to] = made
			left -= len(made)
		}
		if left < 0 {
			return nil, invalid("map: it is more than 10 MB that would be sent of the record")
		}
	}
	return out, nil
}

func (g *registries) sendOne(r request, a due, d *database, s stored) error {
	out, err := a.spec.mapped(d.latest().Schema, s)
	if err != nil {
		return err
	}
	var answer map[string]any
	if a.spec.URL != "" {
		// Outside of any transaction: it can take long.
		if answer, err = g.post(r.Context(), a, s, out); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.load(r.Context(), tx, "id", d.ID, lockShare)
		if err != nil || d == nil {
			return err
		}
		if a.spec.Database != "" {
			if answer, err = g.copyTo(r, tx, a, out); err != nil {
				return err
			}
		}
		to := a.spec.Database
		if u, err := url.Parse(a.spec.URL); err == nil && u.Host != "" {
			to = u.Scheme + "://" + u.Host // the rest can have a token in it, and an auditor reads this
		}
		e := r.entry(d.ID, "send", map[string]any{"to": to})
		e.record, e.service = s.ID, a.name
		if err := tx.QueryRow(r.Context(), `SELECT owners FROM records WHERE id = $1`, s.ID).Scan(&e.owners); errors.Is(err, pgx.ErrNoRows) {
			return nil // it was deleted meanwhile
		} else if err != nil {
			return err
		}
		for p := range valuesOf(d.latest().Schema.byID()) {
			if (p.PersonalData || p.PersonalDataID) && slices.ContainsFunc(slices.Collect(maps.Values(a.spec.Map)), func(from string) bool { return strings.Contains(from, "{"+p.name()+"}") }) {
				e.fields = append(e.fields, p.ID)
			}
		}
		if err := g.write(r.Context(), tx, e); err != nil {
			return err
		}
		rev := s.Rev
		if len(a.spec.Back) > 0 {
			if rev, err = g.writeBack(r, tx, a, d, s, answer); err != nil {
				return err
			}
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO automation_done (automation_id, record_id, rev) VALUES ($1, $2, $3)
			ON CONFLICT (automation_id, record_id) DO UPDATE SET rev = $3, tries = 0, error = '', retry_at = NULL`, a.id, s.ID, rev)
		return err
	})
}

// copyTo writes the record in the other database: the one that has the same
// primary key, or a new one.
func (g *registries) copyTo(r request, tx pgx.Tx, a due, content map[string]any) (map[string]any, error) {
	to, err := g.byCode(r.Context(), tx, a.spec.Database, lockShare)
	if err != nil {
		return nil, err
	}
	as := r
	if a.spec.By != "" {
		as.admin, as.subject = false, a.spec.By
	}
	if err := g.manages(as, tx, to); err != nil {
		return nil, err
	}
	u, err := g.inside(r, tx, to, "automation")
	if err != nil {
		return nil, err
	}
	nested := map[string]any{}
	for name, v := range content {
		in := nested
		steps := strings.Split(strings.TrimPrefix(name, "/"), "/")
		for _, step := range steps[:len(steps)-1] {
			inside, ok := in[step].(map[string]any)
			if !ok {
				inside = map[string]any{}
				in[step] = inside
			}
			in = inside
		}
		in[steps[len(steps)-1]] = v
	}
	s, _, err := g.put(u, nested, true)
	if err != nil {
		return nil, err
	}
	return u.show(*s)
}

func (g *registries) writeBack(r request, tx pgx.Tx, a due, d *database, s stored, answer map[string]any) (int, error) {
	u, err := g.inside(r, tx, d, "automation")
	if err != nil {
		return 0, err
	}
	var q args
	where := `r.id = ` + q.add(s.ID)
	now, err := g.find(u, q, []string{where}, "", 1, lockWrite+" OF r")
	if err != nil || len(now) == 0 {
		return s.Rev, err
	}
	change := doc{}
	for to, from := range a.spec.Back {
		var v any = answer
		for _, step := range strings.Split(strings.TrimPrefix(from, "/"), "/") {
			m, _ := v.(map[string]any)
			v = m[step]
		}
		at, f := d.latest().Schema.find(to)
		if f == nil || v == nil {
			continue
		}
		if f.Type == "string" {
			v = text(v)
		}
		if v, err = f.parse(v, to); err != nil {
			return 0, err
		}
		put(change, at.ids, v)
	}
	after, err := g.store(u, &now[0], change)
	if err != nil {
		return 0, err
	}
	if now[0].Rev != s.Rev {
		return s.Rev, nil // it was changed meanwhile, and what is new was not sent yet
	}
	return after.Rev, nil
}

func (g *registries) post(ctx context.Context, a due, s stored, content map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.spec.URL, bytes.NewReader(encode(content)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The same record in the same state can come twice, when the answer was lost.
	req.Header.Set("Idempotency-Key", fmt.Sprintf("%s-%d", s.ID, s.Rev))
	if a.header != nil {
		plain, err := g.Open(a.header, headerAbout(a.database, a.name))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", string(plain))
	}
	res, err := g.HTTP().Do(req)
	if err != nil {
		return nil, problem{message: "the address did not answer"}
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, problem{message: "the address did not answer to the end"}
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, problem{message: fmt.Sprintf("the address answered %d", res.StatusCode)}
	}
	if len(a.spec.Back) == 0 {
		return nil, nil
	}
	var answer map[string]any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if err := d.Decode(&answer); err != nil {
		return nil, problem{message: "the address answered no JSON object, and a value of it is needed"}
	}
	return answer, nil
}
