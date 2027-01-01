# scalars-db

Applies Schema Studio `scalars-migrations/1` bundles to a UTF-8 database on Postgres 16 or newer.
It does migrations: no introspection, no code generation, no sign-in. It also writes
the models as [OpenAPI](#the-models-as-openapi), from which other tools make code and docs.
With `access` in the models, the database also keeps workspaces apart and
people to their roles: [docs/access.md](docs/access.md).
`id_default: uuidv7` emits `DEFAULT uuidv7()`, which needs Postgres 18; on an
older server, and on any server older than 16, the run refuses with
`unsupported_server` before changing anything. Every refusal comes before the
first write: a refused run on an empty database leaves no `scalars_db` or
`scalars` schema behind.

## Install

Download a binary for Linux, macOS or Windows from
[Releases](https://github.com/dufeut/scalars-db/releases), or use the image
(amd64 and arm64):

    docker run --rm -e SCALARS_DB_URL -v "$PWD:/work:ro" \
      ghcr.io/dufeut/scalars-db:0.2 apply shop.migrations.json

`/work` is the image's working directory. It runs as a user without rights, so
the bundle must be readable by everyone. In the container `localhost` is the
container itself: name the database's host. `docker stop` ends a run cleanly;
the next `apply` resumes it.

With Go:

    go install github.com/dufeut/scalars-db/cmd/scalars-db@latest

## Commands

    scalars-db apply         <bundle>             apply the pending revisions
    scalars-db rollback      <bundle> --to <n>    run the down steps back to version n
    scalars-db status        <bundle>             show each revision as applied, partial or pending
    scalars-db plan          <bundle>             print the SQL apply would run
    scalars-db plan-rollback <bundle> --to <n>    print the SQL rollback to version n would run
    scalars-db drift         <bundle>             show what was changed in the database by hand
    scalars-db check         <bundle>             verify the bundle; no database needed
    scalars-db openapi       <bundle>             write the models as OpenAPI; no database needed

For projects with access rules ([docs/access.md](docs/access.md)):

    scalars-db api-roles --user-role <r> --owner <login>    print the SQL that prepares a server and a database
    scalars-db roles     <file> [--check]                   make the roles those of the file, or only compare
    scalars-db attack    <bundle> --roles <file>            try to get past the rules of an empty database, and undo it
    scalars-db front     <address> --workspace <id>         test the API that runs: tokens, workspaces, counts

[docs/postgrest.md](docs/postgrest.md) makes an API of such a database with
PostgREST.

`plan` and `plan-rollback` mark each revision that needs `--confirm-destroy`
with ` (destructive)` after its name, and say below it which tables and columns
go with their data and how many rows the table has now (an estimate, "about",
above 10,000). They also say which tables are rewritten, with reads and writes
waiting, if the table has 10,000 rows or more or the number is not known (see
Large tables). Neither takes the lock or writes anything.

`drift` compares the tables with the models at the version the database is at,
and exits 1 when something is missing, extra or changed:

    changed column email of "auth"."user"
      models:   scalars.email NOT NULL
      database: text NOT NULL

It covers the columns, constraints, indexes and enums of the models' own
tables. In a project with access rules it also covers row rules, rights, the
schemas `scalars_api` and `scalars_access`, the signed-in role, and what that
role reaches beside the models. In one with rules on a status it covers their triggers and the
schema `scalars_rules`. It does not look at other tables, column
order, triggers of your own or the `scalars` schema; without access
rules, not at policies and grants either. It changes nothing, but makes
temporary tables to compare with, so the role needs the `TEMPORARY` privilege
(every role has it by default), with access rules or rules on a status also `CREATE` on the
database, and the server cannot be a read replica.

An index or constraint of your own on those tables is reported too, as `extra`, and
the exit code is 1 each time: compare the list with what you added yourself.

Flags:

| Flag | Meaning |
| --- | --- |
| `--db <url>` | Postgres URL; default `$SCALARS_DB_URL`. Needed by `apply`, `rollback`, `status`, `plan-rollback`, `drift`; optional for `plan` (offline without it, so with no row counts) |
| `--to <n>` | target version; required by `rollback` and `plan-rollback`. For `openapi`, the version of the models (default the last) |
| `--confirm-destroy` | allow destructive revisions: steps marked destructive, or SQL that drops a table, column or type or changes a column's type (a column whose data moves elsewhere first does not count, nor does what the revision itself added) |
| `--skip-scalars` | do not install the scalars schema; only check that a `scalars` schema exists (its version is not checked: `scalars.sql` has no version marker) |
| `--lock-timeout <d>` | wait this long for a connection and for another run on the database (default `30s`) |
| `--table-lock-timeout <d>` | how long each statement waits for a table or row lock held by other work before the run fails with `table_locked` (default `5s`) |
| `--user-role <r>`, `--issuer <url>`, `--audience <name>` | access rules: who may come in; needed by the first `apply` |
| `--for models\|tables`, `--out <file>` | `openapi` only: whose view of the data, and where to write it (default stdout) |
| `--json` | print the result as JSON on stdout |

`--json` prints `{"action", "current", "revisions": [{"version", "revision",
"name", "state", "sql", "destructive", "drops", "rewrites", "duration_ms"}]}`; `duration_ms` is an
integer, `destructive` is true when running the revision in that direction
needs `--confirm-destroy`, and `revisions` is `[]`, never `null`, when empty.
`drops`, only in plans that drop data, is `[{"table", "column", "rows",
"estimated"}]`: no `column` when the whole table goes, `rows` -1 when unknown.
`rewrites`, only in plans that rewrite a table there is already, has the same
form, for a table of any size.
`drift` adds `"differences": [{"state", "kind", "table", "name", "want",
"have"}]`, also `[]` when empty; `attack` adds `"findings"` in the same way, and `"warnings"` for the rules
on a status that it couldn't try.

A backfill fills a required column in batches, then, with the
table locked, fills rows written since and sets the column NOT NULL. A
backfill on a many link, or inside a list, is refused (`unsupported_backfill`).
So is a value the column cannot take (wrong type, failed check, a link to a
missing row, one value for several rows of a unique column), before its
revision changes anything: correct the bundle and apply it.

A revision interrupted in its backfill stays partial, and the next `apply`
resumes it. If another version of `scalars-db` started it and splits the work
differently, the run refuses with `partial_revision`: finish it with that
version.

Progress goes to stderr, one line per event. Exit codes: 0 success, 1 a failed
run, 2 bad usage.

## Example

    $ export SCALARS_DB_URL=postgres://postgres:postgres@localhost:54318/demo
    $ scalars-db check shop.migrations.json
    ok
    $ scalars-db apply shop.migrations.json --confirm-destroy
    scalars installed
    revision 1 started
    revision 1 done
    ...
    applied 1 create_shop
    applied 2 rename_user_to_account_add_total
    applied 3 drop_status_add_note
    applied 4 restore_v2
    current: 4
    $ scalars-db apply shop.migrations.json --to 2
    error[ahead_of_target]: the database is at version 4, past the target 2; use rollback to go back
      --> revision 4

(Progress lines go to stderr, the rest to stdout; `...` marks lines left out.)

## Unique fields

`"$db": { "unique": ["code", ["year", "number"]] }` on a model makes `code`
unique, and `year` with `number` together. Plain types, enums and single links
can be unique; lists, embedded models and what is stored as `jsonb` cannot.

- Rows with an empty value never clash. Capital letters count.
- `apply` and `rollback` look for duplicates before a revision changes anything,
  also those its own backfill or a change of type would make. They stop with
  `duplicate_values`: the fields and how many values, never the values.
- A duplicate written while the revision runs stops it too. Change the row and run
  it again.
- The constraint is called `<table>__<column>__<column>_key`.
- Adding one locks the table while Postgres builds the index.
- Postgres can't index a very long text (about 2,700 bytes and up): it then
  refuses the row.

## Limits

A field's limits become a check on its column, so the database refuses what the app lets through:

| In the models | The check |
| --- | --- |
| `"total": { "type": "decimal", "gt": "0", "lte": "9999.99" }`, also `gte` and `lt`, on numbers | the value |
| `"title": { "type": "string", "min": 1, "max": 80 }`, also on `text` | characters |
| `"title": { "type": "string", "blank": false }`, also on `text` | not empty, and not only white space |
| `"tags": { "type": "array", "items": "string", "max": 10 }` | items, stored as `jsonb` or as an array |
| `"extra": { "type": "object", "max": 20 }` | keys |

What each one means is in [scalars' README](https://github.com/dufeut/scalars#limits). A field that copies another
takes over its settings and can change each.

- `apply` and `rollback` look for rows outside a new limit before a revision changes anything, by the values that
  its own backfill or change of type would leave. They stop with `outside_limits`: the field and how many rows, never
  the values. An empty value is never outside.
- A row outside the limit that is written while the revision runs stops it too. Change the row and run it again.
- A new limit locks the table while Postgres reads its rows.
- Inside `jsonb` the database checks nothing: the limits of a list's items, and those of an embedded model that isn't
  stored as columns, are for the app's `validate`.
- A decimal is rounded to its `scale` first: with `"scale": 2, "lte": "0.99"` the database keeps 0.994 as 0.99, which
  `validate` refuses.

A setting that the field's type doesn't take, or a misspelled one, is refused (`invalid_bundle`), as is all else that
scalars refuses.

## Fields that depend on another

A problem needs a comment, and only a lost deal has a reason. Two settings of a nullable field say so, for every table:

```json
"comment":       { "type": "text", "nullable": true, "blank": false, "$db": { "required_when": { "result": ["problem"] } } },
"lost_reason":   { "type": "text", "nullable": true, "$db": { "required_when": { "status": ["lost"] }, "only_when": { "status": ["lost"] } } },
"renews_months": { "type": "int32", "nullable": true, "$db": { "only_when": { "ends_on": "given" } } }
```

- `required_when`: while all conditions hold, the field can't be empty. `only_when`: while they don't all hold, it must be.
- A condition is an enum or a boolean of the same row with a list of its values, or a nullable field with `"given"`: it is filled in. That one can't be a link to many or hold
  an embedded model; for `only_when`, nor what the database may empty: a member's field, or a link with `set_null`.
  An empty enum has none of the values.
- Nothing is filled in or emptied for you. Change both fields in one request: to reopen the deal, send the new status and an empty reason.
- An upsert must also fit as a new row, as with a required field: send both fields, even if the row that is there has one.
- Spaces count as filled in. Add `"blank": false` where they shouldn't.
- The database refuses with `23514` and the name of the check, `<table>_<field>_depends`. scalars' `validate` doesn't know these
  settings, so let a form check them itself.
- `apply` and `rollback` count the rows that wouldn't fit before a revision changes anything (`outside_limits`). A row that is written
  while it runs is checked at the end. A new field that rows need already comes in two versions: first the field, then, once it is filled in, the setting. A `backfill` fills in required
  fields only. A rollback that brings such a field back needs the rows changed first, so that none needs it.
- `check` refuses what can't work: a field that is always required, a condition on itself, both settings at odds, or a field that the database
  empties by itself. It warns of a status that can hardly be reached, as the rules on a status lock the field that it needs.

Other rules between fields, such as an end after a start, are an ordinary trigger of yours: `drift` reports a `CHECK` that isn't in the models.

## Values of an enum

A version can add values to an enum and take them out.

- `apply` and `rollback` look for rows that have a value which goes, before a revision changes anything. They stop with
  `enum_value_removed`: the value, the field and how many rows. Which value those rows get instead is for you to say, in SQL.
- A row that gets the value while the revision runs stops it too. Change the row and run it again.
- With access rules an enum is text with a check, and only the check changes. Without them it is an enum type, which
  Postgres can't take a value out of: the type is made again, and the tables that use it are rewritten while the app waits. `plan` says which.
  A rollback that brings a value back does the same.
- What you made on such a column stops this (`sql_failed`): a view, a trigger that names it (`UPDATE OF` or `WHEN`), a check, a
  generated column, an index with a `WHERE` on it, or a column or function of your own that uses the type.
  Drop it first and make it again after. A comment on the type, or a grant, is gone afterwards. If a trigger of your own reads the row, reconnect the app afterwards: a connection
  remembers the old type.
- Values inside `jsonb` are neither counted nor checked by the database.

## First values

`"$db": { "default": "open" }` on a field gives a new row that value when it doesn't give one
itself. It is a string, number, `true` or `false`, written as the field's own values are. A `null` that
is given counts.

`"default": "now"` on a `date_time` is the time of the request, and on a `date` its day in UTC. Which
type to use:

| What it is | Type |
| --- | --- |
| something happened: created, paid | `date_time`, kept in UTC; the app shows it in each person's own time |
| an appointment: 9:00 in Madrid | `date_time_local` and a `timezone` beside it, so that it stays 9:00 there |
| a day: a birthday, an invoice date | `date`. If it must be the person's own day, the app sends it: in UTC it can be tomorrow already |

A default never changes rows that are there: a new required field still needs a backfill. Links, people, lists,
objects, embedded models and binary fields have none, nor does a field that is unique by itself (but for `now`). A
value that the field would refuse is refused before the revision starts (`unsupported_setting`).

## Rules on a status

An expense that nobody edits once it is sent, a decision that approves it, a `closed_at` that fills itself: settings
in the `$db` of a model and its fields say so (`add`, `change`, `delete`, `then`, `moves`, `needs`, `matches`,
`since`), and triggers in the database keep to it. All but `since` need access rules. See
[docs/access.md](docs/access.md#rules-on-a-status), also for what stays a trigger of your own.
`last_change` on a field holds when, or by whom, other fields of its row were last changed; the time needs no access rules.

## The models as OpenAPI

    scalars-db openapi shop.migrations.json --out openapi.json

writes one OpenAPI 3.1 file with the shapes of every model, so that nobody writes them again by hand. A model `shop:order` gives:

| Shape | What it is |
| --- | --- |
| `ShopOrder` | the row as it is read |
| `ShopOrderCreate` | what adds one: without fields that are `later` or `never`. Those with a default can be left out, and so can `id`; with `--for tables` only if the project has `"id_default": "uuidv7"` |
| `ShopOrderUpdate` | what changes one: without fields that are `once` or `never`. All can be left out |
| `ShopOrderStatus` | the values of the enum `status` |

Embedded and virtual models have one shape. `shared` models have only the row, as nobody writes them through the API, and `private` ones have
none. Names always start with the domain, so a new domain never renames a type. If two models give the same name, the command says which
(`same_name`).

A row looks different depending on who sends it. `--for` says which one the file describes:

| | `--for models` (default) | `--for tables` |
| --- | --- | --- |
| For | an API of your own, which validates with scalars | PostgREST, and Hasura with its default names |
| A link | `customer` | `customer_id` |
| `int64`, `uint64`, `decimal`, `decimal128` | text, exact | number |
| Bytes, `duration`, `time` | as scalars writes them | text as Postgres writes it |
| An embedded model stored as columns | an object | its columns |
| A link with `many` | a list of ids | left out: it is a table of its own |

`x-scalars` has what OpenAPI has no word for: the type's name, where a link leads, a limit on a number that is text. The file describes the data,
not an API: its one operation, `GET /schemas`, only lists the shapes, as some generators drop what nothing refers to. Rows with their linked
rows aren't in it, because each API names those in its own way: join the shapes in your code.

Code that these made of it compiles (2026-12-31). The TypeScript and Python code also refuses a new row without a required field:

| Language | Tool |
| --- | --- |
| TypeScript | `openapi-typescript` 7.13.0, with `--default-non-nullable false`, or fields with a default must be given |
| Python | `openapi-generator` 7.30.0-SNAPSHOT, `-g python` |
| Go | `oapi-codegen` v2, `-generate types` |
| Swift | `openapi-generator` 7.30.0-SNAPSHOT, `-g swift6` |

## Errors

Errors print as `error[<code>]: <message>`, with `  --> revision <n>` on a
second line when the error belongs to a revision. Codes: `invalid_bundle`,
`checksum_mismatch`, `snapshot_mismatch`, `has_problems`,
`unsupported_setting`, `unsupported_change`, `unsupported_backfill`,
`scalars_too_old`, `scalars_missing`, `project_mismatch`, `behind_bundle`,
`ahead_of_bundle`, `ahead_of_target`, `rollback_beyond_bundle`,
`partial_revision`, `destructive_not_confirmed`, `backfill_required`,
`duplicate_values`, `outside_limits`, `enum_value_removed`, `unsupported_server`, `lock_timeout`,
`table_locked`, `sql_failed`, and from `openapi` `same_name`; with access rules also `api_role_missing`,
`api_identity_missing`, `api_not_prepared`, `server_too_old`, `invalid_roles`,
`role_in_use`, `attack_needs_empty`, `attack_needs_sample`,
`front_needs_an_answer` and `access_needs_empty_table`.

`table_locked` means the app or another session was using the table, or that
Postgres ended a deadlock with it by cancelling the run's statement. The wait
is short because the app's own queries queue behind a waiting schema change.
The transaction it was in is rolled back; run the command again.

## Connections

`apply` and `rollback` do all their work on the one connection that holds the
lock, so a run that loses it stops, and can be run again. Tables of a project
with `$db.tables: prefix` always go to the `public` schema, whatever
`search_path` the role or URL sets. A `statement_timeout` or
`transaction_timeout` set there does not apply to a run. Connect straight to
Postgres or through a session-mode pooler: PgBouncer in transaction mode does
not keep the lock.

## Large tables

A revision's schema changes hold their table locks until its transaction
commits. Backfills run in batches without that, but these still take time in
proportion to the table, with the app's writes (often reads too) waiting:

- Adding a column whose type is a scalars domain with a check, such as
  `scalars.email`: Postgres rewrites the whole table, even when the column is
  nullable and has no backfill. `$db.domains: "false"` avoids the rewrite; the
  check then only scans the table. Choose it when a project starts: set later,
  it changes the type of every such column there is.
- Changing a column's type, unless the values are stored the same and need no
  check, such as `email` to `text`.
- Making a column required, and adding a link, a unique or an index.

`plan` and `plan-rollback` name the tables of the first two, which are the
slowest: with the domain, a million short rows took 1.3 s, against 0.2 s for a
link's index.

`--table-lock-timeout` does not bound this: it limits the wait for a lock, not
how long a statement holds it. Time the bundle on a copy of the database, and
pick a quiet moment.

## Core API

```go
import scalarsdb "github.com/dufeut/scalars-db"

pool, _ := pgxpool.New(ctx, url) // each Run uses one connection
res, err := scalarsdb.Run(ctx, scalarsdb.Job{
	Action: scalarsdb.Apply, Bundle: raw,
	OnEvent: func(e scalarsdb.Event) { log.Println(e.Kind, e.Version) },
}, pool) // pool may be nil for Check and Plan
var se *scalarsdb.Error
if errors.As(err, &se) { log.Println(se.Code, se.Version, se.Message) }
```

The core never prints, exits, parses flags or reads the environment.

## Limits

A bundle is refused when a table needs more than 1600 columns (Postgres's
limit), a field copies through more than 100 others, embedded models nest in more
than 100,000 places, a number has more digits than a double keeps (whole
numbers are safe up to 9007199254740992), or any text contains a NUL
character, which Postgres cannot store.

## Bundle format

The format, its JSON Schema, the `$db` settings catalogue and sample bundles
live in [`contract/`](contract/).
