# When a row was last changed, and by whom: `last_change`

Status: approved by the owner on 2026-12-29.

## Why

`notes` and `wiki` in `backend-template` both show when something was last edited, and each keeps a trigger of its own for it. In
the wiki only a new title or body counts, not that a page was moved or archived; it also says who it was.

## What it looks like

```json
"title":      "string",
"body":       "text",
"position":   "int32",
"updated_at": { "type": "date_time", "$db": { "set": "never", "last_change": ["title", "body"] } },
"updated_by": { "type": "string", "nullable": true, "$db": { "set": "never", "last_change": ["title", "body"] } }
```

- The value is a list of fields of the same model, or `"any"` for all of them.
- **The field's type says what is filled in:** a `date_time` gets the time of the request, a `string` the id of who sent it.
- A new row gets both at once, so a required `updated_at` needs no `default`.
- Only another value counts. Sending the value that is there already is no change, as for `change`.
- `"any"` leaves out the fields that the database fills in by itself: those with `last_change` or `since`.
- The names of the fields are the author's. A model can have several, such as one for its text and one for its price.

## Who counts

| Who changes the row | `updated_at` | `updated_by` |
| --- | --- | --- |
| a person, through the API | the time | their id |
| a decision, by `then` | the time | who decided |
| a program with the login that owns the tables | the time | empty: nobody is signed in |
| a migration's `backfill` | stays | stays: nobody edited the row |

- `updated_by` is a plain id, like `created_by`: it stays when the person leaves. So `person` isn't allowed beside it.
- A program that adds a row may give both values, so old data can be brought in with its times.
- A change of a `many` link isn't one of the row, and doesn't count.

## Nobody overwrites somebody else

With `updated_at`, a program saves only if nobody else did in between, by naming the time it read:

    PATCH /wiki_page?id=eq.0198...&updated_at=eq.2026-12-29T10:15:30.123456%2B00:00

No row comes back when somebody was faster: read again. This needs no setting. The time must be sent back as the text it came
as: a JavaScript `Date` cuts it to milliseconds, and then it never matches. It protects only the fields that `last_change` lists.

## What is refused

By `check`, with the place and the reason:

- a type other than `date_time` or `string`; a model without a table
- a `string` that is required, as a program has no id to fill in; or one in a model whose access isn't `workspace`, as nobody is known there
- without `"set": "never"` in a model with access `workspace`; beside `default`, `since` or `person`
- a name that isn't a field of the model, is the field itself, a `many` link, or a field with `last_change` or `since`; an empty list; a name twice

## Approaches

- **One setting, whose meaning follows the field's type (picked).** One word to learn; both fields are declared in the same way.
- **Two columns that every table gets,** as `created_by` is one. Nothing to write, but every table would pay for it, and the wiki's "only title or body"
  couldn't be said.
- **Two settings, one for the time and one for the person.** More words, and the type already says which it is.

The name says what the field holds. `touch` was dropped, as it says nothing; `changed` is too close to `change`, which means something else.

## In the parts

- **Contract:** `last_change` in `db-settings.json`, the schema and `contract/README.md`. In a `set_db` step it is a list or `"any"`.
- **Renames** go into the list; removing a field that is in it is refused, as for the settings on a status.
- **SQL:** in the function that fills in `since` (`scalars_2_since`), after the rules have held. For every login, also in projects without access rules.
- **`drift`** compares it like the others. **`attack`** tries that nobody can write the fields, and that they follow a change.
- **`docs/access.md`:** the settings' table, and "nobody overwrites somebody else".
- **Studio:** with the other settings, in the step that is approved already. It needs nothing of its own.

## Done when

- `notes` and `wiki` pages are written as models, and behave as their triggers do now, on Postgres 16 and 18.
- Two people save the same page at once: one wins, the other gets no row.
- A `backfill` in a later version leaves both fields as they were.
- A row changed by a decision, a program and an upsert has what the table above says.
- Projects without the setting keep the same SQL and checksums.

## Not in this

The wiki's `version` counter and its history of versions stay the app's own trigger: one app needs them.
