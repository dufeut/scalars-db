# SDB-R07: A function in `public` can run inside the migration with its rights

- **Severity:** Medium. Privilege escalation, but only where someone else may create objects in `public`: databases upgraded from Postgres 14 or older, or with that grant. It also breaks the lock, as the attacker chooses the key.
- **Status:** open, reproduced.
- **Regression test:** `TestStressSearchPathHijack`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/history/lock.go:38` and `:71` call `hashtextextended($1, 0)`. The built-in takes `(text, bigint)`; a `public.hashtextextended(text, int)` fits the literal `0` better and wins, although `pg_catalog` is searched first.

## Reproduction

Create that function in `public`, apply any bundle: it runs twice as the migration role.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressSearchPathHijack$' -v -count=1 .

## Mitigation

Write `pg_catalog.pg_try_advisory_lock(pg_catalog.hashtextextended($1::text, 0::bigint))`, and qualify the other calls (`set_config`, `current_setting`, `to_regclass`, `now`) the same way.

## Source

- https://wiki.postgresql.org/wiki/A_Guide_to_CVE-2018-1058:_Protect_Your_Search_Path
