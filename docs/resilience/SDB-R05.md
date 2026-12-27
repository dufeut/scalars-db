# SDB-R05: The step that sets NOT NULL deadlocks with ordinary app transactions

- **Severity:** Medium. Every migration that adds a required field to a live table can fail app requests. In the reproduction Postgres cancelled the app's transaction, not the migration, so the migration reports success.
- **Status:** open, reproduced.
- **Regression test:** `TestStressLockUpgradeDeadlock`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/sqlplan/backfill.go:36` takes `SHARE ROW EXCLUSIVE`, then `SET NOT NULL` needs `ACCESS EXCLUSIVE`. An app transaction that has read the table and then writes to it waits for the first lock while the migration waits for the app's read lock. When the migration is the victim instead, `failCode` (`run.go:424`) reports 40P01 as `sql_failed`, not as something to retry.

## Reproduction

App: `BEGIN; SELECT ... FROM app_person;` then `UPDATE app_person ...` while the last segment runs: `deadlock detected (SQLSTATE 40P01)` in the app.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressLockUpgradeDeadlock$' -v -count=1 .

## Mitigation

Take `ACCESS EXCLUSIVE` in that `LOCK TABLE`. Tried in the clone: this test and `TestNullsAfterBatches` pass. The final fill then blocks readers too, but it only covers rows written since the last batch. Also map 40P01 to `table_locked`.

## Source

- https://www.postgresql.org/docs/current/explicit-locking.html ("the first lock acquired on an object in a transaction is the most restrictive mode that will be needed")
