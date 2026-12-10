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
- `base` is in no checksum; the replay is what ties it to the chain (`up`
  and the snapshots are hashed, and every step refuses a state it does not
  expect). Keep the steps strict.
- A `change_field` to required on a value object stored as columns fills
  only its required leaves; nullable leaves stay NULL, since filling them
  would overwrite real NULLs.
- Renames that share a namespace go through `ordered` (`sqlplan/renames.go`)
  so that chained renames cannot collide.
