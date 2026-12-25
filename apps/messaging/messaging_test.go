package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
)

type testMessaging struct {
	blocktest.Block
	*messaging
	t *testing.T
}

func start(t *testing.T, env map[string]string) testMessaging {
	t.Helper()
	c, err := configFromEnv(func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	var m *messaging
	b := blocktest.New(t, options(), func(b *blocksdk.Block) { m = setup(b, c) })
	return testMessaging{b, m, t}
}

func startEmail(t *testing.T) (testMessaging, *relay) {
	r, url := startRelay(t)
	return start(t, map[string]string{"SMTP_URL": url, "MAIL_FROM": "Nexus <no-reply@nexus.example.mn>", "RETRY_MINUTES": "1,5", "EMAIL_PER_SECOND": "1000"}), r
}

// work does what the block's jobs would.
func (m testMessaging) work() {
	m.t.Helper()
	ctx := context.Background()
	if err := m.prepareDue(ctx); err != nil {
		m.t.Fatal(err)
	}
	for channel := range m.channels {
		if err := m.sender(channel)(ctx); err != nil {
			m.t.Fatal(err)
		}
	}
}

// later moves everything that waits to now.
func (m testMessaging) later() {
	m.t.Helper()
	m.sql(`UPDATE messages SET next_at = now() - interval '1 second' WHERE finished_at IS NULL`)
	m.sql(`UPDATE requests SET next_at = now() - interval '1 second' WHERE next_at IS NOT NULL`)
}

func (m testMessaging) sql(sql string) {
	m.t.Helper()
	if _, err := m.messaging.DB().Exec(context.Background(), sql); err != nil {
		m.t.Fatal(err)
	}
}

func (m testMessaging) count(sql string) (n int) {
	m.t.Helper()
	if err := m.messaging.DB().QueryRow(context.Background(), sql).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

func (m testMessaging) create(status int, key, body string) string {
	m.t.Helper()
	var made struct{ ID string }
	if err := json.Unmarshal(m.Do(status, "POST", "/v1/messages", key, body).Body.Bytes(), &made); err != nil {
		m.t.Fatal(err)
	}
	return made.ID
}

func (m testMessaging) stateOf(key, id string) status {
	m.t.Helper()
	var s status
	if err := json.Unmarshal(m.Do(200, "GET", "/v1/messages/"+id, key, "").Body.Bytes(), &s); err != nil {
		m.t.Fatal(err)
	}
	return s
}

func message(transaction, address, more string) string {
	return fmt.Sprintf(`{"transaction_id":%q,"channel":"email","content":{"title":"Таны хүсэлт","body":"Шийдвэр гарлаа."},"recipients":[{"address":%q}]%s}`,
		transaction, address, more)
}

func TestTheManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if m.ID != options().ID {
		t.Errorf("the manifest is of %s and the block is %s", m.ID, options().ID)
	}
}

func TestTheDocumentDescribesTheRoutes(t *testing.T) {
	if err := start(t, nil).messaging.CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

func TestAnEmailArrivesAndLeavesNothingBehind(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead, "webhooks")
	m.Do(201, "POST", "/webhooks", key, `{"url":"https://example.mn/hook","events":["message.delivered"]}`)
	id := m.create(202, key, `{"transaction_id":"t1","channel":"email","sender":{"name":"Татвар","reply_to":"tax@example.mn"},
		"content":{"title":"Таны хүсэлт","body":"Шийдвэр гарлаа.\nБаярлалаа."},
		"recipients":[{"address":"bat@example.mn","name":"Бат","cc":["cc@example.mn","gone-cc@example.mn"],"bcc":["bcc@example.mn"]}]}`)
	if s := m.stateOf(key, id); s.Scheduled != 1 {
		t.Errorf("before it is prepared: %+v", s)
	}
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 1 || s.Scheduled != 0 {
		t.Errorf("after: %+v", s)
	}

	got := relay.mail()
	if len(got) != 1 || !slices.Equal(got[0].to, []string{"bat@example.mn", "cc@example.mn", "bcc@example.mn"}) {
		t.Fatalf("the relay has %+v", got)
	}
	sent := got[0].parse(t)
	if strings.Contains(got[0].text, "bcc@") {
		t.Error("the blind copy is in the message")
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(sent.Header.Get("Subject"))
	body, _ := io.ReadAll(quotedprintable.NewReader(sent.Body))
	from, _ := sent.Header.AddressList("From")
	if subject != "Таны хүсэлт" || strings.TrimSpace(string(body)) != "Шийдвэр гарлаа.\r\nБаярлалаа." ||
		from[0].Name != "Татвар" || from[0].Address != "no-reply@nexus.example.mn" || sent.Header.Get("Reply-To") != "tax@example.mn" {
		t.Errorf("the message: %q %q %v %q", subject, body, from, sent.Header)
	}

	if n := m.count(`SELECT (SELECT count(*) FROM messages WHERE sealed IS NOT NULL) + (SELECT count(*) FROM requests WHERE sealed IS NOT NULL)`); n != 0 {
		t.Errorf("%d texts are still kept", n)
	}
	if n := m.count(`SELECT count(*) FROM block_audit WHERE detail::text || target LIKE '%example.mn%'`); n != 0 {
		t.Error("the audit log has an address")
	}
	if n := m.count(`SELECT count(*) FROM block_audit WHERE action IN ('message.accept', 'message.delivered')`); n != 2 {
		t.Errorf("%d audit entries", n)
	}
	if n := m.count(`SELECT count(*) FROM block_deliveries`); n != 1 {
		t.Errorf("%d events", n)
	}
}

func TestWhatWaitsCannotBeReadInTheDatabase(t *testing.T) {
	m, relay := startEmail(t)
	relay.setBusy(true)
	_, key := m.Key(permSend, permRead)
	m.create(202, key, message("t1", "bat@example.mn", ""))
	m.create(202, key, message("t2", "bat@example.mn", `,"send_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"`))
	m.work()
	if n := m.count(`SELECT count(*) FROM messages WHERE sealed IS NOT NULL`) + m.count(`SELECT count(*) FROM requests WHERE sealed IS NOT NULL`); n != 2 {
		t.Fatalf("%d texts wait", n)
	}
	if n := m.count(`SELECT (SELECT count(*) FROM requests r WHERE position('example.mn'::bytea IN sealed) > 0 OR r::text LIKE '%example%')
		+ (SELECT count(*) FROM messages m WHERE position('example.mn'::bytea IN sealed) > 0 OR m::text LIKE '%example%')`); n != 0 {
		t.Error("an address can be read")
	}
}

func TestTheSameRequestTwiceIsOneMessage(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	first := m.create(202, key, message("t1", "bat@example.mn", ""))
	if again := m.create(200, key, message("t1", "bat@example.mn", "")); again != first {
		t.Errorf("another id: %s and %s", first, again)
	}
	m.Do(409, "POST", "/v1/messages", key, message("t1", "other@example.mn", ""))
	m.create(202, key, message("t2", "bat@example.mn", ""))
	_, other := m.Key(permSend, permRead)
	m.create(202, other, message("t1", "bat@example.mn", ""))
	m.Do(404, "GET", "/v1/messages/"+first, other, "")
	m.Do(409, "POST", "/v1/messages/"+first+"/cancel", other, "")
	m.work()
	if n := len(relay.mail()); n != 3 {
		t.Errorf("%d messages were sent, want 3", n)
	}
}

func TestAnEmergencyGoesFirstAndTheRestInOrder(t *testing.T) {
	m, relay := startEmail(t)
	m.limits["email"].SetBurst(1) // one after another, so that the order can be seen
	_, key := m.Key(permSend)
	for i := range 3 {
		m.create(202, key, message(fmt.Sprint(i), fmt.Sprintf("p%d@example.mn", i), ""))
	}
	m.create(202, key, message("sos", "sos@example.mn", `,"type":"emergency"`))
	ctx := context.Background()
	if err := m.prepareDue(ctx); err != nil {
		t.Fatal(err)
	}
	var order []string
	for range 4 {
		// One at a time, as the claim orders them.
		m.sql(`UPDATE messages SET next_at = next_at + interval '1 hour' WHERE state = 'processing' AND id NOT IN (
			SELECT id FROM messages WHERE state = 'processing' ORDER BY priority, next_at LIMIT 1)`)
		if err := m.sender("email")(ctx); err != nil {
			t.Fatal(err)
		}
		m.sql(`UPDATE messages SET next_at = next_at - interval '1 hour' WHERE state = 'processing'`)
	}
	for _, d := range relay.mail() {
		order = append(order, strings.Split(d.to[0], "@")[0])
	}
	if !slices.Equal(order, []string{"sos", "p0", "p1", "p2"}) {
		t.Errorf("sent in the order %v", order)
	}
}

func TestARelayThatIsBusyIsAskedAgainAndThenGivenUp(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	id := m.create(202, key, message("t1", "bat@example.mn", ""))
	relay.setBusy(true)
	m.work()
	m.work() // too soon: nothing happens
	if s := m.stateOf(key, id); s.Deferred != 1 {
		t.Fatalf("after one attempt: %+v", s)
	}
	m.Do(409, "POST", "/v1/messages/"+id+"/resend", key, "")
	for range 2 {
		m.later()
		m.work()
	}
	if s := m.stateOf(key, id); s.NotSent != 1 {
		t.Fatalf("after every attempt: %+v", s)
	}
	if n := m.count(`SELECT attempts FROM messages`); n != 3 {
		t.Errorf("%d attempts, want 3", n)
	}
	relay.setBusy(false)
	m.Do(202, "POST", "/v1/messages/"+id+"/resend", key, "")
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 1 || len(relay.mail()) != 1 {
		t.Errorf("after asking again: %+v", s)
	}
}

func TestABatchIsAMessageForEachRecipient(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	id := m.create(202, key, `{"transaction_id":"b","channel":"email","content":{"title":"a","body":"b"},
		"recipients":[{"address":"a@example.mn"},{"address":"gone@example.mn"},{"address":"c@example.mn"}]}`)
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 2 || s.Bounced != 1 {
		t.Errorf("%+v", s)
	}
	for _, d := range relay.mail() {
		if len(d.to) != 1 {
			t.Errorf("one message to %v: they see each other", d.to)
		}
	}
	if n := m.count(`SELECT count(*) FROM messages WHERE reason LIKE '%gone@%'`); n != 0 {
		t.Error("the relay's words, with the address in them, were kept")
	}
}

func TestSpaceAroundTheReplyAddressDoesNotEndTheHeaders(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend)
	m.create(202, key, strings.Replace(message("t1", "bat@example.mn", ""), `{`, `{"sender":{"reply_to":" tax@example.mn\r\n\r\n"},`, 1))
	m.work()
	if got := relay.mail()[0].parse(t).Header; got.Get("Reply-To") != "tax@example.mn" || got.Get("Subject") == "" || got.Get("Message-ID") == "" {
		t.Errorf("the headers are %v", got)
	}
}

func TestCopiesCountAsRecipients(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	with := func(transaction string, copies, recipients int) string {
		cc := strings.TrimSuffix(strings.Repeat(`"c@example.mn",`, copies/2), ",")
		bcc := strings.TrimSuffix(strings.Repeat(`"b@example.mn",`, copies-copies/2), ",")
		one := `{"address":"a@example.mn","cc":[` + cc + `],"bcc":[` + bcc + `]}`
		return `{"transaction_id":"` + transaction + `","channel":"email","content":{"title":"t","body":"b"},"recipients":[` +
			strings.TrimSuffix(strings.Repeat(one+",", recipients), ",") + `]}`
	}
	m.Do(400, "POST", "/v1/messages", key, with("too many for one", 101, 1))
	m.Do(400, "POST", "/v1/messages", key, with("too many together", 100, 50))
	m.create(202, key, with("as many as can be", 100, 1))
	m.work()
	if got := relay.mail(); len(got) != 1 || len(got[0].to) != 101 {
		t.Errorf("%d messages were sent", len(got))
	}
	if n := m.count(`SELECT (detail->>'copies')::int FROM block_audit WHERE action = 'message.accept'`); n != 100 {
		t.Errorf("the audit log has %d copies", n)
	}
}

func TestAMessageWaitsForItsTimeAndRepeats(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	at := time.Now().Add(time.Hour).UTC()
	when := func(t time.Time) string { return t.Format(time.RFC3339) }
	id := m.create(202, key, message("later", "bat@example.mn", `,"send_at":"`+when(at)+`","repeat":{"every_minutes":60,"until":"`+when(at.Add(30*24*time.Hour))+`"}`))
	m.work()
	if s := m.stateOf(key, id); s.Scheduled != 1 || len(relay.mail()) != 0 {
		t.Fatalf("sent early: %+v", s)
	}
	m.later()
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 1 || s.Scheduled != 1 || s.NextAt == nil || !s.NextAt.After(time.Now().Add(50*time.Minute)) {
		t.Fatalf("after the first round: %+v", s)
	}
	// A block that was down for days sends one round, not all it missed.
	m.sql(`UPDATE requests SET next_at = now() - interval '73 hours'`)
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 2 || !s.NextAt.After(time.Now()) {
		t.Fatalf("after being down: %+v", s)
	}
	m.Do(204, "POST", "/v1/messages/"+id+"/cancel", key, "")
	if s := m.stateOf(key, id); s.Scheduled != 0 || s.CancelledAt == nil {
		t.Errorf("after cancelling: %+v", s)
	}
	m.Do(409, "POST", "/v1/messages/"+id+"/cancel", key, "")

	id = m.create(202, key, message("once more", "bat@example.mn", `,"repeat":{"every_minutes":60,"until":"`+when(time.Now().UTC().Add(time.Hour+30*time.Minute))+`"}`))
	m.work()
	m.sql(`UPDATE requests SET repeat_until = now() WHERE next_at IS NOT NULL`)
	m.later()
	m.sql(`UPDATE requests SET repeat_until = now() + interval '1 minute' WHERE next_at IS NOT NULL`)
	m.work()
	if s := m.stateOf(key, id); s.Delivered != 2 || s.NextAt != nil {
		t.Errorf("after the last round: %+v", s)
	}
}

// Such a repeat is refused now, but one from before may still be waiting.
func TestARequestThatCannotBePreparedDoesNotKeepTheOthersWaiting(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead)
	until := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	repeats := `,"type":"emergency","repeat":{"every_minutes":60,"until":"` + until + `"}`
	zero := m.create(202, key, message("a step of nothing", "zero@example.mn", repeats))
	long := m.create(202, key, message("a step without end", "long@example.mn", repeats))
	broken := m.create(202, key, message("of another secret", "broken@example.mn", repeats))
	good := m.create(202, key, message("good", "bat@example.mn", ""))
	// In nanoseconds the first is 0 and the second is less.
	m.sql(`UPDATE requests SET repeat_seconds = CASE id::text WHEN '` + zero + `' THEN 1::bigint << 55 WHEN '` + long + `' THEN 12000000000 ELSE repeat_seconds END,
		sealed = CASE id::text WHEN '` + broken + `' THEN 'x'::bytea ELSE sealed END`)
	m.work()
	if s := m.stateOf(key, good); s.Delivered != 1 {
		t.Errorf("the message behind them: %+v", s)
	}
	for _, id := range []string{zero, long} {
		if s := m.stateOf(key, id); s.Delivered != 1 || s.NextAt != nil {
			t.Errorf("a repeat with no second round before its end: %+v", s)
		}
	}
	if s := m.stateOf(key, broken); s.Scheduled != 1 || s.NextAt == nil || !s.NextAt.After(time.Now()) {
		t.Errorf("the one that cannot be read is to be tried later: %+v", s)
	}
	if n := len(relay.mail()); n != 3 {
		t.Errorf("%d were sent, want 3", n)
	}
	m.Do(204, "POST", "/v1/messages/"+broken+"/cancel", key, "")
}

func TestWhatIsWrongIsRefusedBeforeItIsQueued(t *testing.T) {
	m, _ := startEmail(t)
	_, key := m.Key(permSend, permRead)
	for name, body := range map[string]string{
		"no id":             message("", "bat@example.mn", ""),
		"no address":        message("x", "", ""),
		"a name in it":      message("x", "Bat <bat@example.mn>", ""),
		"another header":    message("x", "bat@example.mn\r\nBcc: all@example.mn", ""),
		"a field unknown":   message("x", "bat@example.mn", `,"urgent":true`),
		"a type unknown":    message("x", "bat@example.mn", `,"type":"urgent"`),
		"a channel unknown": strings.Replace(message("x", "bat@example.mn", ""), `"email"`, `"fax"`, 1),
		"no text":           strings.Replace(message("x", "bat@example.mn", ""), "Шийдвэр гарлаа.", " ", 1),
		"a repeat for ever": message("x", "bat@example.mn", `,"repeat":{"every_minutes":1}`),
		"a repeat too long": message("x", "bat@example.mn", `,"repeat":{"every_minutes":200000000,"until":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`),
		"not JSON":          "hello",
	} {
		t.Run(name, func(*testing.T) { m.Do(400, "POST", "/v1/messages", key, body) })
	}
	m.Do(503, "POST", "/v1/messages", key, strings.Replace(message("x", "99112233", ""), `"email"`, `"sms"`, 1))
	m.Do(413, "POST", "/v1/messages", key, `{"transaction_id":"`+strings.Repeat("x", 2<<20)+`"}`)
	_, reader := m.Key(permRead)
	m.Do(403, "POST", "/v1/messages", reader, message("x", "bat@example.mn", ""))
	if n := m.count(`SELECT count(*) FROM requests`); n != 0 {
		t.Errorf("%d were queued", n)
	}
}

func TestAnSMSGoesThroughTheGateway(t *testing.T) {
	status, answer := 200, `{"result":{"items":[{"is_sent":1}]}}`
	var got struct {
		Phones []string `json:"phone_numbers"`
		Text   string   `json:"message_value"`
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "k" {
			t.Error("without the key")
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer gateway.Close()
	m := start(t, map[string]string{"SMS_URL": gateway.URL, "SMS_API_KEY": "k"})
	_, key := m.Key(permSend, permRead)
	send := func(id string) status_ {
		made := m.create(202, key, `{"transaction_id":"`+id+`","channel":"sms","content":{"body":"Код `+id+`"},"recipients":[{"address":"+976 9911-2233"}]}`)
		m.work()
		return status_(m.stateOf(key, made))
	}
	if s := send("1"); s.Delivered != 1 || got.Text != "Код 1" || !slices.Equal(got.Phones, []string{"99112233"}) {
		t.Errorf("%+v, the gateway got %+v", s, got)
	}
	answer = `{"result":{"items":[{"is_sent":0}]}}`
	if s := send("2"); s.Bounced != 1 {
		t.Errorf("an operator that refused: %+v", s)
	}
	status = 502
	if s := send("3"); s.Deferred != 1 {
		t.Errorf("a gateway that is down: %+v", s)
	}
	status = 401
	if s := send("4"); s.Deferred != 1 {
		t.Errorf("a key that is wrong: %+v", s)
	}
	status = 400
	if s := send("5"); s.NotSent != 1 {
		t.Errorf("a message the gateway will not take: %+v", s)
	}
	m.Do(400, "POST", "/v1/messages", key, `{"transaction_id":"9","channel":"sms","content":{"body":"x"},"recipients":[{"address":"12345678"}]}`)
}

func TestTheGatewaysKeyDoesNotFollowARedirect(t *testing.T) {
	asked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer other.Close()
	gateway := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer gateway.Close()
	m := start(t, map[string]string{"SMS_URL": gateway.URL, "SMS_API_KEY": "k"})
	_, key := m.Key(permSend, permRead)
	id := m.create(202, key, `{"transaction_id":"1","channel":"sms","content":{"body":"x"},"recipients":[{"address":"99112233"}]}`)
	m.work()
	// SMS_URL is to be put right, and the message waits for that.
	if s := m.stateOf(key, id); asked != 0 || s.Deferred != 1 {
		t.Errorf("the other host was asked %d times, %+v", asked, s)
	}
}

// status_ keeps the gateway's status variable from hiding the type.
type status_ status

// GovStack's own tests are run by conformance/run.mjs. This is what they do
// not look at: that the message was sent, and that a reply is passed on.
func TestTheGovStackAPISendsAndPassesReplies(t *testing.T) {
	m, relay := startEmail(t)
	_, key := m.Key(permSend, permRead, "webhooks")
	m.Do(201, "POST", "/webhooks", key, `{"url":"https://example.mn/hook","events":["message.reply"]}`)
	do := func(method, path, uid, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("api_key", key)
		if uid != "" {
			req.Header.Set("requestUID", uid)
		}
		rec := httptest.NewRecorder()
		m.messaging.Router.ServeHTTP(rec, req)
		return rec
	}
	list := base64.StdEncoding.EncodeToString([]byte(`[{"recipientInfo":{"email":"a@example.mn","emailCC":"cc@example.mn"}},{"recipientInfo":{"email":"b@example.mn"}}]`))
	body := `{"callback":{"URI":"https://example.com/"},"senderInfo":{"name":"Эмч","email":"doctor@example.mn"},
		"recipientInfo":{"batchEmailAsBase64":"` + list + `"},"emailContent":{"encoding":"UTF-8","title":"Цаг","content":"Маргааш"}}`
	var made struct{ RequestUID string }
	if err := json.Unmarshal(do("POST", "/send/email/batch", "", body).Body.Bytes(), &made); err != nil || made.RequestUID == "" {
		t.Fatalf("%v %+v", err, made)
	}
	m.work()
	if got := relay.mail(); len(got) != 2 {
		t.Errorf("sent %+v", got)
	}
	if rec := do("GET", "/status/email?status[]=delivered&status[]=not%20sent", made.RequestUID, ""); strings.TrimSpace(rec.Body.String()) != `{"delivered":2,"not sent":0}` {
		t.Errorf("status %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/callback/email", made.RequestUID, `{"meta":"m","content":"0JfQsA=="}`); rec.Code != 200 {
		t.Errorf("reply %d %s", rec.Code, rec.Body)
	}
	if n := m.count(`SELECT count(*) FROM block_events WHERE type = 'message.reply'`); n != 1 {
		t.Errorf("%d replies were passed on", n)
	}
	for path, uid := range map[string]string{"/status/email?status[]=delivered": "unknown", "/status/email?status[]=lost": made.RequestUID, "/status/email": made.RequestUID} {
		if rec := do("GET", path, uid, ""); rec.Code != 404 && rec.Code != 405 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

func TestSettingsThatCannotWorkStopTheBlock(t *testing.T) {
	for _, env := range []map[string]string{
		{"SMTP_URL": "mail.example.mn", "MAIL_FROM": "a@example.mn"}, {"SMTP_URL": "smtp://mail.example.mn"},
		{"RETRY_MINUTES": "1,x"}, {"SMS_PER_SECOND": "0"},
	} {
		if _, err := configFromEnv(func(name string) string { return env[name] }); err == nil {
			t.Errorf("%v was taken", env)
		}
	}
}

func TestAnEmailDoesNotTravelInTheClear(t *testing.T) {
	r, url := startRelay(t) // it does not offer STARTTLS
	m := start(t, map[string]string{"SMTP_URL": strings.TrimSuffix(url, "?tls=off"), "MAIL_FROM": "a@example.mn"})
	_, key := m.Key(permSend, permRead)
	id := m.create(202, key, message("t", "bat@example.mn", ""))
	m.work()
	if s := m.stateOf(key, id); s.Deferred != 1 || len(r.mail()) != 0 {
		t.Errorf("%+v, sent %d", s, len(r.mail()))
	}
}
