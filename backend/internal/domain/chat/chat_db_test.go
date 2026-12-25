/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/chat"
	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// everything grants every permission: what is under test here is whose
// conversation it is, not who may ask the assistant.
type everything struct{}

func (everything) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return map[string]bool{"ai.read": true}, nil
}

// echo answers with what it was sent, a word at a time, and fails when told to.
type echo struct {
	asked []chat.Ask
	fail  bool
	// title is what the model would call the conversation; "" names nothing.
	title  string
	titled int
	// hold, when set, stops the answer after its first piece until closed.
	hold chan struct{}
}

func (e *echo) Title(_ context.Context, _, _ string) (string, error) {
	e.titled++
	return e.title, nil
}

var errDown = errors.New("the model is down")

func (e *echo) Answer(_ *http.Request, ask chat.Ask, progress func(chat.Progress)) (chat.Reply, error) {
	e.asked = append(e.asked, ask)
	if e.fail {
		return chat.Reply{}, errDown
	}
	text := "re: " + ask.Prompt
	if progress != nil {
		progress(chat.Progress{Tool: "search"})
		for i, word := range strings.SplitAfter(text, " ") {
			progress(chat.Progress{Text: word})
			if i == 0 && e.hold != nil {
				<-e.hold
			}
		}
	}
	reply := chat.Reply{Text: text, Tools: []string{"search"}, Model: ask.Model}
	if strings.Contains(ask.Prompt, "weather") {
		reply.Widgets = []chat.Widget{{Connector: "Weather", URI: "ui://weather/today", HTML: "<b>sun</b>"}}
	}
	return reply, nil
}

func (e *echo) Failure(_ context.Context, err error) (int, string, string) {
	if errors.Is(err, errDown) {
		return http.StatusBadGateway, "ai_unavailable", "the assistant is not answering"
	}
	return http.StatusInternalServerError, "unknown", "unknown"
}

type fixture struct {
	owner     *pgxpool.Pool
	router    chi.Router
	assistant *echo
	workspace string
	other     string
	author    string
	colleague string
}

// newFixture makes two workspaces, an author who is in both and a colleague in
// the first, and serves the handlers over the workspace role. The session is
// read from X-Test-User and X-Test-Workspace.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	owner := testutil.DB(t)
	app := testutil.AppPool(t)
	f := &fixture{owner: owner, assistant: &echo{}}
	tag := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	for _, w := range []*string{&f.workspace, &f.other} {
		if err := owner.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name, type) VALUES ($1, $1, 'team') RETURNING id::text`,
			"chat-"+uuid.NewString()[:8]+tag).Scan(w); err != nil {
			t.Fatal(err)
		}
	}
	for i, u := range []*string{&f.author, &f.colleague} {
		if err := owner.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Chat') RETURNING id::text`,
			"chat-"+tag+"-"+string(rune('a'+i))+"@example.mn").Scan(u); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id::text = ANY($1)`, []string{f.workspace, f.other})
		_, _ = owner.Exec(context.Background(), `DELETE FROM registry.users WHERE id::text = ANY($1)`, []string{f.author, f.colleague})
	})
	for _, m := range [][2]string{{f.workspace, f.author}, {f.other, f.author}, {f.workspace, f.colleague}} {
		if _, err := owner.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			workspace, user := r.Header.Get("X-Test-Workspace"), r.Header.Get("X-Test-User")
			ctx := nexus.WithWorkspaceID(nexus.WithUser(r.Context(), nexus.UserClaims{
				UserID: user, WorkspaceID: workspace, IsAdmin: r.Header.Get("X-Test-Admin") == "yes",
			}), workspace)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	chat.New(app, f.assistant, live(t)).Routes(r, everything{})
	f.router = r
	return f
}

// doAdmin is do as an administrator of the workspace.
func (f *fixture) doAdmin(t *testing.T, workspace, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, workspace, user, method, path, body, true)
}

func (f *fixture) do(t *testing.T, workspace, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, workspace, user, method, path, body, false)
}

func (f *fixture) send(t *testing.T, workspace, user, method, path, body string, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if admin {
		req.Header.Set("X-Test-Admin", "yes")
	}
	req.Header.Set("X-Test-Workspace", workspace)
	req.Header.Set("X-Test-User", user)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("answered %d, want %d: %s", rec.Code, want, rec.Body.String())
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

func code(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != status || body.Code != want {
		t.Fatalf("answered %d %q; want %d %q: %s", rec.Code, body.Code, status, want, rec.Body.String())
	}
}

type exchange struct {
	Question *chat.Message `json:"question"`
	Answer   chat.Message  `json:"answer"`
	Title    string        `json:"title"`
}

// A long conversation is sent without its oldest texts, but which tools its
// answers used is never forgotten.
func TestALongConversationRemembersItsTools(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	path := "/conversations/" + c.ID + "/messages"
	for range 22 {
		f.do(t, f.workspace, f.author, http.MethodPost, path, `{"text":"next"}`)
	}
	history := f.assistant.asked[len(f.assistant.asked)-1].History
	texts, tools := 0, 0
	for _, step := range history {
		if step.Text != "" {
			texts++
		}
		if slices.Contains(step.Tools, "search") {
			tools++
		}
	}
	if texts != 40 || tools != 21 {
		t.Errorf("the assistant was sent %d texts and the tools of %d answers; want the last 40 and all 21", texts, tools)
	}
}

// A conversation is kept as it is had: named after its first question, each
// answer following its question, and the assistant sent the path so far —
// from the database, never from the browser.
func TestAConversationIsKeptAsItIsHad(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	path := "/conversations/" + c.ID + "/messages"

	first := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, path, `{"text":"  What is   RLS?  "}`), http.StatusCreated)
	if first.Title != "What is RLS?" || first.Question.ParentID != nil || *first.Answer.ParentID != first.Question.ID {
		t.Fatalf("the first exchange is not kept as a root and its answer: %+v", first)
	}
	second := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, path, `{"text":"And FORCE?"}`), http.StatusCreated)
	if *second.Question.ParentID != first.Answer.ID {
		t.Fatal("a question without a parent should follow the newest message")
	}
	last := f.assistant.asked[len(f.assistant.asked)-1]
	if len(last.History) != 2 || last.History[0].Text != "What is   RLS?" || last.History[1].Role != "assistant" {
		t.Fatalf("the assistant was not sent the path so far: %+v", last.History)
	}

	if !slices.Equal(last.History[1].Tools, []string{"search"}) || last.History[0].Tools == nil || len(last.History[0].Tools) != 0 {
		t.Fatalf("the assistant was not told which tools the path used: %+v", last.History)
	}

	// Editing the first question is a branch beside it; the old one stays.
	edited := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, path, `{"text":"What is RLS, briefly?","parent_id":"`+chat.Root+`"}`), http.StatusCreated)
	if edited.Question.ParentID != nil {
		t.Fatal("an edited first question should start a tree of its own")
	}
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	if read.Title != "What is RLS?" || len(read.Messages) != 6 {
		t.Fatalf("the conversation reads %q with %d messages; want the first title and 6", read.Title, len(read.Messages))
	}

	// Another answer to the first question is a sibling of the first answer.
	again := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost,
		path+"/"+first.Question.ID+"/answers", ""), http.StatusCreated)
	if *again.Answer.ParentID != first.Question.ID || again.Question != nil {
		t.Fatalf("a regenerated answer should answer the same question: %+v", again)
	}
	code(t, f.do(t, f.workspace, f.author, http.MethodPost, path+"/"+first.Answer.ID+"/answers", ""),
		http.StatusConflict, chat.CodeNotAQuestion)

	list := decode[struct{ Conversations []chat.Conversation }](t,
		f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/search", `{"q":"FORCE"}`), http.StatusOK)
	if len(list.Conversations) != 1 || list.Conversations[0].ID != c.ID {
		t.Fatalf("searching what was said should find the conversation: %+v", list)
	}
	none := decode[struct{ Conversations []chat.Conversation }](t,
		f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/search", `{"q":"kubernetes"}`), http.StatusOK)
	if len(none.Conversations) != 0 {
		t.Fatal("a search for what was never said found a conversation")
	}
}

// A failed answer loses nothing: the question is kept and is answered later.
func TestAFailedAnswerKeepsTheQuestion(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"x"}`), http.StatusCreated)
	f.assistant.fail = true
	code(t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"hello"}`),
		http.StatusBadGateway, "ai_unavailable")
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	if len(read.Messages) != 1 || read.Messages[0].Role != "user" {
		t.Fatalf("the question should be kept on its own: %+v", read.Messages)
	}
	f.assistant.fail = false
	decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost,
		"/conversations/"+c.ID+"/messages/"+read.Messages[0].ID+"/answers", ""), http.StatusCreated)
}

// Nobody but the author, in the workspace it was started in, reaches a
// conversation: not a colleague, not the author in another workspace, not a
// support session, and not by naming a message of another conversation.
func TestAConversationIsOnlyItsAuthors(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"private"}`), http.StatusCreated)
	mine := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"secret"}`), http.StatusCreated)

	for _, who := range []struct{ name, workspace, user string }{
		{"a colleague", f.workspace, f.colleague},
		{"the author in another workspace", f.other, f.author},
	} {
		for _, req := range []struct{ method, path, body string }{
			{http.MethodGet, "/conversations/" + c.ID, ""},
			{http.MethodPatch, "/conversations/" + c.ID, `{"title":"mine"}`},
			{http.MethodDelete, "/conversations/" + c.ID, ""},
			{http.MethodPost, "/conversations/" + c.ID + "/messages", `{"text":"hi"}`},
			{http.MethodPost, "/conversations/" + c.ID + "/messages/" + mine.Question.ID + "/answers", ""},
		} {
			code(t, f.do(t, who.workspace, who.user, req.method, req.path, req.body), http.StatusNotFound, chat.CodeNotFound)
		}
		list := decode[struct{ Conversations []chat.Conversation }](t,
			f.do(t, who.workspace, who.user, http.MethodGet, "/conversations", ""), http.StatusOK)
		if len(list.Conversations) != 0 {
			t.Errorf("%s lists somebody's conversation", who.name)
		}
	}

	// A message of another conversation cannot be followed.
	theirs := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	code(t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+theirs.ID+"/messages",
		`{"text":"x","parent_id":"`+mine.Answer.ID+`"}`), http.StatusNotFound, chat.CodeNoParent)

	// Leaving the workspace takes the conversations there with the membership.
	if _, err := f.owner.Exec(context.Background(),
		`DELETE FROM workspace.members WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, f.workspace, f.author); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.owner.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.messages WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, f.workspace, f.author).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d messages outlived the membership (%v)", left, err)
	}
}

// Renaming, pinning and deleting are the author's.
func TestAConversationIsArrangedByItsAuthor(t *testing.T) {
	f := newFixture(t)
	a := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"a"}`), http.StatusCreated)
	b := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"b"}`), http.StatusCreated)
	pinned := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPatch, "/conversations/"+a.ID,
		`{"title":"  renamed\n title ","pinned":true}`), http.StatusOK)
	if pinned.Title != "renamed title" || !pinned.Pinned {
		t.Fatalf("the change was not kept as asked: %+v", pinned)
	}
	list := decode[struct{ Conversations []chat.Conversation }](t,
		f.do(t, f.workspace, f.author, http.MethodGet, "/conversations", ""), http.StatusOK)
	if len(list.Conversations) != 2 || list.Conversations[0].ID != a.ID {
		t.Fatalf("a pinned conversation should come first: %+v", list.Conversations)
	}
	code(t, f.do(t, f.workspace, f.author, http.MethodPatch, "/conversations/"+a.ID, `{}`), http.StatusBadRequest, chat.CodeInvalid)
	if rec := f.do(t, f.workspace, f.author, http.MethodDelete, "/conversations/"+b.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("deleting answered %d", rec.Code)
	}
	code(t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+b.ID, ""), http.StatusNotFound, chat.CodeNotFound)
	code(t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/not-an-id", ""), http.StatusNotFound, chat.CodeNotFound)
}

// event is one Server-Sent Event as the client reads it.
type event struct{ name, data string }

func events(body string) []event {
	var out []event
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		var e event
		for _, line := range strings.Split(block, "\n") {
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				e.name = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok {
				e.data = v
			}
		}
		out = append(out, e)
	}
	return out
}

func (f *fixture) stream(t *testing.T, ctx context.Context, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-Test-Workspace", f.workspace)
	req.Header.Set("X-Test-User", f.author)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// Streamed, the answer arrives as it is written, then as kept; a failure is
// said in the stream with the assistant's code and loses the question no more
// than a JSON answer would.
func TestAnAnswerIsSaidAsItIsWritten(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	path := "/conversations/" + c.ID + "/messages"

	rec := f.stream(t, context.Background(), path, `{"text":"one two"}`)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("answered %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var names, said []string
	var kept exchange
	for _, e := range events(rec.Body.String()) {
		names = append(names, e.name)
		switch e.name {
		case "delta":
			var d struct{ Text string }
			_ = json.Unmarshal([]byte(e.data), &d)
			said = append(said, d.Text)
		case "answer":
			_ = json.Unmarshal([]byte(e.data), &kept)
		}
	}
	if strings.Join(names, ",") != "question,tool,delta,delta,delta,answer" {
		t.Fatalf("the stream said %v", names)
	}
	if strings.Join(said, "") != "re: one two" || kept.Answer.Content != "re: one two" || kept.Title != "one two" {
		t.Fatalf("said %q, kept %+v", said, kept)
	}

	f.assistant.fail = true
	failed := events(f.stream(t, context.Background(), path, `{"text":"three"}`).Body.String())
	if last := failed[len(failed)-1]; last.name != "error" || !strings.Contains(last.data, `"ai_unavailable"`) {
		t.Fatalf("a failure should end the stream with its code: %+v", failed)
	}
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	if n := len(read.Messages); n != 3 || read.Messages[2].Content != "three" {
		t.Fatalf("the failed question should be kept on its own: %d messages", n)
	}
}

// The answer is kept when the person has gone before it was written: it is
// there when they come back.
func TestAnAnswerIsKeptWhenThePersonHasGone(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	f.stream(t, gone, "/conversations/"+c.ID+"/messages", `{"text":"still there?"}`)
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	if len(read.Messages) != 2 || read.Messages[1].Content != "re: still there?" {
		t.Fatalf("the answer was not kept for the person's return: %+v", read.Messages)
	}
}

// An answer can be rated by its asker, changed and taken back; a question, a
// colleague, or the same person in another workspace cannot rate it.
func TestAnAnswerIsRatedByWhoeverAskedIt(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	ex := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"hi"}`), http.StatusCreated)
	path := "/conversations/" + c.ID + "/messages/" + ex.Answer.ID + "/feedback"
	rating := func() int {
		t.Helper()
		read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
		for _, m := range read.Messages {
			if m.ID == ex.Answer.ID {
				return m.Rating
			}
		}
		t.Fatal("the answer is gone")
		return 0
	}

	if rec := f.do(t, f.workspace, f.author, http.MethodPut, path, `{"rating":-1,"note":"wrong date"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("rating answered %d %s", rec.Code, rec.Body.String())
	}
	if got := rating(); got != -1 {
		t.Fatalf("rating = %d, want -1", got)
	}
	f.do(t, f.workspace, f.author, http.MethodPut, path, `{"rating":1}`)
	if got := rating(); got != 1 {
		t.Fatalf("a changed rating = %d, want 1", got)
	}
	f.do(t, f.workspace, f.author, http.MethodPut, path, `{"rating":0}`)
	if got := rating(); got != 0 {
		t.Fatalf("a taken-back rating = %d, want 0", got)
	}

	code(t, f.do(t, f.workspace, f.author, http.MethodPut, path, `{"rating":5}`), http.StatusBadRequest, chat.CodeInvalid)
	code(t, f.do(t, f.workspace, f.author, http.MethodPut,
		"/conversations/"+c.ID+"/messages/"+ex.Question.ID+"/feedback", `{"rating":1}`), http.StatusNotFound, chat.CodeNoParent)
	code(t, f.do(t, f.workspace, f.colleague, http.MethodPut, path, `{"rating":1}`), http.StatusNotFound, chat.CodeNoParent)
	code(t, f.do(t, f.other, f.author, http.MethodPut, path, `{"rating":1}`), http.StatusNotFound, chat.CodeNoParent)
}

// A new conversation takes the title the model writes after its first answer,
// cleaned of quotes; later questions, and a title the person chose, keep theirs.
func TestANewConversationIsNamedByTheModel(t *testing.T) {
	f := newFixture(t)
	f.assistant.title = "«Мэндчилгээ ба танилцах»."
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	first := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"сайн уу, би Бат"}`), http.StatusCreated)
	if first.Title != "Мэндчилгээ ба танилцах" {
		t.Fatalf("title = %q", first.Title)
	}
	f.assistant.title = "Something else"
	next := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages",
		`{"text":"дараагийнх","parent_id":"`+first.Answer.ID+`"}`), http.StatusCreated)
	if next.Title != "Мэндчилгээ ба танилцах" || f.assistant.titled != 1 {
		t.Fatalf("a later question renamed it to %q (asked %d times)", next.Title, f.assistant.titled)
	}

	chosen := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"Миний нэр"}`), http.StatusCreated)
	kept := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+chosen.ID+"/messages", `{"text":"x"}`), http.StatusCreated)
	if kept.Title != "Миний нэр" {
		t.Fatalf("a chosen title became %q", kept.Title)
	}
}

// The model a person picks is asked, and is kept with what it answered; an
// answer asked again can be asked of another.
func TestAnAnswerKeepsWhichModelWroteIt(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	ex := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages",
		`{"text":"hi","model":"openai:gpt-4o-mini"}`), http.StatusCreated)
	if ex.Answer.Model != "openai:gpt-4o-mini" {
		t.Fatalf("answer model = %q", ex.Answer.Model)
	}
	again := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost,
		"/conversations/"+c.ID+"/messages/"+ex.Question.ID+"/answers?model=anthropic:claude-sonnet-5-5", ""), http.StatusCreated)
	if again.Answer.Model != "anthropic:claude-sonnet-5-5" {
		t.Fatalf("regenerated model = %q", again.Answer.Model)
	}
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	models := map[string]string{}
	for _, m := range read.Messages {
		models[m.ID] = m.Model
	}
	if models[ex.Answer.ID] != "openai:gpt-4o-mini" || models[again.Answer.ID] != "anthropic:claude-sonnet-5-5" || models[ex.Question.ID] != "" {
		t.Fatalf("kept models: %v", models)
	}
}

// A member's instructions are theirs, in the one workspace: a colleague and the
// same person elsewhere read none, and an empty write removes them.
func TestInstructionsAreTheMembersOwn(t *testing.T) {
	f := newFixture(t)
	read := func(workspace, user string) string {
		t.Helper()
		return decode[chat.Instructions](t, f.do(t, workspace, user, http.MethodGet, "/me/instructions", ""), http.StatusOK).Content
	}
	if got := read(f.workspace, f.author); got != "" {
		t.Fatalf("instructions before any = %q", got)
	}
	decode[chat.Instructions](t, f.do(t, f.workspace, f.author, http.MethodPut, "/me/instructions", `{"content":"  I am an accountant. Answer briefly.  "}`), http.StatusOK)
	if got := read(f.workspace, f.author); got != "I am an accountant. Answer briefly." {
		t.Fatalf("instructions = %q", got)
	}
	if read(f.workspace, f.colleague) != "" || read(f.other, f.author) != "" {
		t.Fatal("instructions leaked to a colleague or another workspace")
	}
	code(t, f.do(t, f.workspace, f.author, http.MethodPut, "/me/instructions",
		`{"content":"`+strings.Repeat("ө", chat.MaxInstructions+1)+`"}`), http.StatusBadRequest, chat.CodeInvalid)
	decode[chat.Instructions](t, f.do(t, f.workspace, f.author, http.MethodPut, "/me/instructions", `{"content":""}`), http.StatusOK)
	if got := read(f.workspace, f.author); got != "" {
		t.Fatalf("removed instructions = %q", got)
	}
}

// A workspace's instructions are set by its administrators, read by its
// members, and stay that workspace's: they never become the shared prompt.
func TestWorkspaceInstructionsAreSetByItsAdministrators(t *testing.T) {
	f := newFixture(t)
	path := "/workspace/instructions"
	code(t, f.do(t, f.workspace, f.colleague, http.MethodPut, path, `{"content":"x"}`), http.StatusForbidden, chat.CodeNotAdmin)
	set := f.doAdmin(t, f.workspace, f.author, http.MethodPut, path, `{"content":"We sell tractors."}`)
	if set.Code != http.StatusOK {
		t.Fatalf("an administrator was answered %d %s", set.Code, set.Body.String())
	}
	if got := decode[chat.Instructions](t, f.do(t, f.workspace, f.colleague, http.MethodGet, path, ""), http.StatusOK).Content; got != "We sell tractors." {
		t.Fatalf("a member reads %q", got)
	}
	if got := decode[chat.Instructions](t, f.do(t, f.other, f.author, http.MethodGet, path, ""), http.StatusOK).Content; got != "" {
		t.Fatalf("another workspace reads %q", got)
	}
	var shared int
	if err := f.owner.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.ai_prompts WHERE workspace_id IS NULL AND prompt_key = $1`, chat.WorkspacePromptKey).Scan(&shared); err != nil || shared != 0 {
		t.Fatalf("%d shared rows (%v)", shared, err)
	}
	f.doAdmin(t, f.workspace, f.author, http.MethodPut, path, `{"content":""}`)
	if got := decode[chat.Instructions](t, f.do(t, f.workspace, f.colleague, http.MethodGet, path, ""), http.StatusOK).Content; got != "" {
		t.Fatalf("removed instructions read %q", got)
	}
}

// A question carries pictures and documents: the assistant reads a document's
// text and is shown a picture, now and when the question is asked again; a
// follow-up still reads the document; the files are their owner's alone.
func TestAQuestionCarriesFiles(t *testing.T) {
	f := newFixture(t)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	upload := func(name, mime string, data []byte) string {
		return `{"name":"` + name + `","mime":"` + mime + `","data":"` + base64.StdEncoding.EncodeToString(data) + `"}`
	}
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	ex := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages",
		`{"text":"what is in these?","files":[`+upload("plan.md", "", []byte("# Plan\nSell 40 tractors"))+`,`+upload("cat.png", "image/png", png)+`]}`), http.StatusCreated)
	asked := f.assistant.asked[len(f.assistant.asked)-1]
	if !strings.Contains(asked.Prompt, "Sell 40 tractors") || !strings.Contains(asked.Prompt, `<file name="plan.md">`) || len(asked.Pictures) != 1 || asked.Pictures[0].Mime != "image/png" {
		t.Fatalf("asked %q with %d pictures", asked.Prompt, len(asked.Pictures))
	}
	if len(ex.Question.Files) != 2 || ex.Question.Content != "what is in these?" || ex.Title != "what is in these?" {
		t.Fatalf("kept question %+v", ex.Question)
	}

	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	var picture chat.Attachment
	for _, m := range read.Messages {
		for _, a := range m.Files {
			if a.Mime == "image/png" {
				picture = a
			}
		}
	}
	got := f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID+"/files/"+picture.ID, "")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), png) || got.Header().Get("Content-Type") != "image/png" ||
		!strings.Contains(got.Header().Get("Content-Security-Policy"), "sandbox") || !strings.HasPrefix(got.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("file answered %d %v", got.Code, got.Header())
	}
	code(t, f.do(t, f.workspace, f.colleague, http.MethodGet, "/conversations/"+c.ID+"/files/"+picture.ID, ""), http.StatusNotFound, chat.CodeNoFile)
	code(t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID+"/files/"+uuid.NewString(), ""), http.StatusNotFound, chat.CodeNoFile)

	f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"how many?"}`)
	followUp := f.assistant.asked[len(f.assistant.asked)-1]
	if len(followUp.History) == 0 || !strings.Contains(followUp.History[0].Text, "Sell 40 tractors") || len(followUp.Pictures) != 0 {
		t.Fatalf("a follow-up lost the document: %+v", followUp.History)
	}
	decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages/"+ex.Question.ID+"/answers", ""), http.StatusCreated)
	again := f.assistant.asked[len(f.assistant.asked)-1]
	if !strings.Contains(again.Prompt, "Sell 40 tractors") || len(again.Pictures) != 1 {
		t.Fatalf("asked again without its files: %q, %d pictures", again.Prompt, len(again.Pictures))
	}

	for name, files := range map[string]string{
		"a program":           upload("run.exe", "application/octet-stream", []byte("MZ")),
		"a picture that lies": upload("cat.png", "image/png", []byte("not a picture")),
		"a document not text": upload("a.txt", "text/plain", []byte{0xff, 0xfe, 0x00}),
		"a document with NUL": upload("a.txt", "text/plain", []byte("valid\x00utf-8")),
		"too many":            strings.Repeat(upload("a.txt", "text/plain", []byte("a"))+",", chat.MaxFiles) + upload("a.txt", "text/plain", []byte("a")),
	} {
		rec := f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"x","files":[`+files+`]}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), chat.CodeBadFile) {
			t.Errorf("%s: answered %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// An archived conversation leaves the list for the archive; a temporary one is
// never listed, closes when it expires, and the sweep deletes it.
func TestArchivedAndTemporaryConversations(t *testing.T) {
	f := newFixture(t)
	list := func(query string) []string {
		t.Helper()
		got := decode[struct{ Conversations []chat.Conversation }](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations"+query, ""), http.StatusOK)
		var ids []string
		for _, c := range got.Conversations {
			ids = append(ids, c.ID)
		}
		return ids
	}
	kept := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"kept"}`), http.StatusCreated)
	old := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"old"}`), http.StatusCreated)
	archived := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPatch, "/conversations/"+old.ID, `{"archived":true}`), http.StatusOK)
	if !archived.Archived || !slices.Contains(list(""), kept.ID) || slices.Contains(list(""), old.ID) || !slices.Equal(list("?archived=true"), []string{old.ID}) {
		t.Fatalf("archived %v; list %v; archive %v", archived.Archived, list(""), list("?archived=true"))
	}
	decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPatch, "/conversations/"+old.ID, `{"archived":false}`), http.StatusOK)
	if !slices.Contains(list(""), old.ID) {
		t.Fatal("an unarchived conversation is not listed")
	}

	temp := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"temporary":true}`), http.StatusCreated)
	if temp.ExpiresAt == nil || time.Until(*temp.ExpiresAt) < chat.TemporaryFor-time.Minute || slices.Contains(list(""), temp.ID) {
		t.Fatalf("temporary %+v listed in %v", temp, list(""))
	}
	decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+temp.ID+"/messages", `{"text":"hi"}`), http.StatusCreated)
	if _, err := f.owner.Exec(context.Background(), `UPDATE workspace.conversations SET expires_at = now() - interval '1 minute' WHERE id = $1::uuid`, temp.ID); err != nil {
		t.Fatal(err)
	}
	code(t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+temp.ID, ""), http.StatusNotFound, chat.CodeNotFound)
	code(t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+temp.ID+"/messages", `{"text":"again"}`), http.StatusNotFound, chat.CodeNotFound)
	if gone, err := chat.Sweep(context.Background(), testutil.AppPool(t)); err != nil || gone < 1 {
		t.Fatalf("swept %d (%v)", gone, err)
	}
	var left int
	if err := f.owner.QueryRow(context.Background(), `SELECT count(*) FROM workspace.messages WHERE conversation_id = $1::uuid`, temp.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d messages outlived the sweep (%v)", left, err)
	}
}

// A share is a snapshot of one branch, opened by any signed-in person with the
// link, made and revoked by the author alone; only its hash is kept.
func TestASharedConversationIsASnapshot(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", `{"title":"Plan"}`), http.StatusCreated)
	ex := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"hello"}`), http.StatusCreated)
	share := "/conversations/" + c.ID + "/share"
	code(t, f.do(t, f.workspace, f.colleague, http.MethodPost, share, `{"message_id":"`+ex.Answer.ID+`"}`), http.StatusNotFound, chat.CodeNotFound)
	made := decode[struct{ Token, Path string }](t, f.do(t, f.workspace, f.author, http.MethodPost, share, `{"message_id":"`+ex.Answer.ID+`"}`), http.StatusCreated)
	if made.Path != "/s#"+made.Token || len(made.Token) < 40 {
		t.Fatalf("share %+v", made)
	}
	var stored int
	if err := f.owner.QueryRow(context.Background(), `SELECT count(*) FROM workspace.conversation_shares WHERE token_hash = $1`, made.Token).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("the token itself is stored (%d, %v)", stored, err)
	}
	f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"after the share"}`)

	for _, who := range []struct{ workspace, user string }{{f.workspace, f.colleague}, {f.other, f.author}} {
		got := decode[chat.Shared](t, f.do(t, who.workspace, who.user, http.MethodPost, "/shares/open", `{"token":"`+made.Token+`"}`), http.StatusOK)
		if got.Title != "Plan" || len(got.Messages) != 2 || got.Messages[0].Text != "hello" || got.Messages[1].Role != "assistant" {
			t.Fatalf("shared %+v", got)
		}
	}
	state := decode[struct{ Shared bool }](t, f.do(t, f.workspace, f.author, http.MethodGet, share, ""), http.StatusOK)
	if !state.Shared {
		t.Fatal("the share is not reported")
	}
	if rec := f.do(t, f.workspace, f.author, http.MethodDelete, share, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke answered %d", rec.Code)
	}
	code(t, f.do(t, f.workspace, f.colleague, http.MethodPost, "/shares/open", `{"token":"`+made.Token+`"}`), http.StatusNotFound, chat.CodeNoShare)
	code(t, f.do(t, f.workspace, f.colleague, http.MethodPost, "/shares/open", `{"token":"short"}`), http.StatusNotFound, chat.CodeNoShare)
}

// A connector's interface is kept with the answer it came with and read
// back with the conversation, by its owner only.
func TestAnAnswersWidgetsAreKept(t *testing.T) {
	f := newFixture(t)
	c := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations", ""), http.StatusCreated)
	sent := decode[exchange](t, f.do(t, f.workspace, f.author, http.MethodPost, "/conversations/"+c.ID+"/messages", `{"text":"weather today"}`), http.StatusCreated)
	want := []chat.Widget{{Connector: "Weather", URI: "ui://weather/today", HTML: "<b>sun</b>"}}
	if !slices.Equal(sent.Answer.Widgets, want) || len(sent.Question.Widgets) != 0 {
		t.Fatalf("sent: %+v / %+v", sent.Answer.Widgets, sent.Question.Widgets)
	}
	read := decode[chat.Conversation](t, f.do(t, f.workspace, f.author, http.MethodGet, "/conversations/"+c.ID, ""), http.StatusOK)
	if len(read.Messages) != 2 || !slices.Equal(read.Messages[1].Widgets, want) || read.Messages[0].Widgets != nil {
		t.Fatalf("read: %+v", read.Messages)
	}
}
