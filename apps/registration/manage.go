package main

import (
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// What those in charge see: where applications are, what is stuck, and the
// figures. They see nobody's answers.

type managed struct {
	ID        string     `json:"id"`
	Number    *string    `json:"number"`
	Service   string     `json:"service"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Trial     bool       `json:"trial"`
	Client    string     `json:"client"`
	CreatedAt time.Time  `json:"createdAt"`
	SentAt    *time.Time `json:"sentAt"`
	DueAt     *time.Time `json:"dueAt"`
	EndedAt   *time.Time `json:"endedAt"`
}

func (a *application) managed() managed {
	return managed{a.ID, a.Number, a.service.Key, a.service.title(a.service.Name), a.State, a.Trial, a.Client, a.CreatedAt, a.SentAt, a.DueAt, a.EndedAt}
}

func (g *registration) manageApplications(r request) (any, error) {
	q := r.URL.Query()
	if state := q.Get("state"); state != "" && !slices.Contains([]string{stateDraft, statePending, statePayment, stateSentBack, stateApproved, stateRejected, "late", "stuck"}, state) {
		return nil, invalid("there is no state " + cut(state, 50))
	}
	var from int64
	if text := q.Get("from"); text != "" {
		var err error
		if from, err = number(text); err != nil {
			return nil, err
		}
	}
	all, err := g.applications(r.Context(), g.DB(), `JOIN services s ON s.id = a.service_id WHERE NOT a.trial AND ($1 = '' OR s.key = $1) AND ($2 = '' AND a.state <> 'draft' OR a.state = $2
			OR $2 = 'late' AND a.state IN ('pending', 'payment') AND a.due_at < now()
			OR $2 = 'stuck' AND EXISTS (SELECT 1 FROM tasks t WHERE t.application_id = a.id AND t.bot AND t.state = 'open' AND t.next_at IS NULL))
		AND ($3 = '' OR a.number ILIKE '%' || $3 || '%' OR a.id::text = $3) ORDER BY a.created_at DESC, a.id OFFSET $4 LIMIT 101`, q.Get("service"), q.Get("state"), strings.TrimSpace(q.Get("q")), from)
	if err != nil {
		return nil, err
	}
	out := []managed{}
	for _, a := range all[:min(len(all), 100)] {
		out = append(out, a.managed())
	}
	return map[string]any{"applications": out, "more": len(all) > 100}, nil
}

func (g *registration) inspect(r request) (any, error) {
	a, err := g.application(r.Context(), g.DB(), r.Param("id"), "")
	if err != nil {
		return nil, err
	}
	tasks, err := g.readTasks(r, g.DB(), `WHERE t.application_id = $1 ORDER BY t.created_at`, a.ID)
	if err != nil {
		return nil, err
	}
	paid, err := g.payments(r.Context(), g.DB(), a.ID)
	if err != nil {
		return nil, err
	}
	results, err := g.documents(r.Context(), g.DB(), `WHERE application_id = $1 AND result AND handed_at IS NOT NULL ORDER BY handed_at`, a.ID)
	if err != nil {
		return nil, err
	}
	lines, err := g.lines(r.Context(), `WHERE application_id = $1 ORDER BY id LIMIT 1000`, a.ID)
	waits := a.Flow.Waiting
	if waits == nil {
		waits = []waiting{}
	}
	return map[string]any{"application": a.managed(), "version": a.version, "tasks": tasks, "waiting": waits, "payments": paid, "results": results, "log": lines}, err
}

// revoke takes back a certificate: whoever checks it learns that it does not
// count any more.
func (g *registration) revoke(r request) (any, error) {
	if err := g.InTx(r.Context(), func(tx pgx.Tx) error {
		a, err := g.application(r.Context(), tx, r.Param("id"), forUpdate)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `UPDATE documents SET revoked_at = now() WHERE application_id = $1 AND id::text = $2 AND handed_at IS NOT NULL AND revoked_at IS NULL`, a.ID, r.Param("document"))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("certificate that counts")
		}
		return g.note(r.Context(), tx, r.By, &a.ID, a.service.Key, "result revoked", map[string]any{"document": r.Param("document")})
	}); err != nil {
		return nil, err
	}
	return g.inspect(r)
}

func (g *registration) overview(r request) (any, error) {
	out := map[string]any{}
	var open, late, stuck, waitingPayment, sentBackNow int
	if err := g.DB().QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE state = 'pending'), count(*) FILTER (WHERE state IN ('pending', 'payment') AND due_at < now()), count(*) FILTER (WHERE state = 'payment'),
			count(*) FILTER (WHERE state = 'sentBack'), (SELECT count(*) FROM tasks WHERE bot AND state = 'open' AND next_at IS NULL AND NOT trial) FROM applications WHERE NOT trial`).
		Scan(&open, &late, &waitingPayment, &sentBackNow, &stuck); err != nil {
		return nil, err
	}
	out["pending"], out["late"], out["payment"], out["sentBack"], out["stuck"] = open, late, waitingPayment, sentBackNow, stuck
	type atRole struct {
		Service string     `json:"service"`
		Role    string     `json:"role"`
		Bot     bool       `json:"bot"`
		Open    int        `json:"open"`
		Late    int        `json:"late"`
		Oldest  *time.Time `json:"oldest"`
	}
	rows, err := g.DB().Query(r.Context(), `SELECT s.key, t.role_name, t.bot, count(*)::int, (count(*) FILTER (WHERE t.due_at < now()))::int, min(t.created_at) FROM tasks t JOIN services s ON s.id = t.service_id
		WHERE t.state = 'open' AND NOT t.trial GROUP BY 1, 2, 3 ORDER BY 4 DESC, 1, 2`)
	if err != nil {
		return nil, err
	}
	out["roles"], err = pgx.CollectRows(rows, pgx.RowToStructByPos[atRole])
	return out, err
}

type figures struct {
	Service  string   `json:"service"`
	Sent     int      `json:"sent"`
	Approved int      `json:"approved"`
	Rejected int      `json:"rejected"`
	SentBack int      `json:"sentBack"` // that were, at least once
	Days     *float64 `json:"days"`     // from being sent to the decision, on average
	Late     int      `json:"late"`     // decided after they were due
}

// statistics are of the applications that were sent in a time.
func (g *registration) statistics(r request) (any, error) {
	from, to := today().AddDate(0, 0, -29), today()
	for name, at := range map[string]*time.Time{"from": &from, "to": &to} {
		if text := r.URL.Query().Get(name); text != "" {
			t, err := time.Parse(dateLayout, text)
			if err != nil {
				return nil, invalid(name + " is a date like 2026-12-22")
			}
			*at = t
		}
	}
	if to.Sub(from) > 10*366*24*time.Hour || to.Before(from) {
		return nil, invalid("the time is at most ten years")
	}
	service := r.URL.Query().Get("service")
	args := []any{from, to, zone.String(), service}
	const within = ` BETWEEN $1 AND $2 AND ($4 = '' OR s.key = $4) `
	read := func(sql string) (pgx.Rows, error) { return g.DB().Query(r.Context(), sql, args...) }

	rows, err := read(`SELECT s.key, count(*)::int, (count(*) FILTER (WHERE a.state = 'approved'))::int, (count(*) FILTER (WHERE a.state = 'rejected'))::int,
			(count(*) FILTER (WHERE EXISTS (SELECT 1 FROM tasks t WHERE t.application_id = a.id AND t.state = 'sentBack')))::int, (avg(extract(epoch FROM a.ended_at - a.sent_at)) / 86400)::float8,
			(count(*) FILTER (WHERE a.ended_at > a.due_at))::int
		FROM applications a JOIN services s ON s.id = a.service_id WHERE NOT a.trial AND (a.sent_at AT TIME ZONE $3)::date` + within + `GROUP BY 1 ORDER BY 2 DESC, 1`)
	if err != nil {
		return nil, err
	}
	services, err := pgx.CollectRows(rows, pgx.RowToStructByPos[figures])
	if err != nil {
		return nil, err
	}

	type oneDay struct {
		Day     string `json:"day"`
		Sent    int    `json:"sent"`
		Decided int    `json:"decided"`
	}
	rows, err = read(`SELECT to_char(day, 'YYYY-MM-DD'), sum(sent)::int, sum(decided)::int FROM (
			SELECT (a.sent_at AT TIME ZONE $3)::date AS day, 1 AS sent, 0 AS decided, a.service_id FROM applications a WHERE NOT a.trial AND a.sent_at IS NOT NULL
			UNION ALL SELECT (a.ended_at AT TIME ZONE $3)::date, 0, 1, a.service_id FROM applications a WHERE NOT a.trial AND a.ended_at IS NOT NULL
		) x JOIN services s ON s.id = x.service_id WHERE day` + within + `GROUP BY day ORDER BY day`)
	if err != nil {
		return nil, err
	}
	days, err := pgx.CollectRows(rows, pgx.RowToStructByPos[oneDay])
	if err != nil {
		return nil, err
	}

	type atWork struct {
		Service  string  `json:"service"`
		Role     string  `json:"role"`
		Operator string  `json:"operator"`
		Done     int     `json:"done"`
		Approved int     `json:"approved"`
		Rejected int     `json:"rejected"`
		SentBack int     `json:"sentBack"`
		Hours    float64 `json:"hours"` // from getting it to deciding, on average
	}
	// Who decided is for administrators. For others all of a role are one.
	args = append(args, r.Admin)
	rows, err = read(`SELECT s.key, t.role_name, CASE WHEN $5 THEN t.operator ELSE '' END, count(*)::int, (count(*) FILTER (WHERE t.state = 'approved'))::int, (count(*) FILTER (WHERE t.state = 'rejected'))::int,
			(count(*) FILTER (WHERE t.state = 'sentBack'))::int, (avg(extract(epoch FROM t.closed_at - t.created_at)) / 3600)::float8
		FROM tasks t JOIN services s ON s.id = t.service_id WHERE NOT t.trial AND t.state IN ('approved', 'rejected', 'sentBack') AND (t.closed_at AT TIME ZONE $3)::date` + within + `GROUP BY 1, 2, 3 ORDER BY 1, 2, 4 DESC, 3 LIMIT 500`)
	if err != nil {
		return nil, err
	}
	args = args[:4]
	roles, err := pgx.CollectRows(rows, pgx.RowToStructByPos[atWork])
	if err != nil {
		return nil, err
	}

	type money struct {
		Service      string  `json:"service"`
		Registration string  `json:"registration"`
		Method       string  `json:"method"`
		Currency     string  `json:"currency"`
		Amount       float64 `json:"amount"`
		Payments     int     `json:"payments"`
	}
	rows, err = read(`SELECT s.key, f->>'registration', p.method, p.currency, sum((f->>'amount')::numeric)::float8, count(DISTINCT p.id)::int
		FROM payments p JOIN applications a ON a.id = p.application_id JOIN services s ON s.id = a.service_id CROSS JOIN jsonb_array_elements(p.fees) f
		WHERE NOT a.trial AND p.state = 'paid' AND (p.paid_at AT TIME ZONE $3)::date` + within + `GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, 4`)
	if err != nil {
		return nil, err
	}
	fees, err := pgx.CollectRows(rows, pgx.RowToStructByPos[money])
	return map[string]any{"from": from.Format(dateLayout), "to": to.Format(dateLayout), "services": services, "days": days, "roles": roles, "fees": fees}, err
}
