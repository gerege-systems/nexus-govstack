/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in with Google for the first time, and the second.
 *
 * The other end-to-end test covers adding Google from the profile, where the
 * person is already signed in. This covers the flow that starts at the sign-in
 * screen: Google answers, nobody here recognises the account, so the identity
 * is parked and e-ID is asked to say who this is. What the two share is the
 * thing worth proving — that afterwards the Google identity is written down,
 * under the same issuer and subject the next sign-in will look for.
 *
 * If it is not, the symptom is not an error. It is e-ID being asked again every
 * single time, and a profile that says Google is not connected while the
 * person is looking at the Google account they just used.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/domain/identity/...
 */

package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
	kerneleid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

// bindFixture is the link fixture without the person: nobody is signed in when
// this flow starts, which is the whole difference.
type bindFixture struct {
	*linkFixture
}

func newBindFixture(t *testing.T) *bindFixture {
	t.Helper()
	// The e-ID service reads this at construction, so it has to be set before
	// the server is built. A mock runs only in a named non-production
	// environment.
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("EID_MOCK_MODE", "true")
	// The mock approves on its own here, as these flows were written for.
	t.Setenv("EID_MOCK_APPROVE_AFTER", "1.5s")
	t.Setenv("EID_RP_SECRET", "test-linking-key")

	f := &bindFixture{linkFixture: newLinkFixture(t)}
	f.server.eidSvc = eid.NewEIDService()

	// The person this flow will land on already exists and already signs in
	// with e-ID — which is the case worth testing, because it is the one people
	// are actually in. newLinkFixture made them; this points their e-ID identity
	// at whoever the mock provider will say they are, so the flow resolves to
	// them rather than provisioning somebody new.
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE registry.user_eid_identities SET user_etsi = $2 WHERE user_id = $1`,
		f.userID, kerneleid.UserEtsi("CID-AA90010111")); err != nil {
		t.Fatalf("point the e-ID identity at the mock: %v", err)
	}
	return f
}

// signInWithGoogle walks the sign-in start and callback, returning where the
// browser is sent afterwards.
func (f *bindFixture) signInWithGoogle(t *testing.T) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "https://nexus.test.invalid/api/v1/auth/google/start", nil)
	rec := httptest.NewRecorder()
	f.server.HandleGoogleStart(rec, req)

	authorizeURL := rec.Header().Get("Location")
	if !strings.HasPrefix(authorizeURL, f.google.server.URL) {
		t.Fatalf("sign-in did not reach the provider: %q", authorizeURL)
	}
	return f.returnFromGoogle(t, authorizeURL, rec.Result().Cookies(), "")
}

// bindingTokenFrom pulls the token out of the /login/bind redirect.
func bindingTokenFrom(t *testing.T, landing string) string {
	t.Helper()
	parsed, err := url.Parse(landing)
	if err != nil {
		t.Fatalf("parse the landing URL %q: %v", landing, err)
	}
	if !strings.HasSuffix(parsed.Path, "/login/bind") {
		t.Fatalf("landed at %q, want the binding screen", landing)
	}
	token := parsed.Query().Get("b")
	if token == "" {
		t.Fatalf("the binding screen was given no token: %q", landing)
	}
	return token
}

// bindCookie is the browser's half of the binding, as the callback set it.
func (f *bindFixture) bindCookie(t *testing.T) *http.Cookie {
	t.Helper()
	for _, cookie := range f.callbackCookies {
		if cookie.Name == bindingCookieName {
			return cookie
		}
	}
	t.Fatal("the callback set no binding cookie")
	return nil
}

// bindRequest is a request from the browser the binding was parked in: the
// body names the token, the cookie proves it was handed to this browser.
func (f *bindFixture) bindRequest(t *testing.T, path, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.AddCookie(f.bindCookie(t))
	return req
}

// completeEID consents and then drives the e-ID step to completion. The mock
// provider reports RUNNING for its first moment, which is what the real one
// does while somebody reaches for their phone.
func (f *bindFixture) completeEID(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()

	consent := f.bindRequest(t, "/api/v1/auth/identity-binding/consent", `{"binding":"`+token+`"}`)
	rec := httptest.NewRecorder()
	f.server.HandleBindingConsent(rec, consent)
	if rec.Code != http.StatusOK {
		t.Fatalf("consent returned %d: %s", rec.Code, rec.Body.String())
	}

	start := f.bindRequest(t, "/api/v1/auth/identity-binding/eid/start", `{"binding":"`+token+`"}`)
	rec = httptest.NewRecorder()
	f.server.HandleBindingEIDStart(rec, start)
	if rec.Code != http.StatusOK {
		t.Fatalf("e-ID start returned %d: %s", rec.Code, rec.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
		// The session is finished only by the client that started it: a
		// browser carries the cookie, and this test, like a native shell,
		// echoes the token from the start response.
		FlowToken string `json:"flow_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.SessionID == "" || started.FlowToken == "" {
		t.Fatalf("no e-ID session and flow token came back: %s", rec.Body.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		poll := f.bindRequest(t, "/api/v1/auth/identity-binding/eid/poll",
			`{"binding":"`+token+`","session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`)
		rec = httptest.NewRecorder()
		f.server.HandleBindingEIDPoll(rec, poll)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"RUNNING"`) {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatal("the e-ID step never left RUNNING")
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// The first sign-in: parked, verified with e-ID, and written down.
func TestAFirstGoogleSignInIsBoundByEID(t *testing.T) {
	f := newBindFixture(t)

	landing := f.signInWithGoogle(t)
	token := bindingTokenFrom(t, landing)

	rec := f.completeEID(t, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("the e-ID step failed with %d: %s", rec.Code, rec.Body.String())
	}

	// Whoever e-ID said this is now owns the Google identity. Found by issuer
	// and subject, because that is how the next sign-in will look for it.
	var userID string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		f.google.server.URL, f.google.subject).Scan(&userID); err != nil {
		t.Fatalf("the Google identity was not written down: %v", err)
	}
	if userID != f.userID {
		t.Fatalf("Google was attached to %s, want the e-ID account %s", userID, f.userID)
	}

	identities := f.server.LinkedIdentities(context.Background(), userID)
	if len(identities) != 2 {
		t.Fatalf("identities = %d, want the e-ID and the Google that started this: %+v", len(identities), identities)
	}
	var sawGoogle bool
	for _, identity := range identities {
		if identity.Kind == "sso" {
			sawGoogle = true
			if identity.Email != f.google.email {
				t.Errorf("email = %q, want %q", identity.Email, f.google.email)
			}
			if identity.Claims["picture"] == nil {
				t.Error("what Google said was not kept")
			}
		}
	}
	if !sawGoogle {
		t.Error("the profile would show no Google account")
	}
}

// The second sign-in is the one that was broken: it must go straight through
// rather than asking for e-ID again.
func TestASecondGoogleSignInDoesNotAskForEIDAgain(t *testing.T) {
	f := newBindFixture(t)

	token := bindingTokenFrom(t, f.signInWithGoogle(t))
	if rec := f.completeEID(t, token); rec.Code != http.StatusOK {
		t.Fatalf("the first sign-in failed with %d: %s", rec.Code, rec.Body.String())
	}
	var userID string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT user_id::text FROM registry.user_sso_identities WHERE issuer = $1 AND subject = $2`,
		f.google.server.URL, f.google.subject).Scan(&userID); err != nil {
		t.Fatalf("the first sign-in linked nothing: %v", err)
	}

	// Same Google account, a fresh visit.
	landing := f.signInWithGoogle(t)
	if strings.Contains(landing, "/login/bind") {
		t.Fatalf("the second sign-in was sent to e-ID again: %s", landing)
	}
	if strings.Contains(landing, "sso_error") {
		t.Fatalf("the second sign-in failed: %s", landing)
	}

	// And it did not quietly make a second account.
	var accounts int
	if err := f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM registry.user_sso_identities WHERE subject = $1`, f.google.subject).Scan(&accounts); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if accounts != 1 {
		t.Errorf("the subject is recorded %d times, want once", accounts)
	}
}

// Consent is not a formality: the e-ID step must refuse until it is given.
func TestTheEIDStepRefusesUntilConsentIsGiven(t *testing.T) {
	f := newBindFixture(t)
	token := bindingTokenFrom(t, f.signInWithGoogle(t))

	start := f.bindRequest(t, "/api/v1/auth/identity-binding/eid/start", `{"binding":"`+token+`"}`)
	rec := httptest.NewRecorder()
	f.server.HandleBindingEIDStart(rec, start)
	if rec.Code == http.StatusOK {
		t.Error("e-ID was started before the person agreed to what would be shared")
	}
}

// The token in the /login/bind link names the binding only from the browser
// the callback handed it to. Sent on — mailed to a citizen who then proves
// their e-ID — it must name nothing, or their approval attaches the sender's
// Google account to their own.
func TestABindingTokenIsNothingWithoutItsBrowser(t *testing.T) {
	f := newBindFixture(t)
	token := bindingTokenFrom(t, f.signInWithGoogle(t))

	for name, cookie := range map[string]*http.Cookie{
		"no cookie at all":       nil,
		"another browser's half": {Name: bindingCookieName, Value: secrethash.Hex("some-other-token")},
	} {
		session := httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session?b="+token, nil)
		consent := httptest.NewRequest(http.MethodPost, "/api/v1/auth/identity-binding/consent", strings.NewReader(`{"binding":"`+token+`"}`))
		if cookie != nil {
			session.AddCookie(cookie)
			consent.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		f.server.HandleBindingSession(rec, session)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: the binding was described to a browser it was not handed to: %d %s", name, rec.Code, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		f.server.HandleBindingConsent(rec, consent)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: consent was taken from a browser the binding was not handed to: %d %s", name, rec.Code, rec.Body.String())
		}
	}

	// The browser that was handed it reads it as before.
	session := httptest.NewRequest(http.MethodGet, "/api/v1/auth/identity-binding/session?b="+token, nil)
	session.AddCookie(f.bindCookie(t))
	rec := httptest.NewRecorder()
	f.server.HandleBindingSession(rec, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("the browser the binding was handed to was refused: %d %s", rec.Code, rec.Body.String())
	}
	// And is asked to forget its half once the binding is spent.
	if rec := f.completeEID(t, token); rec.Code != http.StatusOK {
		t.Fatalf("the e-ID step failed with %d: %s", rec.Code, rec.Body.String())
	} else if cookies := rec.Result().Cookies(); !clearsCookie(cookies, bindingCookieName) {
		t.Errorf("a spent binding left its cookie on the browser: %+v", cookies)
	}
}

// clearsCookie reports whether the response tells the browser to drop name.
func clearsCookie(cookies []*http.Cookie, name string) bool {
	for _, cookie := range cookies {
		if cookie.Name == name && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

// textRP records the text of the push it is asked to send.
type textRP struct {
	coreeid.Client
	displayText *string
}

func (p textRP) Initiate(_ context.Context, _, displayText, _ string) (*coreeid.StartResult, error) {
	*p.displayText = displayText
	return &coreeid.StartResult{SessionID: fmt.Sprintf("bind-push-%d", time.Now().UnixNano()), VerificationCode: "1234"}, nil
}

func (p textRP) QRInitiate(_ context.Context, displayText, _, _ string) (*coreeid.StartResult, error) {
	*p.displayText = displayText
	return &coreeid.StartResult{SessionID: fmt.Sprintf("bind-qr-%d", time.Now().UnixNano()), VerificationCode: "1234"}, nil
}

// Whoever parked a binding can type any registration number, so the push the
// citizen receives must say it links an account — and whose — rather than
// read like the sign-in they might think they started.
func TestABindingPushNamesWhatItLinks(t *testing.T) {
	f := newBindFixture(t)
	token := bindingTokenFrom(t, f.signInWithGoogle(t))
	consent := f.bindRequest(t, "/api/v1/auth/identity-binding/consent", `{"binding":"`+token+`"}`)
	rec := httptest.NewRecorder()
	f.server.HandleBindingConsent(rec, consent)
	if rec.Code != http.StatusOK {
		t.Fatalf("consent returned %d: %s", rec.Code, rec.Body.String())
	}

	local, domain, _ := strings.Cut(f.google.email, "@")
	var text string
	f.server.eidSvc = eid.NewEIDServiceWith(textRP{displayText: &text}, coreeid.VerifyEnforce)
	// The push, and the QR code: a code drawn with the sign-in prompt asks
	// whoever scans it to approve something other than what they read.
	for name, body := range map[string]string{
		"push": `{"binding":"` + token + `","national_id":"АА90010111"}`,
		"qr":   `{"binding":"` + token + `"}`,
	} {
		text = ""
		rec = httptest.NewRecorder()
		f.server.HandleBindingEIDStart(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/eid/start", body))
		if rec.Code != http.StatusOK {
			t.Fatalf("the %s start returned %d: %s", name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(text, "бүртгэл холбох") || !strings.Contains(text, "***@"+domain) {
			t.Fatalf("the binding %s reads %q; it must name the action and the account", name, text)
		}
		if len(local) > 2 && strings.Contains(text, local) {
			t.Fatalf("the binding %s shows the whole address: %q", name, text)
		}
	}
}

// A linked identity that the sign-in path cannot see is worse than no link at
// all: the person is sent through e-ID again, every time, while their profile
// shows the provider as connected. This asks what happens when the membership
// the lookup joins against is not there.
func TestASignInFindsALinkedIdentityWithoutAMember(t *testing.T) {
	f := newBindFixture(t)

	// Link it the ordinary way first, then take the membership away — the
	// state somebody is in after being removed from a workspace, or
	// provisioned into none.
	token := bindingTokenFrom(t, f.signInWithGoogle(t))
	if rec := f.completeEID(t, token); rec.Code != http.StatusOK {
		t.Fatalf("the first sign-in failed with %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := f.pool.Exec(context.Background(),
		`DELETE FROM workspace.members WHERE user_id = $1`, f.userID); err != nil {
		t.Fatalf("remove the membership: %v", err)
	}

	// The identity is still there, and the profile still shows it.
	identities := f.server.LinkedIdentities(context.Background(), f.userID)
	if len(identities) != 2 {
		t.Fatalf("the profile lost an identity along with the membership: %+v", identities)
	}

	landing := f.signInWithGoogle(t)
	if strings.Contains(landing, "/login/bind") {
		t.Fatalf("a linked Google account was sent through e-ID again because the membership was missing: %s", landing)
	}
	// And it signs in. This used to land on `?error=no_organisation`: the link
	// was found, which was the bug this test was written for, and then the
	// sign-in was refused anyway because there was no workspace to open.
	// 00085 removed the second half by giving everybody a workspace of their
	// own, which is the answer this platform keeps.
	if strings.Contains(landing, "no_organisation") || strings.Contains(landing, "error=") {
		t.Errorf("landed at %q; belonging to no workspace is not a reason to refuse a sign-in", landing)
	}

	var kind string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT t.type FROM registry.workspaces t
		   JOIN workspace.members m ON m.workspace_id = t.id
		  WHERE m.user_id = $1`, f.userID).Scan(&kind); err != nil {
		t.Fatalf("find the workspace the sign-in opened: %v", err)
	}
	if kind != "personal" {
		t.Errorf("the sign-in opened a %q workspace, want the person's own", kind)
	}
}

// A binding opened on a phone under v3 links starts its QR session with the
// phone's return, so the CA issues the same-device link; under legacy links
// it starts without one, as it always has. A return that comes back with a
// verifier that is not the approval's binds nothing and spends nothing.
func TestABindingOnAPhoneReturnsThroughTheCallbackUnderV3Links(t *testing.T) {
	f := newBindFixture(t)
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.gerege.net")
	token := bindingTokenFrom(t, f.signInWithGoogle(t))
	rec := httptest.NewRecorder()
	f.server.HandleBindingConsent(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/consent", `{"binding":"`+token+`"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("consent returned %d: %s", rec.Code, rec.Body.String())
	}

	const phone = "https://nexus.gerege.net/auth/eid/callback?retPkg=com.android.chrome"
	for _, tc := range []struct {
		mode coreeid.DeviceLinkMode
		want string
	}{{coreeid.DeviceLinkLegacy, ""}, {coreeid.DeviceLinkV3, phone}} {
		sent := "unset"
		f.server.eidSvc = eid.NewEIDServiceWith(callbackRP{callback: &sent}, coreeid.VerifyEnforce).UseDeviceLinkMode(tc.mode)
		rec = httptest.NewRecorder()
		f.server.HandleBindingEIDStart(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/eid/start", `{"binding":"`+token+`","callbackUrl":"`+phone+`"}`))
		if rec.Code != http.StatusOK || sent != tc.want {
			t.Fatalf("%s: answered %d and sent callback %q, want %q: %s", tc.mode, rec.Code, sent, tc.want, rec.Body.String())
		}
	}

	f.server.eidSvc = eid.NewEIDServiceWith(challengeRP{userChallenge: "the-challenge-the-phone-signed"}, coreeid.VerifyEnforce)
	flows := newFakeFlows()
	f.server.flows = flows
	flowToken, _ := flows.Open(context.Background(), "s1")
	rec = httptest.NewRecorder()
	f.server.HandleBindingEIDPoll(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/eid/poll",
		`{"binding":"`+token+`","session_id":"s1","flow_token":"`+flowToken+`","user_challenge_verifier":"c29tZWJvZHktZWxzZXMtdmVyaWZpZXItZm9yLWFub3RoZXI"}`))
	if rec.Code != http.StatusForbidden || flows.spent["s1"] {
		t.Fatalf("a return with another approval's verifier answered %d (spent %v): %s", rec.Code, flows.spent["s1"], rec.Body.String())
	}
}

// A binding's e-ID session and a public sign-in's are different things, and
// neither poll finishes the other's: a sign-in started at /auth/eid/start
// links nothing when polled as a binding, and a binding's session signs
// nobody in at /auth/eid/poll. Both are refused before the CA is asked.
func TestABindingAndASignInDoNotFinishEachOthersSessions(t *testing.T) {
	f := newBindFixture(t)
	token := bindingTokenFrom(t, f.signInWithGoogle(t))

	rec := httptest.NewRecorder()
	f.server.HandleBindingConsent(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/consent", `{"binding":"`+token+`"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("consent returned %d: %s", rec.Code, rec.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
		FlowToken string `json:"flow_token"`
	}
	rec = httptest.NewRecorder()
	f.server.HandleBindingEIDStart(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/eid/start", `{"binding":"`+token+`"}`))
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.FlowToken == "" {
		t.Fatalf("the binding's e-ID step did not start: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	f.server.HandleEIDPoll(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/poll",
		strings.NewReader(`{"session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("the sign-in poll accepted a binding's session: %d %s", rec.Code, rec.Body.String())
	}
	// The binding screen still redraws its own QR code through /auth/eid/qr.
	rec = httptest.NewRecorder()
	f.server.HandleEIDQR(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/qr",
		strings.NewReader(`{"session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`)))
	if rec.Code == http.StatusForbidden {
		t.Errorf("the binding's own QR redraw was refused: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	f.server.HandleEIDStart(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/eid/start", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.FlowToken == "" {
		t.Fatalf("the sign-in did not start: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	f.server.HandleBindingEIDPoll(rec, f.bindRequest(t, "/api/v1/auth/identity-binding/eid/poll",
		`{"binding":"`+token+`","session_id":"`+started.SessionID+`","flow_token":"`+started.FlowToken+`"}`))
	if rec.Code != http.StatusForbidden {
		t.Errorf("the binding poll accepted a sign-in's session: %d %s", rec.Code, rec.Body.String())
	}
}
