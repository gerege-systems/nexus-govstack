package main

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// done is what an action did, for whoever set it off.
type done struct {
	Go    string       `json:"go,omitempty"`    // to a screen or an address
	Say   []string     `json:"say,omitempty"`   // on the screen
	Files []string     `json:"files,omitempty"` // that were made
	Bad   string       `json:"bad,omitempty"`   // why it stopped
	Wrong []FieldFault `json:"wrong,omitempty"`

	saves map[string]any
	sends []string
	pdfs  []incoming
}

// perform does the steps of an action. Calls go out here, outside of any
// transaction; what is to be kept is in done for the caller to write. id is the
// same when the same thing is tried again.
func (g *registration) perform(ctx context.Context, in *situation, a *application, act *Action, id string) (*done, error) {
	out := &done{saves: map[string]any{}}
	in.values = maps.Clone(in.values)
	st := in.judge()
	if !act.When.holds(in.service, st.sc) {
		return out, nil
	}
	var answer any
	for i, t := range act.Steps {
		sc := within(st.sc, "answer", answer)
		save := func() {
			for _, p := range t.Save {
				v := formula(p.Value, sc)
				out.saves[p.Name], in.values[p.Name] = v, v
			}
			st = in.judge()
		}
		switch t.Do {
		case doCall:
			got, skipped, err := g.call(ctx, a, t, sc, id+"-"+strconv.Itoa(i))
			var failed blockapi.CallError
			if errors.As(err, &failed) && (failed.Code == "HTTP_404" || failed.Code == "HTTP_422") {
				// The other system says no, which is an answer.
				out.Bad = say(in.lang, "NOT_FOUND", "")
				if own := t.Fail.in(in.lang); own != "" {
					out.Bad = filled(own, sc, nil)
				}
				return out, nil
			}
			if err != nil {
				return out, err
			}
			if skipped {
				continue
			}
			answer = got
			sc = within(st.sc, "answer", answer)
			if t.OK != "" && !truthy(formula(t.OK, sc)) {
				out.Bad = say(in.lang, "NOT_FOUND", "")
				if own := t.Fail.in(in.lang); own != "" {
					out.Bad = filled(own, sc, nil)
				}
				return out, nil
			}
			save()
		case doSet:
			save()
		case doValidate:
			out.Wrong = st.Faults
			if t.To != "" {
				out.Wrong = nil
				for _, f := range st.Faults {
					if f.Screen == t.To {
						out.Wrong = append(out.Wrong, f)
					}
				}
			}
			if len(out.Wrong) > 0 {
				out.Bad = say(in.lang, "INCOMPLETE", "")
				return out, nil
			}
		case doGo:
			out.Go = t.To
		case doSay:
			out.Say = append(out.Say, filled(t.Text.in(in.lang), sc, nil))
		case doSend:
			out.sends = append(out.sends, filled(t.Text.in(in.lang), sc, nil))
		case doPDF:
			page := in.service.template(t.Template)
			body, err := g.paper(ctx, g.DB(), in.service, page, sc, in.lang)
			if err != nil {
				return out, err
			}
			out.pdfs = append(out.pdfs, incoming{Name: strings.NewReplacer("/", "-", "\\", "-").Replace(cut(page.Name.in(in.lang), 200)) + ".pdf", Type: "application/pdf", Content: body, template: page.ID})
		}
	}
	return out, nil
}

// call makes the request of a step. A trial calls the connection that has
// "-test" after its name, and nobody when there is none.
func (g *registration) call(ctx context.Context, a *application, t *Step, sc scope, id string) (answer any, skipped bool, err error) {
	c := blockapi.Call{Connection: t.Connection, Method: t.Method, Path: filled(t.Path, sc, escapePath), Timeout: 20 * time.Second, ID: id}
	if a.Trial {
		c.Connection += "-test"
	}
	if len(t.Query) > 0 {
		q := url.Values{}
		for _, p := range t.Query {
			q.Set(p.Name, asText(formula(p.Value, sc)))
		}
		c.Path += "?" + q.Encode()
	}
	if t.Method != "GET" && t.Method != "DELETE" {
		c.Body, c.HasBody = body(t.Send, sc), true
	}
	_, answer, err = g.Do(ctx, c)
	var failed blockapi.CallError
	if a.Trial && errors.As(err, &failed) && failed.Code == "NO_CONNECTION" {
		return nil, true, nil
	}
	return answer, false, err
}

// keepDone writes what an action did into an application that is held.
func (g *registration) keepDone(ctx context.Context, tx pgx.Tx, a *application, d *done, given bool, by who) error {
	for name, v := range d.saves {
		if v == nil {
			delete(a.Values, name)
		} else {
			a.Values[name] = v
		}
	}
	if len(d.pdfs) > 0 {
		// They take the place of what was made from the same templates before.
		was, err := g.documents(ctx, tx, `WHERE application_id = $1 AND document = '' AND given = $2`, a.ID, given)
		if err != nil {
			return err
		}
		for _, x := range was {
			if x.template == "" || !slices.ContainsFunc(d.pdfs, func(f incoming) bool { return f.template == x.template }) {
				continue
			}
			if _, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1`, x.ID); err != nil {
				return err
			}
		}
	}
	for _, f := range d.pdfs {
		id, err := g.keep(ctx, tx, &a.ID, f, documentMeta{Template: f.template}, given, false, by)
		if err != nil {
			return err
		}
		d.Files = append(d.Files, id)
	}
	for _, text := range d.sends {
		if err := g.write(ctx, tx, a, false, "", text, by); err != nil {
			return err
		}
	}
	return nil
}

// ---- Bots ----

// again is how long a bot waits before it tries once more.
var again = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

const lease = 5 * time.Minute

// work does the task of one bot after another, until there is none.
func (g *registration) work(ctx context.Context) error {
	for {
		var task, application, role string
		var attempts int
		err := g.DB().QueryRow(ctx, `UPDATE tasks SET next_at = now() + make_interval(secs => $1), attempts = attempts + 1
			WHERE id = (SELECT id FROM tasks WHERE next_at <= now() AND state = 'open' ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id, application_id, role, attempts`, lease.Seconds()).
			Scan(&task, &application, &role, &attempts)
		if none(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := g.bot(ctx, task, application, role); err != nil {
			if ctx.Err() != nil {
				return err
			}
			if err := g.stumbled(ctx, task, application, attempts, err); err != nil {
				return err
			}
		}
	}
}

func (g *registration) bot(ctx context.Context, task, id, role string) error {
	a, err := g.application(ctx, g.DB(), id, "")
	if err != nil {
		return err
	}
	r := a.service.role(role)
	in, err := g.situation(ctx, g.DB(), a, a.service.languages()[0])
	if err != nil {
		return err
	}
	d, err := g.perform(ctx, in, a, a.service.action(r.Action), task)
	if err != nil {
		return err
	}
	decision := approved
	if d.Bad != "" {
		if r.Rejected == nil {
			return problem{Status: 409, Code: "REFUSED", Message: d.Bad}
		}
		decision = rejected
	}
	by := who{Actor: "bot", Person: a.service.title(r.Name)}
	return g.InTx(ctx, func(tx pgx.Tx) error {
		a, err := g.application(ctx, tx, id, forUpdate)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE tasks SET state = $2, closed_at = now(), next_at = NULL, problem = '', note = $3, operator = $4 WHERE id = $1 AND state = 'open'`,
			task, decision, g.Seal(encode(d.Bad), "task:"+task), by.Person)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := g.keepDone(ctx, tx, a, d, true, by); err != nil {
			return err
		}
		if err := g.note(ctx, tx, by, &a.ID, a.service.Key, "role "+decision, map[string]any{"role": role, "task": task}); err != nil {
			return err
		}
		return g.decided(ctx, tx, a, r, decision, by)
	})
}

// stumbled puts a bot's task off, or leaves it to an administrator when it has
// failed too often or will never succeed by itself.
func (g *registration) stumbled(ctx context.Context, task, application string, attempts int, cause error) error {
	var failed blockapi.CallError
	var p problem
	text, retry := "it failed inside the block", true
	switch {
	case errors.As(cause, &failed):
		text = failed.Error()
		retry = failed.Code == "CALL_FAILED" || failed.Code == "HTTP_429" || failed.Code == "HTTP_408" || strings.HasPrefix(failed.Code, "HTTP_5")
	case errors.As(cause, &p):
		text, retry = p.Code+": "+p.Message, false
	}
	var next *time.Time
	if retry && attempts <= len(again) {
		next = new(time.Now().Add(again[attempts-1]))
	}
	if _, err := g.DB().Exec(ctx, `UPDATE tasks SET next_at = $2, problem = $3 WHERE id = $1 AND state = 'open'`, task, next, cut(text, 500)); err != nil {
		return err
	}
	if next != nil {
		return nil
	}
	return g.note(ctx, g.DB(), who{Actor: "bot"}, &application, "", "bot stuck", map[string]any{"task": task})
}
