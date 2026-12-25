package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// An application goes from role to role by what each decides. Where it is are
// its open tasks, and the roles that wait: for a payment, or for the others who
// are at work on it.

type flow struct {
	Waiting []waiting `json:"waiting,omitempty"`
	Resume  []string  `json:"resume,omitempty"` // the roles that had it when it was sent back
	Refused bool      `json:"refused,omitempty"`
	Unpaid  []string  `json:"unpaid,omitempty"` // results that a role gave, and that wait for a payment: the ids of their files
}

type waiting struct {
	Role string `json:"role"`
	Why  string `json:"why"` // payment or others
}

// mover moves one application, in one transaction that holds its row.
type mover struct {
	g     *registration
	tx    pgx.Tx
	a     *application
	st    *State
	by    who
	open  []string // roles with an open task
	steps int
}

func (g *registration) mover(ctx context.Context, tx pgx.Tx, a *application, by who) (*mover, error) {
	_, st, err := g.judge(ctx, tx, a, "")
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT role FROM tasks WHERE application_id = $1 AND state = 'open'`, a.ID)
	if err != nil {
		return nil, err
	}
	m := &mover{g: g, tx: tx, a: a, st: st, by: by}
	m.open, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return m, err
}

// enter gives the application to roles.
func (m *mover) enter(ctx context.Context, roles []string) error {
	for _, id := range roles {
		if id == theEnd {
			continue
		}
		if m.steps++; m.steps > 500 {
			return conflict("CIRCLE", "the application goes round in a circle")
		}
		if slices.Contains(m.open, id) || slices.ContainsFunc(m.a.Flow.Waiting, func(w waiting) bool { return w.Role == id }) {
			continue
		}
		r := m.a.service.role(id)
		if !r.When.holds(m.a.service, m.st.sc) || !m.concerns(r) {
			next := []string{theEnd}
			if r.Approved != nil {
				next = r.Approved.To
			}
			if err := m.enter(ctx, next); err != nil {
				return err
			}
			continue
		}
		switch {
		case m.unpaid(id):
			m.a.Flow.Waiting = append(m.a.Flow.Waiting, waiting{id, "payment"})
		case r.WaitForOthers:
			m.a.Flow.Waiting = append(m.a.Flow.Waiting, waiting{id, "others"})
		default:
			if err := m.task(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// concerns is whether a role works for one of the chosen registrations.
func (m *mover) concerns(r *Role) bool {
	chosen := m.st.chosen()
	return len(r.Registrations) == 0 || slices.ContainsFunc(r.Registrations, func(id string) bool { return slices.Contains(chosen, id) })
}

func (m *mover) unpaid(before string) bool {
	return slices.ContainsFunc(m.st.Fees, func(f FeeState) bool { return f.Before == before && !f.Paid })
}

// owed is whether a fee has to be paid before a result is handed over. One that
// is to be paid before a role that is still to come is not due yet. One that
// grew after its role had the application is.
func (f FeeState) owed() bool { return !f.Paid && (f.Before == "" || f.Before == theEnd || f.late) }

func (m *mover) owed() bool { return slices.ContainsFunc(m.st.Fees, FeeState.owed) }

// release hands over what waited for a payment, when nothing is owed any more.
func (m *mover) release(ctx context.Context) error {
	if len(m.a.Flow.Unpaid) == 0 || m.owed() {
		return nil
	}
	for _, r := range m.st.Results {
		d, err := m.g.resultOf(ctx, m.tx, m.a, r.Document)
		if err != nil {
			return err
		}
		if d == nil || !slices.Contains(m.a.Flow.Unpaid, d.ID) {
			continue
		}
		if err := m.give(ctx, r, false); err != nil {
			return err
		}
	}
	return nil
}

func (m *mover) task(ctx context.Context, r *Role) error {
	s := m.a.service
	names := []string{}
	for _, id := range m.st.chosen() {
		if len(r.Registrations) == 0 || slices.Contains(r.Registrations, id) {
			names = append(names, s.title(s.registration(id).Name))
		}
	}
	var due, next *time.Time
	now := time.Now()
	if r.Days > 0 {
		due = new(now.AddDate(0, 0, r.Days))
	}
	if r.Kind == "bot" {
		next = &now
	}
	groups := r.Groups
	if groups == nil {
		groups = []string{}
	}
	var id string
	if err := m.tx.QueryRow(ctx, `INSERT INTO tasks (application_id, service_id, role, role_name, registrations, entity, groups, bot, trial, due_at, next_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		m.a.ID, m.a.ServiceID, r.ID, s.title(r.Name), names, r.Entity, groups, r.Kind == "bot", m.a.Trial, due, next).Scan(&id); err != nil {
		return err
	}
	m.open = append(m.open, r.ID)
	if r.Kind == "bot" || m.a.Trial {
		return nil
	}
	return m.g.Broadcast(ctx, m.tx, permProcess, eventTask, map[string]any{"task": id, "application": m.a.ID, "service": s.Key, "role": r.ID, "groups": groups})
}

// reach is whether an application can come from one role to another.
func (s *Service) reach(from, to string) bool {
	seen := map[string]bool{}
	var walk func(id string) bool
	walk = func(id string) bool {
		r := s.role(id)
		if r == nil || seen[id] {
			return false
		}
		seen[id] = true
		for _, o := range []*Outcome{r.Approved, r.Rejected, r.SentBack} {
			if o != nil && slices.ContainsFunc(o.To, func(next string) bool { return next == to || walk(next) }) {
				return true
			}
		}
		return false
	}
	return walk(from)
}

// settle lets go of the roles that need not wait any more, and ends the
// application when nobody has it.
func (m *mover) settle(ctx context.Context) error {
	if err := m.release(ctx); err != nil {
		return err
	}
	for {
		held := m.a.Flow.Waiting
		at := slices.IndexFunc(held, func(w waiting) bool {
			if w.Why == "payment" {
				return !m.unpaid(w.Role)
			}
			others := slices.Clone(m.open)
			for _, o := range held {
				if o.Role != w.Role {
					others = append(others, o.Role)
				}
			}
			return !slices.ContainsFunc(others, func(id string) bool { return m.a.service.reach(id, w.Role) })
		})
		if at < 0 && len(m.open) == 0 && len(held) > 0 {
			// Those that wait for each other would wait for ever.
			at = slices.IndexFunc(held, func(w waiting) bool { return w.Why == "others" })
		}
		if at < 0 {
			break
		}
		w := held[at]
		m.a.Flow.Waiting = slices.Delete(slices.Clone(held), at, at+1)
		if m.steps++; m.steps > 500 {
			return conflict("CIRCLE", "the application goes round in a circle")
		}
		if w.Why == "payment" {
			if err := m.enter(ctx, []string{w.Role}); err != nil {
				return err
			}
		} else if err := m.task(ctx, m.a.service.role(w.Role)); err != nil {
			return err
		}
	}
	switch {
	case len(m.open) > 0:
		m.a.State = statePending
	case len(m.a.Flow.Waiting) > 0:
		return m.state(ctx, statePayment)
	default:
		if err := m.finish(ctx); err != nil {
			return err
		}
	}
	m.expect()
	return nil
}

// finish is when everybody has approved: what the applicant gets is made, and
// handed over when it is paid for.
func (m *mover) finish(ctx context.Context) error {
	for _, r := range m.st.Results {
		if err := m.give(ctx, r, false); err != nil {
			return err
		}
	}
	if m.owed() {
		return m.state(ctx, statePayment)
	}
	m.a.EndedAt = new(time.Now())
	return m.state(ctx, stateApproved)
}

// state changes the state, and tells the applicant and whoever listens.
func (m *mover) state(ctx context.Context, to string) error {
	if m.a.State == to {
		return nil
	}
	m.a.State = to
	if err := m.g.note(ctx, m.tx, m.by, &m.a.ID, m.a.service.Key, to, nil); err != nil {
		return err
	}
	if m.a.Trial {
		return nil
	}
	if to != statePending {
		if err := m.g.notice(ctx, m.tx, m.a, to); err != nil {
			return err
		}
	}
	return m.g.announce(ctx, m.tx, m.a)
}

// announce tells the system through which the application came.
func (g *registration) announce(ctx context.Context, tx pgx.Tx, a *application) error {
	id, isClient := strings.CutPrefix(a.Client, "client:")
	if a.Trial || !isClient {
		return nil
	}
	return g.Publish(ctx, tx, id, eventApplication, map[string]any{"application": a.ID, "number": a.Number, "service": a.service.Key, "state": a.State})
}

// expect works out when it should be ready: what the roles that are left take,
// if all of them approve.
func (m *mover) expect() {
	if m.a.ended() {
		return
	}
	s := m.a.service
	took := map[string]int{} // from each role to the end; one that comes round to itself adds nothing
	var longest func(ids []string) int
	longest = func(ids []string) int {
		most := 0
		for _, id := range ids {
			r := s.role(id)
			if r == nil {
				continue
			}
			if _, known := took[id]; !known {
				took[id] = 0
				days := 0
				if m.concerns(r) && r.When.holds(s, m.st.sc) {
					days = r.Days
				}
				if r.Approved != nil {
					days += longest(r.Approved.To)
				}
				took[id] = days
			}
			most = max(most, took[id])
		}
		return most
	}
	at := slices.Clone(m.open)
	for _, w := range m.a.Flow.Waiting {
		at = append(at, w.Role)
	}
	m.a.DueAt = nil
	if days := longest(at); days > 0 {
		m.a.DueAt = new(time.Now().AddDate(0, 0, days))
	}
}

// send is when the applicant sends it, the first time or corrected.
func (g *registration) send(ctx context.Context, tx pgx.Tx, a *application, by who) error {
	m, err := g.mover(ctx, tx, a, by)
	if err != nil {
		return err
	}
	to := a.service.Start
	action := "sent"
	if a.State == stateSentBack {
		if to, err = m.again(ctx); err != nil {
			return err
		}
		action = "sent again"
	}
	a.Flow.Resume, a.Marks = nil, nil
	if a.Number == nil {
		year := time.Now().In(zone).Year()
		n, err := nextNumber(ctx, tx, fmt.Sprintf("application-%d", year))
		if err != nil {
			return err
		}
		a.Number, a.SentAt = new(fmt.Sprintf("%d-%06d", year, n)), new(time.Now())
	}
	if err := g.note(ctx, tx, by, &a.ID, a.service.Key, action, nil); err != nil {
		return err
	}
	// Its number and date are something that formulas read.
	if _, m.st, err = g.judge(ctx, tx, a, ""); err != nil {
		return err
	}
	a.State = statePending
	if err := m.enter(ctx, to); err != nil {
		return err
	}
	if err := m.settle(ctx); err != nil {
		return err
	}
	if a.State == statePending {
		if err := g.announce(ctx, tx, a); err != nil {
			return err
		}
	}
	return g.save(ctx, tx, a)
}

// again are the roles that get an application that was corrected: those that had
// it, and those on its way that it went past, or that never decided, and that it
// concerns now. Whoever comes after one of these waits until it has approved.
func (m *mover) again(ctx context.Context) ([]string, error) {
	rows, err := m.tx.Query(ctx, `SELECT DISTINCT ON (role) role, state FROM tasks WHERE application_id = $1 AND state <> 'cancelled' ORDER BY role, created_at DESC`, m.a.ID)
	if err != nil {
		return nil, err
	}
	last := map[string]string{}
	var id, state string
	if _, err := pgx.ForEachRow(rows, []any{&id, &state}, func() error { last[id] = state; return nil }); err != nil {
		return nil, err
	}
	s, missed, seen := m.a.service, []string{}, map[string]bool{}
	var walk func(ids []string)
	walk = func(ids []string) {
		for _, id := range ids {
			r := s.role(id)
			if r == nil || seen[id] || slices.Contains(m.a.Flow.Resume, id) {
				continue
			}
			seen[id] = true
			went := map[string]*Outcome{approved: r.Approved, rejected: r.Rejected, sentBack: r.SentBack}[last[id]]
			switch {
			case went != nil && len(went.To) > 0:
				walk(went.To)
			case r.When.holds(s, m.st.sc) && m.concerns(r):
				missed = append(missed, id)
			case r.Approved != nil:
				walk(r.Approved.To)
			}
		}
	}
	walk(s.Start)
	return append(missed, slices.DeleteFunc(slices.Clone(m.a.Flow.Resume), func(id string) bool { return s.after(missed, id) })...), nil
}

// after is whether a role gets an application when some others approve.
func (s *Service) after(some []string, id string) bool {
	seen := map[string]bool{}
	var walk func(from string) bool
	walk = func(from string) bool {
		r := s.role(from)
		if r == nil || r.Approved == nil || seen[from] {
			return false
		}
		seen[from] = true
		return slices.Contains(r.Approved.To, id) || slices.ContainsFunc(r.Approved.To, walk)
	}
	return slices.ContainsFunc(some, walk)
}

// decided is what comes after a role's decision. The task is closed already.
func (g *registration) decided(ctx context.Context, tx pgx.Tx, a *application, r *Role, decision string, by who) error {
	m, err := g.mover(ctx, tx, a, by)
	if err != nil {
		return err
	}
	o := map[string]*Outcome{approved: r.Approved, rejected: r.Rejected, sentBack: r.SentBack}[decision]
	switch {
	case decision == approved:
		for _, res := range m.st.Results {
			if slices.Contains(r.Gives, res.Document) {
				if err := m.give(ctx, res, true); err != nil {
					return err
				}
			}
		}
	case decision == sentBack && len(o.To) == 0:
		// The others stop until it comes back: what they look at will change.
		a.Flow.Resume = append([]string{r.ID}, m.open...)
		for _, w := range a.Flow.Waiting {
			a.Flow.Resume = append(a.Flow.Resume, w.Role)
		}
		a.Flow.Waiting, a.DueAt = nil, nil
		if err := m.cancel(ctx); err != nil {
			return err
		}
		if err := m.state(ctx, stateSentBack); err != nil {
			return err
		}
		return g.save(ctx, tx, a)
	case decision == rejected && slices.Equal(o.To, []string{theEnd}):
		a.Flow.Waiting, a.EndedAt, a.DueAt = nil, new(time.Now()), nil
		if err := m.cancel(ctx); err != nil {
			return err
		}
		if err := m.state(ctx, stateRejected); err != nil {
			return err
		}
		return g.save(ctx, tx, a)
	}
	if err := m.enter(ctx, o.To); err != nil {
		return err
	}
	if err := m.settle(ctx); err != nil {
		return err
	}
	return g.save(ctx, tx, a)
}

func (m *mover) cancel(ctx context.Context) error {
	m.open = nil
	_, err := m.tx.Exec(ctx, `UPDATE tasks SET state = 'cancelled', closed_at = now(), next_at = NULL WHERE application_id = $1 AND state = 'open'`, m.a.ID)
	return err
}

// paidUp is after a payment: whoever waited for it goes on. One that is with its
// applicant goes on when it is sent again.
func (g *registration) paidUp(ctx context.Context, tx pgx.Tx, a *application, by who) error {
	if a.open() || a.State == stateApproved {
		return nil
	}
	m, err := g.mover(ctx, tx, a, by)
	if err != nil {
		return err
	}
	onward := m.settle
	if a.State == stateRejected {
		onward = m.release // what a role gave before another rejected it
	}
	if err := onward(ctx); err != nil {
		return err
	}
	return g.save(ctx, tx, a)
}
