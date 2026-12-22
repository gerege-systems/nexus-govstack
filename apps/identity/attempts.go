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
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	attemptLife = 5 * time.Minute
	// A person's phone rings at most this often in ten minutes, whoever asks:
	// somebody who is asked again and again ends by saying yes.
	asksInTenMinutes = 5
)

var errAskedTooOften = errors.New("this person was asked too often in the last ten minutes")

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
}

// ask starts an attempt. For somebody who is not known it looks the same as for
// somebody who does not answer, so that it cannot be used to find out who is.
func (i *identity) ask(ctx context.Context, r request) (string, error) {
	var b begun
	var target []byte
	var err error
	if r.individual == "" {
		b, err = i.provider.show(ctx, r.text)
	} else {
		var national string
		var ok bool
		if national, ok, err = i.resolve(ctx, r.individual); err != nil {
			return "", err
		}
		target = i.print("national", r.individual)
		if ok {
			target = i.print("national", national)
		}
		if err := i.mayAsk(ctx, target); err != nil {
			return "", err
		}
		err = errNoSuchPerson
		if ok {
			b, err = i.provider.ask(ctx, national, r.text)
		}
		if errors.Is(err, errNoSuchPerson) {
			n, _ := rand.Int(rand.Reader, big.NewInt(100000)) // never fails
			b, err = begun{code: fmt.Sprintf("%05d", n), expires: time.Now().Add(attemptLife)}, nil
		}
	}
	if err != nil {
		return "", err
	}
	var id string
	if err := i.DB().QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		return "", err
	}
	var state, checks []byte
	if b.state != nil {
		state = i.Seal(b.state, "state:"+id)
	}
	if r.checks != nil {
		if checks, err = i.sealJSON(r.checks, "checks:"+id); err != nil {
			return "", err
		}
	}
	_, err = i.DB().Exec(ctx, `INSERT INTO attempts (id, transaction_hash, system_id, provider_state, verification_code, target_print, purpose, checks, expires_at)
		VALUES ($1, $2, nullif($3, '')::uuid, $4, $5, $6, $7, $8, $9)`,
		id, r.transaction, r.system, state, b.code, target, r.purpose, checks, earlier(b.expires, time.Now().Add(attemptLife)))
	return id, err
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// mayAsk keeps a phone from ringing for ever. What the person approved was
// wanted, and does not count.
func (i *identity) mayAsk(ctx context.Context, target []byte) error {
	var asked int
	if err := i.DB().QueryRow(ctx, `SELECT count(*) FROM attempts WHERE target_print = $1 AND status <> 'approved' AND created_at > now() - interval '10 minutes'`, target).
		Scan(&asked); err != nil {
		return err
	}
	if asked >= asksInTenMinutes {
		return errAskedTooOften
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
		if target != nil && !bytes.Equal(target, i.print("national", who.id)) {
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
		_, err = tx.Exec(ctx, `UPDATE attempts SET status = 'approved', provider_state = NULL, checks = NULL, person_id = $2, attributes = $3, answers = $4, authenticated_at = now()
			WHERE id = $1 AND status IN ('waiting', 'linked')`, a.id, person, attributes, answers)
		return err
	})
}
