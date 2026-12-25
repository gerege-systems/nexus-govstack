package main

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// What the people of an institution do with applications. They see the tasks of
// their groups, and of an application what concerns the registrations that their
// role works for.

type task struct {
	ID          string     `json:"id"`
	Application string     `json:"application"`
	Role        string     `json:"role"`
	RoleName    string     `json:"roleName"`
	Entity      string     `json:"entity"`
	Groups      []string   `json:"groups"`
	Bot         bool       `json:"bot"`
	State       string     `json:"state"`
	Assignee    string     `json:"assignee"`
	Operator    string     `json:"operator"`
	Trial       bool       `json:"trial"`
	CreatedAt   time.Time  `json:"createdAt"`
	DueAt       *time.Time `json:"dueAt"`
	ClosedAt    *time.Time `json:"closedAt"`
	NextAt      *time.Time `json:"nextAt"`
	Problem     string     `json:"problem"`
	ServiceID   string     `json:"-"`
}

const taskColumns = `SELECT t.id, t.application_id, t.role, t.role_name, t.entity, t.groups, t.bot, t.state, t.assignee, t.operator, t.trial, t.created_at, t.due_at, t.closed_at, t.next_at, t.problem, t.service_id FROM tasks t `

type taskAnswer struct {
	task
	Number  *string `json:"number"`
	Service string  `json:"service"`
	Title   string  `json:"title"`
	Name    string  `json:"name"` // of the applicant, as far as it is known
	Unread  int     `json:"unread"`
}

func (g *registration) readTasks(r request, db querier, where string, args ...any) ([]task, error) {
	rows, err := db.Query(r.Context(), taskColumns+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[task])
}

func (g *registration) listTasks(r request) (any, error) {
	q := r.URL.Query()
	states := map[string][]string{"": {"open"}, "open": {"open"}, approved: {approved}, rejected: {rejected}, sentBack: {sentBack}, "closed": {approved, rejected, sentBack}, statePayment: {approved}}[q.Get("state")]
	if states == nil {
		return nil, invalid("state is open, closed, approved, rejected, sentBack or payment")
	}
	// Applications that are decided, and wait for money that this desk takes.
	unpaid := q.Get("state") == statePayment
	var p person
	if !r.Admin {
		var err error
		if p, err = g.Person(r, g.DB()); err != nil {
			return nil, err
		}
	}
	all, err := g.readTasks(r, g.DB(), `WHERE t.state = ANY ($1) AND ($2 OR NOT t.bot AND NOT t.trial AND (t.assignee = '' OR $7 OR lower(t.assignee) = lower($3)) AND t.groups && $4)
		AND ($5 = '' OR t.role = $5) AND (NOT $6 OR lower(t.assignee) = lower($3))
		AND (NOT $7 OR EXISTS (SELECT 1 FROM applications a WHERE a.id = t.application_id AND a.state = 'payment')) ORDER BY CASE WHEN t.state = 'open' THEN t.due_at END NULLS LAST, t.closed_at DESC NULLS LAST, t.created_at LIMIT 300`,
		states, r.Admin, p.UserName, nonNil(p.Groups), q.Get("role"), q.Get("mine") == "true", unpaid)
	if err != nil {
		return nil, err
	}
	out, about := []taskAnswer{}, map[string]*application{}
	ids := []string{}
	for _, t := range all {
		ids = append(ids, t.Application)
	}
	apps, err := g.applications(r.Context(), g.DB(), `WHERE a.id = ANY ($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		about[a.ID] = a
	}
	unread := map[string]int{}
	rows, err := g.DB().Query(r.Context(), `SELECT application_id, count(*) FROM messages WHERE application_id = ANY ($1::uuid[]) AND from_applicant AND read_at IS NULL GROUP BY 1`, ids)
	if err != nil {
		return nil, err
	}
	var id string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&id, &n}, func() error { unread[id] = n; return nil }); err != nil {
		return nil, err
	}
	look := strings.ToLower(strings.TrimSpace(q.Get("q")))
	for _, t := range all {
		a := about[t.Application]
		if role := t.Role; a == nil || unpaid && (a.service.role(role) == nil || !a.service.role(role).Cash) {
			continue
		}
		one := taskAnswer{task: t, Number: a.Number, Service: a.service.Key, Title: a.service.title(a.service.Name), Name: a.who(), Unread: unread[a.ID]}
		if number := ""; look != "" {
			if a.Number != nil {
				number = *a.Number
			}
			if !strings.Contains(strings.ToLower(number+"\n"+one.Title+"\n"+one.Name), look) {
				continue
			}
		}
		out = append(out, one)
	}
	return map[string]any{"tasks": out}, nil
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// who is what to call the applicant in a list.
func (a *application) who() string {
	if name, _ := a.Claims["name"].(string); name != "" {
		return name
	}
	return a.Name
}

// desk is a task as the one who opened it may see it.
type desk struct {
	task
	a    *application
	role *Role
	me   person // empty for an administrator
}

// desk reads a task that the caller may see, and holds its application when it
// is for a change.
func (g *registration) desk(r request, db querier, change bool) (*desk, error) {
	return g.anyDesk(r, db, change, false)
}

// anyDesk is desk, also after the decision when it still takes the money.
func (g *registration) anyDesk(r request, db querier, change, money bool) (*desk, error) {
	all, err := g.readTasks(r, db, `WHERE t.id::text = $1`, r.Param("id"))
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, missing("task")
	}
	d := &desk{task: all[0]}
	if !r.Admin {
		if d.me, err = g.Person(r, db); err != nil {
			return nil, err
		}
		if d.Bot || d.Trial || !slices.ContainsFunc(d.Groups, func(name string) bool { return slices.Contains(d.me.Groups, name) }) {
			return nil, missing("task")
		}
	}
	lock := ""
	if change {
		lock = forUpdate
	}
	if d.a, err = g.application(r.Context(), db, d.Application, lock); err != nil {
		return nil, err
	}
	if change {
		// It may have been decided while the application was held by another.
		if all, err = g.readTasks(r, db, `WHERE t.id = $1`, d.ID); err != nil {
			return nil, err
		}
		d.task = all[0]
		switch {
		case d.Bot:
			return nil, conflict("BOT", "this is done by the block itself")
		case d.State != "open" && (!money || !d.owing()):
			return nil, conflict("OVER", "it was decided already")
		case d.State == "open" && d.Assignee != "" && !strings.EqualFold(d.Assignee, d.me.UserName) && !r.Admin:
			return nil, conflict("TAKEN", d.Operator+" has taken it")
		}
	}
	d.role = d.a.service.role(d.Role)
	return d, nil
}

// owing is whether the application was decided, or a result waits for a payment,
// and the desk still takes the money for it.
func (d *desk) owing() bool {
	role := d.a.service.role(d.Role)
	return role != nil && role.Cash && d.State == approved && (d.a.State == statePayment || len(d.a.Flow.Unpaid) > 0)
}

func (d *desk) name() string { return d.me.Name }

// concerns is whether something of these registrations is this role's business.
func (o *Role) concerns(registrations []string) bool {
	return len(o.Registrations) == 0 || len(registrations) == 0 || slices.ContainsFunc(registrations, func(id string) bool { return slices.Contains(o.Registrations, id) })
}

// relevant are the elements that a role sees: without those that only other
// registrations need, and blocks that have nothing left.
func (o *Role) relevant(all []*Element) []*Element {
	out := []*Element{}
	for _, e := range all {
		if !o.concerns(e.Registrations) || e.Type == typeButton {
			continue
		}
		if e.Type == typeBlock {
			c := *e
			if c.Elements = o.relevant(e.Elements); len(c.Elements) == 0 {
				continue
			}
			e = &c
		}
		out = append(out, e)
	}
	return out
}

func (g *registration) readTask(r request) (any, error) {
	d, err := g.desk(r, g.DB(), false)
	if err != nil {
		return nil, err
	}
	if err := g.note(r.Context(), g.DB(), r.By, &d.a.ID, d.a.service.Key, "looked at", map[string]any{"task": d.ID}); err != nil {
		return nil, err
	}
	return g.showDesk(r, d)
}

func (g *registration) showDesk(r request, d *desk) (map[string]any, error) {
	ctx, a, s := r.Context(), d.a, d.a.service
	in, st, err := g.judge(ctx, g.DB(), a, lang(r.Request))
	if err != nil {
		return nil, err
	}
	catalogs, err := g.catalogs(ctx, g.DB(), s)
	if err != nil {
		return nil, err
	}
	names, err := g.institutionNames(ctx)
	if err != nil {
		return nil, err
	}
	// What the applicant wrote, and what other roles added.
	parts, seen := []map[string]any{}, []*Element{}
	part := func(id string, name Text, all []*Element) {
		if elements := d.role.relevant(all); len(elements) > 0 {
			seen = append(seen, elements...)
			parts = append(parts, map[string]any{"id": id, "name": name, "elements": publicElements(elements, catalogs)})
		}
	}
	for _, c := range s.Screens {
		if slices.Contains(st.Screens, c.ID) {
			part(c.ID, c.Name, c.Elements)
		}
	}
	for _, o := range s.Roles {
		if o.ID != d.Role && d.role.concerns(o.Registrations) && len(o.Elements) > 0 {
			part(o.ID, o.Name, o.Elements)
		}
	}
	values, shown := map[string]any{}, []string{}
	each(slices.Concat(seen, d.role.Elements), func(e *Element) {
		if st.shown[e.ID] {
			shown = append(shown, e.ID)
			if v, there := st.Values[e.ID]; there {
				values[e.ID] = v
			}
		}
	})
	changed := map[string]change{}
	for id, c := range a.changes() {
		if slices.Contains(shown, id) {
			changed[id] = c
		}
	}
	documents, needs, err := g.papers(r, g.DB(), d, st)
	if err != nil {
		return nil, err
	}
	fees := []map[string]any{}
	for _, f := range st.Fees {
		if x := s.registration(f.Registration); d.role.concerns([]string{x.ID}) {
			fees = append(fees, map[string]any{"id": f.ID, "name": byID(x.Fees, f.ID, func(f *Fee) string { return f.ID }).Name, "amount": f.Amount, "currency": f.Currency, "paid": f.Paid, "due": f.Due, "before": f.Before})
		}
	}
	registrations := []map[string]any{}
	for _, x := range s.Registrations {
		if slices.Contains(st.chosen(), x.ID) && d.role.concerns([]string{x.ID}) {
			registrations = append(registrations, map[string]any{"id": x.ID, "name": x.Name, "entity": names[x.Entity], "basis": x.Basis})
		}
	}
	summary, history, err := g.summary(ctx, a, false)
	if err != nil {
		return nil, err
	}
	said, err := g.messages(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	may, err := g.mayWrite(ctx, a, false)
	if err != nil {
		return nil, err
	}
	decisions := []string{}
	for name, o := range map[string]*Outcome{approved: d.role.Approved, rejected: d.role.Rejected, sentBack: d.role.SentBack} {
		if o != nil {
			decisions = append(decisions, name)
		}
	}
	slices.Sort(decisions)
	mine := publicElements(d.role.Elements, catalogs)
	faults := in.wrong(st, d.Role, d.role.Elements)
	if faults == nil {
		faults = []FieldFault{}
	}
	return map[string]any{"task": d.task, "application": summary, "applicant": a.who(), "history": history, "parts": parts, "elements": mine, "values": values, "shown": shown,
		"texts": in.texts(st, slices.Concat(seen, d.role.Elements)), "faults": faults, "changed": changed, "documents": documents, "needs": needs, "fees": fees,
		"registrations": registrations, "messages": said, "mayWrite": may, "decisions": decisions, "edits": d.role.Edits, "cash": d.role.Cash && (d.State == "open" || d.owing()), "mustClaim": d.role.Claim, "links": nonNil(a.Links),
		"languages": s.languages()}, nil
}

// paperNeed is a document that has to be there before the role approves.
type paperNeed struct {
	Document string   `json:"document"`
	Name     Text     `json:"name"`
	How      []string `json:"how"`
	Optional bool     `json:"optional"`
	There    bool     `json:"there"`
	Seen     string   `json:"seen"`   // who saw the original
	Adds     bool     `json:"adds"`   // the role puts it there
	Result   bool     `json:"result"` // it is what the registration gives
	Makes    bool     `json:"makes"`  // from a template
	Signed   bool     `json:"signed"` // it has to be put there signed
}

// about are the registrations that ask for a document, or give it.
func (s *Service) about(document string) []string {
	var out []string
	for _, x := range s.Registrations {
		if slices.ContainsFunc(x.Documents, func(n *Need) bool { return n.Document == document }) || slices.ContainsFunc(x.Results, func(r *Result) bool { return r.Document == document }) {
			out = append(out, x.ID)
		}
	}
	return out
}

// adds is whether it is for a role to put a document there.
func (o *Role) adds(document string) bool {
	return slices.ContainsFunc(o.Documents, func(n *Need) bool { return n.Document == document })
}

// papers are the documents that a role sees, and those that it needs.
func (g *registration) papers(r request, db querier, d *desk, st *State) ([]*document, []paperNeed, error) {
	s := d.a.service
	all, err := g.documents(r.Context(), db, `WHERE application_id = $1 ORDER BY created_at`, d.a.ID)
	if err != nil {
		return nil, nil, err
	}
	there := map[string]*document{}
	all = slices.DeleteFunc(all, func(x *document) bool {
		if !d.role.concerns(s.about(x.Document)) {
			return true
		}
		there[x.Document] = x
		return false
	})
	needs := []paperNeed{}
	for _, n := range st.Documents {
		if d.role.concerns(n.Registrations) {
			needs = append(needs, paperNeed{Document: n.Document, Name: s.document(n.Document).Name, How: n.How, Optional: n.Optional, There: there[n.Document] != nil, Seen: d.a.Seen[n.Document]})
		}
	}
	for _, n := range d.role.Documents {
		if n.When.holds(s, st.sc) {
			needs = append(needs, paperNeed{Document: n.Document, Name: s.document(n.Document).Name, How: []string{n.How}, Optional: n.Optional, There: there[n.Document] != nil, Seen: d.a.Seen[n.Document], Adds: true})
		}
	}
	for _, res := range st.Results {
		if slices.Contains(d.role.Gives, res.Document) {
			x := there[res.Document]
			needs = append(needs, paperNeed{Document: res.Document, Name: s.document(res.Document).Name, How: []string{}, Result: true, Adds: true, Makes: res.result.Template != "", Signed: res.result.needsHand(),
				There: x != nil && (x.Signed || !res.result.needsHand())})
		}
	}
	return all, needs, nil
}

// atDesk does something with a task's application and shows it as it is then.
func (g *registration) atDesk(r request, do func(tx pgx.Tx, d *desk) error) (any, error) {
	return g.atAnyDesk(r, false, do)
}

func (g *registration) atAnyDesk(r request, money bool, do func(tx pgx.Tx, d *desk) error) (any, error) {
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		d, err := g.anyDesk(r, tx, true, money)
		if err != nil {
			return err
		}
		return do(tx, d)
	}); err != nil {
		return nil, err
	}
	d, err := g.desk(r, g.DB(), false)
	if err != nil {
		return nil, err
	}
	return g.showDesk(r, d)
}

func (g *registration) claim(take bool) handler {
	return func(r request) (any, error) {
		return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
			user, name, action := "", "", "released"
			if take {
				if d.me.UserName == "" {
					return conflict("NOT_AN_OPERATOR", "an administrator does not take tasks")
				}
				user, name, action = d.me.UserName, d.name(), "claimed"
			}
			if _, err := tx.Exec(r.Context(), `UPDATE tasks SET assignee = $2, operator = $3 WHERE id = $1`, d.ID, user, name); err != nil {
				return err
			}
			return g.note(r.Context(), tx, r.By, &d.a.ID, d.a.service.Key, action, map[string]any{"task": d.ID})
		})
	}
}

// putValues takes what an operator filled in: the fields of their role, and the
// applicant's when they may correct them, which is remembered.
func (d *desk) putValues(values map[string]any, by string) error {
	own, theirs := map[string]*Element{}, map[string]*Element{}
	each(d.role.Elements, func(e *Element) {
		if e.isField() && e.Formula == "" && !e.ReadOnly {
			own[e.ID] = e
		}
	})
	each(d.role.relevant(d.a.service.screenElements()), func(e *Element) {
		if e.isField() && e.Formula == "" {
			theirs[e.ID] = e
		}
	})
	for name, v := range values {
		if err := notTooLong(name, v, d.a.Values[name]); err != nil {
			return err
		}
		if own[name] == nil {
			if theirs[name] == nil || !d.role.Edits {
				return invalid(name + " is not for this role to fill in")
			}
			if equal(d.a.Values[name], v) && !isTable(v) {
				continue
			}
			if d.a.Changed == nil {
				d.a.Changed = map[string]change{}
			}
			c, before := d.a.Changed[name]
			if !before {
				c.From = d.a.Values[name]
			}
			c.By, c.At = by, time.Now()
			d.a.Changed[name] = c
		}
		if v == nil {
			delete(d.a.Values, name)
		} else {
			d.a.Values[name] = v
		}
	}
	return nil
}

func isTable(v any) bool { _, is := v.([]any); return is }

func (g *registration) changeTask(r request) (any, error) {
	var in struct {
		Values map[string]any `json:"values"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
		if err := d.putValues(in.Values, d.name()); err != nil {
			return err
		}
		names := []string{}
		for name := range in.Values {
			names = append(names, name)
		}
		slices.Sort(names)
		if err := g.note(r.Context(), tx, r.By, &d.a.ID, d.a.service.Key, "values changed", map[string]any{"task": d.ID, "fields": names}); err != nil {
			return err
		}
		return g.save(r.Context(), tx, d.a)
	})
}

// actTask is a button of a role's screen, or a field of it that changed.
func (g *registration) actTask(r request) (any, error) {
	var in struct {
		Values map[string]any `json:"values"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	var d *desk
	put := func(more func(tx pgx.Tx, d *desk) error) error {
		return g.InTx(r.Context(), func(tx pgx.Tx) (err error) {
			if d, err = g.desk(r, tx, true); err != nil {
				return err
			}
			if err := more(tx, d); err != nil {
				return err
			}
			return g.save(r.Context(), tx, d.a)
		})
	}
	if err := put(func(_ pgx.Tx, d *desk) error { return d.putValues(in.Values, d.name()) }); err != nil {
		return nil, err
	}
	situation, st, err := g.judge(r.Context(), g.DB(), d.a, lang(r.Request))
	if err != nil {
		return nil, err
	}
	e := trigger(d.role.Elements, r.Param("element"))
	if e == nil || !st.shown[e.ID] {
		return nil, missing("button")
	}
	did, err := g.perform(r.Context(), situation, d.a, d.a.service.action(e.Action), d.ID+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err != nil {
		return nil, err
	}
	if err := put(func(tx pgx.Tx, d *desk) error { return g.keepDone(r.Context(), tx, d.a, did, true, r.By) }); err != nil {
		return nil, err
	}
	out, err := g.showDesk(r, d)
	if err == nil {
		out["did"] = did
	}
	return out, err
}

func (g *registration) addToTask(r request) (any, error) {
	var f incoming
	if err := r.Read(&f); err != nil {
		return nil, err
	}
	return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
		_, st, err := g.judge(r.Context(), tx, d.a, "")
		if err != nil {
			return err
		}
		if slices.Contains(d.role.Gives, f.Document) {
			for _, res := range st.Results {
				if res.Document == f.Document {
					if err := f.fits(d.a.service.document(f.Document)); err != nil {
						return err
					}
					_, err := g.prepare(r.Context(), tx, d.a, st, res, &f, r.By)
					return err
				}
			}
			return conflict("NO_RESULT", "this applicant does not get that")
		}
		if !d.role.adds(f.Document) && (!d.role.Edits || !d.role.concerns(d.a.service.about(f.Document))) {
			return forbidden("this role does not add that document")
		}
		if _, err := g.add(r.Context(), tx, d.a, f, true, r.By); err != nil {
			return err
		}
		return g.save(r.Context(), tx, d.a)
	})
}

func (g *registration) removeFromTask(r request) (any, error) {
	return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
		all, err := g.documents(r.Context(), tx, `WHERE id::text = $1 AND application_id = $2 AND NOT result`, r.Param("document"), d.a.ID)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return missing("document")
		}
		if !d.role.adds(all[0].Document) && (!d.role.Edits || !d.role.concerns(d.a.service.about(all[0].Document))) {
			return forbidden("this role does not take documents away")
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM documents WHERE id = $1`, all[0].ID); err != nil {
			return err
		}
		return g.note(r.Context(), tx, r.By, &d.a.ID, d.a.service.Key, "document removed", map[string]any{"document": all[0].Document})
	})
}

func (g *registration) downloadFromTask(r request) (any, error) {
	d, err := g.desk(r, g.DB(), false)
	if err != nil {
		return nil, err
	}
	_, st, err := g.judge(r.Context(), g.DB(), d.a, "")
	if err != nil {
		return nil, err
	}
	all, _, err := g.papers(r, g.DB(), d, st)
	if err != nil {
		return nil, err
	}
	x := byID(all, r.Param("document"), func(x *document) string { return x.ID })
	if x == nil {
		return nil, missing("document")
	}
	if err := g.note(r.Context(), g.DB(), r.By, &d.a.ID, d.a.service.Key, "document read", map[string]any{"document": x.Document}); err != nil {
		return nil, err
	}
	return g.contents(r.Context(), g.DB(), x)
}

// makeResult prints a result from its template, for the operator to look at, or
// to sign and put back.
func (g *registration) makeResult(r request) (any, error) {
	return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
		_, st, err := g.judge(r.Context(), tx, d.a, "")
		if err != nil {
			return err
		}
		for _, res := range st.Results {
			if res.Document == r.Param("document") && slices.Contains(d.role.Gives, res.Document) && res.result.Template != "" {
				_, err := g.prepare(r.Context(), tx, d.a, st, res, nil, r.By)
				return err
			}
		}
		return missing("result")
	})
}

// seen notes that the original of a document was shown at the desk, or that it
// was signed there.
func (g *registration) seen(r request) (any, error) {
	var in struct {
		Seen bool `json:"seen"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	return g.atDesk(r, func(tx pgx.Tx, d *desk) error {
		id := r.Param("document")
		if d.a.service.document(id) == nil || !d.role.adds(id) && !d.role.concerns(d.a.service.about(id)) {
			return missing("document")
		}
		if d.a.Seen == nil {
			d.a.Seen = map[string]string{}
		}
		delete(d.a.Seen, id)
		if in.Seen {
			d.a.Seen[id] = firstOf(d.name(), r.By.Person, r.By.Actor)
		}
		if err := g.note(r.Context(), tx, r.By, &d.a.ID, d.a.service.Key, "original seen", map[string]any{"document": id, "seen": in.Seen}); err != nil {
			return err
		}
		return g.save(r.Context(), tx, d.a)
	})
}

func firstOf(all ...string) string {
	for _, s := range all {
		if s != "" {
			return s
		}
	}
	return ""
}

// takeCash notes what was paid at the desk.
func (g *registration) takeCash(r request) (any, error) {
	var in struct {
		Receipt string `json:"receipt"`
	}
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	if in.Receipt = strings.TrimSpace(in.Receipt); in.Receipt == "" || len(in.Receipt) > 200 {
		return nil, invalid("receipt is the number of the receipt")
	}
	return g.atAnyDesk(r, true, func(tx pgx.Tx, d *desk) error {
		if !d.role.Cash {
			return forbidden("this role takes no money")
		}
		_, st, err := g.judge(r.Context(), tx, d.a, "")
		if err != nil {
			return err
		}
		p := payment{Method: "cash", State: "paid", Reference: in.Receipt}
		cents := 0.0
		for _, f := range st.Fees {
			if f.Due > 0 && (p.Currency == "" || p.Currency == f.Currency) {
				p.Currency = f.Currency
				p.Fees = append(p.Fees, paidFee{f.ID, f.Registration, f.Due})
				cents += f.Due * 100
			}
		}
		if len(p.Fees) == 0 {
			return conflict("NOTHING_DUE", "there is nothing to pay")
		}
		p.Amount = tidy(cents / 100).(float64)
		if _, err := g.addPayment(r.Context(), tx, d.a, p, r.By); err != nil {
			return err
		}
		return g.paidUp(r.Context(), tx, d.a, r.By)
	})
}

func (g *registration) writeFromTask(r request) (any, error) {
	var in written
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	d, err := g.desk(r, g.DB(), false)
	if err != nil {
		return nil, err
	}
	may, err := g.mayWrite(r.Context(), d.a, false)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, conflict("NO_MESSAGES", "this service has no messages from the office")
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		return g.write(r.Context(), tx, d.a, false, firstOf(d.name(), d.a.service.title(d.role.Name)), in.Text, r.By)
	}); err != nil {
		return nil, err
	}
	all, err := g.messages(r.Context(), d.a.ID)
	return created(map[string]any{"messages": all}), err
}

func (g *registration) readTaskMessages(r request) (any, error) {
	d, err := g.desk(r, g.DB(), false)
	if err != nil {
		return nil, err
	}
	return gone(), g.readBy(r.Context(), d.a.ID, false)
}

type decision struct {
	Decision string         `json:"decision"`
	Note     string         `json:"note"`
	Marks    []Mark         `json:"marks"`
	Values   map[string]any `json:"values"`
}

func (g *registration) decide(r request) (any, error) {
	var in decision
	if err := r.Read(&in); err != nil {
		return nil, err
	}
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		d, err := g.desk(r, tx, true)
		if err != nil {
			return err
		}
		return g.decideTask(r, tx, d, in)
	}); err != nil {
		return nil, err
	}
	return g.readTask(r)
}

func (g *registration) decideTask(r request, tx pgx.Tx, d *desk, in decision) error {
	ctx, s := r.Context(), d.a.service
	o := map[string]*Outcome{approved: d.role.Approved, rejected: d.role.Rejected, sentBack: d.role.SentBack}[in.Decision]
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case o == nil:
		return invalid("this role does not decide so")
	case len(in.Note) > 10_000 || len(in.Marks) > 200:
		return invalid("the note is too long")
	case in.Decision != approved && in.Note == "" && len(in.Marks) == 0:
		return invalid("say why in note")
	case d.role.Claim && d.Assignee == "":
		return conflict("NOT_CLAIMED", "take the task first")
	}
	if err := d.putValues(in.Values, d.name()); err != nil {
		return err
	}
	fields := s.fields()
	for _, m := range in.Marks {
		if (m.Field == "") == (m.Document == "") || m.Field != "" && fields[m.Field] == nil || m.Document != "" && s.document(m.Document) == nil || len(m.Note) > 2000 {
			return invalid("a mark is of a field or of a document, with a note")
		}
	}
	if in.Decision == approved {
		if err := g.complete(r, tx, d); err != nil {
			return err
		}
	}
	if in.Decision == sentBack && len(o.To) == 0 {
		d.a.Marks = in.Marks
	}
	operator := firstOf(d.name(), r.By.Person, r.By.Actor)
	if _, err := tx.Exec(ctx, `UPDATE tasks SET state = $2, closed_at = now(), assignee = $3, operator = $4, note = $5 WHERE id = $1`,
		d.ID, in.Decision, firstOf(d.Assignee, d.me.UserName), operator, g.Seal(encode(in.Note), "task:"+d.ID)); err != nil {
		return err
	}
	if err := g.note(ctx, tx, r.By, &d.a.ID, s.Key, "role "+in.Decision, map[string]any{"task": d.ID, "role": d.Role, "marks": len(in.Marks)}); err != nil {
		return err
	}
	return g.decided(ctx, tx, d.a, d.role, in.Decision, r.By)
}

// complete is whether a role may approve: its own fields are filled in, and the
// documents that it needs are there.
func (g *registration) complete(r request, tx pgx.Tx, d *desk) error {
	in, st, err := g.judge(r.Context(), tx, d.a, lang(r.Request))
	if err != nil {
		return err
	}
	faults := in.wrong(st, d.Role, d.role.Elements)
	// Originals are looked at by the time that somebody hands over a result or
	// closes the application.
	last := len(d.role.Gives) > 0 || slices.Contains(d.role.Approved.To, theEnd)
	_, needs, err := g.papers(r, tx, d, st)
	if err != nil {
		return err
	}
	for _, n := range needs {
		code := ""
		switch {
		case n.Optional:
		case n.Adds && !n.There && (!n.Result || n.Signed):
			code = "DOCUMENT"
		case last && !n.Result && n.Seen == "" && (slices.Contains(n.How, "bring") || slices.Contains(n.How, "sign")):
			code = "ORIGINAL"
		}
		if code != "" {
			faults = append(faults, FieldFault{d.Role, n.Document, code, say(in.lang, code, n.Name.in(in.lang))})
		}
	}
	// After the last decision nobody can fill in what a fee is worked out from.
	ends := slices.Contains(d.role.Approved.To, theEnd) && len(d.a.Flow.Waiting) == 0
	if ends {
		if err := tx.QueryRow(r.Context(), `SELECT NOT EXISTS (SELECT 1 FROM tasks WHERE application_id = $1 AND state = 'open' AND id <> $2)`, d.a.ID, d.ID).Scan(&ends); err != nil {
			return err
		}
	}
	for _, f := range st.Fees {
		code := ""
		switch {
		case d.role.Cash && f.Before == "" && f.Due > 0:
			code = "UNPAID"
		case ends && f.Amount == nil && f.owed():
			code = "FEE"
		}
		if code != "" {
			name := byID(d.a.service.registration(f.Registration).Fees, f.ID, func(f *Fee) string { return f.ID }).Name.in(in.lang)
			faults = append(faults, FieldFault{d.Role, f.ID, code, say(in.lang, code, name)})
		}
	}
	if len(faults) > 0 {
		return problem{Status: http.StatusUnprocessableEntity, Code: "INCOMPLETE", Message: say(in.lang, "INCOMPLETE", ""), Details: faults}
	}
	return nil
}

// retryTask has a bot that is stuck try again.
func (g *registration) retryTask(r request) (any, error) {
	tag, err := g.DB().Exec(r.Context(), `UPDATE tasks SET next_at = now(), attempts = 0, problem = '' WHERE id::text = $1 AND bot AND state = 'open'`, r.Param("id"))
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, missing("bot's task that is stuck")
	}
	return blockapi.Accepted(map[string]any{"id": r.Param("id")}), g.note(r.Context(), g.DB(), r.By, nil, "", "bot retried", map[string]any{"task": r.Param("id")})
}
