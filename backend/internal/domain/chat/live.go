/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// Live is where an answer being written is recorded, so that a person who
// reloads, or opens the conversation on another device, picks it up where it
// is (GET /conversations/{id}/live) instead of waiting for it to be kept.
// Without one (no Redis) an answer is only seen by the request that asked.
type Live interface {
	// Record starts the recording of a conversation's answer; it replaces any
	// earlier one.
	Record(ctx context.Context, conversation string) Tape
	// Follow plays the answer being written from its start and then as it is
	// written, until it ends or ctx does. It reports false when no answer is
	// being written.
	Follow(ctx context.Context, conversation string, each func(event string, data []byte)) (bool, error)
}

// Tape is one answer's recording.
type Tape interface {
	Put(event string, data []byte)
	// End closes the recording; it is played for a short while after.
	End()
}

const (
	// liveFor bounds a recording that is never ended (the process died).
	liveFor = 15 * time.Minute
	// endedFor is how long an ended recording is kept, for a reload racing it.
	endedFor   = time.Minute
	liveLength = 20000
)

// RedisLive records on Redis streams, so every replica can play an answer any
// of them is writing: chat:live:{conversation} names the recording,
// chat:live:{conversation}:{id} is it.
type RedisLive struct{ client *redis.Client }

// NewLive answers nil (no recording) when there is no Redis.
func NewLive(client *redis.Client) Live {
	if client == nil {
		return nil
	}
	return RedisLive{client: client}
}

func liveKey(conversation string) string { return "chat:live:" + conversation }

type redisTape struct {
	client *redis.Client
	key    string
	failed bool
}

func (l RedisLive) Record(ctx context.Context, conversation string) Tape {
	key := liveKey(conversation) + ":" + uuid.NewString()
	t := &redisTape{client: l.client, key: key}
	pipe := l.client.TxPipeline()
	pipe.XAdd(ctx, &redis.XAddArgs{Stream: key, Values: map[string]any{"event": "start", "data": "{}"}})
	pipe.Expire(ctx, key, liveFor)
	pipe.Set(ctx, liveKey(conversation), key, liveFor)
	if _, err := pipe.Exec(ctx); err != nil {
		t.fail(ctx, err)
	}
	return t
}

func (t *redisTape) fail(ctx context.Context, err error) {
	if !t.failed {
		slog.WarnContext(ctx, "chat: the answer could not be recorded; a reload will not show it until it is kept", "error", err)
	}
	t.failed = true
}

func (t *redisTape) Put(event string, data []byte) {
	if t.failed {
		return
	}
	ctx := context.Background()
	err := t.client.XAdd(ctx, &redis.XAddArgs{Stream: t.key, MaxLen: liveLength, Approx: true, Values: map[string]any{"event": event, "data": data}}).Err()
	if err != nil {
		t.fail(ctx, err)
	}
}

func (t *redisTape) End() {
	if t.failed {
		return
	}
	ctx := context.Background()
	pipe := t.client.TxPipeline()
	pipe.XAdd(ctx, &redis.XAddArgs{Stream: t.key, Values: map[string]any{"event": "end", "data": "{}"}})
	pipe.Expire(ctx, t.key, endedFor)
	if _, err := pipe.Exec(ctx); err != nil {
		t.fail(ctx, err)
	}
}

func (l RedisLive) Follow(ctx context.Context, conversation string, each func(event string, data []byte)) (bool, error) {
	key, err := l.client.Get(ctx, liveKey(conversation)).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	last := "0"
	for {
		streams, err := l.client.XRead(ctx, &redis.XReadArgs{Streams: []string{key, last}, Count: 500, Block: 10 * time.Second}).Result()
		switch {
		case errors.Is(err, redis.Nil):
			// Nothing for a while: carry on while the recording is there.
			if n, err := l.client.Exists(ctx, key).Result(); err != nil || n == 0 {
				return last != "0", err
			}
			continue
		case err != nil:
			if ctx.Err() != nil {
				return true, nil //nolint:nilerr // the reader left; the answer goes on without it
			}
			return last != "0", err
		}
		for _, s := range streams {
			for _, m := range s.Messages {
				last = m.ID
				event, _ := m.Values["event"].(string)
				data, _ := m.Values["data"].(string)
				switch event {
				case "start":
				case "end":
					return true, nil
				default:
					each(event, []byte(data))
				}
			}
		}
	}
}

// HandleLive answers GET /conversations/{id}/live: the answer being written
// in one's own conversation, as event-stream (delta, tool, answer, error, as
// POST .../messages says them), or 204 when none is.
func (h *Handlers) HandleLive(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.owns(r.Context(), id, workspaceID, userID); errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	if h.live == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !h.following.enter(userID) {
		httpx.ErrorCode(w, http.StatusTooManyRequests, "too_many_streams", "too many answers followed at once")
		return
	}
	defer h.following.leave(userID)
	rc := http.NewResponseController(w)
	started := false
	start := func() {
		if started {
			return
		}
		started = true
		_ = rc.SetWriteDeadline(time.Time{})
		head := w.Header()
		head.Set("Content-Type", "text/event-stream")
		head.Set("Cache-Control", "no-cache, no-transform")
		head.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
	}
	found, err := h.live.Follow(r.Context(), id, func(event string, data []byte) {
		start()
		_, _ = w.Write([]byte("event: " + event + "\ndata: "))
		_, _ = w.Write(data)
		_, _ = w.Write([]byte("\n\n"))
		_ = rc.Flush()
	})
	if err != nil {
		slog.WarnContext(r.Context(), "chat: could not play an answer being written", "error", err)
	}
	if !found && !started {
		w.WriteHeader(http.StatusNoContent)
	}
}

// followPerUser is how many answers one person may follow at once on a
// replica (GET .../live): a stream holds a connection for as long as the
// answer is written, so one account must not hold them all.
const followPerUser = 8

// followers counts the answers each person is following on this replica.
type followers struct {
	mu  sync.Mutex
	now map[string]int
}

func (f *followers) enter(user string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.now == nil {
		f.now = map[string]int{}
	}
	if f.now[user] >= followPerUser {
		return false
	}
	f.now[user]++
	return true
}

func (f *followers) leave(user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.now[user]--; f.now[user] <= 0 {
		delete(f.now, user)
	}
}
