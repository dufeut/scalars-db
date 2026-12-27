# Resilience knowledge base

What breaks scalars-db on purpose, what was found, and what held. The backend's
issues are in `docs/resilience/` of scalars-backend.

## Rerun

    scripts/stress.sh            # everything, about a minute; known issues are skipped
    scripts/stress.sh --known    # the known issues only: PASS means fixed
    scripts/stress.sh --soak     # long versions of the random tests, about 13 minutes
    scripts/stress.sh --race     # race detector, in a Linux container
    scripts/stress.sh --down     # remove its servers and volumes

It starts its own Postgres 16 and 18 (compose project `scalars-stress`, ports
55316 and 55318, localhost only) and removes them. scalars-backend and
scalars-gui are looked for beside this checkout. For the Studio part, set
`ESBUILD_DIR` to a `node_modules` that has esbuild.

Single tests need `SCALARS_DB_TEST_URL` and `SCALARS_DB_TEST_URL_18` (see
`docs/HANDOFF.md`). A random test logs its seed; `STRESS_SEED=<n>` repeats it.

**After a fix:** delete the test's `chaos.Known` line, so that it runs always,
and set the entry's status to fixed.

## Open issues

| Issue | Severity | Summary |
| --- | --- | --- |
| [SDB-R01](SDB-R01.md) | High | A 9-byte number costs 25 ms of CPU in Check |
| [SDB-R02](SDB-R02.md) | High | Nested value models stored as columns multiply without limit |
| [SDB-R03](SDB-R03.md) | High | A chain of copied fields costs n^3 |
| [SDB-R05](SDB-R05.md) | Medium | The step that sets NOT NULL deadlocks with ordinary app transactions |
| [SDB-R06](SDB-R06.md) | Medium | A backfill never ends when a trigger turns the value back into NULL |
| [SDB-R07](SDB-R07.md) | Medium | A function in `public` can run inside the migration with its rights |
| [SDB-R10](SDB-R10.md) | Medium | Text with a NUL passes Check and fails halfway through a run |
| [SDB-R11](SDB-R11.md) | Low | Planning cost grows between n^2 and n^3 with the steps of a revision, and ignores the context |
| [SDB-R04](SDB-R04.md) | Low | Two bundles with one checksum can write different numbers |
| [SDB-R08](SDB-R08.md) | Low | `LockTimeout` does not cover waiting for a pool connection |
| [GUI-R01](GUI-R01.md) | Low | Studio exports bundles with half an emoji, which never verify |

## Known before this work

Fixed on `main` at 463ba80 in another session, not investigated here. Merged with
that commit, the tests for SDB-K02 and [SDB-R09](SDB-R09.md)
(`transaction_timeout`) pass and all the open issues above still fail.

| Issue | Summary |
| --- | --- |
| SDB-K01 | (fix not checked) A bad backfill value leaves a revision partial; apply, rollback and a corrected bundle are then all refused |
| SDB-K02 | A `statement_timeout` on the role or URL cancels migrations. Test: `TestStressRoleSettings/statement_timeout` |
| SDB-K03 | (fix not checked) Resuming a partial revision after a tool upgrade compares only the segment count, not the plan |

## Held up

On Postgres 16 and 18 unless noted. "Mutation" names the protection that was
removed for a moment to see the test fail.

| Scenario | Test | Mutation |
| --- | --- | --- |
| Connection cut at every COMMIT of apply and rollback, before and after the server ran it | `TestStressAmbiguousCommit` | history row left out of the transaction |
| Sessions killed at random moments, over and over | `TestStressRandomKills` | |
| Process killed outright in mid-backfill | `TestStressProcessKilled` | |
| Server crash and log replay in mid-backfill (18) | `TestStressServerCrash` | |
| Disk full in mid-backfill, then resumed (16) | `TestStressDiskFull` | |
| App updates and inserts during a backfill: none lost | `TestStressWritersDuringBackfill` | backfill without its `IS NULL` test |
| Many applies and rollbacks at once | `TestStressMixedRuns` | advisory lock removed |
| 13 role settings: isolation levels, `search_path`, idle timeouts, `standard_conforming_strings = off`, read-only and others (16) | `TestStressRoleSettings` | `search_path` not set |
| Truncated, duplicate-key, deeply nested and non-UTF-8 input | `TestStressMalformedInput` | |
| Damaged bundles with valid checksums: no panic, no uncoded error | `TestStressMutatedBundles` | |
| Damaged bundles that still pass Check: up, down and up again give the same schema (18) | `TestStressMutantsApply` | |
| Studio and scalars-db agree on checksums for emoji, combining marks, separators, quotes and long text | `scripts/studio-contract.mjs` | |
| Race detector over all tests | `--race` | |

Not a bug: a pooler in transaction mode loses the lock (README, Connections;
https://www.pgbouncer.org/features.html).

## Background

- Lock queues: https://gocardless.com/blog/zero-downtime-postgres-migrations-the-hard-parts/
- Migration, deadlock, outage: https://blog.github.com/news-insights/company-news/github-availability-report-november-2021/
- Lost answer to COMMIT: https://www.enterprisedb.com/blog/traceable-commit-postgresql-10
- Untested recovery: https://about.gitlab.com/blog/postmortem-of-database-outage-of-january-31/
