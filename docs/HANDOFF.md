# Handoff

## Current state

Built on branch `feat/core-and-cli`: the core (package `scalarsdb`: bundle
parsing and checks, model replay, physical schema, SQL planning, history and
the database lock, `Run` for apply, rollback, status, plan and check) and the
`scalars-db` CLI over it, with CI. Design: `docs/superpowers/specs/`; plan:
`docs/superpowers/plans/`.

Next: the worker and agent shells, built later on the same `Run` API.

## Running the tests

    go test ./...                      # unit tests, no database

Integration tests need Postgres 16 and 18 (start Docker Desktop first):

    docker compose -f docker-compose.test.yml up -d
    export SCALARS_DB_TEST_URL=postgres://postgres:postgres@localhost:54316/postgres
    export SCALARS_DB_TEST_URL_18=postgres://postgres:postgres@localhost:54318/postgres
    go test -tags=integration ./...

A test whose URL is unset is skipped. Each test makes its own database and
drops it. CI runs the same against `postgres:16` and `postgres:18`.

## Rules that are easy to break

- Golden SQL files: after changing SQL output run
  `go test ./internal/sqlplan -run Golden -update` and review the diff.
- The examples under `contract/` stay byte-identical to Schema Studio's, and
  the contract tests keep the schema closed.
- A name over 63 bytes becomes its first 54 bytes (cut at a UTF-8 boundary),
  `_`, and 8 hex chars of the sha256 of the full name.
- Physical keys are logical: a rename changes names, never keys.
- The core never prints, exits, parses flags or reads the environment; only
  `cmd/scalars-db` does.
- One lock per database, not per project; a run holds one pool connection for
  it, so a pool needs 2 connections per concurrent run.
- The scalars schema version is embedded; installing never downgrades an
  installed newer one (`scalars_too_old`). `--skip-scalars` checks only that a
  `scalars` schema exists: `scalars.sql` has no version marker.
- Refusals write nothing: under the lock the state is read without creating
  tables, and the history tables are created in prepare's transaction, after
  every refusal.
- Risk marks are not in the checksum: the planner's own `Destructive` flag
  (drops and type changes, not columns whose data it moves first) also
  requires confirmation. `TestDestructiveMatchesMarks` keeps the two in step
  on the samples.

## Known gaps

Minor items deferred during the build.

- Catalogue: `{k}` is not replaced before the column name is substituted, so a column named `{length}` misbehaves.
- Catalogue: checks follow the settings key order, not a sorted order.
- Catalogue tests miss domains=false with typmods, checks with typmods and fractional_seconds.
- Catalogue tests ignore the ok result of Lookup and have no positive case.
- Replay: TestReplayExamples compares order-insensitively; it should also compare marshalled bytes.
- Replay: step index and path accept only integers written by Atoi (1.0 and 1e0 are refused, unlike the TypeScript).
- Replay: `reversed` is accepted on any step kind.
- Replay: renameAndRewrite wraps errors with a prefix.
- Replay: the Resolved.Source comment should say it is the last copy source.
- Replay: apply.go is about 411 lines.
- Replay: the no-$db check also refuses a literal `$db` key inside default or enum data.
- Checks: `base` is not tied to the baseline or from checksum (it is unhashed); the n==0 message and silent integer() zero need work; tests are missing for baseline+from, Destructive false and last!=to.
- Models: no test for an unsupported `$db` in a snapshot; the has_problems test flips v4 rather than v2; replaceLast is brittle; Rechain ignores a non-string seed.
- Planner: enum labels over 63 bytes or duplicated are not refused by the planner; Postgres refuses them when the SQL runs.
- Planner: Build relies on the CheckDB precondition for set_null.
- Planner: a copied enum through a value-model chain reuse is untested.
- Planner: fieldSetting's doc names the wrong parameter; build.go is about 443 lines; no Check test fails only in a later snapshot.
- Planner: the reserved-schema check also runs on value-only domains; a join self-link column collision needs a comment.
- Planner: chained renames can collide inside one step (a_c to a_b_c while a_b_c exists); it fails loudly with no data loss.
- Planner: TestUUIDv7NeedsServer never asserts NeedsServer==180000.
- Planner: a change_field to required on a value object stored as columns fills only its required leaves; nullable leaves stay NULL (filling them would overwrite real NULLs).
- Planner: jsonb args are double-encoded in Text; diff.go is about 410 lines.
- History: a t.Fatal with an open tx or lock can hang cleanup; Lock's QueryRow cancel returns a wrapped error; history errors are not wrapped and compare against ErrNoRows directly; testdb discards the drop error.
- Run: the resume duration covers the last run only; the prepare error wording could be better.
