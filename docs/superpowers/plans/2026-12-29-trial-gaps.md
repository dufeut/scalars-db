# Trial Gaps Implementation Plan (scalars-db)

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:executing-plans. Steps use checkboxes.

**Done 2026-12-29**, with a review; what it found is at the end of the design.

**Goal:** three of the trial's four gaps closed: rows that only their author changes, reports that pass `attack` and `drift`, linked rows that are kept.

**Architecture:** `"created_by": "own"` is read beside the conditions of a model but kept apart from them, as row rules enforce it, not the status
triggers. The view exemption is in the query of `attack.Inventory`, which `drift` uses too. `on_delete` of a `many` link sets the foreign key of
the join table's `target`; the planner already remakes a foreign key whose `OnDelete` changed.

**Tech Stack:** Go, Postgres 16 and 18. **Spec:** `docs/superpowers/specs/2026-12-29-trial-gaps-design.md`, parts 1 to 3. Part 4 (`blank`), Studio and
the second trial get plans of their own.

## Global Constraints

- Projects without the new settings keep the same SQL and checksums: golden files don't change.
- `access.sql` doesn't change, so `access.Version` doesn't either.
- `created_by` in `change` and `delete` takes only `"own"`; `on_delete` of a `many` link only `cascade` and `restrict`. All else is refused with the place.
- This repository is public: nothing is copied from private ones.
- No push, no tag.

## Review Focus

- An owner submits or withdraws somebody's expense, changing nothing but the status: 0 rows (Task 2).
- `then` approves somebody else's expense although its `change` is `"own"` (Task 2).
- The setting is added to, and removed from, a table that is there, with `many` links: the rules of the join table follow (Task 2).
- An `INSTEAD OF` trigger or a rule on a `security_invoker` view (Task 4).
- A workspace with attached files is deleted (Task 3).

## Tasks

### Task 1: `"created_by": "own"` in the models

**Files:** `internal/models/status.go`, `contract/db-settings.json`, `contract/scalars-migrations-1.schema.json`, `contract/db-cases.json`, `contract/README.md`;
tests in `internal/models/status_test.go` and `contract/contract_test.go`.

**Produces:** `StatusRules.ChangeOwn, DeleteOwn bool`. The lists `Change` and `Delete` never hold it, so no other reader of them changes.

- [ ] Tests, seen to fail:
  - fits: with a status, alone, in both keys, on a model without any status; `Change` then holds only the status.
  - refused, with place and key: in `add`; `"<link>.created_by": "own"`; `"created_by": "others"`, `["own"]` or `true` in `change`; `"status": "own"`; a model that is
    `shared` or `private`; a project without access.
  - renames of the model and its fields leave `created_by` alone (`eachStatusName`); `set_db` adds and removes it; the schema agrees.
  - `db-cases.json`: 3 that fit, 6 refused.
- [ ] Build it. `go test ./internal/models ./contract` passes. Commit.

### Task 2: the row rules

**Files:** `internal/physical/schema.go`, `build.go`, `internal/sqlplan/rules.go`; tests in `internal/sqlplan/rules_test.go`,
`scalarsdb_own_integration_test.go`.

**Consumes:** `ChangeOwn`, `DeleteOwn`. **Produces:** `physical.Table.Own []string`, some of `change`, `delete` in that order; a join table has `change`
when its record does.

- [ ] Unit tests, seen to fail: for an action in `Own` the rule ends in `AND <mine>`, without `scalars_api.all_rows`; the join table's add and delete rules too; `sameRules` is
  false when `Own` differs.
- [ ] Integration test `TestOwnOnModel` on both servers, seen to fail. `owner` and a role with `full` get 0 rows for somebody else's row when they: change a field, change only the
  status, delete it, remove one of its links. Adding a link to it gives `42501`. Their own row works. A row without `created_by` can't be changed by anybody, but by the
  owner's login. A decision with `then` approves somebody else's. Adding the setting in version 2 and rolling back changes the rules of both tables, and `drift` is clean each time.
- [ ] Build it. Both pass, golden files unchanged. Commit.

### Task 3: `on_delete` of a `many` link

**Files:** `internal/models/dbsettings.go` (`fieldValues`), `internal/physical/columns.go` (`join`), `contract/db-settings.json` (`"many_link": ["cascade", "restrict"]`), the schema,
`db-cases.json`, `contract/README.md`; `internal/physical` tests and a new `scalarsdb_keep_integration_test.go`.

- [ ] Tests, seen to fail: both values fit; `set_null`, `no_action` and an unknown word are refused; left out is `cascade`.
- [ ] Integration test `TestKeepLinked` on both servers: deleting an attached row gives `23503` in 16 and what 18 gives for `RESTRICT` (write down which); an unattached one goes; after its
  record goes, it can go; the record itself can be deleted; the whole workspace can. Version 2 switches `cascade` to `restrict` with rows there, rollback switches it back, `drift` is
  clean, no row changes. With and without access rules.
- [ ] One request through PostgREST in `scalarsdb_http_test.go`: the refusal is HTTP 409 on Postgres 18 as well. If it isn't, use `NO ACTION` for `restrict` here: it was tried too, and refuses
  the same with `23503`.
- [ ] Build it, commit.

### Task 4: views that read as the person who asks

**Files:** `internal/attack/inventory.go`; tests in `scalarsdb_attack_integration_test.go`, `scalarsdb_drift_integration_test.go`.

- [ ] Tests, seen to fail. No finding: a view with `security_invoker` `true` or `on`, for the signed-in role and for `_anon`; the same with `INSERT` granted. A finding: without the option; with it
  `false`; materialized; with the option and an `INSTEAD OF` trigger; with the option and a rule; one in `scalars_access`; one that belongs to the signed-in role; the plain view under an
  invoker view, when the role reaches it.
- [ ] One more test that proves the reason: the signed-in role writes into another workspace through the rule on an invoker view.
- [ ] In the query leave out `relkind = 'v'` whose option `security_invoker` is true and that has no `pg_trigger` and no `pg_rewrite` but its `SELECT` one. The finding for another view says
  `... reaches it; with (security_invoker = true) it would keep to the rules`. Commit.

### Task 5: attack, breaks, pages

**Files:** `internal/attack/attack.go` (`onlyOwn` adds `Table.Own`, for every role), `samples.go`, `status.go`, `scalarsdb_breaks_integration_test.go`, `docs/access.md`,
`CHANGELOG.md`, `docs/HANDOFF.md`.

- [ ] Breaks first, seen to be missed: the change, delete and link rules of a table with `Own` get back `all_rows(...) OR`; the foreign key of `target` becomes `CASCADE`. Then `attack` notices the first
  three as `owner` by trying, and `drift` all four.
- [ ] `attack` on a sample with both settings, a decision with `then` and a report: 0 findings, and no new `warning`.
- [ ] `docs/access.md`: the first sample gets `"created_by": "own"`; the settings table; how it differs from a status in `change`; whose rows nobody can change; `on_delete` for `many`; reports. It must
  still pass `TestStatusPage`. HANDOFF, "Next", item 0 says what is left.
- [ ] Everything, the slow parts beside each other in one call, each with its own log: `go test ./...`; `-tags=integration` split by package and by `-run` halves; `-tags=http -run '^TestHTTP'`. The
  two known tests that measure time are run again alone if they fail. Commit.

### Task 6: a look by somebody else

- [ ] One reviewer with fresh eyes reads the whole difference against the design, and the Review Focus line by line. What it finds and is real gets a failing test, then a fix. Commit.
