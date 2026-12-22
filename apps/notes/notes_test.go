package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// people answers for two people in one workspace: the launch token for the
// tab, an access token for the tools, and nothing for anything else.
type people struct{}

var (
	workspace = uuid.NewString()
	ann, bat  = uuid.NewString(), uuid.NewString()
)

func (people) Verify(_ context.Context, token string) (appsdk.Caller, error) {
	switch token {
	case "launch-ann":
		return appsdk.Caller{UserID: ann, WorkspaceID: workspace}, nil
	case "launch-bat":
		return appsdk.Caller{UserID: bat, WorkspaceID: workspace}, nil
	}
	return appsdk.Caller{}, errors.New("no")
}

func (people) Introspect(_ context.Context, token string) (appsdk.Caller, error) {
	if token == "gat-ann" {
		return appsdk.Caller{UserID: ann, WorkspaceID: workspace}, nil
	}
	return appsdk.Caller{}, appsdk.ErrInactive
}

func testStore(t *testing.T) store {
	t.Helper()
	dsn := os.Getenv("NOTES_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("NOTES_TEST_DATABASE_URL is not set")
	}
	db, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	sub, _ := fs.Sub(migrations, "migrations")
	if err := appsdk.Migrate(context.Background(), db, sub); err != nil {
		t.Fatal(err)
	}
	return store{db}
}

func do(t *testing.T, h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// A person's notes are theirs: the tab writes and reads them with its launch
// token, another person in the same workspace sees none and cannot delete
// them, and nobody gets in without a token the platform vouches for.
func TestNotesAreTheirAuthorsOwn(t *testing.T) {
	h := handler(testStore(t), people{}, "https://nexus.example.mn")
	if rec := do(t, h, "GET", "/api/notes", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a token: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/api/notes", "forged", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("with a forged token: %d", rec.Code)
	}
	rec := do(t, h, "POST", "/api/notes", "launch-ann", `{"body":"  Хурлын өрөө 3 давхарт  "}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	var note Note
	_ = json.Unmarshal(rec.Body.Bytes(), &note)
	if note.Body != "Хурлын өрөө 3 давхарт" {
		t.Errorf("stored %q", note.Body)
	}
	if rec := do(t, h, "POST", "/api/notes", "launch-ann", `{"body":"   "}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty note: %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/api/notes", "launch-bat", ""); strings.Contains(rec.Body.String(), note.ID) {
		t.Error("another person read the note")
	}
	if rec := do(t, h, "DELETE", "/api/notes/"+note.ID, "launch-bat", ""); rec.Code != http.StatusNotFound {
		t.Errorf("another person's delete: %d", rec.Code)
	}
	if rec := do(t, h, "DELETE", "/api/notes/"+note.ID, "launch-ann", ""); rec.Code != http.StatusNoContent {
		t.Errorf("the author's delete: %d", rec.Code)
	}
}

// The assistant reaches the notes only with an access token the platform says
// is this app's: a launch token, or anything else, is refused before MCP starts.
func TestTheAssistantUsesTheToolsInThePersonsName(t *testing.T) {
	h := handler(testStore(t), people{}, "https://nexus.example.mn")
	rpc := func(token, body string) *httptest.ResponseRecorder { return do(t, h, "POST", "/mcp", token, body) }
	if rec := rpc("launch-ann", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a launch token at the tools: %d", rec.Code)
	}
	if rec := rpc("gat-ann", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(rec.Body.String(), "list_notes") {
		t.Fatalf("tools: %s", rec.Body)
	}
	rec := rpc("gat-ann", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"add_note","arguments":{"body":"Даваа гаригт тайлан"}}}`)
	if !strings.Contains(rec.Body.String(), "Saved the note") {
		t.Fatalf("add_note: %s", rec.Body)
	}
	rec = rpc("gat-ann", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_notes","arguments":{}}}`)
	if !strings.Contains(rec.Body.String(), "Даваа гаригт тайлан") {
		t.Fatalf("list_notes: %s", rec.Body)
	}
	if rec := rpc("gat-ann", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); rec.Code != http.StatusAccepted {
		t.Errorf("a notification: %d", rec.Code)
	}
}

// Only the platform's shell may frame the app, and the page is told which
// host to believe.
func TestOnlyThePlatformFramesTheApp(t *testing.T) {
	h := handler(store{}, people{}, "https://nexus.example.mn/")
	rec := do(t, h, "GET", "/config.json", "", "")
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors https://nexus.example.mn;") {
		t.Errorf("frame-ancestors: %q", csp)
	}
	if !strings.Contains(rec.Body.String(), `"host":"https://nexus.example.mn"`) {
		t.Errorf("config: %s", rec.Body)
	}
}
