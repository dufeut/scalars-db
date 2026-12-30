# Taking Values out of an Enum: Implementation Plan (scalars-db)

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use checkboxes.

**Goal:** `apply` and `rollback` take a value out of an enum when no row has it, and otherwise refuse and say how many rows do.

**Architecture:** The refusal in `differ.enums` goes. Text enums already have all they need in `Outside`. Enum types only grow while the
steps are planned (`planner.enums` holds what each type has by then), and one statement list at the end of the revision makes those with too many values again.
A plan down never uses `ADD VALUE`.

**Tech Stack:** Go, Postgres 16 and 18. **Spec:** `docs/superpowers/specs/2026-12-30-enum-values-design.md`.

## Global Constraints

- Plans that take no value out, and add none on the way down, keep the same SQL: golden files don't change.
- Refusals write nothing. Messages hold words of the models, never what is in a row.
- No `CASCADE`. In SQL strings, `pg_catalog.f(...)` as everywhere.
- The code `enum_value_removed` keeps its name; its meaning becomes "some rows still have it".
- This repo is public: nothing from private repos goes into it.
- No tag, no release, no deploy.

## Review Focus

- A value that goes in one step and comes back in a later one, with rows that have it: they stay, nothing is refused (Task 2).
- A rollback that brings back a value that is then the default (Task 2).
- A type that several columns share, also in another table, and one whose field, model or domain is renamed in the same revision (Task 2).
- The app writes the value between the count and the end: the run stops, and goes on after the row is changed (Task 2).
- A view or a trigger of the author's on the column: `sql_failed`, and nothing of that transaction stays (Task 2).

## Tasks

### Task 1: Text enums (with access rules), and the message

**Files:** `internal/sqlplan/diff.go` (`enums`), `internal/sqlplan/outside.go`, `run.go` (`outside`); tests in `internal/sqlplan/access_test.go`,
`internal/sqlplan/outside_test.go`, `scalarsdb_status_integration_test.go`.

**Produces:** `Outside.Gone []string`: the values that go, in the old order; empty for a limit. `runner.outside` answers
`enum_value_removed` when it is set.

- [x] Failing tests. Unit: `["x","y"]` to `["x"]` with access gives `DROP CONSTRAINT`, then `ADD CONSTRAINT ... CHECK ("a" = ANY (ARRAY['x']))`, one
  count with `Gone: ["y"]`, not destructive; the case in `TestGoldenDesk` that expects a refusal expects this. Out and back in one revision: no count finds rows
  that have `y`. Integration, a status with `default`, `moves` and a `then`: a version adds `returned`; rolled back with 2 rows, then 1 row (both messages word
  for word, database unchanged), then none; `noDrift`, and `attack` finds nothing. The same by a new version instead of a rollback.
- [x] Run `go test ./internal/sqlplan` and the new integration tests. Expected: FAIL with `enum_value_removed` from the planner.
- [x] Take the loop over columns out of `enums`; fill `Gone` from the column as it was before the revision (`planner.firstOf`); word the message as in the spec:
  one value `takes "a" out of f in d:m, but 1 row has it; change that row first`, several `takes "a", "b" out of ..., but 2 rows have one of them; change those rows first`.
- [x] Run them again. Expected: PASS. Commit `feat: take a value out of an enum kept as text`.

### Task 2: Enum types (without access rules)

**Files:** create `internal/sqlplan/enums.go` (moves `enums` and `enumValues` there), `internal/sqlplan/enums_test.go`, `scalarsdb_enums_integration_test.go`;
modify `internal/sqlplan/diff.go`, `internal/sqlplan/plan.go`, `run_rollback.go` (the comment on `ADD VALUE`), `scalarsdb_default_integration_test.go`.

**Interfaces:**
- `planner.down bool`, set by `PlanRevision`.
- `planner.enums map[string][]string`: enum key to the values the type has by now, following renames; an entry goes with its type.
- `(p *planner) rebuild(s *physical.Schema, e *physical.Enum, values []string) []Statement`: rename to `scalars_old_enum`, `CREATE TYPE`, for each column of `s`
  with `Enum == e.Key` drop its default, `ALTER COLUMN ... TYPE ... USING c::text::type`, set the default that is in the database by then, `DROP TYPE`. Each `ALTER` has its `Rewrite`.
- `(p *planner) shrink() []Statement`: `rebuild` for each type of `p.last` that has values the models don't, and the counts for them. `steps` puts it after `defaults` and before `rules`.

- [x] Failing unit tests: the statements in that order; two columns in two tables; up only `ADD VALUE` for a value that is only added; down a rebuild with both sets of values
  in the step that adds one; `b` out in step 1 and back in step 3 gives no rebuild and no count; a rename of field, model and domain beside it uses the new names in the SQL and the old ones in the count;
  a copy that gets its own shorter list is counted.
- [x] Failing integration tests on both servers, one for each line of the Review Focus, and: rows keep their values, nullable stays NULL, unique and index are still there, refused with rows, `noDrift` after each,
  up and down twice. "a new word of an enum" in `scalarsdb_default_integration_test.go` goes down again too.
- [x] Run both. Expected: FAIL with `enum_value_removed` from the planner.
- [x] Implement. `TestEnumValueRemoved` becomes a test of the plan.
- [x] Run `go test ./...`, `go vet ./...`, `gofmt -l .` and all integration tests, split over processes. Expected: PASS, and no golden file changed.
  Commit `feat: take a value out of an enum type`.

### Task 3: Docs and handoff

**Files:** `README.md` (a short part "Values of an enum", with the limits of the spec), `CHANGELOG.md` (Unreleased), `docs/HANDOFF.md` (the deferred note on copies is closed),
`docs/superpowers/specs/2026-12-29-trial-gaps-design.md` (its line points to the new design).

- [x] Write them. Run the HTTP tests. Commit `docs: values taken out of an enum`.
- [x] A review of the whole branch by a fresh reviewer; fix what matters, each with a test that failed first.
- [x] Merge into `main`, push, wait for CI, delete the branch.

### Task 4: The other repos

- [x] `scalars-backend`: take the new scalars-db; a test that a run with such rows fails with `enum_value_removed` and changes nothing; all suites; push `main`.
- [x] `scalars-gui`: words for `enum_value_removed` beside those for `outside_limits` in `apps/web/components/studio/database/database-model.ts`, with the server's
  message shown (`DETAILED`); test first; handoff; all checks; push `main`.
- [x] Run the change test of the trial app again, with the refusal expected while rows have the value, and version 1's checks, `drift` and `roles` after the rollback.
  Its results stay on this computer.
