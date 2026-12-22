// Package live tells an open page, the moment it happens, that something it shows has changed — a
// partnership asked, accepted or ended, a message, a notification — so it asks again then, as a social
// app does, instead of on a timer.
//
// The database says what changed (migration 00216: triggers on registry.partnerships, messages,
// conversation_participants and notifications pg_notify the channel "nexus_live" with a topic and whom it
// concerns: a few users by id, or (since 00236, as a notify payload ends at 8000 bytes and a workspace
// may have hundreds of people) the workspaces or the conversation, which the hub turns into users through
// registry.live_recipients). One connection per replica LISTENs and hands each event to that user's open
// streams; the page reads them as Server-Sent Events (GET /api/v1/me/live) and reloads what the topic
// names. An event carries no data, only its topic: what the page then reads goes through the API's
// own checks, as any read does.
//
// The one event that carries data is "signal" (channel "nexus_signal"): a WebRTC offer, answer or ICE
// candidate one party of a conversation hands another (POST /messages/conversations/{id}/signal), which
// the messages package checked and nobody keeps (docs/MESSAGES_P2P.md).
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
)

// Channel is the Postgres channel the triggers notify.
const Channel = "nexus_live"

// SignalChannel carries one passing event to one user, kept nowhere: {"e": event, "u": user, "c": conversation,
// "f": peer, "d": data}. The event is "signal" (a WebRTC offer, answer or candidate) or "typing".
const SignalChannel = "nexus_signal"

// heartbeat keeps the stream open through a proxy's idle timeout (nginx's 60s).
const heartbeat = 25 * time.Second

type event struct {
	Topic        string   `json:"t"`
	Users        []string `json:"u"`
	Workspaces   []string `json:"g"`
	Conversation string   `json:"c"`
}

// resolveTimeout bounds one lookup of whom an event concerns.
const resolveTimeout = 5 * time.Second

// frame is one Server-Sent Event: its name, and its data ("{}" for a topic).
type frame struct{ event, data string }

type stream struct {
	user string
	ch   chan frame
}

// Hub fans the database's events out to the streams open on this replica.
type Hub struct {
	mu      sync.Mutex
	streams map[string]map[*stream]struct{}
	// resolve turns an event's workspaces and conversation into its users (set by Start).
	resolve func(ctx context.Context, workspaces []string, conversation string) ([]string, error)
	// closed ends every open stream (Close); made on first use, so the zero Hub works.
	closed    chan struct{}
	closeOnce sync.Once
}

// Default is the process's hub.
var Default = &Hub{streams: map[string]map[*stream]struct{}{}}

// done is closed once Close has been called.
func (h *Hub) done() chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed == nil {
		h.closed = make(chan struct{})
	}
	return h.closed
}

// Close ends every open stream and refuses new ones, so a graceful shutdown
// does not wait its whole timeout on connections that never finish by
// themselves (http.Server.Shutdown does not cancel request contexts). Pages
// reconnect after the stream's retry interval, to whichever replica is up.
// Safe to call more than once; registered with http.Server.RegisterOnShutdown.
func (h *Hub) Close() {
	c := h.done()
	h.closeOnce.Do(func() { close(c) })
}

// PerUser is how many streams one person may hold open on a replica: a page
// per tab and device, with room to spare. Past it the stream is refused
// (429), so one account cannot hold the replica's connections.
const PerUser = 16

// add opens a stream for its user, or refuses it past PerUser.
func (h *Hub) add(s *stream) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.streams[s.user]) >= PerUser {
		return false
	}
	if h.streams[s.user] == nil {
		h.streams[s.user] = map[*stream]struct{}{}
	}
	h.streams[s.user][s] = struct{}{}
	return true
}

func (h *Hub) remove(s *stream) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.streams[s.user], s)
	if len(h.streams[s.user]) == 0 {
		delete(h.streams, s.user)
	}
}

// send hands a topic to a user's streams; a stream too far behind skips it (its page reloads on the
// next one, and on reconnecting).
func (h *Hub) send(user, topic string) { h.sendFrame(user, frame{topic, "{}"}) }

func (h *Hub) sendFrame(user string, f frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.streams[user] {
		select {
		case s.ch <- f:
		default:
		}
	}
}

// everyone tells every open stream to read all again (the listener came back after a gap).
func (h *Hub) everyone(topic string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, set := range h.streams {
		for s := range set {
			select {
			case s.ch <- frame{topic, "{}"}:
			default:
			}
		}
	}
}

// open reports whether any stream is open on this replica.
func (h *Hub) open() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams) > 0
}

// dispatch reads one notification's payload.
func (h *Hub) dispatch(ctx context.Context, payload string) {
	var e event
	if json.Unmarshal([]byte(payload), &e) != nil || e.Topic == "" {
		return
	}
	for _, u := range e.Users {
		h.send(u, e.Topic)
	}
	if (len(e.Workspaces) > 0 || e.Conversation != "") && h.resolve != nil && h.open() {
		// Off the listener: a slow lookup (a busy pool) must not hold back the next
		// notification, call signalling included.
		async.Go("live-resolve", func() { h.resolveAndSend(ctx, e) })
	}
}

// resolveAndSend looks up whom an event's workspaces and conversation concern and tells them.
func (h *Hub) resolveAndSend(ctx context.Context, e event) {
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	more, err := h.resolve(rctx, e.Workspaces, e.Conversation)
	cancel()
	if err != nil {
		// Whom is unknown: every open page reads its topic again rather than miss it.
		slog.Warn("live: resolving an event's users", "topic", e.Topic, "error", err)
		h.everyone(e.Topic)
		return
	}
	for _, u := range more {
		h.send(u, e.Topic)
	}
}

// resolver looks an event's users up in db (registry.live_recipients, migration 00236).
func resolver(db *pgxpool.Pool) func(context.Context, []string, string) ([]string, error) {
	return func(ctx context.Context, workspaces []string, conversation string) ([]string, error) {
		var conv any
		if conversation != "" {
			conv = conversation
		}
		if workspaces == nil {
			workspaces = []string{}
		}
		rows, err := db.Query(ctx, `SELECT u::text FROM registry.live_recipients($1::uuid[], $2::uuid) u`, workspaces, conv)
		if err != nil {
			return nil, fmt.Errorf("live_recipients: %w", err)
		}
		users, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, fmt.Errorf("live_recipients: %w", err)
		}
		return users, nil
	}
}

// dispatchSignal hands one signal to its user's streams, without the user: {"c", "from", "d"}.
// A signal for nobody open here is dropped — the sender's page times out and tries again.
func (h *Hub) dispatchSignal(payload string) {
	var e struct {
		Event        string          `json:"e"`
		User         string          `json:"u"`
		Conversation string          `json:"c"`
		From         string          `json:"f"`
		Data         json.RawMessage `json:"d"`
	}
	if json.Unmarshal([]byte(payload), &e) != nil || e.User == "" || len(e.Data) == 0 {
		return
	}
	out, err := json.Marshal(map[string]any{"c": e.Conversation, "from": e.From, "d": e.Data})
	if err != nil {
		return
	}
	if e.Event == "" {
		e.Event = "signal"
	}
	if e.Event != "signal" && e.Event != "typing" {
		return
	}
	h.sendFrame(e.User, frame{e.Event, string(out)})
}

// Start LISTENs on db until ctx ends, coming back after a dropped connection; after a gap every open
// page is told to read everything again, as it may have missed something.
func (h *Hub) Start(ctx context.Context, db *pgxpool.Pool) {
	h.resolve = resolver(db)
	async.Go("live-listen", func() {
		missed := false
		for ctx.Err() == nil {
			if err := h.listen(ctx, db, &missed); err != nil && ctx.Err() == nil {
				slog.Warn("live: listening", "error", err)
				missed = true
				select {
				case <-ctx.Done():
				case <-time.After(3 * time.Second):
				}
			}
		}
	})
}

func (h *Hub) listen(ctx context.Context, db *pgxpool.Pool, missed *bool) error {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+Channel+"; LISTEN "+SignalChannel); err != nil {
		return err
	}
	if *missed {
		h.everyone("all")
		*missed = false
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			// The connection is in an unknown state: not back to the pool.
			_ = conn.Conn().Close(context.Background())
			return err
		}
		if n.Channel == SignalChannel {
			h.dispatchSignal(n.Payload)
		} else {
			h.dispatch(ctx, n.Payload)
		}
	}
}

// Handler is GET /me/live for the signed-in user: a Server-Sent Events stream of topics
// ("partners", "messages", "notifications", "all"), each the name of what to read again, and "signal".
func (h *Hub) Handler(user func(*http.Request) (string, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := user(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		stop := h.done()
		select {
		case <-stop:
			// Shutting down: the page retries, and lands on a replica that is up.
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		default:
		}
		// Room for a connection's worth of ICE candidates arriving at once.
		s := &stream{user: id, ch: make(chan frame, 64)}
		if !h.add(s) {
			http.Error(w, "too many open streams", http.StatusTooManyRequests)
			return
		}
		defer h.remove(s)
		rc := http.NewResponseController(w)
		// Open for as long as the page is: not the server's write deadline.
		_ = rc.SetWriteDeadline(time.Time{})
		hd := w.Header()
		hd.Set("Content-Type", "text/event-stream")
		hd.Set("Cache-Control", "no-cache, no-transform")
		hd.Set("Connection", "keep-alive")
		// nginx passes it through as it comes, not buffered.
		hd.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		if _, err := fmt.Fprint(w, "retry: 3000\n: open\n\n"); err != nil || rc.Flush() != nil {
			return
		}
		tick := time.NewTicker(heartbeat)
		defer tick.Stop()
		for {
			var err error
			select {
			case <-r.Context().Done():
				return
			case <-stop:
				return
			case f := <-s.ch:
				_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", f.event, f.data)
			case <-tick.C:
				_, err = fmt.Fprint(w, ": ping\n\n")
			}
			if err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}
