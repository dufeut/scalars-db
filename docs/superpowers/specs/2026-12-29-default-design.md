# A first value for a field: `default`

Status: approved by the owner on 2026-12-29, and built.

## Why

The three apps that we measure access with start a ticket as `open` and an expense as a `draft`. Our
JSON can't say so: the status is empty until somebody sets it, and a field with `set: later` can't even
be required. Every table of those apps also has a `created_at` that fills itself in.

## What it looks like

```json
"status":     { "type": "enum", "values": ["open", "waiting", "solved"], "$db": { "default": "open", "set": "later" } },
"internal":   { "type": "boolean", "$db": { "default": false, "set": "once" } },
"created_at": { "type": "date_time", "$db": { "default": "now", "set": "never" } }
```

- A new row that doesn't give the field gets the value. A value that is given counts, also `null` where the
  field is nullable.
- The value is a string, number or boolean, written as the field's own values are.
- `"now"` on a `date_time` is the time of the request, and on a `date` its day **in UTC**. On any other type it
  is only a text. So there is one special word, and it can't be mistaken: "now" is no date.
- Everything is in UTC. A moment (`date_time`) is shown in each person's own time by the app. An
  appointment is a `date_time_local` with a `timezone` beside it, since it must keep its hour there; `now`
  is refused on it. Where a `date` must be the person's own day, the app sends it.
- With a default, `later` and `never` no longer need a nullable field. The default is filled in even though
  the person may not write the field.
- It works with and without access by workspace.

## Rows that are already there

**A default never touches them.** Giving, changing or removing a default changes no row. A new required
field on a table with rows needs a `backfill`, as today.

Postgres itself would fill old rows with the default of a new column. We don't let it: the result would
depend on whether the field and its default came in one step or two, and `now` would claim that
old rows were made today. Studio can offer the default as the backfill; the person then sees it.

## Where it isn't allowed, for now

Links, `person`, lists, objects, fields that hold an embedded model or are inside one, and models that aren't
tables. Also a field that is `unique` alone, unless the default is `now`: its second row would always fail.
Each is refused with a message that names the field. None of the three apps needs them.

## Mistakes, and when they are found

| Mistake | Found |
| --- | --- |
| a text for a number, a word that the enum doesn't have, a word such as "today" for a time (Postgres would take it, and keep the day of the deployment), a field where it isn't allowed | by `check`, without a database |
| a value that the type refuses, such as `"abc"` for a phone | by `apply`, before the revision changes anything |
| an enum loses the word that is its default, or a type changes and the default no longer fits | the same two; the default must change in the same version |

The second line needs care: Postgres accepts a wrong default, and refuses each new row later.
A default that still fits must also survive a change of type, which Postgres refuses unless the
default is taken off first and put back. So each default is written once, in the last step that
changes it or its field's type, and before the next backfill, as the app goes on adding rows: a version may change a type in one step and the default in the next.

## What changes in the parts

- **Contract:** `default` in `db-settings.json`; a `set_db` step for it holds a string, number or boolean instead
  of only a string. The page for the format says so.
- **`apply`, `rollback`, `drift`:** set, change and remove it; a default changed by hand is reported.
- **`attack`:** adds rows without the field too, and checks that the default is there.
- **The three apps** get their real defaults. Then the line "the status is empty" goes from the list of
  what can't be written.
- **API page:** when several rows are added at once and only some give a field, PostgREST needs
  `Prefer: missing=default`, or the others get `null`; and `?columns=` with the fields that any gives.
- **Studio:** nothing now. The JSON comes first, as decided.

## Approaches

1. **In `$db`, filled in by the database (chosen).** It holds for every program that writes, and sits
   beside `set`. A form doesn't know the default unless it reads `$db`.
2. In `scalars` itself, beside `nullable`. Validators in every language could fill it in, but it
   means a release of `scalars` and a decision about what checking a value should change. Can come later;
   the word would be the same.
3. A trigger or the app's own code. That is what we have today, and nobody can see it in the JSON.

## Not in this

A default taken from another field or from the person signed in (`created_by` covers that one), numbers
that count up, and `solved_at` when a ticket is solved. The last belongs with the rules that depend on a
status, which come next.
