package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	logoutEvent = "http://schemas.openid.net/event/backchannel-logout"
	// Seven tries, each after a wait four times as long, take under two hours.
	logoutTries = 7
)

// sid is a session as one client knows it: another client gets another, so that
// the two cannot tell that they have the same person.
func (i *identity) sid(session, client string) string {
	return fmt.Sprintf("%x", i.print("sid", session+"\x00"+client)[:16])
}

// endSessions ends the sessions that where finds among sessions s, and leaves
// word for the services they were used at. except is a client that has signed
// the person out itself.
func (i *identity) endSessions(ctx context.Context, tx pgx.Tx, except, where string, args ...any) error {
	if _, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO logouts (client_id, person_id, session_id)
		SELECT c.id, s.person_id, s.id FROM sessions s JOIN session_clients u ON u.session_id = s.id JOIN clients c ON c.id = u.client_id
		WHERE c.active AND c.backchannel_logout_uri <> '' AND c.id <> $%d AND %s`, len(args)+1, where), append(slices.Clone(args), except)...); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM sessions s WHERE `+where, args...)
	return err
}

// leaveServices signs a session out of its services, and keeps the session.
func (i *identity) leaveServices(ctx context.Context, tx pgx.Tx, session string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO logouts (client_id, person_id, session_id) SELECT c.id, s.person_id, s.id FROM sessions s
		JOIN session_clients u ON u.session_id = s.id JOIN clients c ON c.id = u.client_id WHERE s.id = $1 AND c.active AND c.backchannel_logout_uri <> ''`, session); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM session_clients WHERE session_id = $1`, session)
	return err
}

// staying names the services of a session that cannot be told of its end.
func (i *identity) staying(ctx context.Context, s *session) (names string, err error) {
	if s != nil {
		err = i.DB().QueryRow(ctx, `SELECT coalesce(string_agg(c.name, ', ' ORDER BY c.name), '') FROM session_clients u JOIN clients c ON c.id = u.client_id
			WHERE u.session_id = $1 AND c.active AND c.backchannel_logout_uri = ''`, s.id).Scan(&names)
	}
	return names, err
}

// sendLogouts tells services that a session ended (OpenID Connect Back-Channel
// Logout 1.0). One that does not answer is told again.
func (i *identity) sendLogouts(ctx context.Context) error {
	type word struct{ id, client, person, session, to, owner, party string }
	for {
		rows, err := i.DB().Query(ctx, `UPDATE logouts l SET tries = tries + 1, next_at = now() + make_interval(secs => 5 * 4 ^ tries) FROM clients c
			WHERE c.id = l.client_id AND l.id IN (SELECT id FROM logouts WHERE next_at <= now() ORDER BY next_at LIMIT 20 FOR UPDATE SKIP LOCKED)
			RETURNING l.id::text, l.client_id, l.person_id::text, l.session_id::text, c.backchannel_logout_uri, c.owner_id::text, c.relying_party`)
		if err != nil {
			return err
		}
		words, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (w word, err error) {
			return w, row.Scan(&w.id, &w.client, &w.person, &w.session, &w.to, &w.owner, &w.party)
		})
		if err != nil || len(words) == 0 {
			return err
		}
		keys, err := i.signingKeys(ctx)
		if err != nil {
			return err
		}
		var wg sync.WaitGroup
		for _, w := range words {
			wg.Go(func() {
				now := time.Now()
				token, err := sign(keys, "logout+jwt", map[string]any{"iss": i.issuer, "aud": w.client, "sub": i.subject(w.person, w.owner, w.party), "sid": i.sid(w.session, w.client),
					"iat": now.Unix(), "exp": now.Add(2 * time.Minute).Unix(), "jti": secret(), "events": map[string]any{logoutEvent: struct{}{}}})
				if err == nil {
					err = i.tell(ctx, w.to, token)
				}
				if err != nil {
					slog.WarnContext(ctx, "a service was not told that somebody signed out", "client", w.client, "error", err)
					return
				}
				if _, err := i.DB().Exec(ctx, `DELETE FROM logouts WHERE id = $1`, w.id); err != nil {
					slog.ErrorContext(ctx, "a sign-out that was told is told again", "error", err)
				}
			})
		}
		wg.Wait()
		if _, err := i.DB().Exec(ctx, `DELETE FROM logouts WHERE tries >= $1`, logoutTries); err != nil {
			return err
		}
	}
}

func (i *identity) tell(ctx context.Context, address, token string) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(url.Values{"logout_token": {token}}.Encode()))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answer, err := i.HTTP().Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = answer.Body.Close() }()
	_, _ = io.CopyN(io.Discard, answer.Body, 64<<10) // so that the connection can be used again
	if answer.StatusCode != http.StatusOK && answer.StatusCode != http.StatusNoContent {
		return errors.New(answer.Status)
	}
	return nil
}
