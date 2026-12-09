package history

import (
	"context"
	"sync"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/jackc/pgx/v5/pgxpool"
)

const lockPoll = 250 * time.Millisecond

// Lock takes a session advisory lock for the project on a dedicated
// connection, polling until timeout (lock_timeout). release is safe to call
// more than once.
func Lock(ctx context.Context, pool *pgxpool.Pool, projectID string, timeout time.Duration) (func(), error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	key := "scalars-db:" + projectID
	deadline := time.Now().Add(timeout)
	for {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&got); err != nil {
			conn.Release()
			return nil, err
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
			return nil, errs.New(errs.LockTimeout, "another run holds the lock for project %q (waited %s)", projectID, timeout)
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
