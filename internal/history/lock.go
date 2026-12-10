package history

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/jackc/pgx/v5/pgxpool"
)

const lockPoll = 250 * time.Millisecond

// lockKey is the advisory lock's key. It is fixed, so the lock is
// database-wide: a database holds exactly one project, and two projects
// racing on an empty database must not both pass the project check.
const lockKey = "scalars-db"

// Lock takes the database-wide session advisory lock on a dedicated
// connection, polling until timeout (lock_timeout). The connection is held
// while waiting and until release. release is safe to call more than once.
func Lock(ctx context.Context, pool *pgxpool.Pool, timeout time.Duration) (func(), error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("history: acquire a connection for the lock: %w", err)
	}
	key := lockKey
	deadline := time.Now().Add(timeout)
	for {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&got); err != nil {
			conn.Release()
			// Cancelled while asking: say so as the wait does, not as
			// pgx's wrapped error.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("history: take the lock: %w", err)
		}
		if got {
			break
		}
		wait := lockPoll
		if left := time.Until(deadline); left < wait {
			wait = left
		}
		if wait <= 0 {
			conn.Release()
			return nil, errs.New(errs.LockTimeout, "another scalars-db run holds the lock on this database (waited %s)", timeout)
		}
		select {
		case <-ctx.Done():
			conn.Release()
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			// Unlock on a fresh context so release works after cancellation.
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key); err != nil {
				// A broken connection drops session locks when closed.
				_ = conn.Conn().Close(context.Background())
			}
			conn.Release()
		})
	}, nil
}
