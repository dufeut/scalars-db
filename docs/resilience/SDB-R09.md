# SDB-R09: A `transaction_timeout` on the role or database ends migrations (Postgres 17+)

- **Severity:** Medium. Same family as SDB-K02, with a different setting: fixing only `statement_timeout` leaves it. It ends the session, so the run also loses its lock.
- **Status:** fixed on `main` at 463ba80; reproduced on this branch, which starts at 8ca05ad. After merging, delete the `known` value of this case in the test.
- **Regression test:** `TestStressRoleSettings/transaction_timeout`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/history/lock.go:85` (`Configure`) sets `lock_timeout` and `search_path` only.

## Reproduction

`ALTER DATABASE x SET transaction_timeout = '20ms'`, then apply: `FATAL: terminating connection due to transaction timeout (SQLSTATE 25P04)`.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressRoleSettings$/^transaction_timeout$' -v -count=1 .

## Mitigation

Set `transaction_timeout = 0` beside the `statement_timeout` fix, when `server_version_num >= 170000`. `idle_in_transaction_session_timeout` was tried at 1 s and did no harm.

## Source

- https://www.postgresql.org/docs/current/runtime-config-client.html
