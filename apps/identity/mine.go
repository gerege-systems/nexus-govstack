package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// myClient is the person's own page, as a client that is signed in to.
const myClient = "my-sign-in"

const linesOnPage = 30

func (c *client) mine() bool { return c.id == myClient }

func (i *identity) myPage() string { return i.issuer + "/me" }

// closed reports whether a person has closed their own access.
func (i *identity) closed(ctx context.Context, db querier, person string) (is bool, err error) {
	err = db.QueryRow(ctx, `SELECT closed_at IS NOT NULL FROM people WHERE id = $1`, person).Scan(&is)
	return is, err
}

// mine is what the page shows.
type mine struct {
	In       bool // somebody is signed in
	Name     string
	Closed   bool
	Browsers []myBrowser
	Services []myService
	History  []myLine
	Ways     *myWays
}

type myBrowser struct {
	ID, Name, At, Services string
	This                   bool
}

type myService struct {
	ID, Name, At string
	Claims       []string
}

type myLine struct{ At, What, About string }

// mongolia is Mongolia's time, the same all year. Pages say so.
var mongolia = time.FixedZone("Asia/Ulaanbaatar", 8*60*60)

func when(t time.Time) string { return t.In(mongolia).Format("2006.01.02 15:04") }

func (i *identity) mePage(w http.ResponseWriter, r *http.Request) {
	s, err := i.sessionOf(r)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	m := &mine{}
	if s != nil {
		if m, err = i.mineOf(r.Context(), s, texts[languageOf(r)]); err == nil {
			m.Ways, err = i.waysOf(r, s)
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
	}
	stay, err := i.staying(r.Context(), s)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	i.render(w, r, http.StatusOK, view{Mine: m, Known: s != nil, Stay: stay})
}

func (i *identity) mineOf(ctx context.Context, s *session, words map[string]string) (*mine, error) {
	m := &mine{In: true, Name: s.attributes["name"]}
	var err error
	if m.Closed, err = i.closed(ctx, i.DB(), s.person); err != nil {
		return nil, err
	}
	rows, err := i.DB().Query(ctx, `SELECT s.id::text, s.browser, s.authenticated_at, coalesce(string_agg(c.name, ', ' ORDER BY c.name), '')
		FROM sessions s LEFT JOIN session_clients u ON u.session_id = s.id LEFT JOIN clients c ON c.id = u.client_id
		WHERE s.person_id = $1 AND s.expires_at > now() GROUP BY s.hash ORDER BY s.id = $2::uuid DESC, s.authenticated_at DESC`, s.person, s.id)
	if err != nil {
		return nil, err
	}
	if m.Browsers, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (b myBrowser, err error) {
		var at time.Time
		err = row.Scan(&b.ID, &b.Name, &at, &b.Services)
		b.At, b.This = when(at), b.ID == s.id
		return b, err
	}); err != nil {
		return nil, err
	}
	if rows, err = i.DB().Query(ctx, `SELECT c.id, c.name, g.at, g.claims FROM consents g JOIN clients c ON c.id = g.client_id
		WHERE g.person_id = $1 ORDER BY c.name, c.id`, s.person); err != nil {
		return nil, err
	}
	if m.Services, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (v myService, err error) {
		var at time.Time
		err = row.Scan(&v.ID, &v.Name, &at, &v.Claims)
		v.At = when(at)
		return v, err
	}); err != nil {
		return nil, err
	}
	if rows, err = i.DB().Query(ctx, `SELECT at, action, detail FROM history WHERE person_id = $1 AND action = ANY($2) ORDER BY at DESC, id LIMIT $3`,
		s.person, shownActions, linesOnPage); err != nil {
		return nil, err
	}
	m.History, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (l myLine, err error) {
		var at time.Time
		var action string
		var detail struct {
			Client, Browser, Purpose, Reason, Evidence string
			Claims                                     []string
		}
		err = row.Scan(&at, &action, &detail)
		l.At, l.What = when(at), words[action]
		about := []string{detail.Client, detail.Browser, detail.Purpose, detail.Reason, detail.Evidence}
		for _, c := range detail.Claims {
			about = append(about, words[c])
		}
		l.About = strings.Join(slices.DeleteFunc(about, func(s string) bool { return s == "" }), " · ")
		return l, err
	})
	return m, err
}

// These are what a person did, or what was done about them. The page's words
// for them are in texts by the same names.
const (
	didBegin    = "session.began"
	didEnd      = "session.ended"
	didWithdraw = "consent.withdrawn"
	didClose    = "access.closed"
	didOpen     = "access.opened"
)

var shownActions = []string{didBegin, didEnd, didAddWay, didRemoveWay, didWithdraw, didClose, didOpen, "identity.consented", "identity.verified", "number.given", "history.read", eventDisabled, eventEnabled}

// meSignIn signs a person in to their own page. With again they prove it with
// the strongest way, now.
func (i *identity) meSignIn(w http.ResponseWriter, r *http.Request) {
	s, err := i.sessionOf(r)
	var c *client
	if err == nil {
		c, err = i.clientByID(r.Context(), myClient)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	again := r.URL.Query().Get("again") != ""
	if s != nil && !again || c == nil {
		http.Redirect(w, r, "/me", http.StatusSeeOther)
		return
	}
	t := &transaction{client: c, redirect: i.myPage(), scopes: []string{"openid"}, essential: []string{}, voluntary: []string{}, level: levelLow}
	if again {
		t.level = levelHigh
	}
	id, err := i.openTransaction(w, r, t, nil, "")
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	i.signInPage(w, r, t, id, false)
}

// ownPage refuses what another site asks for.
func ownPage(w http.ResponseWriter, r *http.Request) bool {
	if from := r.Header.Get("Sec-Fetch-Site"); from != "" && from != "same-origin" {
		blocksdk.Fail(w, http.StatusForbidden, "OTHER_SITE", "only the page itself may ask for this")
		return false
	}
	return true
}

// forMe runs what a person does on their own page. The session's cookie does not
// come with a form of another site; the header is one more look at the same.
func (i *identity) forMe(do func(w http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if !ownPage(w, r) {
			return
		}
		if err := r.ParseForm(); err != nil {
			blocksdk.Fail(w, http.StatusBadRequest, "INVALID", "the form cannot be read")
			return
		}
		s, err := i.sessionOf(r)
		if err == nil && s != nil {
			err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error { return do(w, r, tx, s) })
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		to := "/me"
		if v := w.Header().Get("Location"); v != "" {
			to = v
		} else if l := languageOf(r); l != "mn" {
			to += "?ui_locales=" + l
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

// meEnd signs one browser out, or all of them.
func (i *identity) meEnd(w http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	where, args := `s.person_id = $1`, []any{s.person}
	if id := r.PostFormValue("session"); id != "all" {
		where, args = where+` AND s.id::text = $2`, append(args, id)
	}
	rows, err := tx.Query(r.Context(), `SELECT s.id::text, s.browser FROM sessions s WHERE s.expires_at > now() AND `+where, args...)
	if err != nil {
		return err
	}
	type one struct{ ID, Browser string }
	ended, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		return err
	}
	for _, e := range ended {
		if err := i.note(r.Context(), tx, s.person, "person", didEnd, map[string]any{"browser": e.Browser}); err != nil {
			return err
		}
		if e.ID == s.id {
			http.SetCookie(w, i.sessionCookie("", -1))
		}
	}
	return i.endSessions(r.Context(), tx, "", where, args...)
}

// meWithdraw takes back what a person agreed to give a service: it is signed out
// of, and asks again the next time. What it has already got is its own to keep.
func (i *identity) meWithdraw(_ http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	client := r.PostFormValue("client")
	var name string
	err := tx.QueryRow(r.Context(), `DELETE FROM consents g USING clients c WHERE c.id = g.client_id AND g.person_id = $1 AND g.client_id = $2 RETURNING c.name`, s.person, client).Scan(&name)
	if err != nil {
		return ignoreNone(err)
	}
	for _, q := range []string{
		`INSERT INTO logouts (client_id, person_id, session_id) SELECT c.id, s.person_id, s.id FROM sessions s JOIN session_clients u ON u.session_id = s.id
			JOIN clients c ON c.id = u.client_id WHERE s.person_id = $1 AND c.id = $2 AND c.active AND c.backchannel_logout_uri <> ''`,
		`DELETE FROM session_clients u USING sessions s WHERE s.id = u.session_id AND s.person_id = $1 AND u.client_id = $2`,
		`DELETE FROM grants WHERE person_id = $1 AND client_id = $2`,
	} {
		if _, err := tx.Exec(r.Context(), q, s.person, client); err != nil {
			return err
		}
	}
	return i.note(r.Context(), tx, s.person, "person", didWithdraw, map[string]any{"client": name})
}

// meClose closes the person's access, and ends what is open but this page.
func (i *identity) meClose(_ http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	tag, err := tx.Exec(r.Context(), `UPDATE people SET closed_at = now() WHERE id = $1 AND closed_at IS NULL`, s.person)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := i.leaveServices(r.Context(), tx, s.id); err != nil {
		return err
	}
	if err := i.endSessions(r.Context(), tx, "", `s.person_id = $1 AND s.id::text <> $2`, s.person, s.id); err != nil {
		return err
	}
	if _, err := tx.Exec(r.Context(), `DELETE FROM grants WHERE person_id = $1`, s.person); err != nil {
		return err
	}
	return i.note(r.Context(), tx, s.person, "person", didClose, nil)
}

// meOpen opens it again, for somebody who has proved who they are by the
// strongest way.
func (i *identity) meOpen(w http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	if s.level != levelHigh {
		w.Header().Set("Location", "/me/sign-in?again=1")
		return nil
	}
	tag, err := tx.Exec(r.Context(), `UPDATE people SET closed_at = NULL WHERE id = $1 AND closed_at IS NOT NULL`, s.person)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return i.note(r.Context(), tx, s.person, "person", didOpen, nil)
}
