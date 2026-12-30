This folder is the home of the format; scalars-gui tests against this copy.
# scalars-migrations/1

The migration bundle Schema Studio exports from its migrations page
(`/studio/<id>/migrations`). It is the contract between the Studio and
anything that builds storage from a schema.

- `scalars-migrations-1.schema.json`: JSON Schema (draft 2020-12) for the bundle.
- `db-cases.json`: models files with settings in `$db`. One without `refused` fits; otherwise
  `refused` names the place (`domain:model`, `domain:model.field`, a domain, or `""` for the project) and the
  setting. Whoever checks settings runs them, so that all give the same verdict; the wording is their own.
- `examples/`: sample bundles exported from a fixed project. Build and test a
  consumer against them.
  - `shop-v0-v4.migrations.json`: from an empty database, the full history
  - `shop-v2-v4.migrations.json`: upgrades a database at v2
  - `shop-checkpoint-v2-v4.migrations.json`: from an empty database, starting
    at the checkpoint v2
  - `invoices-v0-v4.migrations.json`: unique fields, alone and together
  - `expenses-v0-v4.migrations.json`: access rules and rules on a status, how
    they follow a renamed field and model, rows that only their author changes,
    and linked rows that are kept
  - `products-v0-v4.migrations.json`: limits on fields, made stricter in v3 and
    looser in v4

## Out of scope here: database generators

This repo produces bundles. It does not turn them into SQL or any other
database's DDL. Postgres, MySQL, SQLite and other generators belong in a
separate project that reads bundles. The conventions already agreed for a
Postgres generator are recorded in
`docs/superpowers/specs/2026-12-07-migration-export-design.md`, section
"Conventions handed to a separate generator project".

## What a bundle holds

- `base`: the models file at `from`, or at `baseline` (`{}` when both are
  absent).
- `baseline`: present only when the bundle starts at a checkpoint (then `from`
  is null). It names the version, with its checksum, that `base` stands in
  for. See "Starting at a checkpoint".
- One revision per version after `from` (or `baseline`), up to `to`. Each
  revision holds:
  - `up` and `down`: the steps, exactly as the Studio stores them
  - `risk`: one list of marks per step
  - `snapshot`: the models file after the revision
  - `checksum`
- Models files keep `$db`, the storage settings. Keys and values come from the
  Studio's catalogue (`src/core/db.ts`). A consumer should refuse a setting it
  doesn't support rather than ignore it.
- `$db` of a model has `unique`, a list. Each entry is a field, or a list of
  fields that are unique together. `rename_field` also renames in it, without
  a rewrite listed; removing a field that is in it is refused.
- `on_delete` in the `$db` of a link is what happens when the row it leads to is deleted. For a link with `many` that
  is `cascade`, the link goes and the record stays, or `restrict`, the row can't be deleted. When the record goes, its links do. A
  row that goes when a person leaves can't be kept: not by `restrict`, nor by a link to one row (without `cascade` or `set_null`) of a model with `"created_by": "own"`.
- `$db` `access`: `workspace` at the project turns access rules on. Each model
  may then say `shared` or `private`; without it, its rows belong to a
  workspace. A string field with `person: member` holds the id of a member of
  the row's workspace. A field with `set` is given `once` (with a new row), `later` (only
  by a change) or `never` through the API. What it means: `scalars-access-1.md`; what
  roles may do is in a file of its own, `scalars-roles-1.schema.json`. Tokens that an API
  must refuse, for the command `front`, are in one too,
  `scalars-front-1.schema.json`.
- `default` in the `$db` of a field is the value of a new row that doesn't give it: a
  string, number or boolean, as the field's own values are written. `db-settings.json`
  lists only the special words: `now` on a `date_time` is the time of the request, on a
  `date` its day in UTC. It never changes rows that are there; `backfill` does.
- Rules on a status, for a model with access `workspace` (`since` for every table). They say when something
  can be done; who may do it stays with the roles.
  - `$db` of a model: `add`, `change` and `delete` hold conditions, `{ "<field>": [values] }`, on required enums and
    booleans; all must hold. `link.field` is a field of the linked row; `add` takes only those, and also
    `"<link>.created_by": "others"`. `change` and `delete` also take `"created_by": "own"`: only who added the row, whatever
    their role; it isn't a field, so no rename reaches it. `delete` may be `"never"`. `then`, `{ "link.status": "<field>" }`: after a row is
    added, the linked row's status becomes the value of that field.
  - `$db` of a field: `moves`, on a status, lists for each status those it may become. `needs`, on a status, says what every
    row below must have to reach it: `{ "<status>": { "model.field": [values] } }`, with `domain:model.field` for another
    domain. `matches`, `"link.field"`: a new row must send the value that field has now. `since`, on a `date_time` without a `default`: since
    when the row's own fields have these values.
  - `last_change` in the `$db` of a field isn't about a status: a list of the model's own fields, or `"any"` for all that the
    database doesn't fill in. A `date_time` holds when one of them was last changed, for every table; a nullable `string` the
    id of who did it, with access `workspace`. A new row counts, a `backfill` doesn't.
  - The three renames also rename in them, in every model of the file, without a rewrite listed; removing a field that
    one of them names is refused. In a `set_db` step they are objects, but for `matches`, `last_change` and `"never"`.
- `required_when` and `only_when` in the `$db` of a nullable field, for every table: while all conditions hold, the field can't be
  empty; while they don't all hold, it must be. The conditions are `{ "<field>": [values] }` as above, on enums and booleans of the row itself, which
  may be empty here and then have none of the values; or `"given"` in place of the list: any nullable field that is filled in. Renames rename in
  them too, and removing a field that they name is refused.
- `backfill` on `add_field` and `change_field` is the value for rows that
  already exist. scalars has already checked it against the field's type.

A consumer can either replay the steps, which keeps renames as renames, or
compare snapshots.

## Starting at a checkpoint

A checkpoint is a version marked in the Studio as a starting point for new
databases. A bundle that starts at one has `from: null`, its `base` is the
checkpoint's models file, and `baseline` names the checkpoint. A runner:

- on an empty database: applies `base`, records `baseline.checksum` as
  applied, then applies the revisions
- on a database already at or past the baseline: skips `base` and applies the
  revisions after its current checksum
- on a database before the baseline: this bundle can't upgrade it; export a
  bundle from that database's version instead

Checksums don't change: a revision has the same checksum whether or not the
bundle starts at a checkpoint.

## Checksums

`checksum(N) = sha256_hex(JCS(content(N)) + checksum(N-1))`, starting from the
literal `genesis` before version 1. `content(N)` is
`{ version, message, createdAt, scalarsVersion, up, snapshot }`. JCS is RFC 8785.
The chain always starts at version 1, so a revision has the same checksum in
every bundle that contains it.

## Compatibility

- Consumers must ignore keys they don't know. Adding an optional key keeps `/1`.
- A change that breaks consumers moves the format to `/2`, with a new schema file.
- The published schema allows unknown keys. The Studio's tests check bundles
  against a closed copy, so an undocumented key fails the build.

## Updating

`test/bundle-schema.test.ts` checks the schema, the examples and what the
Studio emits against each other. After an intended change to the bundle,
regenerate the examples from `packages/schema-studio`:

```bash
UPDATE_EXAMPLES=1 npx vitest run test/bundle-schema.test.ts
```

Then update the schema if the test still fails, and review the diff.
