package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	attemptLife = 5 * time.Minute
	// A person's phone rings at most this often in ten minutes, whoever asks:
	// somebody who is asked again and again ends by saying yes.
	asksInTenMinutes = 5
)

var (
	errAskedTooOften = errors.New("this person was asked too often in the last ten minutes")
	errTooManyTries  = errors.New("too many tries; start again at the service")
)

// attempt is one try to find out who somebody is.
type attempt struct {
	id          string
	transaction []byte // or
	system      string // that asked for a verification
	status      string
	state       []byte
	code        string
	expires     time.Time
	person      string
	at          time.Time
}

const attemptColumns = `id::text, transaction_hash, coalesce(system_id::text, ''), CASE WHEN status = 'approved' OR expires_at > now() THEN status ELSE 'expired' END,
	provider_state, verification_code, expires_at, coalesce(person_id::text, ''), coalesce(authenticated_at, 'epoch')`

func scanAttempt(row pgx.CollectableRow) (*attempt, error) {
	var a attempt
	return &a, row.Scan(&a.id, &a.transaction, &a.system, &a.status, &a.state, &a.code, &a.expires, &a.person, &a.at)
}

// attemptBy finds one by an SQL condition; nil when there is none.
func (i *identity) attemptBy(ctx context.Context, where string, args ...any) (*attempt, error) {
	rows, err := i.DB().Query(ctx, `SELECT `+attemptColumns+` FROM attempts WHERE `+where+` ORDER BY created_at DESC LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	a, err := pgx.CollectOneRow(rows, scanAttempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// request is what a new attempt is for.
type request struct {
	transaction []byte
	system      string
	purpose     string
	checks      []check
	// individual is who is asked on their phone. Empty shows a QR code instead.
	individual string
	text       string // on the phone
	// callback is where the application comes back to on the phone that has the page.
	callback string
}

// ask starts an attempt. For somebody who is not known it looks the same as for
// somebody who does not answer, so that it cannot be used to find out who is.
func (i *identity) ask(ctx context.Context, r request) (string, error) {
	var to addressee
	if r.individual != "" {
		var err error
		if to, err = i.addressee(ctx, r.individual); err != nil {
			return "", err
		}
	}
	// It is written down before the phone rings, so that many at once are no
	// way around the limits.
	var id string
	if err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if r.transaction != nil {
			if _, err := tx.Exec(ctx, `SELECT FROM transactions WHERE hash = $1 FOR NO KEY UPDATE`, r.transaction); err != nil {
				return err
			}
			if err := i.mayTry(ctx, tx, r.transaction); err != nil {
				return err
			}
		}
		if r.individual != "" {
			if err := i.mayAsk(ctx, tx, &to); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		var checks []byte
		if r.checks != nil {
			var err error
			if checks, err = i.sealJSON(r.checks, "checks:"+id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO attempts (id, transaction_hash, system_id, asked_print, target_print, purpose, checks, expires_at)
			VALUES ($1, $2, nullif($3, '')::uuid, $4, $5, $6, $7, $8)`, id, r.transaction, r.system, to.asked, to.target, r.purpose, checks, time.Now().Add(attemptLife))
		return err
	}); err != nil {
		return "", err
	}
	// Whoever asked may go away, and the phone rings all the same.
	ctx = context.WithoutCancel(ctx)
	b, err := begun{}, errNoSuchPerson
	if r.individual == "" {
		b, err = i.provider.show(ctx, r.text, r.callback)
	} else if to.known {
		b, err = i.provider.ask(ctx, to.national, r.text)
	}
	if errors.Is(err, errNoSuchPerson) {
		n, _ := rand.Int(rand.Reader, big.NewInt(100000)) // never fails
		b, err = begun{code: fmt.Sprintf("%05d", n), expires: time.Now().Add(attemptLife)}, nil
	}
	if err != nil {
		return "", errors.Join(err, i.forget(ctx, id)) // the provider's trouble is not the person's
	}
	var state []byte
	if b.state != nil {
		state = i.Seal(b.state, "state:"+id)
	}
	_, err = i.DB().Exec(ctx, `UPDATE attempts SET provider_state = $2, verification_code = $3, expires_at = $4 WHERE id = $1 AND status = 'waiting'`,
		id, state, b.code, earlier(b.expires, time.Now().Add(attemptLife)))
	return id, err
}

// forget takes an attempt away that asked nobody, so that it does not count.
func (i *identity) forget(ctx context.Context, id string) error {
	_, err := i.DB().Exec(ctx, `DELETE FROM attempts WHERE id = $1`, id)
	return err
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// addressee is who is to be asked. known is false for a name that is nobody's,
// and for one whose phone is to be left alone.
type addressee struct {
	national string
	known    bool
	// asked is a print of the name that was given, and target of whom it is.
	asked, target []byte
}

func (i *identity) addressee(ctx context.Context, individual string) (addressee, error) {
	individual = strings.TrimSpace(individual)
	if isAlias(individual) {
		individual = tidyAlias(individual)
	}
	national, known, err := i.resolve(ctx, individual)
	a := addressee{national: national, known: known, asked: i.print("national", individual)}
	if a.target = a.asked; known {
		a.target = i.print("national", national)
	}
	return a, err
}

// mayAsk keeps a phone from ringing for ever. What the person approved was
// wanted, and does not count. One name is refused after so many asks, whether it
// is somebody's or not. A person who was asked that often by their other names is
// not asked, and looks like nobody: a refusal would say whose the names are.
func (i *identity) mayAsk(ctx context.Context, tx pgx.Tx, a *addressee) error {
	// One at a time for a person, until tx ends: each sees the asks before it.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))`, a.target); err != nil {
		return err
	}
	var byName, inAll int
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE asked_print = $1), count(*) FILTER (WHERE target_print = $2) FROM attempts
		WHERE (asked_print = $1 OR target_print = $2) AND status <> 'approved' AND created_at > now() - interval '10 minutes'`, a.asked, a.target).
		Scan(&byName, &inAll); err != nil {
		return err
	}
	if byName >= asksInTenMinutes {
		return errAskedTooOften
	}
	if inAll >= asksInTenMinutes {
		a.known, a.target = false, a.asked
	}
	return nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// mayTry keeps one page from trying for ever.
func (i *identity) mayTry(ctx context.Context, db querier, transaction []byte) error {
	var tried int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM attempts WHERE transaction_hash = $1`, transaction).Scan(&tried); err != nil {
		return err
	}
	if tried >= attemptsOnPage {
		return errTooManyTries
	}
	return nil
}

// follow asks the provider what has become of an attempt that waits, and gives
// the attempt as it then is. Only one request at a time asks: the provider may
// give its answer once.
func (i *identity) follow(ctx context.Context, a *attempt) (*attempt, error) {
	if a.status != "waiting" || a.state == nil {
		return a, nil
	}
	tag, err := i.DB().Exec(ctx, `UPDATE attempts SET polling_until = now() + interval '20 seconds' WHERE id = $1 AND status = 'waiting' AND polling_until <= now()`, a.id)
	if err != nil || tag.RowsAffected() == 0 {
		return a, err
	}
	state, err := i.Open(a.state, "state:"+a.id)
	if err != nil {
		return nil, err
	}
	got, who, err := i.provider.result(ctx, state)
	if err != nil {
		slog.ErrorContext(ctx, "the identity provider did not answer; it is asked again", "error", err)
		got = waiting
	}
	// Whoever asked may be gone by now, and the answer does not come twice.
	ctx = context.WithoutCancel(ctx)
	switch got {
	case approved:
		err = i.approve(ctx, a, who)
	case waiting:
		_, err = i.DB().Exec(ctx, `UPDATE attempts SET polling_until = now() WHERE id = $1`, a.id)
	case refused, expired:
		status := map[outcome]string{refused: "refused", expired: "expired"}[got]
		_, err = i.DB().Exec(ctx, `UPDATE attempts SET status = $2, provider_state = NULL WHERE id = $1`, a.id, status)
	}
	if err != nil {
		return nil, err
	}
	return i.attemptBy(ctx, `id = $1`, a.id)
}

// approve keeps who it was. For a verification only the answers are kept; for a
// client the attributes are, encrypted, until the person has chosen among them.
func (i *identity) approve(ctx context.Context, a *attempt, who *evidence) error {
	return pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		// The one who approved has to be the one who was asked.
		var target []byte
		if err := tx.QueryRow(ctx, `SELECT target_print FROM attempts WHERE id = $1 FOR UPDATE`, a.id).Scan(&target); err != nil {
			return err
		}
		if target != nil && !bytes.Equal(target, i.print("national", who.id)) && (who.register == "" || !bytes.Equal(target, i.print("national", who.register))) {
			slog.WarnContext(ctx, "somebody else approved than was asked", "log_type", "security")
			_, err := tx.Exec(ctx, `UPDATE attempts SET status = 'refused', provider_state = NULL WHERE id = $1`, a.id)
			return err
		}
		system, party := a.system, ""
		if a.transaction != nil {
			if err := tx.QueryRow(ctx, `SELECT c.owner_id::text, c.relying_party FROM transactions t JOIN clients c ON c.id = t.client_id WHERE t.hash = $1`,
				a.transaction).Scan(&system, &party); err != nil {
				return err
			}
		}
		person, ok, err := i.remember(ctx, tx, who, system, party)
		if err != nil {
			return err
		}
		if !ok {
			_, err := tx.Exec(ctx, `UPDATE attempts SET status = 'refused', provider_state = NULL WHERE id = $1`, a.id)
			return err
		}
		// Nobody asks about somebody who has closed their access. A sign-in goes on
		// as far as their own page (statusOnPage).
		if a.transaction == nil {
			shut, err := i.closed(ctx, tx, person)
			if err != nil {
				return err
			}
			if shut {
				_, err := tx.Exec(ctx, `UPDATE attempts SET status = 'refused', provider_state = NULL WHERE id = $1`, a.id)
				return err
			}
		}
		var attributes []byte
		var answers *string
		if a.transaction != nil {
			if attributes, err = i.sealJSON(who.attributes, "attributes:"+a.id); err != nil {
				return err
			}
		} else {
			var sealed []byte
			var purpose string
			if err := tx.QueryRow(ctx, `SELECT checks, purpose FROM attempts WHERE id = $1`, a.id).Scan(&sealed, &purpose); err != nil {
				return err
			}
			var checks []check
			if err := i.openJSON(sealed, "checks:"+a.id, &checks); err != nil {
				return err
			}
			raw, err := json.Marshal(answerAll(checks, who.attributes, time.Now()))
			if err != nil {
				return err
			}
			text := string(raw)
			answers = &text
			asked := make([]string, len(checks))
			for n, c := range checks {
				asked[n] = c.Attribute
			}
			if err := i.note(ctx, tx, person, "client:"+system, "identity.verified", map[string]any{"purpose": purpose, "attributes": asked}); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE attempts SET status = 'approved', provider_state = NULL, checks = NULL, person_id = $2, attributes = $3, answers = $4, authenticated_at = now(), level = $5, amr = $6
			WHERE id = $1 AND status IN ('waiting', 'linked')`, a.id, person, attributes, answers, levelHigh, i.provider.amr())
		return err
	})
}
