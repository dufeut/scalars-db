# Linked Rows Implementation Plan (scalars-db)

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development or superpowers:executing-plans. Steps use checkboxes.

**Goal:** `"read": "linked"` in the roles file: a person sees a row when they may read something that links to it, or added it.

**Architecture:** The word is data in `scalars_api.rights`. Each workspace table that a link leads to gets one function in `scalars_rules` that gives
the ids seen that way, and its `scalars_read` rule asks it once. Each table with such links gets a trigger that refuses a new link to a row that
isn't seen. Both are derived from the physical schema alone and go through the machinery of the status triggers (`statusTriggers`, `keepStatus`, `TempStatus`).

**Tech Stack:** Go, plpgsql, Postgres 16 and 18. **Spec:** `docs/superpowers/specs/2026-12-30-linked-rows-design.md`.

## Decided while planning

- **The check on new links is a trigger, not a row rule.** `Rules` names no field of the author's, as a rule that does keeps the field from being
  dropped or changed. A trigger's function names it late, and `keepStatus` follows renames already.
- **A linking row that the person added counts, also when they read its model by `linked`.** It is seen for being theirs. As `change` is at most `own`
  there, whoever may change a row always passes on what it links to. Any other row read by `linked` doesn't count.
- A database from an earlier build is refused with `api_not_prepared`, as before: its rules would lack the way in without a word.

## Global Constraints

- `linked` only for `read`; `change` and `delete` beside it are `own` or left out. `$members` and `$workspace` don't take it. All else is refused with role and model.
- Reach: `own`, then `linked`, then `all`. One role that gives `all` is enough.
- The refusal of a link is `42501`, with the same message whether there is such a row or not.
- Whoever reads the target by `all` or `own`, or not at all, links as today. Row rules don't bind the owner's login: neither does the trigger.
- The function runs once for each statement, and not at all for who reads `all`.
- In SQL: `pg_catalog.f(...)` with exact types, full names, `SET search_path = pg_catalog, pg_temp`.
- Public repository: nothing is copied from private ones; samples are invented. No tag.
- Branch `feat/linked-rows`. Integration tests on 16 and 18, split over parallel runs.

## Review Focus

- A revision that stops halfway, after a rename or a drop of a link: reading and linking still work, with the names of then (Task 3).
- An `UPDATE` that sends every field back unchanged, with a link that somebody else set to an unseen row: works (Task 3).
- A row that links to itself, added with an id of the person's choice: works (Task 3).
- One insert of several rows, one with an unseen link: all refused (Task 3).
- Two models that link to each other, and a model that links to its own: no recursion, one step only (Task 2).

## Tasks

### Task 1: the word, as data

**Files:** `internal/access/roles.go`, `access.sql`, `access.go` (`Version` 4, `Load`), `run_roles.go`, `internal/sqlplan/rules.go` (lines that empty rights),
`contract/scalars-roles-1.schema.json` and its example; tests `internal/access/roles_test.go`, `contract/contract_test.go`, `run_roles_integration_test.go`.

**Produces:**
- `access.Right.Linked bool`. `Own` holds `read` too then, so who knows only `Own` stays on the safe side.
- `(*Roles).Linked(roles []string, model string) bool`: `read` is allowed, for all by no role, and `linked` by one.
- Column `scalars_api.rights.linked boolean NOT NULL DEFAULT false CHECK (NOT linked OR 'read' = ANY (own))`.
- `scalars_api.reads_linked(model text) RETURNS boolean`, in the style of `all_rows`, granted to the signed-in role. False for `owner` and for who reads `all`.

- [ ] Unit tests, seen to fail:
  - `{ "read": "linked" }` and `{ "read": "linked", "add": "all", "change": "own", "delete": "own" }` fit, on `d:m`, `d:*` and `*`.
  - refused: `change`, `delete` or `add` with `"linked"`; `change: "all"` beside it; `$members`; `"Linked"`. The schema gives the same verdicts.
  - `Linked`: alone true; with a second role `own` true, with `all` false, with `owner` false; the closest line counts (`"*": linked`, `d:m: own` is false).
- [ ] Integration, seen to fail: `roles` says `read (linked)` in its changes and `own` to `linked` is a change; `reads_linked` agrees with `Linked` for the cases above;
  who has `own` can't give a role with `linked`, who has `linked` can't give `all`, each the other way round works; a model that goes leaves `linked = false`;
  a database without the column gives `api_not_prepared`.
- [ ] Build it: one more comparison in `may_give`, `allows` stays as it is. `go test ./internal/access ./contract` and `-run TestRoles` pass. Commit.

### Task 2: seeing

**Files:** create `internal/sqlplan/linked.go` and `linked_test.go`; `rules.go`, `status_plan.go`; create `scalarsdb_linked_integration_test.go`.

**Consumes:** `reads_linked`. **Produces:**
- `linksTo(s *physical.Schema, t *physical.Table) []inLink`, `type inLink struct { From, Record *physical.Table; Column string }`: every link to workspace table `t` from a
  workspace table, `Record` being the model's table (`From` itself, but for a join table). Ordered by table and column. The `owner` link of a join table isn't one.
- `linkedSQL(s, t, schema string) []string`: function `<schema>."<key> linked"() RETURNS SETOF uuid`, `STABLE SECURITY DEFINER`, revoked from `PUBLIC`, executable by the signed-in
  role; none without such links.
- `Rules(t, record, role, linked string)`: `linked` is the function's qualified name, `""` for none.

The function gives nothing unless `reads_linked(t)`. Then, for each link, the target's ids where the record is in the workspace of the request, the person may
`read` its model at all (asked without `can`, which raises), and `all_rows(model, 'read')` or the record's `created_by` is `sub()`. The rule becomes:

```sql
ws = (SELECT scalars_api.can(m, 'read')) AND ((SELECT scalars_api.all_rows(m, 'read')) OR created_by = (SELECT scalars_api.sub()) OR id IN (SELECT scalars_rules."d:m linked"()))
```

- [ ] Unit tests, seen to fail: a link to one, to many, both, from two models, to itself, from a `private` model and to a `shared` one (the last two: none).
  `sameRules` is false when a table gets its first link or loses its last. Golden files are made again and read through: only this changed.
- [ ] Integration test `TestLinkedReading` on both servers, seen to fail. Models: `desk:ticket` (`cover` to `desk:file`, `files` many), `desk:file` (`about` to `desk:ticket`, `copy_of` to
  itself), `shop:item` (`photo` to `desk:file`). Roles: `team`, `viewer` (`*` read, files `linked`), `asker` (tickets `own`, files `linked` + add + delete own). Expected:
  - viewer: files with a cover, a ticket or an item, and their own; not an unattached one, nor one of another workspace. Asker: the files of their own ticket only.
  - who reads neither tickets nor items: only their own files, and no error.
  - taken off everywhere, or its ticket deleted: gone at once. A copy of a seen file isn't seen; a copy that is their own passes its original on.
  - tickets `linked` as well as files: the circle gives no error, one step only.
  - nobody signed in, and somebody of another org: refused as today.
  - `EXPLAIN` for `team`: the function is `never executed`; for `viewer`, one loop.
- [ ] Integration test `TestLinkedRevisions`, seen to fail: a first and a last link added and removed; the file model, ticket model, field and domain renamed; two models swap names; a model
  goes from `workspace` to `private`. After each: viewer sees what they should and `noDrift` holds from Task 4 on.
- [ ] Build it. At the end of a revision: policies dropped, functions gone or changed are dropped, functions made, policies made. Between steps a function keeps its name and the model names that
  rights still use, and follows tables and columns. Both tests pass, and so do `-run 'TestOwn|TestStatus|TestAccess'`. Commit.

### Task 3: linking

**Files:** `internal/sqlplan/linked.go`, `status.go` (`statusTriggers`), `status_plan.go`; tests in `linked_test.go`, `scalarsdb_linked_integration_test.go`.

**Consumes:** `linksTo`, the function of the target. **Produces:** trigger `scalars_4_links`, `BEFORE INSERT OR UPDATE`, `WHEN row_security_active(table)`, function `"<key> links"`,
`SECURITY DEFINER`; on every table with a link to a workspace table, with a status or not.

For each link: when it isn't NULL, is new or changed (`IS DISTINCT FROM OLD`), isn't the row's own id, and `reads_linked(target)`: the target must be in its function or be the person's
own, else `RAISE` with `42501` and `new row violates row-level security policy for table "<table>"`.

- [ ] Integration test `TestLinkedHole` on both servers, seen to fail (today the link works and the file is read). As `asker`:
  - by the id of an unseen file: insert into the join table, a ticket with that `cover`, an update of `cover`, an item: `42501` each, and the file stays unseen.
  - an id that is nowhere, and one of another workspace: the same code and message.
  - upload, then attach both ways: works. A file that somebody attached to their ticket: works on another ticket of theirs.
  - the five lines of Review Focus that belong here.
  - `team`, a role with files `own`, and one without files at all: as before. The owner's login: free.
- [ ] Integration, seen to fail: a revision with a batched fill, stopped after the rename of `cover` (as `TestStatus…` does for partial revisions): reading, linking and the refusal work then, and after `apply` again.
- [ ] Build it; `statusTriggers` no longer ends at `t.Status == nil`, and `keepStatus` runs for tables without a status. All of `-run 'TestLinked|TestStatus|TestPartial'` passes. Commit.

### Task 4: `drift`

**Files:** `internal/drift/status.go`, `drift.go`; tests `scalarsdb_drift_integration_test.go`.

- [ ] Tests, seen to fail: no difference on the models of Task 2, nor on the random bundles; found: a function changed, dropped, or executable by `PUBLIC`; the trigger dropped or disabled; the read rule without the function.
- [ ] Build it: the copy's rules name the function of the real schema in the comparison (`realRules` now for policies too). `-run TestDrift` passes. Commit.

### Task 5: `attack`

**Files:** `internal/attack/attack.go`, `world.go`, `status.go`, comment in `inventory.go`; tests `scalarsdb_attack_integration_test.go`, `scalarsdb_breaks_integration_test.go`.

**Consumes:** `Roles.Linked`.

- [ ] Tests, seen to fail. The models and roles of Task 2: no findings, and tries for each link. Breaks, each noticed as a try that names the table, not only by drift:
  - the function gives every id; leaves out the workspace; leaves out `created_by`; leaves out the check on the right to read; gives nothing.
  - the trigger is gone; looks only at inserts; skips one link; `reads_linked` is always false (too little) or true.
  - `may_give` ignores `linked`.
- [ ] Build it. For who reads `t` by `linked`, reading somebody else's row is tried three ways: as the sample links it, with nothing that leads to it (0), and for each link
  alone. Expected is worked out from `Roles`, never from the database. For each link to such a table: an unseen row in a new row and in a changed one, `42501`. `covers` knows the order of reach.
- [ ] The number of tries of the existing apps changes only by these. `-run 'TestAttack|TestBreaks|TestStatusBreaks'` passes. Commit.

### Task 6: over HTTP, and the pages

**Files:** `scalarsdb_http_test.go`, `docs/access.md`, `contract/scalars-access-1.md`, `contract/README.md`, `docs/HANDOFF.md`, the design (header, and "Decided while planning").

- [ ] `TestHTTP`, seen to fail: through PostgREST, viewer lists files, embeds them in tickets, and gets 403 for attaching an unseen one.
- [ ] `access.md`: the word in the table of rights with the example of the design; where nothing links to a model it is the same as `own`; one step; the refusal. **When a role goes from `own` to
  `linked`, links made before count too.** A download link that was given out still works. The contract: a service asks *as the person* whether the row is seen, then gives the contents.
- [ ] Measure once more on 16 and 18 with 50,000 files; put the numbers in the design. More than 100 ms for a page of 100 files stops the work.
- [ ] All unit tests, all integration tests on both servers, `TestHTTP`, vet and gofmt pass. Commit.

### Task 7: does it do what it is for?

**Files:** only in `Documents/trials/inspections` (its own repository, no remote). The expenses trial is only read: its app is copied to a temporary folder there.

- [ ] Inspections: one line for `viewer` in the roles file. All 130 checks pass, X5 with them; 8 of 8 with two people; `attack`, `drift` and `roles` clean. `run.mjs weak` still fails checks.
- [ ] Expenses, in the copy: the same line, and one new check: an unattached receipt isn't seen, an attached one is, and not after it is taken off.
- [ ] Tickets, invented models: who asks sees the files of their own ticket and no others, and `attack` finds nothing.
- [ ] Notes in `results/README.md`; `docs/HANDOFF.md` says what was found. Commit both.

Afterwards: a review of the whole branch, its findings fixed, then merged into `main` and pushed by the git flow of `CLAUDE.md`.
