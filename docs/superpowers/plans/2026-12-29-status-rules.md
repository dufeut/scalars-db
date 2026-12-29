# Rules that depend on a status: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** eight settings under `$db` say when a row can be added, changed or deleted and how its status moves; Postgres enforces them.

**Architecture:** `models` reads and checks the settings without a database and renames what they name. `physical.Table.Status` holds
them by column key. The planner turns that into trigger functions in a schema of their own, `scalars_rules`, written at the end
of a revision beside the row rules, and earlier only where a step would break a function that is there. `drift` and `attack` use the same text.

**Tech Stack:** Go, pgx, PL/pgSQL, Postgres 16 and 18, PostgREST 18 (tag `http`).

**Spec:** `docs/superpowers/specs/2026-12-29-status-rules-design.md`

## Global constraints

- The keys: `add`, `change`, `delete`, `then` on a model; `moves`, `needs`, `matches`, `since` on a field. Anything else is refused as today.
- Refused, naming the place and the reason, code `unsupported_setting`: each misuse that the design lists under "The settings".
- Between two steps, a setting that doesn't fit counts as none; a whole version is checked strictly (as `unique`).
- Everybody through the API is bound, `owner` too; the login that owns the tables isn't. Only `since` is for everybody.
- Errors: `wrong_status`, `wrong_move`, `not_ready`, `changed_meanwhile` with `PT409`; `not_your_own` with `PT403`; `needs_read_committed` with
  `PT500`. The detail names model, field, status and allowed ones; for `changed_meanwhile` only the field.
- Adding is checked `AFTER INSERT`, never before. Functions: `SECURITY DEFINER` but for `since`, `SET search_path = pg_catalog, pg_temp`,
  every name qualified and quoted, every lookup by workspace and id, statuses compared as `::text`.
- Triggers, whose names are their order: `scalars_1_rules` (`BEFORE UPDATE OR DELETE`), `scalars_2_since` (`BEFORE INSERT OR UPDATE`),
  `scalars_3_added` (`AFTER INSERT`). The first and third have `WHEN (row_security_active('<table>'::regclass))`; none names a column.
- A bundle without the new keys gives exactly the SQL it gives today, and no schema `scalars_rules`: no golden file changes.
- No SQL is copied from other projects. `scalars` and `scalars-gui` get no code.

## Review focus

1. A revision that renames the status, the link or either model and has a `backfill`, up and down: runs, and the rules hold afterwards. (Task 2)
2. A run that stops after any statement and runs again: ends with the same rules, and an old table never has fewer than both its versions ask for. (Task 2)
3. An upsert (`resolution=merge-duplicates`) into a locked row or parent: refused as a change is. (Tasks 2 and 4)
4. Two people at once: two decisions, an answer added while its inspection is being finished, the last answer emptied at that moment. (Task 3)
5. Names and values with quotes, capitals, `%`, or 63 characters, and two models that swap names: each keeps its own rules. (Task 2)

### Task 1: the settings

**Files:** `contract/{db-settings.json,scalars-migrations-1.schema.json,README.md}`, `internal/models/{dbsettings,apply,step}.go`,
new `internal/models/status.go` and `status_test.go`

**Produces:**
```go
type Condition struct {        // one field that must have one of Values
	Link, Field string        // Link "" for the row's own
	Values      []string      // as text, also "true" and "false"
	Others      bool          // created_by of the linked row isn't one's own
}
type StatusRules struct {      // of one model
	Add, Change, Delete []Condition
	Never               bool                // delete: "never"
	Then                *Then               // Link, Status, From (the field whose value it becomes)
	Moves               map[string]map[string][]string // status field: from: to
	Needs               []Need              // Status, To, Below (key of the model), Link, Field, Values
	Matches             []Match             // Field, Link, Of
	Since               []Since             // Field, Status, Values
}
func StatusOf(f *jsonx.Object, d, m string, cat *catalog.Catalog) (*StatusRules, error) // what fits; never nil
func CheckStatus(f *jsonx.Object, d, m string, cat *catalog.Catalog) error              // strict, called by CheckDB
func renameInStatus(f *jsonx.Object, s Step) error  // rename_field, rename_model, rename_domain, whole file, both directions
func usedInStatus(f *jsonx.Object, d, m, field string) (place string, err error)        // for remove_field
```
Lists keep the order of the models file, so the SQL is the same each time.

- [ ] **Step 1: failing tests.**
  - `TestStatusFits`: the design's two JSON samples pass `CheckDB`, and `StatusOf` gives their values.
  - `TestStatusRefused`, a table of one change to these samples and part of its message. Conditions: an unknown field, two links away, a nullable or
    list or `string` field, a value the enum lacks, an empty list, `add` with an own field, `since` with a linked one, `"others"` outside `add` or on
    another field than `created_by`, `"sometimes"` for `delete`. `moves`: an unknown status, the same status as its target, no `"set": "later"`.
    `needs`: no link or two links from below; below without `add` or without `change` on this status, or one that allows the status in question.
    `then`: a value that is no status, a nullable or list link, no `add` on that status, a status with `needs`. `then`, `matches`, `"others"`: the link not
    `once`. `matches`: another type, a field that isn't `once`, one stored as `jsonb`. `since`: not `date_time`, required, not `never` with access.
    All but `since` on `shared`, `private` and without access; any on a virtual or embedded model.
  - `TestStatusFollowsRenames`: status field, link, `result`, both models and the domain renamed, each forward and reversed: every setting that
    names it follows, in its place, also in the other model. `TestStatusRemoval`: removing `status` while `decision` names it fails with
    `"expenses:decision" uses it in "add"; change that first`; between steps, a changed enum gives no rule and no error, and the version's end refuses it.
  - `TestSetDBStatus`: `set_db` with objects and `"never"`, from and to; an object for `unique`, `access` or `set` is refused; the bundles fit the schema.
- [ ] **Step 2:** `go test ./internal/models ./contract` fails: unknown setting `add`.
- [ ] **Step 3:** implement.
- [ ] **Step 4:** the same pass, then `go test ./...`. Commit `feat: rules on a status in the models`.

### Task 2: a row's own status, and the linked one

**Files:** `internal/physical/{schema,build,names}.go`, new `internal/sqlplan/status.go`, `internal/sqlplan/{diff,rules}.go`, tests beside
them, new `scalarsdb_status_integration_test.go`

**Consumes:** `StatusOf`. **Produces:**
- `Table.Status *models.StatusRules` (nil for none; a join table has its record's `Change` with `Link` set to `"owner"`)
- `func StatusSQL(s *physical.Schema, t *physical.Table, schema string) []string`: functions and triggers of `t`; `schema` is `"scalars_rules"`, or another name for `drift`
- `func (p *planner) status() []Statement`, called by `rules()`; `func (d *differ) keepStatus()`, at the end of `pre`

How:
- `status()` compares, for each table, `StatusSQL` before and after the revision. Of those that differ it first drops all triggers and functions,
  then makes them, so that swapped names don't clash. That covers both ends of a link. The schema is made with the first one and dropped with the last;
  `reservedSchema` knows it. Nobody gets USAGE on it or EXECUTE.
- `keepStatus()` writes a table's functions again, from the models after this step, when the step renames or drops a table or column that they name. If that
  gives fewer rules than before the step, the rest comes in `status()`, in the same revision.
- `delete: "never"` leaves `DELETE` out of the grant in `Rules`, and `sameRules` compares it.
- `change` compares column by column (`IS DISTINCT FROM`), without the own fields that it names.
- Linked rows are locked in the order of table and id, or two requests with two links could wait for each other.

- [ ] **Step 1: failing tests.** `TestStatusSQL` (unit): the text for the two samples; none for a bundle without. Integration, on 16 and 18, with the
  design's samples, each person through `at.By`:
  - `TestStatusOwnRow`: draft edited; submitted edited `PT409 wrong_status`; back to draft alone works and with a new title doesn't; the same value
    again is no change; `draft` to `approved` `wrong_move`, also for `owner`; a delete of draft and one submitted refuses both; never deleted: `42501`;
    a row of somebody else that the roles hide is skipped and tells nothing; the owner's login can do each of them
  - `TestStatusLinkedRow`: add, change and delete under draft and finished; a changed link checks both ends; an empty link holds; a link to nothing or to
    another workspace gives `23503`, whatever the status there; join tables, add and delete; deleting the parent takes rows below that nobody could delete
  - `TestStatusTellsNobody`: a person without the right to add gets `42501` and never `wrong_status`
  - `TestSince`: enters, stays, leaves, enters again; by the owner's login with a time of its own; a row from before the setting is untouched by an
    update; without access rules; rejected back to draft works and empties `closed_at` (order of the triggers)
  - `TestStatusUpsert` (focus 3), `TestStatusOddNames` (focus 5)
  - `TestStatusMoves` (focus 1): each rename, with a `backfill` of another field in the same revision, up, down, up
  - `TestStoppedStatus` (focus 2), as `TestStoppedDefaults`: after each stop, a locked row of an old table is still locked
- [ ] **Step 2:** `go test ./internal/sqlplan` and `go test -tags=integration -run 'TestStatus|TestSince|TestStoppedStatus' .` fail: the edit works.
- [ ] **Step 3:** implement.
- [ ] **Step 4:** they pass, and `go test ./...` without a changed golden file. Commit `feat: the database keeps to the status`.

### Task 3: approving and finishing

**Files:** `internal/sqlplan/status.go`, `scalarsdb_status_integration_test.go`

**Consumes:** all of Task 2. `then` updates the linked row in `scalars_3_added`, which has it locked `FOR NO KEY UPDATE`; without `then` it's `FOR SHARE`.

- [ ] **Step 1: failing tests.**
  - `TestDecision`: an admin without the right to change expenses approves: 1 row, status `approved`, `closed_at` filled; a second decision, and two in one
    statement, `wrong_status`; `submitted` to `approved` by hand `wrong_move`; one's own `PT403 not_your_own`, also for `owner`; an expense with no
    `created_by` can be decided by anybody; an old or missing amount `changed_meanwhile`, whose detail doesn't hold the amount
  - `TestFinishing`: an empty answer `not_ready`; all answered works; no answers works; `REPEATABLE READ` and `SERIALIZABLE` give
    `PT500 needs_read_committed`, and other changes at these levels still work
  - `TestStatusRaces` (focus 4), two connections, the second seen waiting in `pg_stat_activity` before the first commits, never by a pause: two approvers; the
    amount changed during a decision; an empty answer added, and an answer emptied, while finishing. Each ends with one outcome and one error, no deadlock.
  - `TestStatusSpeed`: finishing an inspection with 50,000 answers uses the index of the link (`EXPLAIN` of the same lookup), not a time limit
- [ ] **Step 2:** they fail: the status stays `submitted`.
- [ ] **Step 3:** implement.
- [ ] **Step 4:** they pass on 16 and 18. Commit `feat: a decision moves the status, and finishing waits for the rest`.

### Task 4: drift, attack and check

**Files:** `internal/drift/{drift,access}.go`, `internal/attack/{attack,samples,inventory}.go`, `internal/physical/warnings.go`,
`scalarsdb_breaks_integration_test.go`, `scalarsdb_status_integration_test.go`, the tests of `drift`

- `drift` makes `StatusSQL` for the temporary table in a schema `scalars_drift_rules`, inside its savepoint, and puts the real names back before it
  compares, as `Platform` does. It never touches or locks the real tables. It looks at triggers whose function is in `scalars_rules`, and at the functions there.
- `attack` puts rows, as the owner, in a status that allows the try; then the same tries again from one that forbids it, which must give the code
  of that rule. A `PT409` for somebody whose role forbids it anyway is a finding: it tells a status.
- `check` warns: `expenses:expense.status: nothing leads to "archived"`, when no default, move or `then` does and the status has `moves`.

- [ ] **Step 1: failing tests.**
  - `TestStatusDrift`: clean after up, down and up; a trigger dropped, disabled or with another `WHEN`, a function with another body, one more function
    in `scalars_rules`: each reported; a trigger of the author's isn't
  - Breaks, on the design's samples, each noticed: each of the three triggers dropped; adding checked `BEFORE INSERT`; each error of the list taken
    out of its function; a function that isn't `SECURITY DEFINER`; `DELETE` granted on `decision`; the lookup without the workspace
  - `TestAttackKnowsStatus`: the samples give no finding, also when each model links to itself or to two parents
  - `TestStatusWarnings`: the text above, and none for the samples
- [ ] **Step 2:** they fail: nothing is noticed.
- [ ] **Step 3:** implement.
- [ ] **Step 4:** they pass, with every older break. Commit `feat: drift, attack and check know the rules on a status`.

### Task 5: the three apps, HTTP and pages

**Files:** `internal/bundletest/apps/*.models.json`, `scalarsdb_apps_integration_test.go`, `scalarsdb_http_test.go`,
`contract/scalars-access-1.md`, `docs/{access,postgrest,HANDOFF}.md`, `README.md`, `CHANGELOG.md`, the design's status line

- [ ] **Step 1: failing tests.**
  - Expenses, inspections and tickets get the rules of the design's table. Each case marked `byStatus` loses its mark. `backend-template`
    skips locked rows and we refuse the whole request, so a case over many rows becomes one case for each row, with the same total. The decision marked
    `byLink` (`admin` on `#12`) and the owner's `DELETE` of a decision now give 0 and lose theirs. The two of tickets that depend on `internal` keep
    theirs, as do the other `ownerFree` ones, one row each. The rows to decide on become `submitted`.
    `testApp` accepts `PT409` and `PT403 not_your_own` where 0 rows are wanted. New cases: payments, templates, moves back.
  - `TestHTTPStatus`: 409 and 403 with `message` and `details` for each error; a decision by `POST` and the expense read back; a merge-duplicates upsert into
    a finished inspection 409; a `PATCH` of many rows with one locked changes none; `/rpc/` of a rules function 404.
- [ ] **Step 2:** they fail.
- [ ] **Step 3:** the models, then the pages: a part "Rules on a status" in `docs/access.md` with the settings, both samples and one ordinary trigger for what
  doesn't fit ("at least one answer"); the errors in the contract; the lines in the older pages that say an app needs triggers for this.
- [ ] **Step 4:** every suite, `go vet` for each tag, the HTTP and stress tests. Independent suites run at the same time.
  Commit `feat: the three apps keep to their status`.

### At the end

One fresh reviewer for the whole branch with "Review focus"; one pass of fixes, each with a test that failed first; merge into `main`
with the design, the research and this plan; push `main`; no tag.
