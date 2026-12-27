# scalars-db: design

Date: 2026-12-08. Status: approved by the owner.

## Intent

scalars-db applies schema changes to a database. It is the `alab migrate`
half of astroladb, with Schema Studio (scalars-gui) taking over the
`alab new` half: Studio diffs versions, asks about renames and backfill
values, and exports a migration bundle (`scalars-migrations/1`). scalars-db
reads that bundle, turns each revision into SQL and applies it safely,
recording what was applied.

Studio may become a commercial product. scalars-db is the part that touches
customers' databases, so it must be predictable, safe to re-run and easy to
ship.

## Goals

- One core usable by every way a customer might run migrations: a worker in
  the product's backend (hosted or connected databases), an agent in the
  customer's network, or a CLI in their CI. A wider customer base is the
  reason.

- Apply a bundle to a Postgres database: every revision not yet applied, in
  order, each in its own transaction.
- Verify the checksum chain before anything runs; refuse on a mismatch.
- Fill existing rows when a required field is added or changed (backfill),
  safely on large tables.
- Roll back with each revision's `down`.
- Status (what is applied, what is pending) and dry run (print the SQL, apply
  nothing).
- Handle checkpoints (bundles with `baseline`) as the bundle README says.
- Own the bundle format: its JSON Schema, the step vocabulary, the `$db`
  catalogue and the sample bundles live in this repo.

## Non-goals

- Reading or exploring an existing database (no introspection, no drift
  detection against a live schema, no reverse engineering).
- Diffing schemas or detecting renames. Studio does that; scalars-db replays
  the steps it is given.
- Code generation of any kind (types, APIs, SDKs).
- Authentication and user management. The product uses Zitadel;
  scalars-db only needs a database connection, and the agent only a token.
- The product's backend: job queues, retries, approvals, storing database
  credentials. scalars-db is what such a backend calls.
- Databases other than Postgres, for now.

## Anti-goals (failure even if it works)

- Inventing its own meaning for a type or setting. Column types come from
  the scalars catalogue (`dist/scalars.json`, each type's `postgres` block);
  storage choices come from `$db`. scalars-db does not reinterpret either.
- Silently ignoring a `$db` setting or step kind it does not support. It
  refuses the bundle instead.
- Dropping data without an explicit flag.

## Constraints

- Go, single static binary, as astroladb. The Postgres driver is pgx.
- Postgres 16 or newer, matching scalars' `scalars.sql`.
- Column types are scalars' domains (`scalars.phone`, `scalars.uuid_v7`, ...),
  so the `scalars` schema must exist in the database.
- No backward compatibility to keep (pre-1.0); breaking changes bump the
  version with a changelog entry, as in scalars.

## Approaches considered

1. **Go, reusing astroladb's migrate code (picked).** astroladb is the
   owner's (BSD-3, hlop3z) and already has a working Postgres runner: history
   table, lock, transactions per migration, batched backfill, destructive
   confirm, dry run, rollback. The new work is reading bundles and turning
   steps into SQL.
2. **TypeScript, sharing Studio's code.** Would share types with Studio, but
   rewrites a runner that already exists in Go and ships as a heavy
   executable. The bundle is JSON with a JSON Schema and sample bundles, so
   sharing code is not needed to stay in step.
3. **Compare snapshots (state-based, like Atlas).** Ignores the steps, so a
   rename becomes drop and add and loses data. Studio already records intent;
   replaying it is the point.

## The how, as decided

### One core, three ways to run it

Customers differ in where their database lives, so scalars-db is a core
library with thin shells around it. The industry has three shapes, and the
core serves all of them:

1. **Hosted** (as Supabase, Neon, PlanetScale): the product hosts the
   database; a **worker** in the product's backend runs migration jobs.
2. **Connected** (as Bytebase): the customer's database, reached by the
   product's backend; the same **worker**, pointed at their database.
3. **Customer-run** (as Atlas, Flyway, Terraform Cloud agents): the
   customer's database, reached only from their network. An **agent** they
   run pulls jobs from the product over outbound HTTPS, or the **CLI** runs
   in their CI.

**The core** (the module's root package `scalarsdb`, importable Go; its
helpers under `internal/`):

- A **job** is the unit of work: a bundle, a target connection, an action
  (`apply`, `rollback`, `plan`, `status`, `check`) and options (`to`,
  `confirmDestroy`, lock timeout). Every shell builds a job and hands it to
  the core.
- The core returns a structured **result** (revisions applied, SQL run,
  durations, final state) and emits **events** while it works (revision
  started, backfill progress, revision done, failed), through a callback.
  Shells turn events into log lines (CLI), job status updates (worker) or
  reports back to the product (agent).
- Errors are typed values with a stable code (`checksum_mismatch`,
  `unsupported_setting`, `destructive_not_confirmed`, `project_mismatch`,
  `behind_baseline`, ...), so an API can show them and a product can
  translate them.
- No global state, no printing, no `os.Exit`, no flag parsing, no reading
  environment variables. Context cancellation stops between statements and
  between backfill batches. Logging is injected.
- The connection is given to it (a pgx pool or a DSN); the core never
  stores credentials.

**The shells:**

- **CLI** (first): flags → job → printed result. Also the main test
  harness for the core.
- **Worker** (later): a library entry point the product's backend calls
  with a job; queueing, retries and storing secrets are the backend's job.
- **Agent** (later): a long-running process that pulls jobs from the
  product and reports events back. Needs the product's job API, which does
  not exist yet (Studio has no backend). Its machine identity comes from
  Zitadel; scalars-db only sends the token it is configured with.

The order is my call: the CLI is thinnest and exercises the whole core;
the worker and agent wait until the product has a backend to talk to.

### CLI commands

`scalars-db`:

- `apply <bundle> --db <url>`: verify, then apply pending revisions up to
  `to`. `--to <version>` stops earlier. `--confirm-destroy` is required when
  any pending step is marked `destructive`.
- `rollback <bundle> --db <url> --to <version>`: apply `down` of each applied
  revision after `<version>`, newest first. Same destructive rule.
- `status <bundle> --db <url>`: applied and pending revisions, any checksum
  mismatch.
- `plan <bundle> [--db <url>]`: print the SQL that `apply` would run. Without
  `--db`, print the SQL for every revision as if from empty (or from
  `from`).
- `check <bundle>`: validate the bundle against the schema and the
  supported settings; no database.

### Bundle intake

1. Parse JSON; validate against `scalars-migrations-1.schema.json` (closed
   copy for unknown-key detection is a test concern, not a runtime one;
   unknown keys are ignored at runtime, as the format says).
2. Recompute every revision's checksum (`sha256_hex(JCS(content) + prev)`,
   from `genesis`) and refuse if any differs from the bundle's.
3. Refuse any `$db` key or value not in the catalogue, any step kind not
   known, and any revision with `hasProblems: true`.

### From steps to SQL

Steps are about the models file (domains, models, fields), not tables. One
step can touch several tables: changing a field of a value model changes
every entity that embeds it with `store: columns`. So translation is:

1. Build the **physical schema** (tables, columns, types, constraints,
   enum types, join tables) from a models file, using the agreed Postgres
   conventions below and the scalars catalogue.
2. For each step, replay it on the models file (before → after) and compute
   the physical schema of both.
3. Diff the two physical schemas **using the step as the guide**: a
   `rename_*` step maps old names to new ones (so columns and tables are
   renamed, not dropped), `add_field` / `change_field` carry the backfill
   value, `reorder_fields` produces no SQL.
4. Emit ordered SQL for the difference (dependency order: types and tables
   before foreign keys, foreign keys dropped before tables).

This keeps renames as renames and still gets embedded values and copied
fields right. Replaying `base` + `up` must equal each `snapshot`; scalars-db
checks that and refuses the bundle when it does not.

`down` is translated the same way from its own steps.

### Postgres conventions

From `scalars-gui/docs/superpowers/specs/2026-12-07-migration-export-design.md`,
"Conventions handed to a separate generator project". Restated:

- **Tables:** `<domain>_<model>`; with `$db.tables: schema`, schema
  `<domain>`, table `<model>`. Every identifier quoted. Over 63 bytes: cut and
  add a hash suffix.
- **Entity id:** `id scalars.uuid_v7 PRIMARY KEY`; `$db.id_default: uuidv7`
  adds a database default, `app` (default) leaves it to the application.
- **Field column type:** the type's `postgres.domain`. Settings reach the
  column as the catalogue says: `typmods` go in the type
  (`numeric(12,2)`), `checks` become a column `CHECK` with `{setting}`
  replaced.
- **Nullability:** `NOT NULL` unless the field is `nullable`.
- **Link:** column `<field>_id`, `NOT NULL` unless nullable, indexed, foreign
  key with `ON DELETE` from `$db.on_delete` (default `no_action`).
  `one: true` adds `UNIQUE`.
- **`many: true`:** join table `<domain>_<model>_<field>` with
  `<owner model>_id` and `<target model>_id` (self-link: `<field>_id` for the
  target), composite primary key, index on the target column, both foreign
  keys `ON DELETE CASCADE`.
- **Embedded value:** `jsonb` with `CHECK (jsonb_typeof(col) = 'object')` by
  default; `$db.store: columns` flattens to `<field>_<subfield>`
  recursively, all nullable when the value is nullable. A link inside a value
  gets a foreign key only with `columns`.
- **Lists:** `jsonb`; a list of a plain type may be a native array with
  `$db.store: array`.
- **Enum:** a named type `<table>_<field>`; a field copied from another enum
  field reuses the source's type. Adding a value is `ALTER TYPE ... ADD
  VALUE`. Removing a value is refused with a message to handle it by hand.
- **`$db.domains`:** `true` (default) uses `scalars.<type>` domains, which
  need `scalars.sql` installed. `false` uses native types
  (`postgres.type`) with the domain's check copied in as a column check
  (Studio's catalogue, migration-export spec). Some copied checks still
  call `scalars.is_<type>()`, so `false` still needs the `scalars`
  functions; it only drops the domain types.

### Backfill

As astroladb: add the column nullable, fill in batches
(`UPDATE ... WHERE col IS NULL`, 5,000 rows a batch, so a re-run is safe),
then `SET NOT NULL`. The value is the step's `backfill`, already checked by
scalars; it is passed as a bound parameter, never spliced into SQL. A
required field added without a backfill to a table with rows fails with a
clear message.

Batched backfill cannot share one transaction with the rest of its revision
(that is the point of batching). A revision with a backfill runs as: DDL
transaction (add nullable), batches, then a final transaction (`SET NOT
NULL` and the history record). A failure in between leaves a nullable
column that a re-run fills and finishes; status reports the revision as
"partially applied".

### History and locking

Reuse astroladb's version manager, adapted:

- Schema `scalars_db` with `project` (one row: project id, name, installed
  scalars version) and `revisions` (one row per applied revision: version,
  revision, name, checksum, segments done, partial, applied at, duration,
  fingerprint of the segments done).
  A rollback deletes the row: the table is what is applied now.
- A database refuses a bundle whose `project.id` differs from what it has
  recorded.
- Lock: Postgres advisory lock, one per database (a database holds one
  project, so two different projects racing on an empty database can't
  both pass the project check),
  with `--lock-timeout`. Released at exit; a crashed process's lock goes with
  its session. The run works on the connection that holds the lock, so losing
  it also ends the open transaction.
- Each statement waits at most `--table-lock-timeout` for a table or row lock,
  then the run fails with `table_locked` and can be run again.
- Each revision and its history row commit in one transaction (except the
  backfill case above).

### Checkpoints

From the bundle README: empty database → apply `base` as one revision, record
`baseline.checksum`, then apply revisions. Database at or past the baseline →
skip `base`. Database before the baseline → refuse, and say to export a
bundle from the database's version.

### The scalars schema

scalars-db embeds `scalars.sql` from the scalars version it is built against
and installs it (idempotent; "run it again to upgrade") before the first
revision, in the same run. The installed scalars version is recorded in the
history table, and the install is skipped when it is already current. A
bundle whose revisions name a newer `scalarsVersion` than the embedded one
is refused. `--skip-scalars` (job option `skipScalars`) leaves it to the
customer, for teams whose DBA controls what gets installed; the run then
checks the `scalars` schema is present at a compatible version and refuses
if not.

Why automatic by default (my call, the owner left it open): the hosted
shape has no one to install it by hand; `scalars.sql` is plain SQL in its
own schema, no extension, so it is as safe to apply as a migration; and a
database with tables built on `scalars.*` types needs exactly the version
those types came from.

Risk to test: an upgrade whose domain check is stricter than the old one
fails on existing rows. The install runs in its own transaction before any
revision, so it fails cleanly and nothing else runs.

### Bundle contract moves here

`scalars-gui/packages/schema-studio/schema/` (JSON Schema, README, examples)
and the `$db` catalogue move to this repo as `contract/`. The Go code embeds
the schema; the examples are the main test inputs. scalars-gui then points
its bundle test at this repo's copy. The move in scalars-gui is a separate
change there.

### Testing

- **Golden SQL:** each sample bundle → expected `.sql` per revision, up and
  down. A diff fails the test.
- **Real Postgres** (Docker, as astroladb's integration tests): apply each
  sample from empty, roll it back to empty, apply again; apply the v2→v4
  bundle on a database at v2; checkpoint bundle on empty and on a database
  past the baseline.
- **Backfill:** large-table batching, interrupted run resumed.
- **Refusals:** tampered checksum, unknown `$db` key, unknown step kind,
  wrong project id, destructive without the flag, removed enum value.
- **Checksums:** RFC 8785 examples, and the samples' golden checksums.

## Left to the builder

- Package layout, internal types, CLI flag spelling beyond what is above.
- How much astroladb code is copied versus rewritten; take what fits.
- SQL formatting.

## Decided

- **Name:** `scalars-db` for the repo and binary; Go module
  `github.com/dufeut/scalars-db` (the repo's remote).
- **Installing `scalars.sql`:** automatic, with an opt-out (above).
