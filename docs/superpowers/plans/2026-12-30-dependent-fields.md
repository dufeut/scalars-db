# Dependent Fields Implementation Plan (scalars-db, Studio's JSON)

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development or superpowers:executing-plans. Steps use checkboxes.

**Goal:** `required_when` and `only_when` in the `$db` of a field: it must be filled in, or must be empty, depending on other fields of the row.

**Architecture:** Both words of a field become one `CHECK` of its table. The physical table holds these checks beside its columns. A revision drops the ones that it
touches first and writes them last, so that no step in between has to fit; rows that would break one at the end are counted before anything changes.

**Tech Stack:** Go, Postgres 16 and 18; TypeScript for Studio. **Spec:** `docs/superpowers/specs/2026-12-30-dependent-fields-design.md`.

## Decided while planning

- **One check for each field, `<table>_<field>_depends`,** with both words in it. Its name in the error says which field is wrong.
- **What a revision touches is unguarded while it runs:** a check goes at the start when its text, or the type or value of a field in it, changes. All others stay as they are.
  A row that the app writes meanwhile and that breaks the new rule stops the revision at its end, as with a limit: change the row, run it again.
- **`check` warns of a move that can hardly be made:** `change` looks at the row as it was, so where a status is locked, its reason can't be sent. An expense whose `change` asks
  for `draft` can't be rejected with a reason that belongs to the expense itself, nor a lost deal be reopened by emptying one. It is a warning, not a refusal, as the field may have been filled in
  before, or be empty already. The advice is to add the status to `change`, or to keep the reason on the decision's row.
- **Studio's JSON is in this plan,** as the trials make their bundles with Studio. An editor for the two words on the screen isn't.

## Global Constraints

- Conditions: `{ "<field>": [values] }` or `{ "<field>": "given" }`, fields of the row itself, all must hold. `"given"` nowhere else.
- `required_when`: `(cond) IS NOT TRUE OR field IS NOT NULL`. `only_when`: `field IS NULL OR (cond) IS TRUE`. An empty other field has none of the values.
- All refusals are those of the design, by `check`, with place and reason: the same verdicts in Studio (`contract/db-cases.json`).
- The checks hold for every login and without access rules. Nothing is ever emptied or filled in by them.
- `apply` and `rollback` say the field and how many rows, never a value of a row.
- Public repository: samples are invented. No tag, no release, no deployment.
- Branches `feat/dependent-fields` here and in `scalars-gui`. Integration tests on 16 and 18, in parts at the same time; never stop a run halfway without cleaning the test servers.

## Review Focus

- A new enum value and a rule that uses it in the same version, also where the enum is a Postgres type: counting must not ask the old type for the new value (Task 3).
- A version that fills both fields by `backfill`, one of them breaking the rule in between: works (Task 3).
- Two fields that each need the other: both sent in one request works (Task 2).
- An upsert that sends only one of the two fields for a row that is there: judged by the row as it is afterwards (Task 2).
- A row deleted elsewhere empties a link that `"given"` names: refused by `check` already, also when the link is made `set_null` later (Task 1).

## Tasks

### Task 1: reading and refusing

**Files:** create `internal/models/depends.go`, `depends_test.go`; `internal/models/status.go` (`statusFieldKeys`, `eachStatusName`, both keys through `keys`), `dbsettings.go`;
`contract/db-settings.json`, `db-cases.json`, `scalars-migrations-1.schema.json`, `README.md`.

**Produces:**
- `type Dependency struct { Field string; Required, Only []Given }`, `type Given struct { Field string; Values []string }`, `Values` nil for `"given"`.
- `DependenciesOf(f *jsonx.Object, d, m string, cat *catalog.Catalog) ([]Dependency, error)`: in the order of the fields; one that doesn't fit counts as none, as in `StatusOf`.
- `CheckDepends(...) error`, called beside `CheckStatus`.

- [ ] Cases in `db-cases.json`, seen to fail. Fit: the three of the design; both words on one field; two conditions; a boolean; a nullable enum; a field in a model without access; two fields that need each other.
  Refused, each with its place: a required field; `many`; inside an embedded model; itself; `"link.field"`; no such field; a list on a string; a value that the enum hasn't; an empty list; `"given"` on a required
  field; `"any"`; `only_when` with `default`; `required_when` and `only_when` that contradict; `required_when` with `"set": "never"`; on a `person`; on a link with `set_null`; `"given"` on either
  of these; `required_when` on a status that a `then` sets, from the model of the decision too.
- [ ] Unit tests, seen to fail: rename of a field, both ways; removing a named field is refused with the place; removing a named enum value is refused.
- [ ] Build it. `go test ./internal/models ./contract` passes. Commit.

### Task 2: the check

**Files:** `internal/physical/schema.go`, `build.go`, `names.go`, `warnings.go`; `internal/sqlplan/diff.go` (`tableBody`), `defaults.go` (probe); create `scalarsdb_depends_integration_test.go`; golden files.

**Consumes:** `DependenciesOf`. **Produces:** `physical.Table.Depends []*Depend`, `type Depend struct { Key, Name, Check string; Columns []string }`, `Key` the field's, `Columns` the keys of all columns
in it; `DependsName(table, column string) string`. The name joins the constraints that are checked for clashes.

- [ ] Unit tests, seen to fail: the exact text for each word, both together, a boolean, `"given"`, quotes in a value; names that are cut; a name that clashes. `Schema.Warnings`: the two moves of "Decided while planning", and none when `change` allows the status.
- [ ] Integration test `TestDepends`, seen to fail, on a new database with and without access. Models: `answer` (`result`, `comment` with `blank: false`), `deal` (`status`, `lost_reason`), `contract` (`ends_on`, `renews_months`).
  - `problem` without a comment: `23514` with `..._comment_depends`; with one: works; with `"  "`: refused by `blank`; an empty `result`: works.
  - `lost` and a reason in one `UPDATE`: works; a reason while `open`: refused; reopening with the reason still there: refused; with it emptied: works.
  - a `PATCH` of one field alone, both ways; the third and fourth line of Review Focus; the owner's login is bound too.
- [ ] Build it. The test passes, and so does `-run 'TestApply|TestDrift'`; `drift` says nothing on an untouched database, and names a check that was dropped or changed by hand. Commit.

### Task 3: revisions

**Files:** create `internal/sqlplan/depends.go`, `depends_test.go`; `plan.go` (first and last segment), `diff.go`, `outside.go`, `run.go` (message); `scalarsdb_depends_integration_test.go`.

**Consumes:** `Table.Depends`, `valueOf`. **Produces:** `(*planner).dependsBefore() []Statement`, `(*planner).dependsAfter() []Statement`; `Outside.Depends bool` for the message:
`revision 3 makes "comment" in d:answer depend on other fields, but 2 rows don't fit; change those rows first; nothing of the revision was applied`.

- [ ] Integration test `TestDependsRevisions`, seen to fail. Each up and down, with rows, `noDrift` after each: a rule comes, changes, goes; its field, the other field, the model and the domain renamed; two
  fields swap names; the other field's type changes; an enum value comes and goes; access added and removed; the field, the other field and the table removed; the first two lines of Review Focus.
- [ ] Rows that don't fit: `outside_limits` with the message above, and the database as before; rows that only the revision's own backfill makes fit: applied.
- [ ] `TestStoppedDepends`, as `TestStoppedLinked` does: stopped after each statement and run again, it ends in the same place. A row written between, which breaks the rule: the run stops and says so; after changing it, it ends.
- [ ] An unrelated revision writes no line about these checks (golden files).
- [ ] Build it. `-run 'TestDepends|TestStopped|TestCrash|TestEnum|TestLimits'` passes. Commit.

### Task 4: `attack`

**Files:** `internal/attack/samples.go`, `world.go`, `attack.go`; tests in `scalarsdb_depends_integration_test.go`.

**Consumes:** `Table.Depends`. **Produces:** `(a *attack) agree(t *physical.Table, row map[string]string) map[string]string`: the row with what its values need filled in from the samples, and emptied what they forbid. Every new row, and
every change of one column, goes through it: the companions go along in the same statement.

- [ ] Tests, seen to fail: `attack` on the three models, with access, roles `own` and `linked`, and a status with `moves`, `change` and `then` beside the rules: no findings, and no warning that the models before didn't have. A needed field
  for which there is no sample: `attack_needs_sample` with its name.
- [ ] The breaks of `TestBreaks`, `TestStatusBreaks` and `TestLinkedBreaks` are still noticed on models with these rules. A dropped check is noticed by its comparison with the models.
- [ ] Build it. The number of tries for models without these words doesn't change. `-run 'TestAttack|TestBreaks|TestStatusBreaks|TestLinked'` passes. Commit.

### Task 5: Studio's JSON (`scalars-gui`)

**Files:** `packages/schema-studio/src/core/db-rules.ts` (`RULES`, `namesFields`, the mapping of names), `db-checks.ts`, `describe.ts`, `missing.ts`; `schema/db-cases.json` and `schema/scalars-migrations-1.schema.json`, copied from
`contract/`; tests `db-checks.test.ts`, `db-rules.test.ts`, `describe.test.ts`.

- [ ] The copied cases fail; then the two words are read, refused, renamed and described, and a field that is named can't be removed before it is let go. Imports and exports keep them.
- [ ] Studio's own test suite, type check and lint pass. No SQL and nothing of a database is added. Commit in `scalars-gui`.

### Task 6: over HTTP, and the pages

**Files:** `scalarsdb_http_test.go`, `README.md` (a section "Fields that depend on another", after "Limits"), `docs/access.md` (the paragraph "What doesn't fit" and the advice on where a reason belongs), `docs/HANDOFF.md`,
`docs/research/2026-12-29-ideas-to-take.md` (line 4, with what it turned out to be), the design (header, "Decided while planning").

- [ ] `TestHTTPDepends`: 400 with `23514` and the name of the check; both fields in one `PATCH`: 200; an upsert.
- [ ] The pages say that a form has to check it itself, that spaces need `"blank": false`, and that nothing is emptied by itself.
- [ ] All unit tests, all integration tests on both servers, `TestHTTP`, vet and gofmt pass. Commit.

### Task 7: does it do what it is for?

**Files:** only in `Documents/trials/inspections`.

- [ ] Inspections: the trigger `z_has_comment` and its function go, one setting comes. All 130 checks pass, the one about spaces too; 8 of 8 with two people; both model changes; `attack`, `drift` and `roles` clean; `run.mjs weak` still fails checks.
- [ ] Deals and contracts, invented models: the rules of the design over the API, `attack` finds nothing.
- [ ] Notes in `results/README.md`, with the new number of handwritten lines. Commit.

Afterwards: one review of both branches, its findings fixed, then merged into `main` and pushed in both repositories by the git flow of `CLAUDE.md`. `scalars-backend` needs the new scalars-db before a Studio with this is
deployed; that is a separate step.
