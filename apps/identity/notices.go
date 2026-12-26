package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// letters are how the block writes to people: through the Messaging block, to
// the mailbox that the platform gives a person by their Gerege ID.
type letters struct{ url, key, domain string }

func lettersFromEnv(plainHTTP bool) (letters, error) {
	l := letters{strings.TrimRight(os.Getenv("IDENTITY_MESSAGING_URL"), "/"), os.Getenv("IDENTITY_MESSAGING_KEY"), os.Getenv("IDENTITY_MAIL_DOMAIN")}
	if l == (letters{}) {
		return l, nil
	}
	u, err := url.Parse(l.url)
	if err != nil || u.Host == "" || l.key == "" || l.domain == "" || u.Scheme != "https" && (u.Scheme != "http" || !plainHTTP) {
		return l, errors.New("IDENTITY_MESSAGING_URL (https), IDENTITY_MESSAGING_KEY and IDENTITY_MAIL_DOMAIN are set together, or none of them")
	}
	return l, nil
}

// notice is one letter.
type notice struct {
	To    string `json:"to"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// browserOf puts what a browser calls itself in two words. Anybody can call
// theirs anything: it is for the person to recognise, and decides nothing.
func browserOf(agent string) string {
	first := func(pairs ...string) string {
		for n := 0; n < len(pairs); n += 2 {
			if strings.Contains(agent, pairs[n]) {
				return pairs[n+1]
			}
		}
		return ""
	}
	name := first("Edg", "Edge", "OPR/", "Opera", "SamsungBrowser", "Samsung Internet", "YaBrowser", "Yandex", "FxiOS", "Firefox", "Firefox", "Firefox",
		"CriOS", "Chrome", "Chrome", "Chrome", "Safari", "Safari")
	system := first("iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Windows", "Windows", "Mac OS X", "Mac", "CrOS", "ChromeOS", "Linux", "Linux")
	return strings.Trim(name+", "+system, ", ")
}

// recognize remembers a browser for a person, and writes to them when it is one
// they have not signed in with before.
func (i *identity) recognize(w http.ResponseWriter, r *http.Request, tx pgx.Tx, a *attempt, attributes map[string]string, name string) error {
	const life = 400 * 24 * time.Hour // the most that browsers keep a cookie
	c := i.sessionCookie("", int(life/time.Second))
	c.Name = strings.Replace(c.Name, "session", "browser", 1)
	if had, _ := r.Cookie(c.Name); had != nil && len(had.Value) == 43 {
		c.Value = had.Value
	} else {
		c.Value = secret()
	}
	var fresh bool
	if err := tx.QueryRow(r.Context(), `INSERT INTO browsers (hash, person_id) VALUES ($1, $2) ON CONFLICT (hash, person_id) DO UPDATE SET seen_at = now()
		RETURNING xmax = 0`, hashed(c.Value), a.person).Scan(&fresh); err != nil {
		return err
	}
	http.SetCookie(w, c)
	if !fresh {
		return nil
	}
	return i.write(r.Context(), tx, attributes, "Шинэ хөтчөөс нэвтэрлээ", fmt.Sprintf("%s-д таны нэрээр шинэ хөтчөөс нэвтэрлээ.\n\nХэзээ: %s (Улаанбаатарын цаг)\nЮунаас: %s\n\n"+
		"Та өөрөө бол юу ч хийх шаардлагагүй. Та биш бол энэ хөтчийг эндээс гаргана уу: %s", r.Host, when(a.at), name, i.myPage()))
}

// write leaves a letter to a person, if there is anywhere to send it.
func (i *identity) write(ctx context.Context, tx pgx.Tx, attributes map[string]string, title, body string) error {
	to := attributes[claimGerege]
	if i.letters.url == "" || to == "" {
		return nil
	}
	var id string
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		return err
	}
	sealed, err := i.sealJSON(notice{to + "@" + i.letters.domain, title, body}, "notice:"+id)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO notices (id, sealed) VALUES ($1, $2)`, id, sealed)
	return err
}

// sendNotices gives the letters to the Messaging block, which sees to it that
// they arrive.
func (i *identity) sendNotices(ctx context.Context) error {
	rows, err := i.DB().Query(ctx, `UPDATE notices SET tries = tries + 1, next_at = now() + make_interval(secs => 5 * 4 ^ tries)
		WHERE id IN (SELECT id FROM notices WHERE next_at <= now() ORDER BY next_at LIMIT 20 FOR UPDATE SKIP LOCKED) RETURNING id::text, sealed`)
	if err != nil {
		return err
	}
	type letter struct {
		ID     string
		Sealed []byte
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[letter])
	if err != nil {
		return err
	}
	for _, l := range list {
		var n notice
		if err := i.openJSON(l.Sealed, "notice:"+l.ID, &n); err != nil {
			return err
		}
		if err := i.send(ctx, l.ID, n); err != nil {
			slog.WarnContext(ctx, "the Messaging block did not take a notice", "error", err)
			continue
		}
		if _, err := i.DB().Exec(ctx, `DELETE FROM notices WHERE id = $1`, l.ID); err != nil {
			return err
		}
	}
	_, err = i.DB().Exec(ctx, `DELETE FROM notices WHERE tries >= $1`, logoutTries)
	return err
}

func (i *identity) send(ctx context.Context, id string, n notice) error {
	raw, err := json.Marshal(map[string]any{"transaction_id": "identity-" + id, "channel": "email", "content": map[string]string{"title": n.Title, "body": n.Body},
		"recipients": []map[string]string{{"address": n.To}}})
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, i.letters.url+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+i.letters.key)
	answer, err := i.HTTP().Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = answer.Body.Close() }()
	_, _ = io.CopyN(io.Discard, answer.Body, 64<<10)
	if answer.StatusCode/100 != 2 {
		return errors.New(answer.Status)
	}
	return nil
}
