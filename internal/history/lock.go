package history

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Function calls here are written pg_catalog.f with arguments of the exact
// type: otherwise a better fitting f in the public schema would run instead,
// with this role's rights.

const lockPoll = 250 * time.Millisecond

// lockKey is the advisory lock's key. It is fixed, so the lock is
// database-wide: a database holds exactly one project, and two projects
// racing on an empty database must not both pass the project check.
const lockKey = "scalars-db"

// Lock takes the database-wide session advisory lock on a dedicated
// connection, polling until timeout (lock_timeout), which also bounds the wait
// for that connection. The connection is held while waiting and until release. release is safe to call more than once.
//
// Do every write of the run on the returned connection: if it is lost, its
// open transaction and the lock end together, so no write outlives the lock.
func Lock(ctx context.Context, pool *pgxpool.Pool, timeout time.Duration) (*pgxpool.Conn, func(), error) {
	deadline := time.Now().Add(timeout)
	actx, cancel := context.WithDeadline(ctx, deadline)
	conn, err := pool.Acquire(actx)
	expired := actx.Err() != nil
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if expired {
			return nil, nil, errs.New(errs.LockTimeout, "no connection to the database within %s: the pool's are all in use, or the server does not answer", timeout)
		}
		return nil, nil, fmt.Errorf("history: acquire a connection for the lock: %w", err)
	}
	key := lockKey
	for {
		var got bool
		if err := conn.QueryRow(ctx, `SELECT pg_catalog.pg_try_advisory_lock(pg_catalog.hashtextextended($1::text, 0::bigint))`, key).Scan(&got); err != nil {
			conn.Release()
			// Cancelled while asking: say so as the wait does, not as
			// pgx's wrapped error.
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, fmt.Errorf("history: take the lock: %w", err)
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
			return nil, nil, errs.New(errs.LockTimeout, "another scalars-db run holds the lock on this database (waited %s)", timeout)
		}
		select {
		case <-ctx.Done():
			conn.Release()
			return nil, nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	var once sync.Once
	return conn, func() {
		once.Do(func() {
			// Unlock on a fresh context so release works after cancellation.
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(uctx, `SELECT pg_catalog.pg_advisory_unlock(pg_catalog.hashtextextended($1::text, 0::bigint))`, key); err != nil {
				// A broken connection drops session locks when closed.
				_ = conn.Conn().Close(context.Background())
			}
			conn.Release()
		})
	}, nil
}

// RunSetting is "on" on the connection of a run: what a migration does to rows
// isn't an edit of them, so last_change leaves them alone.
const RunSetting = "scalars_db.run"

// Configure sets what a run needs on conn, whatever the role or URL sets: each
// statement gives up after waiting d for a table or row lock (lock_timeout),
// nothing limits how long a statement or transaction then works, and
// unqualified names mean the public schema (search_path). restore puts the
// connection's own settings back; call it before releasing conn.
func Configure(ctx context.Context, conn *pgxpool.Conn, d time.Duration) (restore func(), err error) {
	// The names this server has: transaction_timeout is new in Postgres 17.
	const read = `SELECT name, COALESCE(pg_catalog.current_setting(name, true), '') FROM pg_catalog.unnest($1::text[]) name
		WHERE pg_catalog.current_setting(name, true) IS NOT NULL OR name = '` + RunSetting + "'"
	const set = `SELECT pg_catalog.set_config(name, value, false) FROM unnest($1::text[], $2::text[]) s(name, value)`
	want := map[string]string{
		// Postgres reads 0 as no limit, so round a shorter wait up.
		"lock_timeout":        fmt.Sprintf("%dms", max(d.Milliseconds(), 1)),
		"statement_timeout":   "0",
		"transaction_timeout": "0",
		"search_path":         "public",
		RunSetting:            "on",
	}
	rows, err := conn.Query(ctx, read, slices.Collect(maps.Keys(want)))
	if err != nil {
		return nil, wrap("read the connection's settings", err)
	}
	var names, before, during []string
	var name, value string
	if _, err := pgx.ForEachRow(rows, []any{&name, &value}, func() error {
		names, before, during = append(names, name), append(before, value), append(during, want[name])
		return nil
	}); err != nil {
		return nil, wrap("read the connection's settings", err)
	}
	if _, err := conn.Exec(ctx, set, names, during); err != nil {
		return nil, wrap("configure the connection", err)
	}
	return func() {
		// A fresh context, so it works after cancellation.
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(rctx, set, names, before); err != nil {
			// Never hand the pool a connection with our settings on it.
			_ = conn.Conn().Close(context.Background())
		}
	}, nil
}
