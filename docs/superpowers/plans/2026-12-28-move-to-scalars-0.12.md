# Move to scalars 0.12.0 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `scalars-db`, Studio and `scalars-backend` all work with scalars 0.12.0: three kinds of models under `$kind`, and lowercase emails.

**Architecture:** `$value` goes, `$kind` comes, in one go and without conversion. `scalars-db` first, since its `contract/` is the home of the format; then the backend, which must know a bundle before Studio sends one; then Studio.

**Tech Stack:** Go 1.x with pgx (`scalars-db`, `scalars-backend`), TypeScript, React and Vitest (`scalars-gui`).

**Spec:** `docs/superpowers/specs/2026-12-28-access-and-unique-design.md`, "Kinds of models" and "Studio".

## Global Constraints

- Kinds are `table` (default), `embedded`, `virtual`. These words are also `from` and `to` of `set_model_kind`.
- `"$kind": "table"` is accepted and means the same as leaving it out. Studio never writes it.
- `$kind`, when present, is the first key of a model.
- No backward compatibility: no conversion, no special message for `$value`.
- The format stays `scalars-migrations/1`.
- A virtual model has no table, makes no SQL and takes no `$db`, on itself or its fields.
- No SQL, DDL or database-specific code in `scalars-gui`.
- Not here: `$db` settings on a model, lists as `$db` values, `unique`, `access`. They come with their own parts.
- Nothing is tagged. The backend pins the pushed commit of `scalars-db`.

## Review Focus

1. A model with a `$` key that nobody knows (`$value`, `$knd`): refused. Today `scalars-db` skips it, so an old bundle would turn an address into a table.
2. A virtual model reached indirectly from a table (through an embedded one, a list, a copied field): refused, and no column is made.
3. `"$kind": "table"` written out, then `set_model_kind` there and back: same models, `down` replays.
4. A database at 0.11.0 that holds `Ada@Example.com`: the upgrade works and the row can be read; writing capitals is refused.
5. A table made virtual or embedded with rows in it: needs `--confirm-destroy`, and Studio marks it destructive.

---

### Task 1: `scalars-db` knows the three kinds

**Files:**
- Modify: `internal/catalog/scalars.sql`, `internal/catalog/scalars.json` (from `scalars` `v0.12.0`: `dist/postgres/scalars.sql`, `dist/scalars.json`)
- Modify: `internal/models/{apply,step,resolve,dbsettings}.go`, `internal/physical/{build,columns}.go`, `internal/sqlplan/hint.go`
- Modify: `contract/scalars-migrations-1.schema.json`, `contract/README.md`, `contract/examples/*`
- Test: `internal/catalog/catalog_test.go`, `internal/models/models_test.go`, `internal/physical/build_test.go`, `internal/sqlplan/plan_test.go`, `scalarsdb_integration_test.go`, and `$value` in the other tests

**Interfaces:**
- Produces, in `internal/models`: `const KindTable, KindEmbedded, KindVirtual = "table", "embedded", "virtual"`; `func KindOf(model *jsonx.Object) (string, error)`, `invalid_bundle` for an unknown kind; `func IsTable(model *jsonx.Object) bool`, which replaces `IsEntity`; `Resolved.Kind` `Embedded` replaces `Value`; `func CheckKinds(f *jsonx.Object, cat *catalog.Catalog) error`, called wherever `CheckDB` is called.

- [ ] **Step 1: Write the failing tests**
  - `catalog_test.go`: version is `0.12.0`.
  - `TestKindOf`: absent and `"table"` give `table`; `"embedded"`, `"virtual"`; `"value"`, `true` and `null` give `invalid_bundle`.
  - `TestSetModelKind`: all six changes, each undone by its inverse; to `table` removes `$kind`; the others put it first; a wrong `from` is refused; starting from a written `"table"` works.
  - `TestCheckKinds`, each refused with `invalid_bundle` and the place `d:m` or `d:m.f`: a model with `$value` or `$knd`; a table field that is a virtual model, a list of one, a copy of one of its fields; the same in an embedded model; a link to an embedded or virtual model. Accepted: a virtual model with an embedded one, another virtual one, and a copy of a table's field.
  - `TestCheckDB`: `$db` on a virtual model or one of its fields gives `unsupported_setting`.
  - `build_test.go`: a file with only virtual models builds no table and no schema, also with `tables: schema`.
  - `plan_test.go`: a revision that adds, changes and removes only virtual models has no SQL and isn't destructive; `table` to `virtual` and to `embedded` drops the table and is destructive; `embedded` to `virtual`, not used by a table, has no SQL.
  - Integration, on 16 and 18: a revision with only a virtual model is recorded as applied and rolls back. A database made with scalars 0.11.0's SQL that holds `Ada@Example.com` takes the upgrade, still reads the row, and refuses `Bob@Example.com`.
- [ ] **Step 2: Run them.** `go test ./...` Expected: FAIL, first on the version and on `KindOf` not being defined.
- [ ] **Step 3: Copy the two files, then implement the interface above.** `CheckKinds` follows references with the same bounds as `Resolve` (`maxCopies`). A `many` link stays refused in an embedded model only. Messages say "embedded model", not "value model".
- [ ] **Step 4: Change the contract.** `modelKind` is `["table", "embedded", "virtual"]`; `modelDef` has `$kind` with that enum in place of `$value`. The examples: `"$value": true` becomes `"$kind": "embedded"`, `from`/`to` follow, `scalarsVersion` becomes `0.12.0`, and checksums are recomputed with `scalars-db`'s own function, in a throwaway script. Task 3, Step 4 replaces them with what Studio generates, so the two also check each other; run Task 1's tests again then.
- [ ] **Step 5: Run everything**, unit and integration in parallel: `go vet ./... && go test ./...` and `go test -tags=integration ./...`, with the containers of `docker-compose.test.yml`. Expected: PASS. Golden SQL differs in nothing (`git diff --stat` shows no golden file).
- [ ] **Step 6: Update `CHANGELOG.md` (Unreleased) and commit.** `feat!: three kinds of models, and scalars 0.12.0`

### Task 2: `scalars-backend` accepts the new bundles

Not named in the design, but Studio's "Live database" page stops working without it: the backend has `scalars-db` v0.2.0, which refuses a bundle made with a newer scalars (`scalars_too_old`).

**Files:** Modify: `go.mod`, `go.sum`, `go.stress.mod`, `go.stress.sum`; test bundles with `scalarsVersion`, if any; `docs/HANDOFF.md`.

**Interfaces:** Consumes: `scalars-db` as pushed to `main` after Task 1.

- [ ] **Step 1: Write the failing test** next to the existing check tests: a bundle with `scalarsVersion` `0.12.0`, a table, an embedded and a virtual model passes `check`. Run it. Expected: FAIL with `scalars_too_old`.
- [ ] **Step 2:** `go get github.com/dufeut/scalars-db@<commit>` and `go mod tidy`; the same for the stress module.
- [ ] **Step 3:** `go test ./...` and `go test -tags=integration ./...`. Expected: PASS.
- [ ] **Step 4: Commit.** `feat: scalars-db with scalars 0.12.0`

### Task 3: Studio's core

**Files:**
- Modify: `packages/schema-studio/src/core/{format,models-file,commands,steps,project-file,describe,risk,rows,resolve,db}.ts`
- Modify: `packages/schema-studio/schema/*` (the same as `contract/`), `packages/schema-studio/test/example-bundles.ts`, `packages/scalars-loader/test/load.test.ts`
- Modify: `apps/web/lib/scalars-config.ts`, `README.md` (`v0.10.0` becomes `v0.12.0`)
- Test: the `test/*.test.ts` beside them, `apps/web/tests/scalars-config.test.ts`

**Interfaces:**
- Produces: `KIND_KEY = "$kind"` replaces `VALUE_KEY`; `type ModelKind = "table" | "embedded" | "virtual"`; `modelKind(def): ModelKind`; `Resolved` kind `"embedded"` replaces `"value"`, and `"virtual"` is new, both with `domain` and `model`; `embeddable(holder: ModelKind): readonly ModelKind[]` gives `["embedded"]`, or `["embedded", "virtual"]` for a virtual holder.

- [ ] **Step 1: Write the failing tests**
  - `modelKind`, `addModel` and `setModelKind` for the three kinds; `invertStep` of all six changes.
  - `normalizeModels`: drops `"$kind": "table"`, puts the other two first, and **leaves an unknown kind as it is**, so that scalars reports it. The checksum of a file with and without `"table"` is the same.
  - `stepRisk`: `table` to another is destructive; another to `table` is review; between `embedded` and `virtual` nothing. Removing a virtual model or its field is not destructive.
  - `hasRows` is false for a virtual model, so no value for existing rows is asked for.
  - `dbValues` is null for every field of a virtual model, and `staleDb` names what is left after a table became virtual.
  - `describe`: `Made "shop:x" an embedded model`, `a virtual model`, `a table`.
  - `checkFile`: a virtual model held by a table gives the problem `virtual_stored` at that field.
- [ ] **Step 2: Run them.** `npm test -w @workspace/schema-studio`. Expected: FAIL.
- [ ] **Step 3: Copy scalars** (`npm run scalars:local`) **and implement.** `stripDb` before scalars goes from `check.ts` and `rows.ts`, as scalars skips `$db` now; `plain` keeps it, for exports.
- [ ] **Step 4: Regenerate the examples** (`UPDATE_EXAMPLES=1 npx vitest run test/bundle-schema.test.ts`), add a virtual model to the project they come from, and copy schema and examples to `contract/`. `diff -r --strip-trailing-cr` of the two shows only `contract`'s own files.
- [ ] **Step 5: Run the package's tests and typecheck.** Expected: PASS. **Commit.** `feat(core)!: three kinds of models, and scalars 0.12.0`

### Task 4: Studio's screens

**Files:**
- Modify: `apps/web/components/studio/editor/{model-tree,field-picker,field-inspector}.tsx`, `apps/web/components/studio/editor/{defs,picker-model,type-look}.ts`, `apps/web/components/studio/panels/{preview-panel.tsx,preview-payload.ts}`
- Test: `defs.test.ts`, `picker-model.test.ts`, `tree-model.test.ts`, `preview-payload.test.ts`

**Interfaces:** Consumes: `ModelKind`, `embeddable`. Produces: `refOptions(f, here, kinds: readonly ModelKind[])`; `pickerSections` takes the holder's kind; `copyOptions` leaves out the fields of virtual models unless the holder is virtual.

- [ ] **Step 1: Write the failing tests.** Links offer tables only, whatever the holder. A table or embedded model is offered embedded ones; a virtual model also virtual ones. The preview fills in a virtual model held by a virtual one, field by field.
- [ ] **Step 2: Run them.** `npm test -w web`. Expected: FAIL.
- [ ] **Step 3: Implement.** Words on screen:

  | Kind | Name | Sentence |
  | --- | --- | --- |
  | `table` | Model | Has its own table. Other models can link to it. |
  | `embedded` | Embedded | Saved inside the models that use it. |
  | `virtual` | Virtual | Only checked, never saved. |

  A model's menu has the two other kinds: "Make a model", "Make embedded", "Make virtual". Each kind has its icon in the tree, with its name as label. The picker's section is "Embed a model".
- [ ] **Step 4: Run** `npm test`, `npm run typecheck`, `npm run lint`. Expected: PASS. **Commit.** `feat(studio): embedded and virtual models`

### Task 5: The whole way, once

- [ ] **Step 1:** In a browser, with a local backend and a throwaway database: a project with a table, an embedded and a virtual model; commit; create the database; apply; make the table virtual (Studio warns, apply asks to confirm); roll back.
- [ ] **Step 2:** One fresh reviewer over the three branches, with "Review Focus". Fix what is Critical or Important, each with a test that failed first.
- [ ] **Step 3:** Update the handoffs of the three repositories, and say in that of `scalars` that `v0.12.0` is tagged.
- [ ] **Step 4:** Merge and push, in this order: `scalars-db`, `scalars-backend`, `scalars-gui`. Wait for CI after each.
