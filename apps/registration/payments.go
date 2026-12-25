package main

import (
	"context"
	"errors"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// paidFee is one fee in a payment: who gets how much is kept apart, though it is
// paid as one sum.
type paidFee struct {
	Fee          string  `json:"fee"`
	Registration string  `json:"registration"`
	Amount       float64 `json:"amount"`
}

type payment struct {
	ID        string     `json:"id"`
	Fees      []paidFee  `json:"fees"`
	Currency  string     `json:"currency"`
	Amount    float64    `json:"amount"`
	Method    string     `json:"method"`
	State     string     `json:"state"`
	Reference string     `json:"reference"`
	URL       string     `json:"url"`
	CreatedAt time.Time  `json:"createdAt"`
	PaidAt    *time.Time `json:"paidAt"`
}

func (g *registration) payments(ctx context.Context, db querier, application string) ([]payment, error) {
	rows, err := db.Query(ctx, `SELECT id, fees, currency, amount::float8, method, state, reference, url, created_at, paid_at FROM payments WHERE application_id = $1 ORDER BY created_at`, application)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[payment])
}

// due are the fees to pay now, of one currency at a time: a payment is one sum.
func (st *State) due(a *application) (fees []paidFee, currency string, sum float64) {
	now := []string{""}
	if !a.open() {
		now = append(now, theEnd)
		for _, w := range a.Flow.Waiting {
			now = append(now, w.Role)
		}
	}
	// What is due at the end can be paid as soon as a result waits for it.
	last := a.State == statePayment || len(a.Flow.Unpaid) > 0
	cents := 0.0
	for _, f := range st.Fees {
		if f.Paid || f.Amount == nil || !slices.Contains(now, f.Before) && (!f.late || a.open()) || f.Before == theEnd && !last || currency != "" && f.Currency != currency {
			continue
		}
		currency = f.Currency
		fees = append(fees, paidFee{f.ID, f.Registration, f.Due})
		cents += math.Round(f.Due * 100)
	}
	return fees, currency, cents / 100
}

func (g *registration) addPayment(ctx context.Context, db querier, a *application, p payment, by who) (string, error) {
	var id string
	if err := db.QueryRow(ctx, `INSERT INTO payments (application_id, fees, currency, amount, method, state, reference, created_by, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, CASE WHEN $6 = 'paid' THEN now() END) RETURNING id`,
		a.ID, encode(p.Fees), p.Currency, p.Amount, p.Method, p.State, p.Reference, by.Actor).Scan(&id); err != nil {
		return "", err
	}
	return id, g.note(ctx, db, by, &a.ID, a.service.Key, "payment "+p.State, map[string]any{"payment": id, "method": p.Method, "amount": p.Amount, "currency": p.Currency, "reference": p.Reference})
}

// pay asks the payment system for an invoice of what is to be paid now.
func (g *registration) pay(ctx context.Context, a *application, back string, by who) (*payment, error) {
	_, st, err := g.judge(ctx, g.DB(), a, "")
	if err != nil {
		return nil, err
	}
	fees, currency, sum := st.due(a)
	if len(fees) == 0 {
		return nil, conflict("NOTHING_DUE", "there is nothing to pay now")
	}
	if a.Trial {
		// Nobody pays for a trial.
		p := payment{Fees: fees, Currency: currency, Amount: sum, Method: "online", State: "paid", Reference: "trial"}
		return &p, g.InTx(ctx, func(tx pgx.Tx) error {
			now, err := g.application(ctx, tx, a.ID, forUpdate)
			if err != nil {
				return err
			}
			if p.ID, err = g.addPayment(ctx, tx, now, p, by); err != nil {
				return err
			}
			return g.paidUp(ctx, tx, now, by)
		})
	}
	set, err := g.settings(ctx, g.DB())
	if err != nil {
		return nil, err
	}
	if set.Payment == nil {
		return nil, conflict("NO_ONLINE_PAYMENT", "there is no payment system: pay at the desk")
	}
	// An invoice that was asked for and is the same is used again.
	open, err := g.payments(ctx, g.DB(), a.ID)
	if err != nil {
		return nil, err
	}
	for _, p := range open {
		if p.State == "waiting" && p.URL != "" && p.Currency == currency && slices.Equal(p.Fees, fees) && time.Since(p.CreatedAt) < time.Hour {
			return &p, nil
		}
	}
	p := payment{Fees: fees, Currency: currency, Amount: sum, Method: "online", State: "waiting"}
	if p.ID, err = g.addPayment(ctx, g.DB(), a, p, by); err != nil {
		return nil, err
	}
	names := []string{}
	for _, f := range fees {
		names = append(names, a.service.title(byID(a.service.registration(f.Registration).Fees, f.Fee, func(f *Fee) string { return f.ID }).Name))
	}
	sc := scope{today: today(), values: map[string]any{"payment": map[string]any{"id": p.ID, "amount": sum, "currency": currency, "description": strings.Join(names, ", "),
		"returnUrl": back, "notifyUrl": g.address() + "/v1/payments/" + p.ID + "/changed"}}}
	_, answer, err := g.Do(ctx, blockapi.Call{Connection: set.Payment.Connection, Method: "POST", Path: filled(set.Payment.Path, sc, escapePath), Body: body(set.Payment.Send, sc), HasBody: true,
		Timeout: 20 * time.Second, ID: p.ID})
	if err == nil {
		sc = within(sc, "answer", answer)
		p.URL, p.Reference = asText(formula(set.Payment.URL, sc)), asText(formula(set.Payment.Reference, sc))
		if u, bad := url.Parse(p.URL); bad != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !blocksdk.ForTests()) || p.Reference == "" {
			err = badGateway("PAYMENT", "the payment system gave no address to pay at")
		}
	}
	if err != nil {
		if _, failed := g.DB().Exec(ctx, `UPDATE payments SET state = 'failed' WHERE id = $1`, p.ID); failed != nil {
			return nil, failed
		}
		return nil, err
	}
	_, err = g.DB().Exec(ctx, `UPDATE payments SET url = $2, reference = $3, next_at = now() + interval '30 seconds' WHERE id = $1`, p.ID, p.URL, p.Reference)
	return &p, err
}

// body is what pairs make: "a.b" is b inside a.
func body(pairs []Pair, sc scope) map[string]any {
	out := map[string]any{}
	for _, p := range pairs {
		at := out
		parts := strings.Split(p.Name, ".")
		for _, name := range parts[:len(parts)-1] {
			inner, _ := at[name].(map[string]any)
			if inner == nil {
				inner = map[string]any{}
				at[name] = inner
			}
			at = inner
		}
		at[parts[len(parts)-1]] = formula(p.Value, sc)
	}
	return out
}

// checkPayment asks the payment system about one that is waiting. Whatever
// somebody else says of a payment is only a reason to ask.
func (g *registration) checkPayment(ctx context.Context, id string) error {
	var application, reference string
	var amount float64
	var at time.Time
	err := g.DB().QueryRow(ctx, `SELECT application_id, reference, amount::float8, created_at FROM payments WHERE id::text = $1 AND state = 'waiting' AND reference <> ''`, id).Scan(&application, &reference, &amount, &at)
	if none(err) {
		return nil
	}
	if err != nil {
		return err
	}
	set, err := g.settings(ctx, g.DB())
	if err != nil || set.Payment == nil {
		return err
	}
	sc := scope{today: today(), values: map[string]any{"payment": map[string]any{"id": id, "reference": reference, "amount": amount}}}
	_, answer, err := g.Do(ctx, blockapi.Call{Connection: set.Payment.Connection, Method: "GET", Path: filled(set.Payment.CheckPath, sc, escapePath), Timeout: 20 * time.Second, ID: id})
	if err != nil {
		return err
	}
	sc = within(sc, "answer", answer)
	state := ""
	switch {
	case truthy(formula(set.Payment.Paid, sc)):
		state = "paid"
	case set.Payment.Failed != "" && truthy(formula(set.Payment.Failed, sc)):
		state = "failed"
	default:
		return nil
	}
	return g.InTx(ctx, func(tx pgx.Tx) error {
		a, err := g.application(ctx, tx, application, forUpdate)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE payments SET state = $2, next_at = NULL, paid_at = CASE WHEN $2 = 'paid' THEN now() END WHERE id = $1 AND state = 'waiting'`, id, state)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := g.note(ctx, tx, itself, &a.ID, a.service.Key, "payment "+state, map[string]any{"payment": id, "reference": reference}); err != nil {
			return err
		}
		if state != "paid" {
			return nil
		}
		return g.paidUp(ctx, tx, a, itself)
	})
}

// checkPayments asks again about what is waiting, ever less often, for three
// days.
func (g *registration) checkPayments(ctx context.Context) error {
	for range 20 {
		var id string
		err := g.DB().QueryRow(ctx, `UPDATE payments SET next_at = CASE WHEN created_at > now() - interval '3 days' THEN now() + greatest(interval '30 seconds', (now() - created_at) / 4) END
			WHERE id = (SELECT id FROM payments WHERE next_at <= now() AND state = 'waiting' ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id`).Scan(&id)
		if none(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var failed blockapi.CallError
		if err := g.checkPayment(ctx, id); err != nil && !errors.As(err, &failed) {
			return err
		}
	}
	return nil
}

// paymentChanged is for the payment system, which has no key here. It only
// makes the block ask sooner.
func (g *registration) paymentChanged(ctx context.Context, id string) error {
	_, err := g.DB().Exec(ctx, `UPDATE payments SET next_at = now() WHERE id::text = $1 AND state = 'waiting' AND reference <> ''`, id)
	return err
}

func number(text string) (int64, error) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return 0, invalid(cut(text, 50) + " is not a number")
	}
	return n, nil
}
