# A row that is seen through what links to it

2026-12-30. **Approved by the owner on 2026-12-30.** Built the same day; what changed on the way is under "While building".

## Why

Files, mostly. A viewer may open the photo of an answer, but not a file that somebody uploaded and attached nowhere. Today a role reads all
files of a workspace, or only its own. Both trials (expenses, inspections) differ from the first version here.

Of the 13 apps in `backend-template`, 9 attach files:

| Who | Sees | Apps |
| --- | --- | --- |
| the team | every file of the workspace | all 9 |
| a viewer | files attached to something | 8: assets, contracts, crm, expenses, hiring, inspections, notes, workorders |
| who asked | files of their own tickets | 1: tickets |

The last two are one rule: **you see a file when you see something that it is attached to.** It also decides who may open the file, as a service
that gives out download links asks this same question.

## The setting

One more word in the roles file, beside `all` and `own`:

```json
"viewer": { "*": "read", "inspections:file": { "read": "linked" } },
"asker": {
  "desk:ticket": { "read": "own", "add": "all" },
  "desk:file": { "read": "linked", "add": "all", "delete": "own" }
}
```

- **`linked`: rows that a row links to which the person may read, and their own.** Their own, or nobody could upload a file first and attach it
  afterwards. So each word reaches further than the one before: `own`, `linked`, `all`.
- Only for `read`. `change` and `delete` beside it are `own` or left out, as they can't reach further than `read`.
- Every link in the models counts, to one or to many, whatever its name. Nothing is written in the models.
- **One link away.** A row counts only if the person reads it by `all` or `own`, not by `linked` itself.
- Taken off everywhere, the file is gone for them at once.

| Way | For | Against |
| --- | --- | --- |
| **A word in the roles file (chosen)** | says who, which is what differs: the team sees all; one word for all 9 apps; changes without a new version | the rule must be ready in the database before a role uses it |
| A setting on the model, such as `"access": "linked"` | in one place | holds for everybody, also the team, who would lose sight of what isn't attached yet |
| A setting on the link, such as `"shares": true` | one link can show the file and another not | no app needs that; forgetting it closes files without a word |
| SQL of the author's | nothing to build | a rule of one's own is a finding for `attack` and `drift`, and the hole below is easy to miss |

## The hole that comes with it

Tried: a person who knows the id of somebody else's file attaches it to their own ticket, and then reads it. So:

**Whose `read` of a model is `linked` can only link to rows of it that they see.** It holds for links to one and to many, when adding and when changing.
The answer is Postgres's `42501` (403), the same whether there is such a row or not, so nobody learns of an id by trying. A link
that somebody else set stays valid when the person changes another field, as the link itself makes the row visible.

For `all` nothing changes. For `own` neither: a link shows them nothing there.

## How it is made

- The `read` rule of each table that a link leads to gets one more way in, always, as roles change without a new version.
- **By a function with the owner's rights, not a subquery in the rule.** Postgres refuses rules that lead back to each other (`infinite recursion
  detected`), and a ticket with files and a file with a link to its ticket is such a circle. For the same reason `linked` doesn't count for `linked`.
- **The function gives all ids once for each request,** and isn't asked for each row.

Measured on Postgres 18, 50,000 files of which 25,000 attached, milliseconds:

| | Role | Count all | A page of 100 | One file | Files of 100 tickets |
| --- | --- | --- | --- | --- | --- |
| today | `all` | 5 | 1 | 1 | 2 |
| asked for each row | `all` | 5 | 1 | 1 | 2 |
| | `linked`, tickets `all` | 2,212 | 12 | 2 | 5 |
| | `linked`, tickets `own` | 2,946 | 529 | 2 | 9 |
| **once (chosen)** | `all` | 5 | 1 | 1 | 2 |
| | `linked`, tickets `all` | 38 | 32 | 31 | 33 |
| | `linked`, tickets `own` | 12 | 9 | 6 | 13 |

The team pays nothing. A viewer pays about 30 ms for each request at that size, and never seconds. The indexes that it needs are there already.

Also tried there: both kinds of link, the circle, the hole and its closing, uploading and then attaching, and taking off. Not yet: Postgres 16, `attack`,
several models that link to the same file.

## While building

- **The check on new links is a trigger,** not a row rule: a rule that names a field keeps it from being dropped.
- **A linking row that the person added counts, also when they read its model by `linked`:** it is theirs. So whoever may change a row always sees what it shows.
- Databases of an earlier build are refused (`api_not_prepared`).
- **The check comes before the rules on a status** (`scalars_0_links`). After them, changing a link told whether an unseen row exists, and its status.
- Checking a new link to somebody else's row runs the whole function: 25,000 attached files, one row about 50 ms, 500 rows in one insert 4 to 6 s. A function that asks for
  one id would end that; left for when somebody needs it.
- A link inside a value stored as `jsonb` shows nothing.
- `attack` stopped with an error for any two models that link to each other. It doesn't any more.
- Measured again with the real rules, 50,000 files, milliseconds, Postgres 16 / 18: a page of 100 takes `all` 1.2 / 0.7, `linked` with all tickets 11 / 8, with own
  tickets 10 / 7. It is faster than the trial above, as nobody's rows are looked up where the role reads all of a model.

## What changes in the parts

- **Roles file:** the word, and messages for `add`, `change` and `delete` with it. Who gives roles must have at least the same: `own`, then `linked`, then `all`.
- **Database:** one function for each table that a link leads to, in `scalars_rules`, written again when a model or field is renamed; the `read` rule; the check on new links.
- **`attack`:** expects of each person what `linked` gives, tries the hole through every link, and notices when a function or a check is taken out.
- **`drift`:** compares the functions, as it does those of the status rules.
- **Pages:** `docs/access.md`; and in the contract, for whoever serves the contents: ask the database *as the person* whether they see the row, then give the link.
- **Studio and `scalars`:** nothing, as the models stay as they are.

## How we know that it is enough

1. The inspections trial with one more line in its roles file: check X5 passes, no other changes, and the same for a new check in the expenses trial.
2. A person who asks sees the files of their own ticket and no others, with the models of tickets.
3. `attack` finds nothing in all three apps, and finds each of the breaks above.

## Not in this

- **The other way around:** who asked sees the *replies* to their own ticket, and only public ones. One app.
- More than one link away; `linked` for `change` or `delete`; choosing which links count.
- Storing or serving contents. A download link that was given out still works until it ends.
