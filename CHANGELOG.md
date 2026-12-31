# Changelog

## Unreleased

- Added: `openapi` writes the models as OpenAPI 3.1: the row, what adds one and what changes one, for an API of your own or, with
  `--for tables`, as PostgREST and Hasura send them. New error `same_name`; in Go, `scalarsdb.OpenAPI`.

## 0.3.0 (2026-12-30)

- Fixed: `apply` and `attack` now check the issuer role too, not only the
  signed-in role. In the sign-in-service setup every request runs as the
  role named like the issuer (which is granted the signed-in role), so a
  `BYPASSRLS` or a stray grant left on it -- including by another app that
  shares the issuer on the server -- would have walked around the row rules
  while both tools reported the database clean. `apply` refuses such an issuer
  role (`api_not_prepared`) and `attack` reports it. A deployment whose tokens
  name their own `role` has no issuer role and is unaffected.

- Changed: a model's kind is written as `$kind`: `table` (the default), `embedded`
  (before: `"$value": true`), or the new `virtual`, for a model that is only
  checked and never stored. `set_model_kind` uses the same three words. Bundles
  with `$value`, or any other unknown `$` key on a model, are refused
  (`invalid_bundle`).
- Added: `unique` in the `$db` of a model, for one field and for several
  together. `apply` and `rollback` look for duplicates before a revision
  changes anything (`duplicate_values`). This holds for `one` links too, which
  failed half-way before (`sql_failed`).
- Added: `set_db` with the level `model`, whose values are lists.
- Added: access by workspace. `"$db": {"access": "workspace"}` at the project
  gives each table row rules, and people roles in each workspace, all inside
  the database. New commands `api-roles`, `roles` and `attack`, new flags
  `--user-role`, `--issuer` and `--audience`. It needs Postgres 16.16, 17.12,
  18.7 or newer. See `docs/access.md`.
- Added: roles limited to the rows a person added (`"delete": "own"` in the roles file),
  a column `created_by` that says who did, and `"$db": {"set": "once"}`, `later` or
  `never` for fields that the API can't give at any time.
- Added: `"$db": {"default": "open"}` on a field, the value of a new row that doesn't
  give it. `"now"` on a `date_time` or `date` is the time of the request.
- Added: `drift` reports row rules, rights, functions and views changed by hand,
  in a project with access rules.
- Added: `docs/postgrest.md`, an API with PostgREST and Caddy, with tested
  settings and a script that keeps the sign-in service's keys up to date.
- Added: the command `front`, which tests what stands before the database of an
  API that runs.
- Added: `api-roles --issuer`, for tokens that name no database role, and a limit
  of 10 s for each request of the signed-in role, unless you set another.
- Added: in a project with access rules, `check` warns of field names that
  PostgREST can't filter by.
- Added: rules on a status, in a project with access rules. `add`, `change`, `delete` and `then` in the
  `$db` of a model, and `moves`, `needs`, `matches` and `since` in that of a field, say when a row can be added, changed or
  deleted, how its status moves, and what an approval does. Triggers in the new schema `scalars_rules` keep to it, for `owner` too.
  `since` also works without access rules. See `docs/access.md`.
- Added: `"created_by": "own"` in `change` and `delete` of a model: only who added a row changes or deletes it, whatever their role, `owner` too.
- Added: `"on_delete": "restrict"` for a link with `many`: a row can't be deleted while a record links to it.
- Changed: `attack` and `drift` leave a view with `security_invoker` alone, unless it has a rule or a trigger.
- Added: `last_change` in the `$db` of a field, a list of fields or `"any"`. A `date_time` holds when one of them was last
  changed, a `string` by whom. A `backfill` leaves both as they are. See `docs/access.md`.
- Added: `drift` and `attack` cover these rules. `attack` says in `warnings` which it couldn't try, and `check`
  warns of a status that nothing leads to. `drift` needs `CREATE` on the database in a project that has them.
- Changed: a value can be taken out of an enum, by `apply` and by `rollback`, when no row has it.
  `enum_value_removed` now says that some rows still do, and how many.
- Added: `required_when` and `only_when` in the `$db` of a nullable field: it must be filled in, or stay empty, depending on
  other fields of the same row. `apply` and `rollback` look for rows that don't fit first (`outside_limits`). See the README,
  "Fields that depend on another".
- Added: `"read": "linked"` in the roles file: a person sees the rows that a row they may read links to, such as an attached
  file, and their own. In every project with access rules, a new link to a row that the person doesn't see is refused.
  See `docs/access.md`.
- Fixed: filling in a field of an enum type failed (`cache lookup failed for type`) when the type had been dropped and made
  again on the same connection.
- Fixed: a field that is only `"link"`, without a target, crashed `check`. It is
  refused.
- Changed: installs scalars 0.14.0. An `email` column refuses capitals.
- Changed: a database that isn't in UTF-8 is refused (`unsupported_server`): scalars 0.14.0 can't be installed there.
- Added: limits on a field (`gt`, `gte`, `lt`, `lte`, `min`, `max`, `"blank": false`) are checks on its
  column. `apply` and `rollback` look for rows outside a new one before a revision
  changes anything (`outside_limits`). `length` is gone: write `max`.
- Changed: models are checked by scalars itself. What it refuses, such as a misspelled
  setting, is `invalid_bundle`; before, a setting nobody knows was ignored.
- Fixed: a field that copies another and changes a setting, such as `precision` or the
  `values` of an enum, got the column of the one it copies.
- Fixed: a revision that changes or drops something it added itself, such as a
  field whose type changed before the first commit, no longer needs
  `--confirm-destroy`: there is no data in it to lose.

## 0.2.0 (2026-12-27)

- Changed: `apply` and `rollback` do all their work on the connection that
  holds the lock. A run that loses it stops; before, it went on unprotected.
  A run needs one connection, not two.
- Changed: each statement waits at most 5 s for a table or row lock, then the
  run fails with the new code `table_locked` and can be run again. Set it with
  `--table-lock-timeout` or `Job.TableLockTimeout`.
- Changed: tables without a schema of their own always go to `public`; before,
  the connection's `search_path` decided. A database whose tables an earlier
  version put elsewhere needs them moved to `public` first.
- Changed: installs scalars 0.11.0 and accepts bundles made with it. The SQL is
  the same as 0.10.0's apart from the version.
- Changed: a role's or URL's `statement_timeout` and `transaction_timeout` no
  longer cut a run short.
- Changed: a run of steps that only add is planned as one: a new table is one
  `CREATE TABLE` with its columns in the models' order, not an `ALTER TABLE` per field.
  The schema is the same. Planning large revisions takes milliseconds, not
  seconds, and stops when its context ends.
- Added: `drift` shows what was changed in the database by hand: columns,
  constraints, indexes and enums that are missing, extra or changed. It exits
  1 when something differs.
- Added: `plan` and `plan-rollback` say which tables and columns go with their
  data, and how many rows the table has now.
- Added: `plan` and `plan-rollback` warn of a column that is added or changed by
  rewriting its whole table, with the app's reads and writes waiting.
- Added: `--version`.
- Added: binaries for Linux, macOS and Windows, and the image
  `ghcr.io/dufeut/scalars-db`, with each release.
- Fixed: a backfill value the column refuses is found before its revision
  changes anything (`unsupported_backfill`). Before, the revision was left
  partial, and apply, rollback and a corrected bundle were all refused.
- Fixed: a partial revision resumes only if this version splits its work as the
  one that started it did (`partial_revision` otherwise). The history table
  gets a `plan` column for this on the next `apply` or `rollback`.
- Changed: a bundle with a NUL in its text, numbers a double cannot hold, tables over
  1600 columns or endless nesting is refused, quickly and before anything runs
  (README, Limits). A few kB could keep `check` busy for minutes, and a NUL
  failed in the middle of a run.
- Fixed: making a column required no longer deadlocks with an app transaction
  that reads the table and then writes to it. A deadlock is now reported as
  `table_locked`.
- Fixed: a backfill whose value a `BEFORE` trigger removes again stops with an
  error instead of running for ever.
- Fixed: two bundles that differ only in digits a double loses no longer share a
  checksum: such numbers are refused.
- Fixed: `LockTimeout` also covers the wait for a free connection of the pool.
- Security: a function or operator someone put in the `public` schema can no
  longer take the place of a built-in one in the SQL a run sends.
- Fixed: SIGTERM (`docker stop`) cancels the run cleanly, as Ctrl-C does.

## 0.1.0

First release.
