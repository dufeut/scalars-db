# SDB-R08: `LockTimeout` does not cover waiting for a pool connection

- **Severity:** Low. Only a caller that shares a small, busy pool meets it; passing a context with a deadline avoids it.
- **Status:** fixed. The deadline starts before `Acquire`; a wait past it is `lock_timeout`.
- **Regression test:** `TestStressPoolExhausted`.

## Root cause (before the fix)

`internal/history/lock.go:27`: `pool.Acquire(ctx)` comes before the deadline is computed.

## Reproduction

Pool of 1, its connection in use, `LockTimeout` 300 ms: still waiting after 3 s.

    go test -tags integration -run '^TestStressPoolExhausted$' -v -count=1 .

## Mitigation proposed

Start the deadline before `Acquire` and give `Acquire` a context with it.

## Source

- https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool#Pool.Acquire
