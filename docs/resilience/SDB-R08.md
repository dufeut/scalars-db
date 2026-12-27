# SDB-R08: `LockTimeout` does not cover waiting for a pool connection

- **Severity:** Low. Only a caller that shares a small, busy pool meets it; passing a context with a deadline avoids it.
- **Status:** open, reproduced.
- **Regression test:** `TestStressPoolExhausted`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/history/lock.go:27`: `pool.Acquire(ctx)` comes before the deadline is computed.

## Reproduction

Pool of 1, its connection in use, `LockTimeout` 300 ms: still waiting after 3 s.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressPoolExhausted$' -v -count=1 .

## Mitigation

Start the deadline before `Acquire` and give `Acquire` a context with it.

## Source

- https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool#Pool.Acquire
