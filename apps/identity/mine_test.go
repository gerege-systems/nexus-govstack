package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	phone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1"
	laptop = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0"
)

// me signs in to the person's own page.
func (j *jar) me() string {
	j.t.Helper()
	page := j.send("GET", "/me/sign-in", nil, nil)
	j.page(page, "/authorize/start", fields{"individualId": person})
	if s := j.page(page, "/authorize/status", fields{}); s.text("status") != "done" || s.text("goto") != issuer+"/me" {
		j.t.Fatalf("the page says %v", s.v)
	}
	return j.send("GET", "/me", nil, nil).Body.String()
}

func (j *jar) press(path string, form url.Values) {
	j.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if rec := j.send("POST", path, form, nil); rec.Code != 303 || rec.Header().Get("Location") != "/me" {
		j.t.Fatalf("%s answered %d %s", path, rec.Code, rec.Header().Get("Location"))
	}
}

func (w *world) run(query string) {
	w.t.Helper()
	if _, err := w.i.DB().Exec(context.Background(), query); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) one(query string) (s string) {
	w.t.Helper()
	if err := w.i.DB().QueryRow(context.Background(), query).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (j *jar) has(client string) bool {
	return answerOf(j.t, j.open(client, url.Values{"prompt": {"none"}})).Get("code") != ""
}

func TestAPersonSeesAndEndsWhereTheyAreSignedIn(t *testing.T) {
	w := newWorld(t)
	git := w.listen("git")
	mine, other := w.newJar(), w.newJar()
	other.agent = phone
	if page := mine.send("GET", "/me", nil, nil); page.Code != 200 || !strings.Contains(page.Body.String(), "/me/sign-in") || strings.Contains(page.Body.String(), "Сорил") {
		t.Fatalf("a stranger gets %d %s", page.Code, page.Body)
	}
	other.signIn("git")
	page := mine.me()
	for _, want := range []string{"Сорил Иргэн", "iPhone", "Safari", texts["mn"]["thisOne"], texts["mn"]["session.began"], texts["mn"]["identity.consented"]} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, person) {
		t.Error("the page has the person's number")
	}

	theirs := w.one(`SELECT id::text FROM sessions WHERE browser LIKE '%iPhone'`)
	// Another person's session is not theirs to end, nor is it somebody's who is not signed in.
	stranger := w.newJar()
	w.provider.who = &evidence{id: "somebody else", attributes: map[string]string{"name": "Өөр Хүн"}}
	form := stranger.send("GET", "/me/sign-in", nil, nil)
	stranger.page(form, "/authorize/start", fields{})
	if s := stranger.page(form, "/authorize/status", fields{}).text("status"); s != "done" {
		t.Fatalf("the page says %s", s)
	}
	stranger.press("/me/end", url.Values{"session": {theirs}})
	w.newJar().press("/me/end", url.Values{"session": {theirs}})
	if !other.has("git") {
		t.Fatal("somebody else ended the session")
	}
	mine.press("/me/end", url.Values{"session": {theirs}})
	if e := answerOf(t, other.open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "login_required" {
		t.Errorf("the phone is still signed in: %s", e)
	}
	w.sendLogouts()
	if len(git.heard) != 1 {
		t.Errorf("git was told %d times", len(git.heard))
	}
	if again := mine.send("GET", "/me", nil, nil).Body.String(); !strings.Contains(again, texts["mn"]["session.ended"]) {
		t.Error("the history does not have it")
	}
	mine.press("/me/end", url.Values{"session": {"all"}})
	if strings.Contains(mine.send("GET", "/me", nil, nil).Body.String(), "Сорил") {
		t.Error("the person is still signed in")
	}
	if !strings.Contains(stranger.send("GET", "/me", nil, nil).Body.String(), "Өөр Хүн") {
		t.Error("another person was signed out too")
	}
}

func TestAnotherSiteDoesNothingOnThePersonsPage(t *testing.T) {
	w := newWorld(t)
	j := w.newJar()
	j.me()
	r := httptest.NewRequest("POST", "/me/close", nil)
	r.Header.Set("Sec-Fetch-Site", "same-site")
	for _, c := range j.cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, r)
	if rec.Code != 403 {
		t.Errorf("answered %d", rec.Code)
	}
	// The page's client is nobody's to sign in with from outside.
	if rec := j.send("GET", "/authorize?client_id=my-sign-in&redirect_uri=https%3A%2F%2Fevil.example%2F&response_type=code&scope=openid", nil, nil); rec.Code != 400 {
		t.Errorf("answered %d", rec.Code)
	}
}

func TestAConsentIsTakenBack(t *testing.T) {
	w := newWorld(t)
	git := w.listen("git")
	j := w.newJar()
	j.signIn("git")
	if page := j.send("GET", "/me", nil, nil).Body.String(); !strings.Contains(page, `value="git"`) {
		t.Fatalf("the page does not have the service: %s", page)
	}
	access := w.redeem(200, "git", answerOf(t, j.open("git", nil)).Get("code"), nil, clientSecret).text("access_token")
	j.press("/me/withdraw", url.Values{"client": {"git"}})
	j.press("/me/withdraw", url.Values{"client": {"nobody"}})
	w.sendLogouts()
	w.Do(401, "GET", "/oidc/userinfo", access, "")
	if e := answerOf(t, j.open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "consent_required" || len(git.heard) != 1 {
		t.Errorf("git gets %q and was told %d times", e, len(git.heard))
	}
}

func TestClosedAccessIsClosedUntilItsPersonOpensIt(t *testing.T) {
	w := newWorld(t)
	git := w.listen("git")
	j, other := w.newJar(), w.newJar()
	other.signIn("git")
	j.signIn("git")
	j.press("/me/close", nil)
	j.press("/me/close", nil)
	w.sendLogouts()
	if len(git.heard) != 2 {
		t.Errorf("git was told %d times of two browsers", len(git.heard))
	}
	if e := answerOf(t, j.open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "access_denied" {
		t.Errorf("without a question: %s", e)
	}
	if to := j.open("git", nil).Header().Get("Location"); to != "/me" {
		t.Errorf("sent to %s", to)
	}
	// The e-ID gets as far as the person's own page.
	page := other.open("git", nil)
	other.page(page, "/authorize/start", fields{"individualId": person})
	if to := other.page(page, "/authorize/status", fields{}).text("goto"); to != issuer+"/me" {
		t.Errorf("sent to %s", to)
	}
	id := w.do(201, "POST", "/verifications", fields{"individualId": person, "purpose": "x", "checks": []fields{{"attribute": "age", "atLeast": 18}}}).text("id")
	if s := w.do(200, "GET", "/verifications/"+id, nil).text("status"); s != "refused" {
		t.Errorf("a system that asks about them hears %s", s)
	}
	// A weaker sign-in does not open it.
	w.run(`UPDATE sessions SET level = 'substantial'`)
	if to := j.send("POST", "/me/open", url.Values{}, nil).Header().Get("Location"); to != "/me/sign-in?again=1" {
		t.Errorf("sent to %s", to)
	}
	w.run(`UPDATE sessions SET level = 'high'`)
	if !strings.Contains(j.send("GET", "/me", nil, nil).Body.String(), texts["mn"]["closedNow"]) {
		t.Error("the page does not say that it is closed")
	}
	j.press("/me/open", nil)
	if !j.has("git") {
		t.Error("it is still closed")
	}
}

func TestAPersonIsWrittenToAboutANewBrowser(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1")
	w := newWorld(t)
	var got []string
	status := 500
	messaging := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = append(got, r.Header.Get("Authorization")+" "+r.URL.Path+" "+string(raw))
		rw.WriteHeader(status)
	}))
	defer messaging.Close()
	w.i.letters = letters{messaging.URL, "a-key", "example.mn"}
	w.provider.who = &evidence{id: person, attributes: map[string]string{"name": "Сорил Иргэн", claimGerege: "42"}}
	j := w.newJar()
	j.agent = laptop
	j.me()
	j.press("/me/end", url.Values{"session": {"all"}})
	j.me() // the same browser again
	if row := w.one(`SELECT string_agg(n::text, '') FROM notices n`); strings.Contains(row, "example.mn") {
		t.Errorf("the letter is readable: %s", row)
	}
	send := func() {
		if err := w.i.sendNotices(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	send()
	status = 202
	w.run(`UPDATE notices SET next_at = now()`)
	send()
	send()
	if len(got) != 2 || got[0] != got[1] {
		t.Fatalf("sent %q", got)
	}
	var letter struct {
		Recipients []struct{ Address string }
		Content    struct{ Body string }
	}
	head, raw, _ := strings.Cut(got[0], "{")
	if err := json.Unmarshal([]byte("{"+raw), &letter); err != nil || head != "Bearer a-key /v1/messages " || letter.Recipients[0].Address != "42@example.mn" ||
		!strings.Contains(letter.Content.Body, "Edge, Windows") || !strings.Contains(letter.Content.Body, issuer+"/me") {
		t.Errorf("sent %s (%v)", got[0], err)
	}
}

func TestWhatABrowserCallsItself(t *testing.T) {
	for agent, want := range map[string]string{phone: "Safari, iPhone", laptop: "Edge, Windows", "": "", "curl/8": "",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36": "Chrome, Mac"} {
		if got := browserOf(agent); got != want {
			t.Errorf("%q is %q, want %q", agent, got, want)
		}
	}
	if got := when(time.Date(2026, 12, 26, 16, 30, 0, 0, time.UTC)); got != "2026.12.27 00:30" {
		t.Errorf("Mongolia's time is %s", got)
	}
}
