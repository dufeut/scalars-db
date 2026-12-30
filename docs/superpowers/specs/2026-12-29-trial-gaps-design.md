# Closing the four gaps of the first trial

2026-12-29. **Approved by the owner on 2026-12-29.**

## Why

A real app's rules were built again on scalars-db. 95 of 100 checks ended as before, with 38% of the handwritten lines. The
answer was still "not clearly better", for two reasons:

1. **It isn't as safe.** A workspace owner can raise the amount of somebody else's draft, submit it and approve it alone.
2. **Common rules are missing.** A title of spaces passes, an attached file can be deleted, and `attack` and `drift` can never
   pass for an app that has a report.

The aim is a second run of the same trial where both are gone, without a trigger of the author's for any of them.

## 1. Only who added a row may change it, `owner` too

```json
"expense": {
  "$db": {
    "change": { "status": ["draft"], "created_by": "own" },
    "delete": { "status": ["draft", "rejected"], "created_by": "own" }
  }
}
```

**What the apps do.** In four of the 13, one table each may be changed only by who added it. None of them makes an exception for a
role. So it's a fact about the record, not about a role, and the models file is where such facts are: "for everybody, `owner` too".
`"<link>.created_by": "others"` in `add` is there already; this is its counterpart.

| Way | For | Against |
| --- | --- | --- |
| **On the model (chosen)** | one place; holds for every role, also those to come; nobody can give it to themselves | an app can't exempt one role |
| Lines for `owner` in the roles file | near the other `own` | who manages the org can give themselves another role with `all`, and the hole is back; every role must repeat it; needs care that an owner can't be locked out |
| `owner` is bound when every other role is | nothing to write | a rule nobody wrote; it changes when a role is added |

How it works:

- In `change` and `delete` only, only for the row itself, only `"own"`, and only on a model with access `workspace`. It may stand alone, without a
  status. In `add` it's refused: whoever adds a row makes it their own.
- The role must allow the action as well. `"change": "all"` in the roles file then reaches only one's own rows of this model.
- **`change` covers everything a request can change in the row: fields, `many` links and the status itself.** Otherwise an owner could still submit
  somebody's unfinished draft. This differs from a status in `change`, which leaves the status free.
- `then` isn't bound by it, as it isn't bound by `change` today: a manager's decision still approves the expense.
- Somebody else's row isn't touched and gives no error (0 rows), as with `own` in a role today.
- It is written into the table's row rules, where `own` of a role is now, not into a trigger.
- A row that a program added belongs to nobody, and nobody can change it through the API. The draft of somebody who left stays as it is,
  until they are back or a program of the author's changes it.
- `attack` expects it of every person, `owner` first. Taking the rule out by hand is a new hole that `attack` and `drift` must notice.

**What it can't do:** "only the author edits, but a manager moves the status by hand". That is a row like `decision`, with `then`.

## 2. Reports pass `attack` and `drift`

**A view with `security_invoker` is no longer a finding.** Postgres then reads everything under it with the rights of the person who
asks, so the view shows nothing that they couldn't ask for themselves. No setting and no list of exceptions.

Tried on Postgres 16 and 18, with a person who may see one of two rows:

| View | Rows | Now | After |
| --- | --- | --- | --- |
| with `security_invoker` | 1 | finding | fine |
| the same, over a table or view that is closed to the person | refused | finding | fine |
| without it | **2** | finding | finding, and it says to add `security_invoker` |
| materialized | **2** | finding | finding: it can't have `security_invoker` |

A `SECURITY DEFINER` function that a view uses stays a finding of its own. A view that belongs to the signed-in role too.

**Only a view that just reads.** Found while planning: a rule (`CREATE RULE`) on such a view runs with its owner's rights, and so can the function of an
`INSTEAD OF` trigger, which nobody needs a right to run. A view with either stays a finding.

Not chosen: a list of names to ignore (it would also hide a view that becomes unsafe later), and a warning in place of a finding (real holes would
no longer fail CI).

## 3. A linked row can be kept while something links to it

```json
"receipts": { "type": "link", "to": "file", "many": true, "$db": { "on_delete": "restrict" } }
```

- For a `many` link, `on_delete` is `cascade` (as now, and when left out) or `restrict`. `set_null` and `no_action` are refused with the place.
- It's about the linked row, the file. The link itself always goes with its record, the expense.
- Taking a file off is a change of the expense, so an approved expense keeps its files. A file that is attached nowhere can be deleted.
- Deleting one that is attached gives Postgres's foreign key error, HTTP 409, as for a link that isn't `many`.
- Deleting a whole workspace still works. Tried on Postgres 16 and 18, as was deleting the expense and then the file.
- Changing the setting on a database with rows makes the foreign key again; no row changes.

Not chosen: `restrict` when nothing is written. For tags the present way is right: a deleted tag leaves its records.

## 4. A text that isn't only spaces

```json
"title": { "type": "string", "blank": false, "max": 200 }
```

All 13 apps have it, on 34 fields. `min: 1` doesn't say it, as a space is a character.

| Way | For | Against |
| --- | --- | --- |
| **A limit in `scalars` (chosen)** | beside `min` and `max`; screens and programs refuse it with the same message as the database | a release of `scalars`, in five languages |
| In `$db` | only this repository | a form accepts what the database then refuses, with Postgres's message |
| `min` no longer counts spaces | nothing to write | `min` would mean something else than in HTML, JSON Schema and today's data |

- Only for `string` and `text`, and only `false`; anything else is refused. An empty text is blank too, so `min: 1` isn't needed beside it.
- Error code `blank`, message `Can't be blank.`
- "Spaces" is Unicode's list of white space, written out once in `scalars` and used by all languages, as each has its own idea of it.
- The value is kept as sent. Nothing is trimmed.
- Rows that break it are counted before a revision, and stop it with `outside_limits`, as for the other limits.
- `null` is for `nullable` to say, as with the other limits.

## Order

1. scalars-db: 1, 2 and 3, each with tests, holes for `attack`, docs and cases in `contract/db-cases.json`.
2. `scalars`: 4. Then scalars-db takes the new version.
3. Studio: the settings of 1, 3 and 4 in import, export and the editor; `scalars-backend` takes the new versions.
4. The trial again, without its two triggers. Expected: 99 of 100 as in the first version. The one left is accepted: a
   rejected expense is made a draft in one request and edited in the next. `attack` and `drift` end with 0 findings, and `X18` is refused.

If the second run doesn't show that, the answer stays "no", and it's written down so.

## Not part of this

- **A value added to an enum can't be rolled back.** It's a limit of rollback, not of rules, and has its own design: `2026-12-30-enum-values-design.md`.
- Exceptions for one role; `own` for a linked row; checks of what a view calculates.
- Releases and tags: each after its own yes.

## Found by the review, 2026-12-29

- A view names what it reads by its id, so a schema without `USAGE` hides nothing from it. Once the signed-in role reaches a plain view, `attack` and `drift` name
  what it has a right to in every schema.
- A member could make themselves impossible to remove: a file that goes with them, kept by an expense that only they can change. `check` refuses a kept link to a row that goes with a
  person. Without `"own"` a link to one row is still allowed, as before: a manager can clear it, but `attack` reports it.
- When a record and the kept row both go with a third one, the order of the models decides whether deleting that one works. It is refused when the kept
  row's model comes first; nothing is lost. A deferred check would end that, but its error would come only at the end of the transaction. So it's a known limit, written down.
