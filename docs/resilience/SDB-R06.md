# SDB-R06: A backfill never ends when a trigger turns the value back into NULL

- **Severity:** Medium. Rare set-up, bad result: the run holds the database lock and keeps rewriting the same rows until someone stops it, filling the disk with dead rows.
- **Status:** open, reproduced.
- **Regression test:** `TestStressBackfillNeverEnds`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`run.go:365`: a batch repeats until it changes no rows. `WHERE col IS NULL` still matches rows a `BEFORE UPDATE` trigger reset.

## Reproduction

Table of 10 rows, trigger `NEW.nick := nullif(NEW.nick, '')`, `change_field` to required with backfill `''`: about 29,000 updates in 3 s, still going.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressBackfillNeverEnds$' -v -count=1 .

## Mitigation

Stop with a clear error when the rows changed pass the table's row count plus a margin, or add `RETURNING (col IS NULL)` and fail as soon as a batch leaves one unfilled.

## Source

- https://www.postgresql.org/docs/current/trigger-definition.html
