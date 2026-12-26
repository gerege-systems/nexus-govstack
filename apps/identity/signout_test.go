package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
)

// service hears that people signed out.
type service struct {
	mu     sync.Mutex
	status int
	heard  []string
}

// listen registers a program that is told of sign-outs, at a server of the test.
func (w *world) listen(id string) *service {
	w.t.Helper()
	w.t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1")
	s := &service{status: 200}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.heard = append(s.heard, r.PostFormValue("logout_token"))
		rw.WriteHeader(s.status)
	}))
	w.t.Cleanup(server.Close)
	w.software(id, fields{"relyingPartyId": id, "backchannelLogoutUri": "https://" + id + ".example.mn/signed-out"})
	if _, err := w.i.DB().Exec(context.Background(), `UPDATE clients SET backchannel_logout_uri = $2 WHERE id = $1`, id, server.URL); err != nil {
		w.t.Fatal(err)
	}
	return s
}

func (w *world) sendLogouts() {
	w.t.Helper()
	if err := w.i.sendLogouts(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (j *jar) idToken(client string, change url.Values) fields {
	j.t.Helper()
	return j.claimsOf(j.redeem(200, client, answerOf(j.t, j.open(client, change)).Get("code"), nil, clientSecret).text("id_token"))
}

func TestSigningOutIsSaidToEveryService(t *testing.T) {
	w := newWorld(t)
	git, drive, never := w.listen("git"), w.listen("drive"), w.listen("never")
	j := w.newJar()
	j.signIn("git")
	atGit := j.idToken("git", nil)
	if j.page(j.open("drive", nil), "/authorize/consent", fields{"accept": true, "claims": []string{"name"}}).text("status") != "done" {
		t.Fatal("drive is not signed in")
	}
	atDrive := j.idToken("drive", nil)
	if atGit["sid"] == nil || atGit["sid"] == atDrive["sid"] || atGit["sub"] == atDrive["sub"] {
		t.Errorf("the two can tell that they have the same person: %v %v", atGit, atDrive)
	}

	// Signing in again in the same browser is the same session.
	page := j.open("git", url.Values{"prompt": {"login"}})
	j.page(page, "/authorize/start", fields{"individualId": person})
	j.page(page, "/authorize/status", fields{})
	if again := j.idToken("git", nil); again["sid"] != atGit["sid"] {
		t.Errorf("signing in again changed the session: %v", again)
	}
	w.sendLogouts()
	if len(git.heard)+len(drive.heard) != 0 {
		t.Fatal("services were told of a sign-out that was none")
	}

	w.software("old", nil)
	j.page(j.open("old", nil), "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})
	if page := j.send("GET", "/oidc/logout", nil, nil).Body.String(); !strings.Contains(page, "<strong>old</strong>") {
		t.Errorf("the page does not say which service stays open: %s", page)
	}
	drive.status = 503
	if rec := j.send("POST", "/oidc/logout", url.Values{"leave": {"1"}}, nil); rec.Code != 200 {
		t.Fatalf("signing out answered %d", rec.Code)
	}
	w.sendLogouts()
	w.sendLogouts() // it is not time yet for the second try
	if len(git.heard) != 1 || len(drive.heard) != 1 || len(never.heard) != 0 {
		t.Fatalf("told %d, %d, %d times", len(git.heard), len(drive.heard), len(never.heard))
	}
	said := w.claimsOf(git.heard[0])
	events, _ := said["events"].(map[string]any)
	if said["sid"] != atGit["sid"] || said["sub"] != atGit["sub"] || said["aud"] != "git" || said["iss"] != issuer || said["jti"] == nil || said["exp"] == nil || events[logoutEvent] == nil || said["nonce"] != nil {
		t.Errorf("git was told %v", said)
	}
	drive.status = 204
	if _, err := w.i.DB().Exec(context.Background(), `UPDATE logouts SET next_at = now()`); err != nil {
		t.Fatal(err)
	}
	w.sendLogouts()
	var left int
	if err := w.i.DB().QueryRow(context.Background(), `SELECT count(*) FROM logouts`).Scan(&left); err != nil || left != 0 || len(git.heard) != 1 || len(drive.heard) != 2 {
		t.Errorf("after the second try %d are left, git heard %d, drive %d (%v)", left, len(git.heard), len(drive.heard), err)
	}
}

func TestWhoSignedThePersonOutIsNotTold(t *testing.T) {
	w := newWorld(t)
	git, drive := w.listen("git"), w.listen("drive")
	j := w.newJar()
	j.signIn("git")
	j.page(j.open("drive", nil), "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})
	hint := w.redeem(200, "git", answerOf(t, j.open("git", nil)).Get("code"), nil, clientSecret).text("id_token")
	j.send("GET", "/oidc/logout?"+url.Values{"id_token_hint": {hint}}.Encode(), nil, nil)
	w.sendLogouts()
	if len(git.heard) != 0 || len(drive.heard) != 1 {
		t.Errorf("git was told %d times and drive %d", len(git.heard), len(drive.heard))
	}
}

func TestADisabledPersonIsSignedOutEverywhere(t *testing.T) {
	w := newWorld(t)
	git := w.listen("git")
	w.newJar().signIn("git")
	w.newJar().signIn("git")
	for range 2 {
		w.do(204, "POST", "/administration/status", fields{"individualId": person, "status": "disabled", "evidence": "a decision"})
	}
	w.sendLogouts()
	if len(git.heard) != 2 {
		t.Errorf("git was told %d times of two browsers", len(git.heard))
	}
}

func TestASignOutAddressIsOnTheClientsSite(t *testing.T) {
	w := newWorld(t)
	for _, address := range []string{"https://other.example.mn/x", "http://service.example.mn/x", "soon"} {
		w.govstack("invalid_uri", "POST", "/client-mgmt/oidc-client", w.profile(fields{"backchannelLogoutUri": address}))
	}
}

func TestAServiceNamesTheLevelItTakes(t *testing.T) {
	w := newWorld(t)
	class := "idbb:acr:static-code"
	w.software("plain", nil)
	w.software("easy", fields{"authContextRefs": []string{class, levelSubstantial}})
	w.software("levels", fields{"authContextRefs": []string{levelLow}})
	j := w.newJar()
	for _, client := range []string{"plain", "easy", "levels"} {
		page := j.open(client, url.Values{"prompt": {"login"}})
		j.page(page, "/authorize/start", fields{"individualId": person})
		j.page(page, "/authorize/status", fields{})
		j.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})
	}
	level := func(l string) {
		if _, err := w.i.DB().Exec(context.Background(), `UPDATE sessions SET level = $1`, l); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ client, session, asked, acr string }{
		{"plain", levelHigh, "", class}, // as ever
		{"plain", levelHigh, class, class},
		{"plain", levelHigh, "low", levelHigh},
		{"plain", levelSubstantial, "low", ""}, // the address was changed on the way
		{"easy", levelSubstantial, "", ""},     // it named no level, and gets the highest
		{"easy", levelSubstantial, "high substantial", levelSubstantial},
		{"easy", levelSubstantial, "high", ""},
		{"easy", levelLow, "low", ""},
		{"levels", levelLow, "low", levelLow},
		{"levels", levelHigh, "low", levelHigh},
	} {
		level(c.session)
		ask := url.Values{"prompt": {"none"}, "acr_values": {c.asked}}
		if c.acr == "" {
			if e := answerOf(t, j.open(c.client, ask)).Get("error"); e != "login_required" {
				t.Errorf("%v was let in: %s", c, e)
			}
			continue
		}
		token := j.idToken(c.client, ask)
		if amr, _ := token["amr"].([]any); token["acr"] != c.acr || !slices.Equal(amr, []any{"pin"}) {
			t.Errorf("%v: acr %v, amr %v", c, token["acr"], token["amr"])
		}
	}
}
