package main

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// sessionLife is a working day. The cookie ends sooner, with the browser.
const sessionLife = 8 * time.Hour

// session is a browser in which a person has signed in here, so that the next
// service does not ask their phone again.
type session struct {
	id         string // which stays when the person signs in again
	hash       []byte
	person     string
	attributes map[string]string
	at         time.Time
	level      string
	amr        []string
}

func (i *identity) secure() bool { return strings.HasPrefix(i.issuer, "https:") }

func (i *identity) sessionCookie(value string, age int) *http.Cookie {
	c := &http.Cookie{Name: "identity-session", Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: i.secure(),
		// Not strict: people come here from the services.
		SameSite: http.SameSiteLaxMode}
	if c.Secure {
		c.Name = "__Host-" + c.Name
	}
	return c
}

// sessionOf gives nil for a browser in which nobody is signed in.
func (i *identity) sessionOf(r *http.Request) (*session, error) {
	cookie, _ := r.Cookie(i.sessionCookie("", 0).Name)
	if cookie == nil || cookie.Value == "" {
		return nil, nil
	}
	s := session{hash: hashed(cookie.Value)}
	var sealed []byte
	err := i.DB().QueryRow(r.Context(), `SELECT s.id::text, s.person_id::text, s.attributes, s.authenticated_at, s.level, s.amr FROM sessions s JOIN people p ON p.id = s.person_id
		WHERE s.hash = $1 AND s.expires_at > now() AND p.disabled_at IS NULL`, s.hash).Scan(&s.id, &s.person, &sealed, &s.at, &s.level, &s.amr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, i.openJSON(sealed, "session:"+hex.EncodeToString(s.hash), &s.attributes)
}

// begin remembers in this browser who has just signed in on its page.
func (i *identity) begin(w http.ResponseWriter, r *http.Request, a *attempt) error {
	before, err := i.sessionOf(r)
	if err != nil {
		return err
	}
	if before != nil && before.person == a.person && before.at.Equal(a.at) {
		return nil // the attempt is of the session itself
	}
	var sealed []byte
	var level string
	var amr []string
	if err := i.DB().QueryRow(r.Context(), `SELECT attributes, level, amr FROM attempts WHERE id = $1`, a.id).Scan(&sealed, &level, &amr); err != nil {
		return err
	}
	var attributes map[string]string
	if err := i.openJSON(sealed, "attributes:"+a.id, &attributes); err != nil {
		return err
	}
	value, name := secret(), browserOf(r.UserAgent())
	hash := hashed(value)
	if sealed, err = i.sealJSON(attributes, "session:"+hex.EncodeToString(hash)); err != nil {
		return err
	}
	if err := pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
		var id string
		err := pgx.ErrNoRows
		if before != nil && before.person == a.person {
			// The same person again: the services they are signed in at stay in it.
			err = tx.QueryRow(r.Context(), `UPDATE sessions SET hash = $2, attributes = $3, authenticated_at = $4, expires_at = $5, level = $6, amr = $7, browser = $8 WHERE hash = $1 RETURNING id::text`,
				before.hash, hash, sealed, a.at, a.at.Add(sessionLife), level, amr, name).Scan(&id)
		} else if before != nil {
			if err := i.endSessions(r.Context(), tx, "", `s.hash = $1`, before.hash); err != nil {
				return err
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(r.Context(), `INSERT INTO sessions (hash, person_id, attributes, authenticated_at, expires_at, level, amr, browser) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id::text`,
				hash, a.person, sealed, a.at, a.at.Add(sessionLife), level, amr, name).Scan(&id)
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(r.Context(), `UPDATE attempts SET session_id = $2 WHERE id = $1`, a.id, id); err != nil {
			return err
		}
		if level == levelHigh {
			if err := i.prove(r.Context(), tx, a.person, attributes, a.at); err != nil {
				return err
			}
		}
		if err := i.note(r.Context(), tx, a.person, "person", didBegin, map[string]any{"browser": name}); err != nil {
			return err
		}
		return i.recognize(w, r, tx, a, attributes, name)
	}); err != nil {
		return err
	}
	http.SetCookie(w, i.sessionCookie(value, 0))
	return nil
}

// forgetBrowser ends a session, here and at the services it was used at; by is
// the client that has signed the person out itself, if one has.
func (i *identity) forgetBrowser(w http.ResponseWriter, r *http.Request, s *session, by string) error {
	if s != nil {
		if err := pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error { return i.endSessions(r.Context(), tx, by, `s.hash = $1`, s.hash) }); err != nil {
			return err
		}
	}
	http.SetCookie(w, i.sessionCookie("", -1))
	return nil
}

// recent reports whether the session will do for a client that wants the
// person to have signed in at most maxAge seconds ago.
func (s *session) recent(maxAge string) bool {
	if maxAge == "" {
		return true
	}
	n, err := strconv.Atoi(maxAge)
	return err == nil && time.Since(s.at) <= time.Duration(n)*time.Second
}

// adopt puts the session's person into a transaction, as if their phone had
// just said yes.
func (i *identity) adopt(ctx context.Context, t *transaction, s *session) (*attempt, error) {
	var id string
	if err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
			return err
		}
		sealed, err := i.sealJSON(s.attributes, "attributes:"+id)
		if err != nil {
			return err
		}
		if err := i.relate(ctx, tx, s.person, t.client.owner, t.client.party); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO attempts (id, transaction_hash, status, person_id, attributes, authenticated_at, expires_at, level, amr, session_id) VALUES ($1, $2, 'approved', $3, $4, $5, $6, $7, $8, nullif($9, '')::uuid)`,
			id, t.hash, s.person, sealed, s.at, time.Now().Add(attemptLife), s.level, s.amr, s.id)
		return err
	}); err != nil {
		return nil, err
	}
	return i.attemptBy(ctx, `id = $1`, id)
}

// agreed is what the person gave this client before. ok is false when they have
// to be asked: about something new, or about a scope that lets another block
// act for them, which is asked every time.
func (i *identity) agreed(ctx context.Context, t *transaction, person string) (claims []string, ok bool, err error) {
	if t.client.mine() {
		return []string{}, true, nil // it gets nothing
	}
	if t.askConsent || slices.Contains(t.scopes, scopeSign) || slices.Contains(t.scopes, scopeRegisters) {
		return nil, false, nil
	}
	var asked, given []string
	err = i.DB().QueryRow(ctx, `SELECT asked, claims FROM consents WHERE person_id = $1 AND client_id = $2`, person, t.client.id).Scan(&asked, &given)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil || !subset(t.claims(), asked) || !subset(t.essential, given) {
		return nil, false, err
	}
	return known(given, t.claims()), true, nil
}

func (i *identity) agree(ctx context.Context, t *transaction, person string, claims []string) error {
	_, err := i.DB().Exec(ctx, `INSERT INTO consents (person_id, client_id, asked, claims) VALUES ($1, $2, $3, $4)
		ON CONFLICT (person_id, client_id) DO UPDATE SET asked = EXCLUDED.asked, claims = EXCLUDED.claims, at = now()`,
		person, t.client.id, append([]string{}, t.claims()...), append([]string{}, claims...))
	return err
}

// leaving reads who asks to sign a person out, and where they go afterwards.
// The address has to be of a site the client is registered with.
func (i *identity) leaving(r *http.Request) (c *client, sub, to string, err error) {
	hint, id := r.FormValue("id_token_hint"), r.FormValue("client_id")
	if hint != "" {
		keys, err := i.signingKeys(r.Context())
		if err != nil {
			return nil, "", "", err
		}
		if token, err := jwt.ParseSigned(hint, []jose.SignatureAlgorithm{jose.RS256}); err == nil {
			for _, k := range keys {
				var claims jwt.Claims
				// It may have run out: it only says who is meant.
				if token.Claims(k.key.Public(), &claims) == nil && claims.Issuer == i.issuer && len(claims.Audience) == 1 && (id == "" || id == claims.Audience[0]) {
					id, sub = claims.Audience[0], claims.Subject
					break
				}
			}
		}
	}
	if c, err = i.clientByID(r.Context(), id); err != nil || c == nil {
		return nil, "", "", err
	}
	want, _ := url.Parse(r.FormValue("post_logout_redirect_uri"))
	if want == nil || want.Host == "" || want.User != nil {
		return c, sub, "", nil
	}
	if onSiteOf(want.String(), c.redirects) {
		to = back(want.String(), url.Values{"state": {r.FormValue("state")}})
	}
	return c, sub, to, nil
}

// logout is OpenID Connect's end_session_endpoint. A client that shows the ID
// token of whoever is signed in ends their session; without one the person is
// asked, because anybody can send a browser here.
func (i *identity) logout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	s, err := i.sessionOf(r)
	var c *client
	var sub, to string
	if err == nil {
		c, sub, to, err = i.leaving(r)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	// The session's cookie does not come with a form of another site.
	pressed := r.Method == http.MethodPost && r.PostFormValue("leave") != ""
	shown := s != nil && c != nil && sub != "" && sub == i.subject(s.person, c.owner, c.party)
	if s != nil && !pressed && !shown {
		stay, err := i.staying(r.Context(), s)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		i.render(w, r, http.StatusOK, view{Leaving: true, Query: r.Form, Back: to, Stay: stay})
		return
	}
	by := ""
	if shown {
		by = c.id
	}
	if err := i.forgetBrowser(w, r, s, by); err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if to != "" {
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	i.render(w, r, http.StatusOK, view{Left: true})
}
