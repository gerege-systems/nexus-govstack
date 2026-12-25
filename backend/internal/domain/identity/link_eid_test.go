/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Linking an e-ID from the profile, without a database: what the citizen's
 * phone is told, and which sessions the finish will look at.
 */

package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/identity/eid"
	eidflow "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid/flow"
	coreeid "github.com/govstack-mn/nexus-govstack/backend/internal/platform/eid/rp"
)

func TestTheLinkPromptNamesTheActionAndTheAccount(t *testing.T) {
	for _, tc := range []struct{ account, want string }{
		{"Батдорж Дорж", "e-ID холбох: Батдорж Дорж"},
		{"ba***@gmail.com", "e-ID холбох: ba***@gmail.com"},
		{"  ", "e-ID холбох"},
	} {
		if got := linkDisplayText(tc.account); got != tc.want {
			t.Errorf("linkDisplayText(%q) = %q, want %q", tc.account, got, tc.want)
		}
	}
}

// promptRP records the prompt of whichever start it is asked for.
type promptRP struct {
	coreeid.Client
	prompt *string
}

func (p promptRP) QRInitiate(_ context.Context, displayText, _, _ string) (*coreeid.StartResult, error) {
	*p.prompt = displayText
	return &coreeid.StartResult{SessionID: fmt.Sprintf("link-qr-%d", time.Now().UnixNano()), VerificationCode: "1234"}, nil
}

func (p promptRP) Initiate(_ context.Context, _, displayText, _ string) (*coreeid.StartResult, error) {
	*p.prompt = displayText
	return &coreeid.StartResult{SessionID: fmt.Sprintf("link-push-%d", time.Now().UnixNano()), VerificationCode: "1234"}, nil
}

// freshSignIn stands in for the session store: the caller has just signed in
// with a way in the account has. ways_in_db_test.go asks the real one.
type freshSignIn struct{}

func (freshSignIn) SignedInRecently(context.Context, string, time.Duration, []string) (bool, error) {
	return true, nil
}

func (freshSignIn) MayAddFactor(context.Context, string, string) (bool, error) { return true, nil }

func linkRequest(path, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	return r.WithContext(auth.WithUserContext(r.Context(), auth.UserClaims{UserID: "user-1"}))
}

// The QR code the profile draws — and the push it sends — say they link an
// account, not that they sign somebody in, and the flow they open is the
// link's own.
func TestALinkStartNamesTheActionAndOpensTheLinksFlow(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	var prompt string
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(promptRP{prompt: &prompt}, coreeid.VerifyEnforce), flows: flows, pushLocal: newPushLimiter(), signIns: freshSignIn{}}

	for name, body := range map[string]string{"qr": "", "push": `{"national_id":"АА90010111"}`} {
		prompt = ""
		w := httptest.NewRecorder()
		h.HandleLinkEIDStart(w, linkRequest("/api/v1/me/identities/eid/start", body))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: the link start answered %d: %s", name, w.Code, w.Body.String())
		}
		if !strings.HasPrefix(prompt, "e-ID холбох") {
			t.Errorf("%s: the citizen's phone reads %q; it must say what is being linked", name, prompt)
		}
		var opened bool
		for key := range flows.tokens {
			if strings.HasPrefix(key, "link:link-"+name+"-") {
				opened = true
			}
		}
		if !opened {
			t.Errorf("%s: the flow was not recorded under the link's key: %v", name, flows.tokens)
		}
		if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != eidflow.CookieName {
			t.Errorf("%s: the browser was not handed its flow cookie: %+v", name, cookies)
		}
	}
}

// A session begun by the public /auth/eid/start — the sign-in prompt on the
// screen — is not a link, whoever shows its token. The finish looks only
// under the link's key, so it never reaches the CA for one.
func TestTheLinkFinishRefusesASignInSession(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	asked := 0
	flows := newFakeFlows()
	h := &Handlers{eidSvc: eid.NewEIDServiceWith(countingRP{asked: &asked}, coreeid.VerifyEnforce), flows: flows, signIns: freshSignIn{}}
	signIn, _ := flows.Open(context.Background(), "s1")

	w := httptest.NewRecorder()
	h.HandleLinkEID(w, linkRequest("/api/v1/me/identities/eid", `{"session_id":"s1","flow_token":"`+signIn+`"}`))
	if w.Code != http.StatusForbidden || asked != 0 {
		t.Fatalf("a sign-in session was finished as a link: %d after %d CA calls: %s", w.Code, asked, w.Body.String())
	}

	link, _ := flows.Open(context.Background(), linkFlowKey("s1"))
	w = httptest.NewRecorder()
	h.HandleLinkEID(w, linkRequest("/api/v1/me/identities/eid", `{"session_id":"s1","flow_token":"`+link+`"}`))
	if w.Code != http.StatusOK || asked != 1 {
		t.Fatalf("the link's own session answered %d after %d CA calls: %s", w.Code, asked, w.Body.String())
	}
}
