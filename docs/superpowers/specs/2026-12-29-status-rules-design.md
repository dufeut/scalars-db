# Rules that depend on a status: design

Date: 2026-12-29. Status: **approved by the owner on 2026-12-29, with `"others"` and `matches`, and built.** Also decided that day:
an approval is a record that moves the status, the rules are triggers made by `scalars-db`, and the JSON covers the
common rules only.

## Why

The owner builds apps from models. Who may reach a row can be written in JSON; what a row's *status* allows can't,
so each app has triggers written by hand. All 13 apps in `backend-template` were read for this:

| The apps need | Where |
| --- | --- |
| a row's own status limits changing or deleting it | expenses, inspections, deals, weeks |
| only some moves from one status to another | the same |
| the status of the **linked** row decides | 12 tables in 7 apps |
| a time that follows the status, such as `solved_at` | 4 apps |
| a move that needs something of the rows below it | inspections, work orders |
| another row moves the status | expenses, tickets |
| rows that nobody deletes | decisions, stock movements, page versions |

What others do, and why we don't take one of them: `docs/research/2026-12-29-status-rules.md`.

The third is the most common, so it is part of this. Of *whose* the linked row is, only "nobody decides on their own
expense" is; the rest is the next design.

## The principle: common rules in JSON, the rest in SQL

It holds for the whole scalars family, and is in the instructions of each repository.

- A setting is added when several real apps need it, not because it could be useful.
- It says **what** is true, with fixed words, names of fields and lists of values. No expressions, no "or", no
  calculations, no loops.
- What doesn't fit stays an ordinary trigger, function or program of the author's, and our tools leave it alone.

## What it looks like

```json
"expense": {
  "$db": {
    "change": { "status": ["draft"] },
    "delete": { "status": ["draft", "rejected"] }
  },
  "title": "string",
  "amount_cents": "int32",
  "status": {
    "type": "enum", "values": ["draft", "submitted", "approved", "rejected"],
    "$db": {
      "default": "draft", "set": "later",
      "moves": { "draft": ["submitted"], "submitted": ["draft"], "rejected": ["draft"] }
    }
  },
  "closed_at": {
    "type": "date_time", "nullable": true,
    "$db": { "set": "never", "since": { "status": ["approved", "rejected"] } }
  }
},
"decision": {
  "$db": {
    "add": { "expense.status": ["submitted"], "expense.created_by": "others" },
    "then": { "expense.status": "decision" },
    "delete": "never"
  },
  "expense": { "type": "link", "to": "expense", "$db": { "set": "once", "on_delete": "cascade" } },
  "decision": { "type": "enum", "values": ["approved", "rejected"], "$db": { "set": "once" } },
  "amount_cents": { "type": "int32", "$db": { "set": "once", "matches": "expense.amount_cents" } }
}
```

```json
"inspection": {
  "$db": { "add": { "template.archived": [false] }, "change": { "status": ["draft"] }, "delete": { "status": ["draft"] } },
  "template": { "type": "link", "to": "template", "nullable": true, "$db": { "set": "once" } },
  "status": {
    "type": "enum", "values": ["draft", "finished"],
    "$db": {
      "default": "draft", "set": "later",
      "moves": { "draft": ["finished"] },
      "needs": { "finished": { "answer.result": ["ok", "problem", "not_applicable"] } }
    }
  }
},
"answer": {
  "$db": {
    "add": { "inspection.status": ["draft"] },
    "change": { "inspection.status": ["draft"] },
    "delete": { "inspection.status": ["draft"] }
  },
  "inspection": { "type": "link", "to": "inspection", "$db": { "set": "once", "on_delete": "cascade" } },
  "result": { "type": "enum", "values": ["ok", "problem", "not_applicable"], "nullable": true }
}
```

## The settings

| Key | On | Says |
| --- | --- | --- |
| `add` | model | a row can be added only while this holds |
| `change` | model | its fields and its `many` links can be changed only while this holds |
| `delete` | model | it can be deleted only while this holds; or `"never"` |
| `then` | model | after a row is added, the linked row's status becomes the value of this field |
| `moves` | status field | from each status, the ones that a person may set |
| `needs` | status field | to reach this status, every row below has one of these values |
| `matches` | field | a new row must send the value that this field of the linked row has now |
| `since` | `date_time` field | since when the status is one of these; empty while it isn't |

**Conditions.** `add`, `change`, `delete` and `since` hold `{ "<field>": [values] }`.

- A plain name is a field of the row itself. `expense.status` is a field of the row that the link `expense` leads to,
  one link away and no further. `add` takes only linked fields, `since` only the row's own.
- The field is a required enum or boolean, and not a list. The values are its own, at least one.
- Several fields must all hold. There is no "or".
- A link that is empty has nothing to check, so it holds: an inspection without a template can be added.

**`"<link>.created_by": "others"`**, only in `add`: whoever added the linked row can't add this one, `owner` included. A row that a
program added is nobody's, so anybody can.

**`change`** looks at the row **as it was before the request**.

- The row's own fields that it names, here `status`, are free of its own conditions, or a status could never move; `moves` is for
  those. So a submitted expense can go back to `draft`, and be edited in the next request, but not both in one.
- A condition on a linked row holds for every field: under a locked parent nothing of the row can be changed by a request on it
  (a `then` is another way, see there).
- Sending the value that is there already is no change.
- With a link, both the row it led to and the one it leads to now must allow it.

**`add`** is also checked when the link of an existing row is changed to another row.

**`matches`** names a field of the linked row with the same type, stored in one column and not as JSON. A page that shows an old amount can't approve the
new one. An empty link has nothing to match.

**`then`, `matches` and `"others"` are about the moment a row is added.** So the link they use, and the field with `matches`, need
`"set": "once"`; otherwise somebody could change them the next moment.

**`moves`**: a status without a list is final. A status that no list leads to can't be set by hand, by nobody, also not
by `owner`. It needs `"set": "later"`, or a new row could start anywhere.

**`needs`**: `answer.result` is a field of a model that links here, in the same domain, or written `domain:model.field`.
There must be exactly one such link. No rows at all is fine. The model below must have `add` and `change` on this very
status, without the status that needs something; otherwise an empty answer could be added a moment later.

**`then`** names a required enum field of the model with `"set": "once"`, all of whose values are statuses. The link is required.
The model must also have `add` on the same status: that says from where. It isn't bound by `moves`, nor by the linked row's `change`, as it is
the other way to reach a status; only by its own `add`, which reaches one link. So if an expense has `"change": { "period.open": [true] }` and its
period is closed, a request can't change its status, but a decision still approves it. Who wants that stricter writes an ordinary trigger.
It can't lead to a status with `needs`. Where a `needs` looks at the status that it moves, it can make a row ready but not
undo that: it is refused if `add` allows a value that is enough and the field has one that isn't.

**`since`** is filled in when the status enters the list, kept while it stays in it, and emptied when it leaves. Only entering and
leaving do something, so rows from before the setting stay as they are. It follows
the status for everybody, also for a `then` and for the owner's programs, which may give a time of their own when it enters.
It needs a nullable field without a `default`, which would give a new draft a time, and `"set": "never"` where there is access.

**Who is bound.** Everybody who comes through the API, `owner` too; not the login that owns the tables. That is
exactly who the access rules bind. So all but `since` need a model with access `workspace`. Roles keep saying *who* may
do something; these settings say *when* it can be done, for everybody.

**Rows that are there** are never changed or checked when a setting is added, as with `default`.

## What people get

| Error | HTTP | When |
| --- | --- | --- |
| `wrong_status` | 409 | `add`, `change` or `delete` doesn't hold now |
| `wrong_move` | 409 | `moves` doesn't lead there |
| `not_ready` | 409 | `needs` isn't met |
| `changed_meanwhile` | 409 | `matches`: the linked row has another value now |
| `not_your_own` | 403 | `"others"`: the linked row is one's own |
| `needs_read_committed` | 500 | a move with `needs` in a transaction of another isolation level: a mistake of the program, not of the person |
| Postgres's `42501` | 403 | deleting where `delete` is `"never"` |

The detail names the model, the field, its status and those that are allowed, never another value. For
`changed_meanwhile` it names the field, not the value.

- **A request that touches many rows is refused as a whole** if one of them is locked. Rows that a person's roles don't let
  them change are still skipped without a word, as today.
- Who may add to a row can learn its status, and the value that `matches` compares, by trying, also without the right to read it. Nobody without the right to
  add, change or delete does (who may change or delete a row learns the status of its parent), nor anybody of another workspace.

## How it works

`apply` writes triggers, in the same place and moment as the row rules (`internal/sqlplan/rules.go`): once per table, at the
end of a revision, where the rules or columns changed. Both ends of a link count: a change of `expense.status` also
writes `decision` again.

| Trigger | For | Why so |
| --- | --- | --- |
| `BEFORE INSERT OR UPDATE` | `since` | it fills in a value; runs for everybody |
| `BEFORE UPDATE OR DELETE` | `change`, `delete`, `moves`, `needs`, `add` for a changed link | after the row rules chose the rows, so others' rows tell nothing |
| `AFTER INSERT` | `add` with `"others"`, `then`, `matches` | **not before**: Postgres looks at the right to add only after `BEFORE` triggers, so one would tell a status to somebody without the right |
| on join tables | `change` | links belong to their record |

- All but `since` have `WHEN (row_security_active(...))`, as in `access.sql`. So who is bound can't differ from access, and
  what Postgres itself does, such as deleting the answers with their inspection, isn't stopped.
- Their functions run with the owner's rights (`SECURITY DEFINER`, fixed `search_path`), so an approver needs no right to change
  expenses. Each looks up by workspace and id together.
- The linked row is locked while it is looked at: `FOR SHARE`, and with `then` `FOR NO KEY UPDATE`, or two approvers could each
  hold the lock that the other waits for.
- If the status that `then` moves is part of a `unique`, two approvers at the same instant can get Postgres's `40P01` (deadlock) in place of
  `wrong_status`: the foreign key takes its lock before the trigger runs. It is still one decision and one error.
- A move with `needs` is refused unless the transaction is `READ COMMITTED`, Postgres's default. At the stricter levels it can miss a
  row that was added a moment ago (measured), and `SERIALIZABLE` helps only if everybody uses it.
- `"delete": "never"` is no trigger: the right to delete isn't granted.
- `since` runs last of the `BEFORE` ones. Otherwise the time it empties on the way back to `draft` would count as an edit of a locked row.
- The functions name columns, and Postgres doesn't rename in them. So where a step renames or drops something that one names, it is written
  again in the same transaction; otherwise a `backfill` in that revision fails (tried).
- They are in a schema of their own, `scalars_rules`, which nobody else may use, so the API doesn't show them.
- No trigger names a column in its definition (`UPDATE OF`, `WHEN`), so none stops Postgres from dropping a field.

**Tried on Postgres 16 and 18** (2026-12-29, throwaway databases, SQL written by hand): each error above but `"never"`; a person without the right to add gets the
rule's error and not the status; two decisions in one statement; two approvers at once (the second is refused, one decision
stays); an unanswered row added while the parent is being finished (`not_ready`); deleting an expense takes rows below with it that nobody
could delete alone; the owner's login isn't bound and can drop the field. 
Also a changed link (both ends count), an upsert into a finished inspection, links in join tables, one's own expense, and an amount that changes while it is
decided. The rules cost about 0.04 ms for each row changed (50,000 rows: 0.2 s without, 2.1 to 2.5 s with), and finishing an inspection with 50,000 answers takes about
10 ms.

## Held against the 13 apps

| App | In JSON | Stays SQL or differs |
| --- | --- | --- |
| expenses | frozen when submitted or approved, moves, decisions, payments only on approved ones, decisions stay, nobody decides on their own, the amount is the one they saw | editing a rejected one takes two requests |
| inspections | finished ones and their answers frozen, every answer has a result, no archived template, `finished_at` | at least one answer; a `problem` needs a comment; copying the template's questions |
| work orders | done only when the list is, closed ones' items and materials frozen, `closed_at` | none |
| assets, hiring | no loan of a retired asset, no application to a closed opening | none |
| tickets | `solved_at` | a reply sets `open` or `waiting`, by who wrote it |
| crm | won and lost are final, `closed_at` | only stage and value freeze; `lost_reason` only when lost |
| timesheets | no new hours on an archived project | a week that was handed in (no link leads to it); the copied rate; admins delete an approved week, members don't |
| stock, wiki | movements and versions are never deleted | levels, versions, "archived only stops what comes in" |

Files weren't part of the comparison (photos of an answer are also two links away). Contracts, notes and okrs have no
such rules.

**A tag of a finished record can still be deleted** as a tag, and its links go with it: Postgres does that itself.

## What changes in the parts

- **Contract:** the eight keys in `db-settings.json` and in the format's page; `set_db` steps can hold objects; the errors in
  `scalars-access-1.md`.
- **`check`** refuses each misuse above with the place and the reason, also a value that the enum doesn't have.
  It warns of a status that no move, `then` or default leads to.
- **Renames** of a field, model or domain rename it in these settings too, in the same step, also in *other*
  models. Removing a field that one names is refused, as with `unique`. Between the steps of a revision they may not fit; its
  end must.
- **`apply`, `rollback`, `drift`:** make, change and remove the triggers; `drift` reports one changed by hand, and still not
  the author's own.
- **`attack`:** tries each rule from a status that forbids it and one that allows it. Each rule gets its holes in
  `scalarsdb_breaks_integration_test.go`.
- **The three sample apps** get their real rules, and the cases marked `byStatus` come out as in `backend-template`, tried row by row.
- **`docs/access.md`:** a part on statuses, with how to write the rest as a trigger.
- **Studio:** nothing now. The JSON comes first, as decided.

## Approaches

**How something is approved**

1. **A record that moves the status (chosen by the owner).** Who, when and why is kept, and the roles file needs nothing new. An extra model.
2. Roles that may make some moves. No extra model, but roles must know moves, and nothing is recorded.

**Where the rules run**

1. **Triggers (chosen by the owner).** They see the row before and after, lock the linked one, and say what is wrong.
2. Row rules. They can't compare before with after, and a refused change looks like "0 rows".
3. The API or gateway. Holds only for what passes there, and the contract says that any gateway will do.

**Where they are written**

1. **In the models, under `$db` (chosen).** They are true for everybody, so they aren't the roles'.
2. A file of its own for how work moves on. It would name the same fields again, and renames would break it.

`then`, `matches` and `"others"` cover one app of the 13, fewer than the principle asks for. `matches` and `"others"` are in by the owner's choice: there it is about
money, and self-approval is what others refuse by default. `then` is in because the owner chose to approve by a
record, and without it every such app needs a trigger.

## Later

More ideas from other projects, for later: `docs/research/2026-12-29-ideas-to-take.md`.

## Not in this

- Whose the linked row is, beyond `"others"`; rules that differ by role; "or"; more than one link away; freezing only some fields (one app).
- `then` with a fixed value, or by a change instead of a new row. No app needs the first, and the second is a chain.
- A log of all status changes.

## Left to the builder

Names of triggers and functions, the exact texts of messages, one function per table or several, and the order of the work.
