# scalars-db core and CLI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go library that applies `scalars-migrations/1` bundles to Postgres (apply, rollback, status, plan, check), and the `scalars-db` CLI over it.

**Architecture:** The root package `scalarsdb` takes a `Job` and runs it. Under it: `internal/bundle` reads and verifies bundles; `internal/models` replays steps on the models file and resolves fields; `internal/physical` turns a models file into Postgres tables; `internal/sqlplan` turns one step into SQL by diffing the physical schema before and after it, using the step for renames and backfill; `internal/history` keeps the applied state and the lock. The worker and agent shells are later work; nothing here prints, exits or reads the environment except `cmd/scalars-db`.

**Tech Stack:** Go 1.24+, `github.com/jackc/pgx/v5` (pgxpool), `github.com/santhosh-tekuri/jsonschema/v6`, `github.com/cyberphone/json-canonicalization`, `github.com/spf13/cobra`. Postgres 16+ (18 for `id_default: uuidv7`). Docker for integration tests.

**Spec:** `docs/superpowers/specs/2026-12-08-scalars-db-design.md`

## Global Constraints

- Module `github.com/dufeut/scalars-db`; binary `scalars-db`; root package name `scalarsdb`.
- Postgres 16 or newer. `id_default: uuidv7` emits `DEFAULT uuidv7()`, which exists from Postgres 18; on an older server the run refuses with `unsupported_server` before changing anything.
- Every identifier is double-quoted. A name over 63 bytes becomes its first 54 bytes (cut at a UTF-8 boundary) + `_` + the first 8 hex chars of sha256(full name).
- Column types and checks come only from the embedded scalars catalogue (`dist/scalars.json` of scalars commit `810c241`, version `0.10.0`); `$db` keys and values only from `contract/db-settings.json`. Anything else is refused, never ignored.
- Checksum: `checksum(N) = sha256_hex(JCS(content(N)) + checksum(N-1))`, `content(N) = { version, message, createdAt, scalarsVersion, up, snapshot }`, the chain seeded by `"genesis"` before version 1.
- Backfill batch size 5,000 rows; batched `UPDATE`s run outside a transaction and are safe to repeat (`WHERE <col> IS NULL`).
- The core never prints, calls `os.Exit`, parses flags or reads environment variables. Only `cmd/scalars-db` does.
- Unknown JSON keys in a bundle are ignored at runtime (the format's rule).
- Conventional commits (`feat(plan): ...`, `test(runner): ...`); each commit ends with the session's attribution lines.
- Integration tests use build tag `integration` and `SCALARS_DB_TEST_URL` (Postgres 16) / `SCALARS_DB_TEST_URL_18`; a test whose URL is unset is skipped. Each test makes its own database and drops it.
- Docker is installed on the dev machine but may not be running; start Docker Desktop before `docker compose`.

## Review Focus

- **A run interrupted mid-backfill** (process killed between batches): the next `apply` resumes that revision from its first unfinished segment and finishes it; `status` shows it `partial` in between. Pinned in Task 10.
- **Two `apply` runs at once on one database:** the second waits for the lock, then finds nothing pending and applies nothing; with a short `LockTimeout` it fails `lock_timeout`. Pinned in Task 9.
- **A database part-way through a bundle** (at v3 of a v2→v4 bundle): only v4 runs; at v1 it refuses `behind_bundle`. Pinned in Task 10.
- **A required field added without backfill to a table with rows:** the revision fails `backfill_required`, its transaction rolls back, the database and history are as before. Pinned in Task 10.
- **Reserved words and long names** (`order`, `user`, a 70-byte model name): quoted, and hashed to 63 bytes, the same name every time. Pinned in Task 7.

---

## File structure

```
go.mod
docker-compose.test.yml          postgres:16-alpine on 54316, postgres:18-alpine on 54318
.github/workflows/test.yml       go vet, go test, integration against both services
contract/                        the bundle format, moved from scalars-gui
  README.md                      copied, plus a line that this is now the home
  scalars-migrations-1.schema.json
  db-settings.json               the $db catalogue, language-neutral
  examples/*.migrations.json     the three samples
  contract.go                    embeds the above (package contract)
internal/errs/errs.go            Error type and codes
internal/jsonx/                  ordered JSON objects, canonical form
internal/catalog/                embedded scalars.json + scalars.sql, the column rule
internal/bundle/                 parse, schema-validate, checksums, checks
internal/models/                 step replay, rewrites, field resolution, $db checks
internal/physical/               models file → Postgres schema description, names
internal/sqlplan/                step → SQL, segments, golden tests
internal/history/                scalars_db tables, advisory lock
scalarsdb.go, job.go, run_*.go   the public API (package scalarsdb)
cmd/scalars-db/main.go           the CLI
docs/HANDOFF.md                  state and easy-to-break rules
```

---

### Task 1: Repo, contract and errors

**Files:**
- Create: `go.mod`, `contract/*` (copy from `../scalars-gui/packages/schema-studio/schema/`), `contract/db-settings.json`, `contract/contract.go`, `contract/contract_test.go`, `internal/errs/errs.go`, `docker-compose.test.yml`, `.gitignore`

**Interfaces:**
- Produces: `contract.Schema []byte`, `contract.DBSettings []byte`, `contract.Examples embed.FS` (paths `examples/<name>.migrations.json`); `errs.Error{Code Code; Version int; Step int; Message string; Err error}` with `Error() string` (`"<code>: <message>"`), `Unwrap() error`; `errs.New(code Code, format string, args ...any) *Error`; codes as `const` of type `Code string`: `invalid_bundle`, `checksum_mismatch`, `snapshot_mismatch`, `has_problems`, `unsupported_setting`, `unsupported_change`, `unsupported_backfill`, `scalars_too_old`, `scalars_missing`, `project_mismatch`, `behind_bundle`, `ahead_of_bundle`, `ahead_of_target`, `rollback_beyond_bundle`, `partial_revision`, `destructive_not_confirmed`, `backfill_required`, `enum_value_removed`, `unsupported_server`, `lock_timeout`, `sql_failed`.

`contract/db-settings.json` (from Studio's `src/core/db.ts`; default value first):

```json
{
  "project": {
    "tables": ["prefix", "schema"],
    "id_default": ["app", "uuidv7"],
    "domains": ["true", "false"]
  },
  "field": {
    "store": { "value": ["jsonb", "columns"], "list_of_plain": ["jsonb", "array"] },
    "on_delete": { "link": ["no_action", "restrict", "cascade"], "nullable_link": ["no_action", "restrict", "cascade", "set_null"] }
  }
}
```

- [ ] **Step 1: Write the failing test** `TestExamplesMatchSchema` in `contract/contract_test.go`: compile `contract.Schema` with jsonschema/v6 and validate every file in `contract.Examples`; also `TestDBSettingsShape`: `project.tables[0] == "prefix"`, `field.on_delete.nullable_link` has 4 entries.
- [ ] **Step 2: Run** `go test ./contract/` — Expected: FAIL (package missing).
- [ ] **Step 3:** `go mod init github.com/dufeut/scalars-db`, copy the contract files, write `contract.go` (`//go:embed`), `errs.go`, the compose file (two services, `POSTGRES_PASSWORD=postgres`), and add to `contract/README.md` a first line: "This folder is the home of the format; scalars-gui tests against this copy."
- [ ] **Step 4: Run** `go test ./contract/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(contract): bundle format moves here, with the $db catalogue`

### Task 2: Ordered JSON and canonical form

**Files:**
- Create: `internal/jsonx/jsonx.go`, `internal/jsonx/jsonx_test.go`

**Interfaces:**
- Produces: `type Object struct` (unexported keys slice + map) with `NewObject() *Object`, `Keys() []string`, `Get(k string) (any, bool)`, `Set(k string, v any)` (appends if new), `Insert(k string, v any, at int)`, `Delete(k string)`, `Rename(from, to string)` (keeps position), `Clone() *Object` (deep), `Len() int`. Values are `nil`, `bool`, `json.Number`, `string`, `[]any`, `*Object`. `Decode(b []byte) (any, error)` (uses `json.Decoder.UseNumber` and the token stream), `Marshal(v any) ([]byte, error)` (key order kept), `Canonical(v any) ([]byte, error)` (Marshal then `jsoncanonicalizer.Transform`), `Equal(a, b any) bool` (canonical bytes equal).

- [ ] **Step 1: Write the failing tests:** `TestDecodeKeepsOrder` (`{"b":1,"a":2}` → `Keys() == ["b","a"]`, `Marshal` round-trips byte-identical); `TestCanonicalRFC8785` (input `{"b":[1e1,"€"],"a":{"z":true,"y":null}}` → `{"a":{"y":null,"z":true},"b":[10,"€"]}`); `TestEqualIgnoresKeyOrder`; `TestRenameKeepsPosition`; `TestInsertAt`.
- [ ] **Step 2: Run** `go test ./internal/jsonx/` — Expected: FAIL.
- [ ] **Step 3: Implement** as above.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(jsonx): ordered objects and RFC 8785 canonical form`

### Task 3: scalars catalogue and the column rule

**Files:**
- Create: `internal/catalog/scalars.json`, `internal/catalog/scalars.sql` (copied from `../scalars/dist/` at `810c241`), `internal/catalog/catalog.go`, `internal/catalog/catalog_test.go`

**Interfaces:**
- Produces: `type Catalog struct{ Version string; Types map[string]*Type }` keyed by name **and** every alias; `type Type struct{ Name string; PG Postgres }`; `type Postgres struct{ Domain, Type, DomainCheck string; Typmods []string; Checks map[string]string; Attr []string }`; `Default() *Catalog` (parsed once, panics on a broken embed); `SQL() string`; `(*Catalog) Lookup(name string) (*Type, bool)`; `(*Catalog) Column(t *Type, settings *jsonx.Object, column string, domains bool) (sqlType string, checks []string, err error)`.

`Column` implements scalars' README "Good to know" rule, `column` already quoted:
1. Typmods: take `t.PG.Typmods` in order, stopping at the first the field lacks. If any: type is `<PG.Type>(v1, v2)`, plus `DomainCheck` with `VALUE` replaced by the column as a check.
2. Else if `domains`: type is `PG.Domain`. Else: `PG.Type` plus `DomainCheck` (when non-empty) as a check.
3. Each setting present in `PG.Checks` adds its expression, `VALUE` → column, `{setting}` → value.
4. `enum` is handled by `physical`, not here; `Column` returns an error for it.

- [ ] **Step 1: Write the failing tests** (values from scalars' README): `decimal {precision:12, scale:2}` col `"total"`, domains → `numeric(12, 2)`, checks `["\"total\" NOT IN ('NaN', 'Infinity', '-Infinity')"]`; `string {length:200}` col `"name"` → `scalars.string`, `["char_length(\"name\") <= 200"]`; `phone` no settings → `scalars.phone`, no checks; `phone` domains=false → `text`, `["scalars.is_phone(\"phone\")"]`; `decimal {scale:2}` only (precision missing) → `scalars.decimal`, no typmod; `Lookup("varchar")` finds `string`; `Default().Version == "0.10.0"`.
- [ ] **Step 2: Run** `go test ./internal/catalog/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(catalog): embed scalars 0.10.0 and its column rule`

### Task 4: Step replay and field resolution

**Files:**
- Create: `internal/models/step.go`, `internal/models/apply.go`, `internal/models/resolve.go`, `internal/models/dbsettings.go`, `internal/models/models_test.go`

Port from scalars-gui `packages/schema-studio/src/core/`: `steps.ts` (`applyStep`, `applySetDb`), `references.ts` (`applyRewrites`, forward only plus `reversed`: undo rewrites first, then rename), `resolve.ts`, `models-file.ts` helpers, `db.ts` (`dbValues`, against `contract/db-settings.json`). Behaviour and error conditions as there.

**Interfaces:**
- Produces: `type Step struct{ Kind, Domain, Model, Name, Key string; From, To, Definition, Backfill any; HasBackfill, Reversed bool; Contents *jsonx.Object; Index int; Rewrites []Rewrite; Target DBTarget; FromSet, ToSet bool }` (`From`/`To` hold a name, a field def, a kind or a `[]any` per kind; `FromSet`/`ToSet` for `set_db`); `Rewrite{Domain, Model, Field string; Path []any; From, To string}`; `DBTarget{Project bool; Domain, Model, Field string}`; `ParseStep(o *jsonx.Object) (Step, error)`; `ApplyStep(f *jsonx.Object, s Step) (*jsonx.Object, error)` (never mutates `f`); `ApplySteps(f, steps) (*jsonx.Object, error)`; `type Resolved struct{ Kind Kind /* Link, Value, List, Plain, Unknown */; Many, One bool; Domain, Model string /* value model, or link target */; Items *Resolved; Type *catalog.Type; Def any /* the def settings come from, after following copies */; Source string /* "domain:model.field" a copy came from, else "" */ }`; `Resolve(f *jsonx.Object, domain string, def any, cat *catalog.Catalog) Resolved`; `IsNullable(f, domain, def, cat) bool`; `CheckDB(f *jsonx.Object, cat *catalog.Catalog) error` (every `$db` key/value allowed for its target, else `unsupported_setting` naming the place); `IsEntity(model *jsonx.Object) bool`; `Fields(model *jsonx.Object) []string` (skips `$` keys).

- [ ] **Step 1: Write the failing tests** (they read the samples from `contract.Examples` with `jsonx.Decode` and `ParseStep`; `internal/bundle` comes next): `TestReplayExamples` (for each sample: `ApplySteps(Base, rev.Up)` chained equals each `rev.Snapshot` by `jsonx.Equal`); `TestDownUndoesUp` (`ApplySteps(snapshot_N, rev.Down)` equals the previous snapshot or `Base`); `TestRenameRewritesReferences` (rename model `auth:user`→`account` with a rewrite at `shop:order.buyer` path `["to"]` → `to == "auth:account"`); `TestApplyRefusesMismatch` (`remove_field` whose `definition` differs → error); `TestResolveCopy` (`"billing:invoice.status"` resolves to the enum, `Source == "billing:invoice.status"`); `TestResolveLink` (`{type:link,to:"auth:user",many:true}` → `Kind==Link`, `Many`, `Domain=="auth"`, `Model=="user"`); `TestCheckDB` (`$db.store:"columns"` on a value field OK; on a plain field → `unsupported_setting`; `on_delete:"set_null"` on a required link → `unsupported_setting`).
- [ ] **Step 2: Run** `go test ./internal/models/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(models): replay steps and resolve fields as Studio does`

### Task 5: Bundle parsing and checksums

**Files:**
- Create: `internal/bundle/bundle.go`, `internal/bundle/checksum.go`, `internal/bundle/bundle_test.go`

**Interfaces:**
- Consumes: `contract.Schema`, `jsonx`, `errs`, `models.Step` and `models.ParseStep` (Task 4).
- Produces: `type Bundle struct{ Project Project; From, Baseline *VersionRef; To VersionRef; Base *jsonx.Object; Revisions []*Revision }`, `Project{ID, Name string}`, `VersionRef{Version int; Checksum string}`, `Revision{ Revision, Name, Message, CreatedAt, ScalarsVersion, Checksum string; Version int; HasProblems bool; Up, Down []models.Step; RiskUp, RiskDown [][]string; Snapshot *jsonx.Object; raw *jsonx.Object }`; `Parse(b []byte) (*Bundle, error)` (schema-validate, then decode; failures are `invalid_bundle`); `(*Bundle) Start() VersionRef` (from, else baseline, else `{0, "genesis"}`); `(*Bundle) StartFile() *jsonx.Object` (= `Base`); `(*Bundle) VerifyChecksums() error` (`checksum_mismatch` with `Version` set); `(*Revision) Destructive(down bool) bool`.

Checksum content uses the revision's raw `up` and `snapshot` values from the decoded JSON (not re-encoded from `Step`), seeded from `Start().Checksum`.

- [ ] **Step 1: Write the failing tests:** `TestParseExamples` (all three samples parse; `shop-v2-v4` has `From.Version == 2`, 2 revisions; checkpoint sample has `Baseline` and `From == nil`); `TestChecksumsMatchExamples` (each sample `VerifyChecksums() == nil`); `TestTamperedRevision` (change revision 3's message → `checksum_mismatch`, `Version == 3`); `TestUnknownKeysIgnored` (add `"x":1` at top level and in a revision → parses); `TestNotABundle` (`{}` → `invalid_bundle`).
- [ ] **Step 2: Run** `go test ./internal/bundle/` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(bundle): parse, validate and verify the checksum chain`

### Task 6: Bundle checks

**Files:**
- Create: `internal/bundle/check.go`, `internal/bundle/check_test.go`

**Interfaces:**
- Produces: `(*Bundle) Check(cat *catalog.Catalog) error`, running in order: `VerifyChecksums`; any `HasProblems` → `has_problems`; replay `Base`+`Up` equals each `Snapshot` → else `snapshot_mismatch`; `models.CheckDB` on `Base` and every snapshot; any `ScalarsVersion` newer than `cat.Version` (numeric semver compare of `MAJOR.MINOR.PATCH`) → `scalars_too_old`; physical build of every snapshot succeeds (Task 7; add this line in Task 7).

- [ ] **Step 1: Write the failing tests:** samples pass; `hasProblems: true` on revision 2 (recompute checksums with a test helper `rechain(b)`) → `has_problems`; a snapshot edited and rechained → `snapshot_mismatch`; `scalarsVersion: "0.11.0"` rechained → `scalars_too_old`; `$db.tables: "x"` in base → `unsupported_setting`.
- [ ] **Step 2: Run** — Expected: FAIL. **Step 3: Implement.** **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(bundle): refuse what scalars-db cannot apply`

### Task 7: Physical schema

**Files:**
- Create: `internal/physical/schema.go`, `internal/physical/build.go`, `internal/physical/names.go`, `internal/physical/build_test.go`

**Interfaces:**
- Consumes: `models.Resolve`, `models.IsNullable`, `catalog.Column`.
- Produces: `type Schema struct{ Schemas []string; Enums []*Enum; Tables []*Table }`; `Table{ Key, Schema, Name string; Columns []*Column; PrimaryKey []string; ForeignKeys []*ForeignKey; Uniques []*Unique; Indexes []*Index }`; `Column{ Key, Name, Type, Default, Check string; NotNull bool; Enum string /* enum key */ }` (`Check` is one expression, several ANDed, empty when none); `ForeignKey{ Name, Column, RefTable /* table key */, OnDelete string }`; `Unique{Name string; Columns []string}`; `Index{Name string; Columns []string}`; `Enum{ Key, Schema, Name string; Values []string }`; `Build(f *jsonx.Object, cat *catalog.Catalog) (*Schema, error)`; `Ident(s string) string` (63-byte rule); `Quote(s string) string`; `QName(schema, name string) string` (`"s"."n"` or `"n"` when schema empty); lookups `(*Schema) Table(key) *Table`, `(*Table) Column(key) *Column`, `(*Schema) Enum(key) *Enum`.

Keys are logical, so a rename only changes names: table `domain:model`; join table `domain:model.field`; column = field path (`id`, `email`, `ship_to.city`); enum = `tableKey#columnKey`.

Rules (spec "Postgres conventions"), with these pinned names:
- Prefix mode (default): schema `""` (search_path), table `Ident(domain_model)`, join `Ident(domain_model_field)`, enum `Ident(table_column)`. Schema mode: schema `domain` (listed in `Schemas`), table `model`, join `model_field`, enum `model_column`.
- Entity: `id` column `scalars.uuid_v7` (`uuid` + `uuid_v7` domain check when `domains: false`), primary key, `Default` `uuidv7()` when `id_default: uuidv7`. Constraint names: `<table>_pkey`, `<table>_<column>_fkey`, `<table>_<column>_key`, `<table>_<column>_check`, `<table>_<column>_idx`, each through `Ident`.
- Value models: no table. Embedded: `jsonb` with check `jsonb_typeof(<col>) = 'object'`; `store: columns` flattens to `<field>_<subfield>` recursively (key `field.subfield`), all nullable when the value field is nullable; a link inside gets its FK only with `columns`. A `many` link inside a value → `unsupported_change` naming the field.
- Link: column `<field>_id` (`scalars.uuid_v7`), FK to the target's `id`, `ON DELETE` from `$db.on_delete` (default `no_action`, written as `NO ACTION`), index; `one: true` adds a unique. `many: true`: join table, columns `<owner model>_id` and `<target model>_id` (self-link: target column `<field>_id`), both NOT NULL, PK on both, index on the target column, both FKs `ON DELETE CASCADE`.
- List: `jsonb`; list of plain with `store: array` → `<column type>[]` when the item type has no typmods/checks for its settings, else `unsupported_setting`.
- Enum: `Enums` entry with the field's `values`; a copy (`Resolved.Source != ""`) points `Column.Enum` at the source's enum key and adds no enum.
- NOT NULL unless `IsNullable`.

- [ ] **Step 1: Write the failing tests:** `TestBuildShopV4` (snapshot of revision 4 of `shop-v0-v4`, schema mode: `Schemas == ["auth","shop"]`; table `shop.order` columns in order `id, buyer_id, ship_to_street, ship_to_city, status, total`; `buyer_id` FK `ON DELETE CASCADE` to `auth:account`; enum `shop.order_status` values `["new","paid"]`; `total` type `numeric(12, 2)`); `TestManyLinkJoinTable` (`shop:order.tags` many → table key `shop:order.tags`, name `shop_order_tags`, columns `order_id`, `tag_id`); `TestSelfLink`; `TestCopiedEnumReusesType`; `TestIdentLongName` (70-byte name → 63 bytes, ends `_` + 8 hex, stable across calls); `TestReservedWordsQuoted` (`QName("", "order") == "\"order\""`); `TestUUIDv7Default`; `TestDomainsFalse` (`email` → `text` with `scalars.is_email("email")` check).
- [ ] **Step 2: Run** `go test ./internal/physical/` — Expected: FAIL. **Step 3: Implement** (and add the build line to `Bundle.Check`). **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(physical): models file to Postgres tables, by the agreed conventions`

### Task 8: Step to SQL

**Files:**
- Create: `internal/sqlplan/plan.go`, `internal/sqlplan/diff.go`, `internal/sqlplan/backfill.go`, `internal/sqlplan/plan_test.go`, `internal/sqlplan/golden_test.go`, `internal/sqlplan/testdata/golden/<example>/<revision>.{up,down}.sql` and `base.sql`

**Interfaces:**
- Consumes: `physical.Build`, `models.ApplyStep`, `bundle.Bundle`.
- Produces: `type Statement struct{ SQL string; Args []any; Batched bool }` (a batched statement is one batch, repeated by the runner until it changes no rows); `type Segment struct{ Statements []Statement; Batched bool }`; `type RevisionPlan struct{ Version int; Revision, Name, Checksum string; Baseline bool; Segments []Segment; NeedsServer int /* 180000 when uuidv7() is used, else 0 */ }`; `PlanSteps(start *jsonx.Object, steps []models.Step, cat *catalog.Catalog) ([]Segment, error)`; `PlanBase(base *jsonx.Object, cat) ([]Segment, error)` (diff from empty); `PlanRevision(b *bundle.Bundle, version int, down bool, cat) (*RevisionPlan, error)` (start file = previous snapshot or `Base` for up, own snapshot for down); `Text(segs []Segment) string` (SQL joined by `;\n`, batched statements preceded by `-- batched, repeats until no rows change` and args as `-- $1 = <json>`).

Per step: `before = Build(state)`, `after = Build(ApplyStep(state, step))`, `Diff(before, after, hintFor(step))`. `hint` maps old keys to new for `rename_domain` (keys `old:` → `new:`), `rename_model` (`d:old` and `d:old.*` → `d:new...`, and enum keys), `rename_field` (column keys `old`/`old.*` in that table and in every table embedding the value model with `columns`, plus the join table `d:m.old`); and carries `Backfill` for `add_field` / `change_field`.

`Diff` emits, in this order: `CREATE SCHEMA IF NOT EXISTS` for new schemas (never drops a schema); new enum types, then `ALTER TYPE ... ADD VALUE` for added values (a removed value → `enum_value_removed`; a reorder only → nothing); drop FKs that change or whose column goes; table renames (`ALTER TABLE ... RENAME TO`, `SET SCHEMA`), column renames, constraint, index and enum type renames; `CREATE TABLE` (columns, PK, checks, uniques inline); `ADD COLUMN`; column changes (`TYPE ... USING <col>::<type>`, `SET/DROP NOT NULL`, `SET/DROP DEFAULT`, check dropped and re-added); `DROP COLUMN`; `DROP TABLE` (FK dependents first); drop enum types no column uses; then add FKs and indexes.

Data moves inside the same segment (not batched): value `store` jsonb→columns: add the columns, `UPDATE t SET <leaf> = (<col> #>> '{path}')::<type>`, drop the jsonb column; columns→jsonb: add it, `UPDATE t SET <col> = jsonb_strip_nulls(jsonb_build_object(...))`, drop the leaves; list `jsonb`↔`array`: `USING ARRAY(SELECT jsonb_array_elements_text(<col>))::<type>[]` / `USING to_jsonb(<col>)`; link `many` false→true: create the join table, `INSERT ... SELECT id, <f>_id FROM t WHERE <f>_id IS NOT NULL`, drop the column. `many` true→false → `unsupported_change`.

Backfill (`backfill.go`): segments split so batches run outside a transaction:
- `add_field` required, with backfill, plain or link column: segment 1 adds the column nullable; batched segment `UPDATE t SET c = $1 WHERE ctid IN (SELECT ctid FROM t WHERE c IS NULL LIMIT 5000)`; segment 3 `SET NOT NULL` and the rest. A link's backfill fills `<field>_id`.
- `change_field` nullable→required with backfill: the same batched update, then `SET NOT NULL`.
- Required field added to a value model embedded with `jsonb` in an entity table: batched `UPDATE t SET c = jsonb_set(c, '{path}', $1::jsonb) WHERE ctid IN (SELECT ctid FROM t WHERE c IS NOT NULL AND NOT (c #> '{path}') IS NOT NULL LIMIT 5000)`, one per embedding; with `columns`, the column form above. Embedded through a list → `unsupported_backfill`.
- Required field added with no backfill: plain `ADD COLUMN ... NOT NULL`; Postgres refuses it when rows exist, and the runner reports that as `backfill_required` (Task 10).

Golden files: `go test ./internal/sqlplan -run Golden -update` rewrites them; review the diff by eye before committing.

- [ ] **Step 1: Write the failing tests:** `TestRenameModelIsRename` (revision 2 of `shop-v0-v4` up contains `ALTER TABLE "shop"."user" RENAME TO "account"` and no `DROP TABLE`); `TestRenameFieldInEmbeddedColumns` (rename `address.city`→`town` with `store: columns` → `RENAME COLUMN "ship_to_city" TO "ship_to_town"`); `TestEnumValueRemoved` → `enum_value_removed`; `TestBackfillSegments` (add required `string` with backfill `"x"` → 3 segments, the middle `Batched`, `Args == ["x"]`); `TestJsonbBackfill`; `TestStoreJsonbToColumns`; `TestManyToJoinTable`; `TestManyToOneRefused`; `TestReorderNoSQL`; `TestGolden` (every sample, every revision up and down, plus `base.sql` for the checkpoint sample, equals the files).
- [ ] **Step 2: Run** `go test ./internal/sqlplan/` — Expected: FAIL.
- [ ] **Step 3: Implement**, then `-update` the golden files and read every one.
- [ ] **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(plan): steps to Postgres SQL, renames kept, backfill in batches`

### Task 9: History and lock

**Files:**
- Create: `internal/history/history.go`, `internal/history/lock.go`, `internal/history/history_integration_test.go`, `internal/testdb/testdb.go` (integration helper: `New(t *testing.T, envVar string) *pgxpool.Pool` creates and drops a fresh database; skips when the env var is unset)

**Interfaces:**
- Produces: `Ensure(ctx, pool) error`; `type State struct{ ProjectID, ProjectName, ScalarsVersion string; Applied []Applied }` (`Applied` ordered by version); `Applied{ Version, SegmentsDone int; Revision, Name, Checksum string; Partial, Baseline bool; AppliedAt time.Time }`; `Load(ctx, q Querier) (*State, error)`; `SetProject(ctx, tx pgx.Tx, id, name string) error`; `SetScalarsVersion(ctx, tx, v string) error`; `Upsert(ctx, tx, a Applied, d time.Duration) error`; `Delete(ctx, tx, version int) error`; `Lock(ctx, pool, projectID string, timeout time.Duration) (release func(), err error)`; `type Querier interface{ Query(...); QueryRow(...) }` (pgx's shape).

Tables, created by `Ensure`:

```sql
CREATE SCHEMA IF NOT EXISTS scalars_db;
CREATE TABLE IF NOT EXISTS scalars_db.project (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  id text NOT NULL, name text NOT NULL, scalars_version text);
CREATE TABLE IF NOT EXISTS scalars_db.revisions (
  version integer PRIMARY KEY, revision text NOT NULL, name text NOT NULL,
  checksum text NOT NULL, segments_done integer NOT NULL,
  partial boolean NOT NULL, baseline boolean NOT NULL DEFAULT false,
  applied_at timestamptz NOT NULL DEFAULT now(), duration_ms bigint NOT NULL DEFAULT 0);
```

Lock: acquire a dedicated connection from the pool, poll `SELECT pg_try_advisory_lock(hashtextextended($1, 0))` with `$1 = "scalars-db:" + projectID` every 250 ms until `timeout` → `lock_timeout`; `release` runs `pg_advisory_unlock` and returns the connection.

- [ ] **Step 1: Write the failing integration tests:** `TestEnsureIdempotent` (twice, no error); `TestUpsertLoadDelete`; `TestLockExclusive` (holder keeps it; second `Lock` with 300 ms timeout → `lock_timeout`; after release, second succeeds).
- [ ] **Step 2: Run** `docker compose -f docker-compose.test.yml up -d` then `SCALARS_DB_TEST_URL=postgres://postgres:postgres@localhost:54316/postgres go test -tags=integration ./internal/history/` — Expected: FAIL.
- [ ] **Step 3: Implement.** **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat(history): applied state and advisory lock`

### Task 10: The public API and runner

**Files:**
- Create: `scalarsdb.go` (doc, re-exported codes), `job.go`, `run.go`, `run_apply.go`, `run_rollback.go`, `run_status.go`, `scalarsdb_test.go` (no database: plan, check), `scalarsdb_integration_test.go`

**Interfaces:**
- Consumes: everything above.
- Produces:
  - `type Action string` consts `Apply`, `Rollback`, `Status`, `Plan`, `Check`.
  - `type Job struct{ Action Action; Bundle []byte; To *int /* nil: bundle's to (apply), required for rollback */; ConfirmDestroy, SkipScalars bool; LockTimeout time.Duration /* 0 → 30s */; OnEvent func(Event); Logger *slog.Logger /* nil → discard */ }`.
  - `func Run(ctx context.Context, job Job, pool *pgxpool.Pool) (*Result, error)`: `pool` may be nil for `Check`, and for `Plan` (then the plan is from the bundle's start).
  - `type Result struct{ Action Action; Current int /* version after the run */; Revisions []RevisionResult }`; `RevisionResult{ Version int; Revision, Name string; State string /* applied | pending | partial | rolled_back */; SQL string; Duration time.Duration }`.
  - `type Event struct{ Kind EventKind; Version int; Revision string; Rows int64; Err error }`, `EventKind` consts `ScalarsInstalled`, `RevisionStarted`, `BackfillProgress`, `RevisionDone`, `Failed`.
  - `type Error = errs.Error`, `type Code = errs.Code`, and every code re-exported as a const.

Apply, in order: `Parse` + `Check`; lock on `Project.ID`; `history.Ensure`; `Load`; project recorded and different → `project_mismatch`; state vs bundle (rules below); destructive in any pending revision's `risk.up` without `ConfirmDestroy` → `destructive_not_confirmed`; any plan needing a newer server than `SHOW server_version_num` → `unsupported_server`; scalars install (below); then each pending unit: segments not yet done, each non-batched segment in its own transaction with `Upsert` (`SegmentsDone` +1, `Partial` true until the last), batched segments outside a transaction emitting `BackfillProgress` per batch; the last segment's transaction sets `Partial` false. A Postgres error is `sql_failed` with the statement; SQLSTATE `23502` on an `ADD COLUMN ... NOT NULL` is `backfill_required`.

State vs bundle: empty history and `From != nil` → `behind_bundle`; empty and `Baseline != nil` → first unit is `PlanBase(Base)` recorded with `Baseline: true` at `Baseline.Version`; otherwise current version `cur` with checksum: `cur < Start().Version` → `behind_bundle`; `cur == Start().Version` and checksum ≠ `Start().Checksum` → `checksum_mismatch`; `cur` inside the bundle and checksum ≠ that revision's → `checksum_mismatch`; `cur > To.Version` → `ahead_of_bundle`; `job.To` < `cur` → `ahead_of_target`; a `Partial` row resumes from `SegmentsDone`.

Scalars install (apply and rollback only): skipped when `SkipScalars` (then `SELECT to_regnamespace('scalars') IS NOT NULL` must hold, else `scalars_missing`) or when the recorded version equals `catalog.Default().Version`; otherwise run `catalog.SQL()` in one transaction with `SetScalarsVersion`, before any revision, emitting `ScalarsInstalled`.

Rollback: `To` required, `>= Start().Version`, and not below a baseline (`rollback_beyond_bundle`); a `Partial` revision in range → `partial_revision`; destructive per `risk.down` needs `ConfirmDestroy`; revisions in `(To, cur]` newest first, each `PlanRevision(..., down=true)` in one transaction ending with `Delete`.

Status: one `RevisionResult` per bundle revision (and the baseline), `State` from history; a checksum mismatch returns the error with the results so far.

- [ ] **Step 1: Write the failing tests.** Unit (`scalarsdb_test.go`): `TestPlanWithoutDB` (`shop-v0-v4` → 4 results, SQL equal to the golden files joined by `Text`); `TestCheckRefusesTampered`. Integration:
  - `TestApplyFromEmpty`: `shop-v0-v4` → `Current == 4`; table `shop.account` exists; history has 4 rows.
  - `TestApplyIsIdempotent`: second run → zero revisions applied.
  - `TestRollbackToStartAndReapply`: rollback `To=0` → no `shop` tables remain; apply again → `Current == 4`.
  - `TestPartway` (Review Focus): apply `shop-v0-v4` with `To=3`; apply `shop-v2-v4` → only v4 runs; a fresh database at v1 with `shop-v2-v4` → `behind_bundle`.
  - `TestCheckpoint`: the checkpoint sample on empty → history row `Baseline` at v2, then v3, v4; on a database at v4 from `shop-v0-v4` → nothing to do.
  - `TestProjectMismatch` (Review Focus): the same bundle with another `project.id` (rechained) → `project_mismatch`, history unchanged.
  - `TestDestructiveNeedsConfirm`: `shop-v2-v4` on v2 without confirm → `destructive_not_confirmed`, nothing applied.
  - `TestBackfillRequired` (Review Focus): insert a row, then a bundle adding a required field with no backfill → `backfill_required`, the column absent, history unchanged.
  - `TestBackfillResume` (Review Focus): 12,000 rows, a bundle adding a required field with backfill; cancel the context on the second `BackfillProgress` event; status shows `partial`; apply again → done, every row filled, column NOT NULL.
  - `TestConcurrentApply` (Review Focus): two goroutines apply the same bundle; both succeed, the revisions are applied once.
  - `TestScalarsInstalledOnce`: first apply emits `ScalarsInstalled`, the second doesn't; `SkipScalars` on a database without `scalars` → `scalars_missing`.
  - `TestUUIDv7NeedsPG18`: `id_default: uuidv7` on the 16 server → `unsupported_server`; on `SCALARS_DB_TEST_URL_18` → applies and the default works.
- [ ] **Step 2: Run** `go test ./...` and the integration command (both URLs) — Expected: FAIL.
- [ ] **Step 3: Implement.** **Step 4: Run** — Expected: PASS.
- [ ] **Step 5: Commit** `feat: Run applies, rolls back and reports bundles`

### Task 11: The CLI, CI and docs

**Files:**
- Create: `cmd/scalars-db/main.go`, `cmd/scalars-db/main_test.go`, `.github/workflows/test.yml`, `README.md`, `docs/HANDOFF.md`

**Interfaces:**
- Consumes: `scalarsdb.Run`, `Job`, `Result`, `Error`.
- Produces: commands `apply|rollback|status|plan|check <bundle>`; flags `--db` (default `$SCALARS_DB_URL`), `--to`, `--confirm-destroy`, `--skip-scalars`, `--lock-timeout` (default `30s`), `--json` (prints `Result` as JSON). Exit 0 on success, 1 on an `Error`, 2 on bad usage. Errors print as `error[<code>]: <message>` (with `--> revision <n>` on a second line when `Version` is set); events print one line each to stderr.

- [ ] **Step 1: Write the failing tests:** `TestCheckCommand` (runs `check` on a sample → exit 0); `TestErrorFormat` (a tampered bundle → exit 1, stderr starts `error[checksum_mismatch]:`); `TestPlanJSON` (`plan --json` parses as a `Result` with 4 revisions).
- [ ] **Step 2: Run** `go test ./cmd/...` — Expected: FAIL.
- [ ] **Step 3: Implement** the CLI; the workflow (Go 1.24 and stable; `gofmt -l .` empty; `go vet ./...`; `go test ./...`; integration with `postgres:16` and `postgres:18` services); a README (what it is, install, the five commands, one example, the core API in 10 lines); `docs/HANDOFF.md` (state, the easy-to-break rules: golden files, the contract's closed-schema test, the 63-byte rule, keys are logical).
- [ ] **Step 4: Run** `go test ./...` and `go build ./cmd/scalars-db` — Expected: PASS, binary builds.
- [ ] **Step 5: Commit** `feat(cli): scalars-db apply, rollback, status, plan, check`, then `docs(handoff): core and CLI` as its own commit.
