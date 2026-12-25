/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/netguard"
	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/appsdk"
	"github.com/jackc/pgx/v5"
)

const document = `{"openapi": "3.1.0", "info": {"title": "Test", "version": "1"},
	"paths": {"/things": {"get": {}}}, "components": {"schemas": {"Thing": {}}}}`

// staff answers for an administrator of the block's workspace, a member of it
// and an administrator of another.
type staff struct{}

func (staff) Verify(_ context.Context, token string) (appsdk.Caller, error) {
	switch token {
	case "admin":
		return appsdk.Caller{UserID: "u1", WorkspaceID: "w1", Roles: []string{"admin"}}, nil
	case "member":
		return appsdk.Caller{UserID: "u2", WorkspaceID: "w1"}, nil
	case "stranger":
		return appsdk.Caller{UserID: "u3", WorkspaceID: "w2", Roles: []string{"admin"}}, nil
	}
	return appsdk.Caller{}, errors.New("no")
}

// testBlock is a block in a schema of its own.
func testBlock(t *testing.T) *Block {
	t.Helper()
	t.Setenv("DATABASE_URL", testutil.OwnSchema(t))
	t.Setenv(EnvSecret, strings.Repeat("s", 32))
	t.Setenv(EnvClientID, "app_test")
	t.Setenv(EnvWorkspace, "w1")
	t.Setenv(appsdk.EnvIssuer, "https://nexus.example.mn")
	b, err := New(context.Background(), Options{ID: "mn.gerege.test", Permissions: []string{"read"}, Events: []string{"thing.made"},
		OpenAPI: []byte(document), Web: fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html>")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	b.people = staff{}
	b.Router.Get("/things", b.For("read", func(w http.ResponseWriter, _ *http.Request, c Client) {
		Answer(w, http.StatusOK, map[string]string{"client": c.Name})
	}))
	return b
}

func call(b *Block, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	b.Router.ServeHTTP(rec, req)
	return rec
}

func want(t *testing.T, rec *httptest.ResponseRecorder, status int) *httptest.ResponseRecorder {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("answered %d %s, want %d", rec.Code, rec.Body, status)
	}
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return v
}

func keyFor(t *testing.T, b *Block, permissions ...string) (Client, string) {
	t.Helper()
	c, key, err := b.AddKey(context.Background(), "test", "A system", permissions...)
	if err != nil {
		t.Fatal(err)
	}
	return c, key
}

func TestAKeyOpensOnlyWhatItWasMadeFor(t *testing.T) {
	b := testBlock(t)
	want(t, call(b, "GET", "/things", "", ""), 401)
	want(t, call(b, "GET", "/things", "blk_made-up", ""), 401)
	_, hooks := keyFor(t, b, PermWebhooks)
	want(t, call(b, "GET", "/things", hooks, ""), 403)
	c, reader := keyFor(t, b, "read")
	want(t, call(b, "GET", "/things", reader, ""), 200)

	rec := want(t, call(b, "DELETE", "/things", reader, ""), 405)
	if rec.Header().Get("Allow") != "GET" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("405 with Allow %q and %q", rec.Header().Get("Allow"), rec.Header().Get("Content-Type"))
	}

	if found, err := b.revokeClient(context.Background(), "test", c.ID, ""); err != nil || !found {
		t.Fatalf("revoke: %v %v", found, err)
	}
	want(t, call(b, "GET", "/things", reader, ""), 401)
	if _, _, err := b.AddKey(context.Background(), "test", "x", "everything"); err == nil {
		t.Error("a permission the block does not have was given")
	}
}

func TestAKeyHasARateLimit(t *testing.T) {
	b := testBlock(t)
	b.perMinute = 12 // two at once
	_, key := keyFor(t, b, "read")
	want(t, call(b, "GET", "/things", key, ""), 200)
	want(t, call(b, "GET", "/things", key, ""), 200)
	if rec := want(t, call(b, "GET", "/things", key, ""), 429); rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	_, other := keyFor(t, b, "read")
	want(t, call(b, "GET", "/things", other, ""), 200)
}

func TestOnlyTheBlocksOwnAdministratorsManageIt(t *testing.T) {
	b := testBlock(t)
	want(t, call(b, "GET", "/admin/keys", "", ""), 401)
	want(t, call(b, "GET", "/admin/keys", "member", ""), 403)
	want(t, call(b, "GET", "/admin/keys", "stranger", ""), 403)

	made := decode[struct{ ID, Key string }](t, want(t, call(b, "POST", "/admin/keys", "admin", `{"name":"Tax","permissions":["read"]}`), 201))
	want(t, call(b, "GET", "/things", made.Key, ""), 200)
	if rec := want(t, call(b, "GET", "/admin/keys", "admin", ""), 200); strings.Contains(rec.Body.String(), made.Key) {
		t.Error("the key can be read again")
	}
	want(t, call(b, "POST", "/admin/keys", "admin", `{"name":"","permissions":["read"]}`), 400)
	want(t, call(b, "DELETE", "/admin/keys/"+made.ID, "admin", ""), 204)
	want(t, call(b, "DELETE", "/admin/keys/"+made.ID, "admin", ""), 404)

	log := decode[struct{ Entries []Entry }](t, want(t, call(b, "GET", "/admin/audit", "admin", ""), 200)).Entries
	if len(log) != 2 || log[0].Action != "key.revoke" || log[1].Action != "key.add" || log[0].Actor != "user:u1" {
		t.Errorf("audit log: %+v", log)
	}
	if _, zone := log[0].At.Zone(); zone != 0 {
		t.Errorf("not in UTC: %v", log[0].At)
	}
}

func TestTheAuditLogCannotBeRewritten(t *testing.T) {
	b := testBlock(t)
	keyFor(t, b, "read")
	for _, sql := range []string{`UPDATE block_audit SET actor = 'x'`, `DELETE FROM block_audit`, `TRUNCATE block_audit`} {
		if _, err := b.db.Exec(context.Background(), sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

func publish(t *testing.T, b *Block, client string) {
	t.Helper()
	if err := pgx.BeginFunc(context.Background(), b.db, func(tx pgx.Tx) error {
		return b.Publish(context.Background(), tx, client, "thing.made", map[string]string{"id": "7"})
	}); err != nil {
		t.Fatal(err)
	}
}

// One block's event reaches another and is handled once: across a failure at
// the receiver, a lost answer, and an attempt by somebody without the secret.
func TestAWebhookIsSignedRetriedAndHandledOnce(t *testing.T) {
	t.Setenv(netguard.AllowPrivateEnv, "1")
	b := testBlock(t)
	ctx := context.Background()

	var mu sync.Mutex
	var receive http.HandlerFunc
	var bodies [][]byte
	var headers []http.Header
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		bodies, headers = append(bodies, body), append(headers, r.Header.Clone())
		r.Body = io.NopCloser(bytes.NewReader(body))
		receive(w, r)
	}))
	defer receiver.Close()

	client, key := keyFor(t, b, PermWebhooks)
	other, _ := keyFor(t, b, PermWebhooks)
	hook := decode[struct{ ID, Secret string }](t, want(t, call(b, "POST", "/webhooks", key, `{"url":"`+receiver.URL+`?token=t","events":["thing.made"]}`), 201))

	handled, broken := 0, true
	receive = b.Receive("the-test", hook.Secret, func(_ context.Context, _ pgx.Tx, e Event) error {
		if broken {
			return errors.New("not today")
		}
		if e.Type != "thing.made" || string(e.Data) != `{"id":"7"}` {
			t.Errorf("event %+v", e)
		}
		handled++
		return nil
	})

	publish(t, b, other.ID) // somebody else's event is not sent to this client
	publish(t, b, client.ID)
	if err := b.deliverDue(ctx); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || handled != 0 {
		t.Fatalf("%d attempts, %d handled", len(bodies), handled)
	}
	again := func() {
		t.Helper()
		if _, err := b.db.Exec(ctx, `UPDATE block_deliveries SET next_at = now(), delivered_at = NULL`); err != nil {
			t.Fatal(err)
		}
		if err := b.deliverDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.deliverDue(ctx); err != nil || len(bodies) != 1 {
		t.Fatalf("tried again without waiting: %d attempts, %v", len(bodies), err)
	}
	broken = false
	again() // the receiver is well: handled
	again() // its answer was lost, so it comes again: known, and not handled
	if len(bodies) != 3 || handled != 1 {
		t.Fatalf("%d attempts, %d handled", len(bodies), handled)
	}
	if headers[0].Get(headerID) != headers[2].Get(headerID) {
		t.Error("an attempt has another id")
	}
	list := want(t, call(b, "GET", "/webhooks/"+hook.ID+"/deliveries", key, ""), 200).Body.String()
	if !strings.Contains(list, `"last_result":"204"`) {
		t.Errorf("deliveries: %s", list)
	}

	forge := func(secret string, body []byte, at time.Time) error {
		_, err := VerifyWebhook(secret, headers[0], body, at)
		return err
	}
	stamp, _ := strconv.ParseInt(headers[0].Get(headerTimestamp), 10, 64)
	sent := time.Unix(stamp, 0)
	if err := forge(hook.Secret, bodies[0], sent); err != nil {
		t.Errorf("the real one: %v", err)
	}
	if forge(hook.Secret, append(bodies[0], ' '), sent) == nil {
		t.Error("a changed body passed")
	}
	if forge(b.signingSecret("another"), bodies[0], sent) == nil {
		t.Error("another secret passed")
	}
	if forge(hook.Secret, bodies[0], sent.Add(time.Hour)) == nil {
		t.Error("an old one passed")
	}
}

func TestAFailedWebhookIsGivenUpAndCanBeAskedForAgain(t *testing.T) {
	t.Setenv(netguard.AllowPrivateEnv, "1")
	b := testBlock(t)
	ctx := context.Background()
	calls := 0
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "/elsewhere", http.StatusFound) // not followed, and not success
	}))
	defer receiver.Close()
	client, key := keyFor(t, b, PermWebhooks)
	hook := decode[struct{ ID string }](t, want(t, call(b, "POST", "/webhooks", key, `{"url":"`+receiver.URL+`","events":["thing.made"]}`), 201))
	publish(t, b, client.ID)
	for range len(waits) + 3 {
		if _, err := b.db.Exec(ctx, `UPDATE block_deliveries SET next_at = now()`); err != nil {
			t.Fatal(err)
		}
		if err := b.deliverDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls != len(waits)+1 {
		t.Fatalf("%d attempts, want %d", calls, len(waits)+1)
	}
	_, stranger := keyFor(t, b, PermWebhooks)
	if rec := call(b, "POST", "/webhooks/"+hook.ID+"/retry", stranger, ""); !strings.Contains(rec.Body.String(), `"retried":0`) {
		t.Errorf("another client: %s", rec.Body)
	}
	want(t, call(b, "DELETE", "/webhooks/"+hook.ID, stranger, ""), 404)
	if rec := want(t, call(b, "POST", "/webhooks/"+hook.ID+"/retry", key, ""), 202); !strings.Contains(rec.Body.String(), `"retried":1`) {
		t.Errorf("retry: %s", rec.Body)
	}
	if err := b.deliverDue(ctx); err != nil || calls != len(waits)+2 {
		t.Errorf("%d attempts after asking again, %v", calls, err)
	}
	want(t, call(b, "DELETE", "/webhooks/"+hook.ID, key, ""), 204)
}

func TestAWebhookGoesOnlyToThePublicInternetOverTLS(t *testing.T) {
	b := testBlock(t)
	client, key := keyFor(t, b, PermWebhooks)
	for _, body := range []string{
		`{"url":"http://example.mn/","events":["thing.made"]}`, `{"url":"https://a:b@example.mn/","events":["thing.made"]}`,
		`{"url":"nonsense","events":["thing.made"]}`, `{"url":"https://example.mn/","events":[]}`,
		`{"url":"https://example.mn/","events":["thing.lost"]}`, `{"url":"https://example.mn/","event":"thing.made"}`, `{} {}`, ``,
	} {
		want(t, call(b, "POST", "/webhooks", key, body), 400)
	}
	called := false
	internal := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer internal.Close()
	hook := decode[struct{ ID string }](t, want(t, call(b, "POST", "/webhooks", key, `{"url":"`+internal.URL+`","events":["thing.made"]}`), 201))
	publish(t, b, client.ID)
	if err := b.deliverDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := call(b, "GET", "/webhooks/"+hook.ID+"/deliveries", key, "").Body.String()
	if called || !strings.Contains(list, "no connection") {
		t.Errorf("an internal address: %s", list)
	}
}

func TestWhatIsSealedOpensOnlyInItsOwnPlace(t *testing.T) {
	b := testBlock(t)
	sealed := b.Seal([]byte("99112233"), "message:1")
	if bytes.Contains(sealed, []byte("99112233")) || bytes.Equal(sealed, b.Seal([]byte("99112233"), "message:1")) {
		t.Error("it can be read, or two of the same can be told")
	}
	if plain, err := b.Open(sealed, "message:1"); err != nil || string(plain) != "99112233" {
		t.Errorf("opened %q, %v", plain, err)
	}
	if _, err := b.Open(sealed, "message:2"); err == nil {
		t.Error("it opened in another place")
	}
	other := testBlock(t)
	other.secret = []byte(strings.Repeat("x", 32))
	if _, err := other.Open(sealed, "message:1"); err == nil {
		t.Error("it opened with another secret")
	}
	if !bytes.Equal(b.Fingerprint([]byte("a")), b.Fingerprint([]byte("a"))) || bytes.Equal(b.Fingerprint([]byte("a")), other.Fingerprint([]byte("a"))) {
		t.Error("a fingerprint is not of the data and the secret")
	}
}

func TestTheDocumentIsHeldToTheRoutes(t *testing.T) {
	b := testBlock(t)
	if err := b.CheckOpenAPI(); err != nil {
		t.Error(err)
	}
	b.Router.Post("/things", func(http.ResponseWriter, *http.Request) {})
	if err := b.CheckOpenAPI(); err == nil || !strings.Contains(err.Error(), "POST /things is not in the document") {
		t.Errorf("an undocumented route: %v", err)
	}
	if wrong := danglingRefs(map[string]any{"a": map[string]any{"b": 1.0}}, []any{
		map[string]any{"$ref": "#/a/b"}, map[string]any{"$ref": "#/a/c"},
		map[string]any{"$ref": map[string]any{"type": "string"}}}); !slices.Equal(wrong, []string{"#/a/c is referred to and is not in the document"}) {
		t.Errorf("references that lead nowhere: %q", wrong)
	}
	if _, err := mergeOpenAPI([]byte(`{"openapi":"3.1.0","info":{},"paths":{"/webhooks":{"get":{}}}}`)); err == nil {
		t.Error("a path of the SDK's was replaced")
	}
}

func TestTheCommandLineMakesAndRevokesKeys(t *testing.T) {
	b := testBlock(t)
	ctx := context.Background()
	var out bytes.Buffer
	if err := b.command(ctx, []string{"key", "add", "-name", "Tax", "-can", "read,webhooks"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(out.String()) // id … key …
	want(t, call(b, "GET", "/things", fields[3], ""), 200)
	if err := b.command(ctx, []string{"key", "revoke", fields[1]}, nil, &out); err != nil {
		t.Fatal(err)
	}
	want(t, call(b, "GET", "/things", fields[3], ""), 401)

	chosen := []string{"key", "add", "-name", "Test", "-can", "read", "-stdin"}
	t.Setenv("ENVIRONMENT", "production")
	if err := b.command(ctx, chosen, strings.NewReader("abcdef12345"), &out); err == nil {
		t.Error("a chosen key was taken in production")
	}
	t.Setenv("ENVIRONMENT", "test")
	if err := b.command(ctx, chosen, strings.NewReader("abcdef12345\n"), &out); err != nil {
		t.Fatal(err)
	}
	want(t, call(b, "GET", "/things", "abcdef12345", ""), 200)
}

func TestASandboxGivesAPersonKeysThatEnd(t *testing.T) {
	const platform = "the-platforms-own-key-of-32-characters"
	if want(t, call(testBlock(t), "GET", "/issued-keys?owner=ann", platform, ""), 404); t.Failed() {
		return
	}
	t.Setenv(EnvIssuerKey, platform)
	t.Setenv(EnvIssued, "read")
	b := testBlock(t)
	want(t, call(b, "GET", "/issued-keys?owner=ann", "", ""), 401)
	want(t, call(b, "GET", "/issued-keys?owner=ann", "admin", ""), 401)
	want(t, call(b, "POST", "/issued-keys", platform, `{"name":"x"}`), 400)
	want(t, call(b, "POST", "/issued-keys?owner=ann", platform, `{"name":" "}`), 400)

	made := decode[newKeyAnswer](t, want(t, call(b, "POST", "/issued-keys?owner=ann", platform, `{"name":"Ann's app"}`), 201))
	if made.ExpiresAt == nil || time.Until(*made.ExpiresAt) > issuedFor || !slices.Equal(made.Permissions, []string{"read"}) {
		t.Fatalf("issued %+v", made.Client)
	}
	want(t, call(b, "GET", "/things", made.Key, ""), 200)
	want(t, call(b, "GET", "/issued-keys?owner=ann", made.Key, ""), 401) // a key does not issue keys

	for range issuedLimit - 1 {
		want(t, call(b, "POST", "/issued-keys?owner=ann", platform, `{"name":"more"}`), 201)
	}
	want(t, call(b, "POST", "/issued-keys?owner=ann", platform, `{"name":"one too many"}`), 409)
	want(t, call(b, "POST", "/issued-keys?owner=bob", platform, `{"name":"Bob's"}`), 201)

	want(t, call(b, "DELETE", "/issued-keys/"+made.ID+"?owner=bob", platform, ""), 404)
	want(t, call(b, "GET", "/things", made.Key, ""), 200)
	want(t, call(b, "DELETE", "/issued-keys/"+made.ID+"?owner=ann", platform, ""), 204)
	want(t, call(b, "GET", "/things", made.Key, ""), 401)

	again := decode[newKeyAnswer](t, want(t, call(b, "POST", "/issued-keys?owner=ann", platform, `{"name":"again"}`), 201))
	if _, err := b.db.Exec(t.Context(), `UPDATE block_clients SET expires_at = now() WHERE id::text = $1`, again.ID); err != nil {
		t.Fatal(err)
	}
	want(t, call(b, "GET", "/things", again.Key, ""), 401)
	list := decode[struct{ Keys []Client }](t, want(t, call(b, "GET", "/issued-keys?owner=ann", platform, ""), 200))
	if len(list.Keys) != issuedLimit-1 {
		t.Fatalf("ann has %d keys in use, want %d", len(list.Keys), issuedLimit-1)
	}
}

func TestASandboxNeedsAStrongIssuerAndKnownPermissions(t *testing.T) {
	for _, env := range [][2]string{{"short", "read"}, {strings.Repeat("k", 32), ""}, {strings.Repeat("k", 32), "read,nothing"}} {
		t.Setenv(EnvIssuerKey, env[0])
		t.Setenv(EnvIssued, env[1])
		b := &Block{opts: Options{Permissions: []string{"read"}}}
		if b.issuerFromEnv() == nil {
			t.Errorf("%v was taken", env)
		}
	}
}
