package dbguard

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// sessionLockCloseTimeout bounds closing a connection whose lock could not be
// released. Closing sends one message and does not wait for an answer; the
// bound is for a socket that no longer accepts even that.
const sessionLockCloseTimeout = 5 * time.Second

// ReleaseSessionLock releases the session-level advisory lock key on the pinned
// connection that took it. When the release fails it closes the connection and
// returns the failure.
//
// A session lock belongs to the connection, not to the code that took it. A
// pinned connection handed back to the pool with its lock still on it keeps
// the lock for as long as the pool keeps the connection, and for all of that
// time pg_try_advisory_lock answers false on every replica: the sweep the lock
// guards stops everywhere, with nothing failing. A failed unlock does not
// always break the connection — a cancelled statement, a context that had
// already ended — so the pool would not have thrown it away by itself.
//
// Closing is the one release that cannot fail: the server drops a session's
// locks with the session, and pgxpool destroys a closed connection on Release
// rather than pooling it. The caller still calls conn.Release, as it did.
//
// ctx should not carry the caller's cancellation (context.WithoutCancel), or
// the unlock is the first thing a shutdown skips. An error means the
// connection is gone and the lock with it; it is for the caller's log.
func ReleaseSessionLock(ctx context.Context, conn *pgxpool.Conn, key int64) error {
	_, err := conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, key)
	if err == nil {
		return nil
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionLockCloseTimeout)
	defer cancel()
	// The error of a close is the same broken socket again; the connection is
	// marked closed either way, which is what Release looks at.
	_ = conn.Conn().Close(closeCtx)
	return fmt.Errorf("release advisory lock %d (its connection was closed instead): %w", key, err)
}
