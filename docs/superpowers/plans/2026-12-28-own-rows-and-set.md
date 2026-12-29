# Own Rows, `created_by` and `set` Implementation Plan (`scalars-db`)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A role can be limited to the rows a person added, a field can be fixed after it is given, and the access of three real apps is written in this JSON to show what it can and can't say.

**Architecture:** `created_by` is one more column of the platform's in each `workspace` table, like `workspace_id`. Row rules always hold both cases (all rows, or one's own), and the roles in the database decide which, so roles still change without a migration. `set` is only which columns the signed-in role may add and change: Postgres's own column rights, no trigger.

**Tech Stack:** Go, pgx, Postgres 16 to 18. No new module.

**Spec:** `docs/superpowers/specs/2026-12-28-access-and-unique-design.md`, "Revision 2".

**Not here:** `access: org` (only a clear refusal), rules that depend on a status or on a linked row, default values, Studio, `api-gateway`.

## Global Constraints

- Projects without `access` keep the same SQL and golden files, byte for byte. Those of `desk` change.
- `own` is always who created the row. `add` is only `all`. An action left out isn't allowed. `change` and `delete` reach no further than `read`.
- Of several roles, the widest counts for each action. `owner` may do everything to every row; `set` binds `owner` too.
- `$members` and `$workspace` know only `all`.
- `created_by`: `text`, may be empty, filled from the token's `sub`, no link, never writable through the API, readable. A row without it is nobody's own.
- `set`: `once` (add only), `later` (change only), `never` (neither).
- No rule names an author's field, but for the two links of a join table, which are its only columns.
- Tests run on Postgres 16 and 18. Test databases and roles as in `internal/accesstest`.
- Nothing is tagged.

## Facts tried on 2026-12-28 with Postgres 18, in a throwaway database

| Tried | Answer |
| --- | --- |
| `(SELECT all_rows(..)) OR created_by = (SELECT sub())` | only one's own rows; an empty `created_by` is nobody's |
| adding with `RETURNING created_by`, when one may read only one's own | works, and gives one's own id |
| sending `created_by`, or a column that isn't granted | refused, 42501 |
| a join table's rule that looks at its owner row with `EXISTS` | shows and accepts only links of one's own rows |
| `ON CONFLICT DO UPDATE` on another person's row | refused |
| dropping the owner's table while the join table's rules name it | refused, as already for its foreign key; works after or together with the join table |

Not tried: "reads all, changes own" (Task 3 does), and all of it on 16.

A join table has no `created_by`: its links are part of the record. Whoever may change only their own tickets may change only the links of those. Models files have no default values, so a field that is `later` or `never` must be nullable: it starts empty.

## Review Focus

1. A person with two roles, one with `own` and one with `all` for the same action: `all` counts, and it doesn't spill to other actions.
2. Links of a record that isn't one's own: neither seen, added nor removed through the join table.
3. Somebody who hands out roles and has `own` themselves: they can't give `all`, nor touch the row of somebody who has it.
4. A field whose `set` changes between versions, both ways and on rollback: the rights follow, rows stay.
5. A database made by an earlier build, whose tables have no `created_by`: a clear refusal and not half an upgrade.

---

### Task 1: the roles file says whose rows

**Files:**
- Modify: `internal/access/roles.go`, `contract/scalars-roles-1.schema.json`, `contract/scalars-roles-1.example.json`
- Test: `internal/access/roles_test.go`, `contract/contract_test.go`

**Interfaces:**
- Produces: `Right{Role, Model string; Actions, Own []string}`, with `Own` the part of `Actions` that is only for one's own rows, in the order of `Actions`, never nil; `(*Roles) OwnOnly(roles []string, model string) []string`: what these roles together may do only with their own rows. `Of` stays as it is and includes those.

- [ ] **Step 1: Write the failing tests.** Accepted: `{"read":"all","add":"all","change":"all","delete":"own"}` gives `Actions` all four and `Own` `["delete"]`; `{"add":"all"}`; `{"read":"own"}`; the four short words, with an empty `Own`. Refused, with these words in the message: `["read"]` ("a list is now an object"), `{}` (`write "none"`), `{"add":"own"}` ("add is only \"all\""), `{"read":"own","change":"all"}` and `{"change":"own"}` ("reach"), `{"read":"others"}`, `{"see":"all"}`, `{"read":"own"}` for `$members` and `$workspace`. `OwnOnly`: roles `a` (`read own, delete own`) and `b` (`read all`) give `["delete"]`; `owner` gives none; the closest line counts alone. The JSON schema accepts and refuses the same cases, but for `reach`, which it may leave to the program if `if/then` can't say it.
- [ ] **Step 2: Run.** `go test ./internal/access ./contract` Expected: FAIL.
- [ ] **Step 3: Implement.** The list goes.
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit.** `feat!: the roles file says whose rows`

### Task 2: `created_by` and `set` in the models

**Files:**
- Modify: `internal/physical/{schema,build,columns}.go`, `internal/models/{access,dbsettings}.go`, `contract/db-settings.json`, `contract/README.md`, `internal/sqlplan/{moves,drops,diff}.go`
- Test: `internal/models/access_test.go`, `internal/physical/build_test.go`

**Interfaces:**
- Produces: `physical.AuthorKey = "$author"`; `physical.Column.Set string` (`""`, `once`, `later`, `never`); `models.SetOf(f *jsonx.Object, d, m, name string) string`, which between two steps gives `""` where it doesn't fit, as `Person` does; `(*Column) Platform() bool`, true for `id`, `$workspace` and `$author`, in place of the comparisons by hand.

- [ ] **Step 1: Write the failing tests.** A `workspace` table has `created_by text DEFAULT scalars_api.signed_in()`, right after `workspace_id`; join tables, `shared` and `private` ones have none. Refused in a whole version, with the field's place: a field `created_by`, also by way of an embedded model stored as columns; `set` with another value; `set` in a project without `access`, on a `shared` or `private` model, on a many link, or inside an embedded model; `later` and `never` on a required field ("no default values, so it must be nullable"). `set` on an embedded field stored as columns holds for each of its columns. `"access": "org"` is refused with "reserved, not built yet".
- [ ] **Step 2: Run.** `go test ./internal/models ./internal/physical` Expected: FAIL.
- [ ] **Step 3: Implement.** A new `created_by` gets its default in a second statement, as `workspace_id` does. Losing the column is no data loss to warn about: access can only change while the table is empty.
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: created_by, and fields that are given once or later`

### Task 3: the rules in the database

**Files:**
- Modify: `internal/access/{access.sql,access.go}`, `internal/sqlplan/rules.go`, `run_roles.go`, golden files of `desk`
- Test: `internal/access/access_integration_test.go`, `internal/sqlplan/{rules,access}_test.go`, `run_roles_integration_test.go`, `scalarsdb_access_integration_test.go`

**Interfaces:**
- Consumes: Tasks 1 and 2.
- Produces: `scalars_api.rights.own text[] NOT NULL DEFAULT '{}'`, with `own <@ actions` and no `add` in it; `scalars_api.all_rows(model text, action text) RETURNS boolean`: whether one of the user's roles in the workspace of the request allows it for all rows; `scalars_api.signed_in()` granted to the signed-in role, for the default; `access.Version = 3`.

Rules of a model's table, for reading, changing and deleting:

```sql
workspace_id = (SELECT scalars_api.can('desk:ticket', 'delete'))
  AND ((SELECT scalars_api.all_rows('desk:ticket', 'delete')) OR created_by = (SELECT scalars_api.sub()))
```

Rules of a join table `j` of `t` are the same, with the second part looking at the record: `EXISTS (SELECT FROM t p WHERE p.workspace_id = j.workspace_id AND p.id = j.<owner> AND p.created_by = (SELECT scalars_api.sub()))`. For adding and deleting links the action is `change`, as now.

- [ ] **Step 1: Write the failing tests,** as the signed-in role with real claims. Role `agent` (`read all, add all, change own, delete own`): sees both tickets, an `UPDATE` without a condition touches one, a `DELETE` without a condition one. Role `asker` (`read own, add all`): sees one, adds one and reads it back. `created_by` is the caller's; sending or changing it is refused; a row the owner's login adds has none and only `all` reaches it. Links: Review Focus 2. Two roles: Review Focus 1. `may_give`: Review Focus 3. `set`: for each value, adding and changing the column alone, as `owner` too; `set` changed up and down: Review Focus 4. A person's row emptied by `set_null` still works for a field that is `once`. A model that goes empties `own` with `actions`. Removing a model with a many link, a many link alone, and changing a model from `workspace` to `shared` while empty all still apply and roll back. A database with version 2 is refused by `apply` with "made by an earlier build", and nothing changes. `roles --check` writes `delete (own)`.
- [ ] **Step 2: Run,** both servers at once. Expected: FAIL.
- [ ] **Step 3: Implement.** `INSERT` is granted for columns whose `Set` is `""` or `once`, `UPDATE` for `""` or `later`; without any changeable column there is no `UPDATE`. `sameRules` looks at `Set` too.
- [ ] **Step 4: Run** the same, then the golden files again and read their difference: only `desk`. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: rules for one's own rows`

### Task 4: `attack` and `drift` know them

**Files:**
- Modify: `internal/attack/{attack,samples}.go`
- Test: `scalarsdb_attack_integration_test.go`, `scalarsdb_breaks_integration_test.go`, `scalarsdb_drift_integration_test.go`

**Interfaces:**
- Consumes: `Roles.OwnOnly`, `Column.Set`.

Each workspace's row belongs to its `staff`. For an action that a person may do only with their own rows, the try with that row must touch nothing, and a second one, with `created_by` of the row (or of a join table's record) set to them before, must work.

- [ ] **Step 1: Write the failing tests.** `desk` gets a role with `own` and fields with each `set`, and `attack` has 0 findings. Then breaks, each noticed at the right table and action:

| Break | Noticed as |
| --- | --- |
| `all_rows` always true | reading, changing and deleting another person's row works |
| the reading rule without its second part; the same for changing, for deleting | that action |
| the join table's rule without its second part | links of another person's record |
| `GRANT INSERT (created_by)`; `GRANT UPDATE (created_by)` | writing `created_by` |
| `GRANT UPDATE` of a field that is `once`; `GRANT INSERT` of one that is `later`; either of one that is `never` | writing it |
| `created_by` without its default | one's own new row can't be read back |
| `may_give` that ignores `own` | giving more than one has |

`drift` names a right on a column that `set` doesn't give, and a rule that lost its second part.
- [ ] **Step 2: Run.** Expected: the 0 findings and each break FAIL.
- [ ] **Step 3: Implement.** Adding uses only the fields one may add, changing only those one may change; a field one may not write is tried alone and must be refused.
- [ ] **Step 4: Run** both suites on both servers. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: attack tries own rows and fixed fields`

### Task 5: three real apps

**Files:**
- Create: `internal/bundletest/apps/{tickets,expenses,inspections}.{models,roles}.json`, `internal/bundletest/apps.go`, `scalarsdb_apps_integration_test.go`
- Modify: the design document, "How we know that it is enough"

**Interfaces:**
- Produces: `bundletest.App(name string) (bundle, roles []byte)`.

The source is `backend-template/apps/<app>/{app.json,metadata/databases/default/tables/*.yaml}`; the files there stay as they are. Files and lists made by hand (`*_files`, `unanswered`, `to_reimburse`, `inspection_results`, `open_problems`) are left out. Roles are `admin`, `member` and `viewer`; `owner` is built in. For tickets:

```json
{
  "admin":  { "tickets:ticket": "full",
              "tickets:reply": { "read": "all", "add": "all", "change": "own", "delete": "all" } },
  "member": { "tickets:ticket": { "read": "all", "add": "all", "change": "all", "delete": "own" },
              "tickets:reply": { "read": "all", "add": "all", "change": "own", "delete": "own" } },
  "viewer": { "tickets:ticket": { "read": "own", "add": "all" } }
}
```

- [ ] **Step 1: Write the failing tests.** For each app `attack` gives 0 findings. And a table of who may do what, taken from the YAML files and not from our roles, each line with its source file: person, action, row (own or another's), field if one, wanted. At least: a viewer sees only their own ticket and can't change it; a member deletes only their own ticket; an admin can't change another's reply; `ticket_id` and `internal` of a reply can't change; `status` can't be sent with a new ticket; `solved_at` never; nobody but the author changes an expense, an admin included; only admins decide and pay; a decision never changes; a member deletes only their own inspection.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Write the files.** A rule of the YAML files that can't be written stays in the table, marked with why, and the test shows what happens instead.
- [ ] **Step 4: Write the list into the design document,** one line for each rule that can't be written. Expected are: deleting and editing by status; deciding on one's own expense; a viewer's replies to their own ticket, and hiding internal ones; a first value for `status`; and that `owner` isn't bound by `own`, unlike in these apps. Anything else is a finding to tell the owner before Studio.
- [ ] **Step 5: Run** both servers. Expected: PASS.
- [ ] **Step 6: Commit.** `test: the access of three real apps`

### Task 6: the pages

**Files:**
- Modify: `docs/access.md`, `docs/postgrest.md`, `contract/scalars-access-1.md`, `contract/README.md`, `CHANGELOG.md`, `docs/HANDOFF.md`, `scripts/front-zitadel.migrations.json` or its roles if they use a list

- [ ] **Step 1: Write** in `docs/access.md`: the object, `own`, `created_by`, `set`, and what they don't do: a person who sees only their own rows can still learn from a refusal that a unique value is taken in their workspace, or that a linked id exists there; `created_by` stays when somebody leaves; rows of a program have none. The status line of the design: Revision 2 is built, but for `org`.
- [ ] **Step 2: Run everything, in parts at the same time:** `gofmt -l .`, `go vet` with the tags `integration`, `http` and `integration stress`, `go test ./...`, both suites on both servers, `go test -tags=http`. One HTTP test more: with PostgREST, `Prefer: return=representation` on a new row for somebody who reads only their own. Expected: PASS.
- [ ] **Step 3: Commit.** `docs: own rows and fields that are given once`

Then one review of the whole branch by a fresh reviewer, with "Review Focus".

## Calls made in this plan

1. **Links of a record follow the record.** Otherwise `change: own` would let people change the tags of others' tickets.
2. **`later` and `never` need a nullable field,** as there are no default values. A setting for a first value (`"status": "open"`) is worth a design of its own; without it apps see an empty status.
3. **`set` isn't for many links,** whose links are added after the record anyway, nor inside embedded models.
4. **A database made by an earlier build is refused.** There are only test databases, so no upgrade is written.
5. **No index on `created_by`.** It can come when a real app is slow.
6. The table for the three apps comes from their own rules and not from our JSON, or it would only prove that we can copy ourselves.
