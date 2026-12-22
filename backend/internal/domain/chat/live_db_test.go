/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/chat"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
)

// live is the recording the fixture's handlers use: Redis when the tests
// have one, else none.
func live(t *testing.T) chat.Live {
	t.Helper()
	client := cache.Dial(os.Getenv("TEST_REDIS_URL"))
	if client == nil || client.Ping(context.Background()).Err() != nil {
		return nil
	}
	t.Cleanup(func() { _ = client.Close() })
	return chat.NewLive(client)
}

// An answer being written is played to whoever opens the conversation — from
// its start, then as it is written, to its end — and to nobody else.
func TestAnAnswerBeingWrittenCanBePickedUp(t *testing.T) {
	if os.Getenv("TEST_REDIS_URL") == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	livePath := "/conversations/" + c.ID + "/live"
	if rec := f.do(t, f.workspace, f.author, http.MethodGet, livePath, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("nothing being written answered %d", rec.Code)
	}

	hold := make(chan struct{})
	f.assistant.hold = hold
	asked := make(chan struct{})
	go func() {
		defer close(asked)
		f.stream(t, context.Background(), "/conversations/"+c.ID+"/messages", `{"text":"one two"}`)
	}()

	server := httptest.NewServer(f.router)
	defer server.Close()
	get := func(user string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, server.URL+livePath, nil)
		req.Header.Set("X-Test-Workspace", f.workspace)
		req.Header.Set("X-Test-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// The recording starts once the question is kept.
	var res *http.Response
	for deadline := time.Now().Add(5 * time.Second); ; {
		res = get(f.author)
		if res.StatusCode == http.StatusOK {
			break
		}
		res.Body.Close()
		if time.Now().After(deadline) {
			t.Fatalf("the answer being written was never offered: %d", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer res.Body.Close()
	other := get(f.colleague)
	defer other.Body.Close()
	if other.StatusCode != http.StatusNotFound {
		t.Errorf("a colleague following it got %d", other.StatusCode)
	}

	lines := bufio.NewScanner(res.Body)
	var seen []string
	next := func() string {
		for lines.Scan() {
			if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				return name
			}
		}
		return ""
	}
	// Mid-answer: what was written so far.
	seen = append(seen, next(), next())
	close(hold)
	for e := next(); e != ""; e = next() {
		seen = append(seen, e)
	}
	<-asked
	if got := strings.Join(seen, ","); got != "tool,delta,delta,delta,answer" {
		t.Errorf("played %s", got)
	}
}
