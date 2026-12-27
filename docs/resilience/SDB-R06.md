# SDB-R06: A backfill never ends when a trigger turns the value back into NULL

- **Severity:** Medium. Rare set-up, bad result: the run holds the database lock and keeps rewriting the same rows until someone stops it, filling the disk with dead rows.
- **Status:** fixed. Each batch returns whether its rows still lack the value; if any does, the run stops with an error that names the cause, and can be resumed. An `AFTER` trigger that removes the value in an update of its own is not detected.
- **Regression test:** `TestStressBackfillNeverEnds`.

## Root cause (before the fix)

`run.go:365`: a batch repeats until it changes no rows. `WHERE col IS NULL` still matches rows a `BEFORE UPDATE` trigger reset.

## Reproduction

Table of 10 rows, trigger `NEW.nick := nullif(NEW.nick, '')`, `change_field` to required with backfill `''`: about 29,000 updates in 3 s, still going.

    go test -tags integration -run '^TestStressBackfillNeverEnds$' -v -count=1 .

## Mitigation proposed

Stop with a clear error when the rows changed pass the table's row count plus a margin, or add `RETURNING (col IS NULL)` and fail as soon as a batch leaves one unfilled.

## Source

- https://www.postgresql.org/docs/current/trigger-definition.html
