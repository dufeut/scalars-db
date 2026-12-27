# Handoff

## Current state

On `main`: the core (package `scalarsdb`: bundle parsing and checks, model
replay, physical schema, SQL planning, history and the database lock, `Run`
for apply, rollback, status, plan, plan_rollback and check) and the
`scalars-db` CLI over it, with CI. Licensed BSD-3-Clause. Design:
`docs/superpowers/specs/`; plans: `docs/superpowers/plans/`.

Plan and PlanRollback report per revision whether it needs ConfirmDestroy
(`destructive`), so a caller can warn before data is lost. PlanRollback
previews the down SQL of a rollback to `To` without the lock or any write.

The private product backend (`dufeut/scalars-backend`) imports this core;
it needs a tagged release to depend on.

## Running the tests

    go test ./...                      # unit tests, no database

Integration tests need Postgres 16 and 18 (start Docker Desktop first):

    docker compose -f docker-compose.test.yml up -d
    export SCALARS_DB_TEST_URL=postgres://postgres:postgres@localhost:54316/postgres
    export SCALARS_DB_TEST_URL_18=postgres://postgres:postgres@localhost:54318/postgres
    go test -tags=integration ./...

A test whose URL is unset is skipped. Each test makes its own database and
drops it. CI runs the same against `postgres:16` and `postgres:18`.

Fault injection and known issues: `docs/resilience/README.md`,
`scripts/stress.sh`.

## Releasing

1. In `CHANGELOG.md`, rename `Unreleased` to the version (`## 0.2.0`), and
   commit. A tag without its section fails before anything is published.
2. Tag `v0.2.0` on `main` and push the tag. `.github/workflows/release.yml`
   runs the tests, then publishes the binaries and the image.

To rehearse, run that workflow by hand (Actions, release, Run workflow): it
builds everything and publishes nothing.

## End-to-end check with Studio

Passed on 2026-12-10 (Studio v0.10.0, Postgres 16). To repeat it:

1. `npm run dev -w web` in `../scalars-gui`, open `http://localhost:3000/studio`.
2. New project; add domain, model and fields; commit in the Changes tab (v1).
   Rename a field and add a required one (Studio asks for a backfill); commit (v2).
3. History → Migrations, From "empty (full history)" To v2, then Export
   bundle (or copy the JSON tab).
4. Against a fresh database: `check`, `plan`, `apply --to 1`, insert a row,
   `apply`, `rollback --to 1 --confirm-destroy`, `apply`, `rollback --to 0
   --confirm-destroy`. Expect: the row survives the rename both ways, the
   backfill fills it, a second `apply` is a no-op, and rollback without
   `--confirm-destroy` is refused.

Postgres 16 has no UUIDv7 generator: insert test rows with a literal v7 id
such as `01890a5d-ac96-774b-bcce-b302099a8057`.

## Rules that are easy to break

- Plan, PlanRollback and the `destructive_not_confirmed` refusals share
  `needsConfirm` (`run.go`); Rollback and PlanRollback share
  `rollbackUnits`. Keep one decision in one place.
- Golden SQL files: after changing SQL output run
  `go test ./internal/sqlplan -run Golden -update` and review the diff.
- The examples under `contract/` stay byte-identical to Schema Studio's, and
  the contract tests keep the schema closed.
- A name over 63 bytes becomes its first 54 bytes (cut at a UTF-8 boundary),
  `_`, and 8 hex chars of the sha256 of the full name.
- Physical keys are logical: a rename changes names, never keys.
- The core never prints, exits, parses flags or reads the environment; only
  `cmd/scalars-db` does.
- One lock per database, not per project. Apply and Rollback do every
  statement on the connection that holds it (`runner.db`), never on
  `runner.pool`: a write on another connection could outlive the lock.
- That connection has `search_path = public` for the run: table names without
  a schema are unqualified in the SQL.
- That connection has a `lock_timeout` (`Job.TableLockTimeout`, 5 s by
  default) for the run, restored before it goes back to the pool. It bounds
  the wait for a lock, not how long a statement then holds it.
- The same connection has `statement_timeout` and `transaction_timeout` off:
  add any new setting a run needs to `history.Configure`, which restores it.
- A backfill's batches run after earlier statements are committed, so a value
  that fails there leaves the revision partial for good. Every fill of a column
  therefore has a `Probe` (`sqlplan/probe.go`), run before the first segment. A
  new way for a column to refuse a value needs a condition there.
- A partial row records the fingerprint of its done segments. Changing the SQL
  or the split of a plan is safe, but revisions left partial by an older
  version must then be finished with it.
- In every SQL string, write `pg_catalog.f(...)` with arguments of the exact
  type (`'{a}'::text[]`, `$1::text`): `public` is on the search path, and
  Postgres prefers a better fitting function or operator there. `public` has to
  stay on it for the user's own triggers.
- A batched statement returns one boolean per row: whether the row still lacks
  the value. Without it a trigger that undoes the value loops for ever.
- Anything that follows references or nested values in a models file needs a
  bound: they multiply (`maxCopies`, `maxColumns`, `maxPlaces`).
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
- A run of plain adds is planned as one step (`plainAdd`, `sqlplan/plan.go`).
  Only steps that never need a batch or a segment of their own may join it:
  partial revisions resume by segment.
- `drift` never compares SQL text: Postgres rewrites types and checks, so
  `internal/drift` makes each expected table as a temporary one, in a
  transaction that is rolled back, and has Postgres describe both. Anything
  new in `physical.Schema` needs a line there; `noDrift` in the tests, also
  on random bundles, finds a false alarm.
- Renames that share a namespace go through `ordered` (`sqlplan/renames.go`)
  so that chained renames cannot collide.
