# Access by workspace

With one setting, the database itself keeps each customer's rows apart, and
lets each person do only what their roles allow. It works for whatever talks
to the database as the signed-in role: PostgREST, or a program of your own.

    org  ->  workspaces  ->  rows
      \-> people, each with roles in each workspace

What each part between a person and the data must do is in
[`contract/scalars-access-1.md`](../contract/scalars-access-1.md).

## In the models

`"$db": { "access": "workspace" }` at the project turns it on. Each model can
then say otherwise in its own `$db`:

| `access` of a model | Who reaches its rows |
| --- | --- |
| `workspace`, also when left out | members of the row's workspace, as far as their roles allow |
| `shared` | everybody signed in reads them; nobody changes them through the API. For lists such as countries |
| `private` | nobody through the API |

- Each table of a workspace gets a column `workspace_id`. Postgres fills it in
  from the request; nobody can write it.
- It also gets a column `created_by`: the id of who added the row, as their token
  says. Nobody can write it either. It is empty for rows that a program of yours
  adds, and stays when the person leaves. Roles can be limited to it (step 3).
- `unique` counts within a workspace, and a link can't lead into another one.
- `"$db": { "person": "member" }` on a string field means it holds the id of a
  member of the row's workspace. When that person leaves, `on_delete` decides:
  the field is emptied (`set_null`), or the row goes (`cascade`). A required
  field needs `cascade`.
- A link with `many` goes when either end is deleted. With `"$db": { "on_delete": "restrict" }` the row it leads to can't be deleted while a
  record has it: a receipt stays as long as its expense does, or until it is taken off, which is a change of the expense. For tags
  leave it out. When the record or the whole workspace is deleted, the links go as always. A row that goes when a person leaves
  (`cascade`) can't be kept: `check` refuses it, or that person could never be removed.
  When the record and the kept row both go with a third one (`cascade`), deleting that one is refused (`23503`) if the kept
  row's model comes before the record's in the models file. Delete the records first, or put their model first.
- `"$db": { "set": "once" }` on a field says when it is given. It holds for every
  role, also `owner`; a program of yours can still write the field.

  | `set` | With a new row | Later |
  | --- | --- | --- |
  | left out | yes | yes |
  | `once` | yes | no |
  | `later` | no | yes |
  | `never` | no | no: for `since` and `last_change` (below), a trigger or a program of yours |

  `later` and `never` need a field that is nullable or has a
  [`default`](../README.md#first-values): `"$db": { "default": "open", "set": "later" }`.
  A `created_at` is a `date_time` with `"$db": { "default": "now", "set": "never" }`.
  `set` isn't for links with `many`, nor for fields inside an
  embedded model.
  There is no `read_only` or `write_only`. Read-only is `"set": "never"`. For a value that nobody may read
  through the API, such as the hash of a token, use a model of its own with `"access": "private"`, and let a
  program of yours write it.
- The word `org` is reserved for `access`, and refused for now.
- Turning access on, or changing it for a model, is refused while the table has
  rows (`access_needs_empty_table`): nobody could say whose they are. If the app
  writes some while the revision runs, it stops there: empty the table and run
  `apply` again.

## Rules on a status

Roles say *who* may do something. These settings say *when* it can be done, for everybody who comes
through the API, `owner` too. The login that owns the tables isn't bound, so a program of yours that uses it is free.

An expense that only who added it can change, that is frozen once it is sent, and approved by a decision of somebody else:

```json
"expense": {
  "$db": {
    "change": { "status": ["draft"], "created_by": "own" },
    "delete": { "status": ["draft", "rejected"], "created_by": "own" }
  },
  "title": "string",
  "amount_cents": "int64",
  "status": {
    "type": "enum", "values": ["draft", "submitted", "approved", "rejected"],
    "$db": {
      "default": "draft", "set": "later",
      "moves": { "draft": ["submitted"], "submitted": ["draft"], "rejected": ["draft", "submitted"] }
    }
  },
  "closed_at": { "type": "date_time", "nullable": true, "$db": { "set": "never", "since": { "status": ["approved", "rejected"] } } }
},
"decision": {
  "$db": {
    "add": { "expense.status": ["submitted"], "expense.created_by": "others" },
    "then": { "expense.status": "decision" },
    "delete": "never"
  },
  "expense": { "type": "link", "to": "expense", "$db": { "set": "once", "on_delete": "cascade" } },
  "decision": { "type": "enum", "values": ["approved", "rejected"], "$db": { "set": "once" } },
  "amount_cents": { "type": "int64", "$db": { "set": "once", "matches": "expense.amount_cents" } }
}
```

An inspection that finishes only when every question is answered, and is then a record, with its answers:

```json
"template": { "name": "string", "archived": { "type": "boolean", "$db": { "default": false } } },
"inspection": {
  "$db": { "add": { "template.archived": [false] }, "change": { "status": ["draft"] }, "delete": { "status": ["draft"] } },
  "template": { "type": "link", "to": "template", "nullable": true, "$db": { "set": "once" } },
  "title": "string",
  "answered_at": { "type": "date_time", "nullable": true, "$db": { "set": "never" } },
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
  "question": "string",
  "result": { "type": "enum", "values": ["ok", "problem", "not_applicable"], "nullable": true }
}
```

A month that can't be closed while something in it is pending, so its total never changes afterwards. Here expenses belong
to a period, and the decision of the first example stays as it is:

```json
"period": {
  "month": "string",
  "status": {
    "type": "enum", "values": ["open", "closed"],
    "$db": {
      "default": "open", "set": "later",
      "moves": { "open": ["closed"] },
      "needs": { "closed": { "expense.status": ["approved", "rejected"] } }
    }
  }
},
"expense": {
  "$db": {
    "add": { "period.status": ["open"] },
    "change": { "status": ["draft"], "period.status": ["open"] },
    "delete": { "status": ["draft", "rejected"], "period.status": ["open"] }
  },
  "period": { "type": "link", "to": "period", "$db": { "set": "once", "on_delete": "restrict" } },
  "amount_cents": "int64",
  "status": {
    "type": "enum", "values": ["draft", "submitted", "approved", "rejected"],
    "$db": {
      "default": "draft", "set": "later",
      "moves": { "draft": ["submitted"], "submitted": ["draft"], "rejected": ["draft", "submitted"] }
    }
  }
}
```

A draft holds the period open too: send it or delete it first. Without `needs` a period closes at any time, and what is
still pending can be approved later, which changes the total of a closed month.

| Setting | On | Says |
| --- | --- | --- |
| `add` | model | a row can be added only while the linked row is so |
| `change` | model | its fields and its `many` links can be changed only while this holds |
| `delete` | model | it can be deleted only while this holds; or `"never"` |
| `then` | model | after a row is added, the linked row's status becomes the value of this field |
| `moves` | status field | from each status, those that a person may set. One without a list is final |
| `needs` | status field | to reach this status, every row below has one of these values. No rows below is fine |
| `matches` | field | a new row must send the value that this field of the linked row has now |
| `since` | `date_time` field | since when the status is one of these; empty while it isn't. Also without access rules, and for every login |

What each needs, or `check` refuses it:

- All but `since` need a model with access `workspace`; for `then` and `"others"` the linked model too.
- `moves`: a required enum with `"set": "later"`, or a new row could start anywhere.
- `then`: a required link, a required enum whose values are all statuses there, both with `"set": "once"`, and an `add` on the same
  status. It can't lead to a status with `needs`, nor undo what a `needs` further up asks for.
- `matches`: `"set": "once"` on the field and on its link, and two fields of the same type, each stored in one column and
  not as JSON. `"others"`: `"set": "once"` on its link.
- `needs`: a required enum; in the model below exactly one link to this model, and `add` and `change` on this very status,
  neither allowing the one that needs something. The field below may be empty; that isn't ready.
- `since`: a nullable `date_time` without a `default`, with `"set": "never"` where the model has access `workspace`, and only fields of the row itself.

How they work:

- `status` is a field of the row itself, `expense.status` one of the row that its link `expense` leads to, one link
  away and no further. The fields are required enums and booleans. Several must all hold; there is no "or". An
  empty link has nothing to check.
- `add` is also checked when the link of a row that is there is changed to another row.
- `"<link>.created_by": "others"`, only in `add`: nobody adds a row to what they added themselves.
- **`change` looks at the row as it was before the request.** The status itself stays free, as `moves` is for it: a
  submitted expense goes back to `draft` in one request, and is edited in the next. Sending the
  value that is there already is no change.
- **`"created_by": "own"`, in `change` and `delete`: only who added the row, whatever their role, `owner` too.** The role must allow it
  as well. It needs no status beside it. Unlike a status in `change`, it holds for everything: the fields, the `many` links and
  the status itself, so nobody submits or withdraws the expense of somebody else. A decision (`then`) isn't bound by it, nor is
  what `on_delete` does: who may delete a tag takes it off everybody's records.
  Somebody else's row isn't touched, and that is no error (0 rows), as with `own` in the roles file. That one is for a single role; this one is a fact about the record.
  A row that a program added is nobody's, and that of a person who left stays as it is: only a program of yours can change them.
- **Under a locked parent nothing of a row can be changed by a request on it**, its own status neither. A decision
  (`then`) is another way: it is bound neither by `moves` nor by the linked row's `change`, only by its own `add`. So an expense whose
  `change` asks for an open period can still be approved when the period is closed. Who doesn't want that
  gives the period a `needs`, as in the example above: then nothing is pending when it closes.
- **A request over many rows is refused as a whole if one of them is locked.** Filter by the status, too. Rows that
  the person's roles don't reach are skipped, as always.
- An add-or-change (upsert) of many rows that moves the link of a row to a parent later in the same list is refused
  (`23503`). List the parent first.
- A tag of a finished record can still be deleted as a tag, and its links go with it.
- When two people approve at the same moment, one of them gets `wrong_status`. If the status is part of
  a `unique`, it can be Postgres's `40P01` (deadlock) instead. There is only ever one decision.
- A move with `needs` works only in a transaction that is `READ COMMITTED`, Postgres's default. PostgREST uses it too, unless you give a
  function of yours another one.
- Rows that are there are neither checked nor changed when a setting is added.
- `check` refuses a setting that can't work, with the place and the reason, and warns of a status that nothing leads to.

What gets past them:

- **The login that owns the tables, and your own `SECURITY DEFINER` functions**, are free, and `then` doesn't run for them either: a program that adds a
  decision must set the expense's status itself. Only `since` is for every login.
- **What the database does by `on_delete`.** A decision with `"delete": "never"` goes with its expense. A member who
  leaves empties a `person` field of a locked row, or takes the row along with `cascade`.
- **`set_null` on a link unlocks a row**, as an empty link has nothing to check: an expense under a closed period can be changed once
  the period is deleted. Give the period a `delete` too, or the link `"on_delete": "restrict"`.

### A field that a status needs

`required_when` and `only_when` ([README](../README.md#fields-that-depend-on-another)) tie a field to a status of its own row: a sent claim has a date, a lost deal
its reason. They hold for every login, also the owner's. Two things to know beside the rules on a status:

- **`change` looks at the row as it was.** With `"change": { "status": ["draft"] }`, nobody can send a reason together with the move from
  `submitted` to `rejected`. Add that status to `change`, or keep the reason on the decision's row. `check` warns of such a move.
- **`then` changes the status alone.** Where the status before a decision and after it differ in what a field needs, `check` refuses the
  setting: the decision couldn't be made. Keep the field on the decision: `"reason": { …, "$db": { "required_when": { "decision": ["rejected"] } } }`.

### What doesn't fit

The settings are for what many apps need. The rest is an ordinary trigger of yours. This one asks for
at least one answer, which `needs` doesn't:

```sql
CREATE FUNCTION inspection_has_answers() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF NEW.status = 'finished' AND OLD.status <> 'finished'
    AND NOT EXISTS (SELECT FROM public.app_answer WHERE workspace_id = NEW.workspace_id AND inspection_id = NEW.id) THEN
    RAISE EXCEPTION USING ERRCODE = 'PT409', MESSAGE = 'not_ready', DETAIL = 'an inspection needs an answer';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER z_has_answers BEFORE UPDATE ON app_inspection
  FOR EACH ROW EXECUTE FUNCTION inspection_has_answers();
```

It is `SECURITY DEFINER` so that it counts all answers. With the rights of the person who asks, somebody who reads only their own rows
couldn't finish an inspection that others answered.

**A trigger that changes the linked row must lock it first.** The rules hold that row so that its status stays, and
two people at once would each wait for the other: one gets `40P01` (deadlock). So a first trigger, whose name sorts
before `scalars_`, takes the stronger lock. Here each answer writes down when its inspection was last answered:

```sql
CREATE FUNCTION answer_locks_inspection() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  PERFORM FROM public.app_inspection
    WHERE workspace_id = NEW.workspace_id AND id = NEW.inspection_id FOR NO KEY UPDATE;
  RETURN NEW;
END $$;

CREATE TRIGGER a_lock_inspection BEFORE INSERT OR UPDATE ON app_answer
  FOR EACH ROW EXECUTE FUNCTION answer_locks_inspection();

CREATE FUNCTION answer_touches_inspection() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  UPDATE public.app_inspection SET answered_at = now()
    WHERE workspace_id = NEW.workspace_id AND id = NEW.inspection_id;
  RETURN NULL;
END $$;

CREATE TRIGGER z_touch_inspection AFTER INSERT OR UPDATE ON app_answer
  FOR EACH ROW EXECUTE FUNCTION answer_touches_inspection();
```

These two need `SECURITY DEFINER` as well: nobody may write `answered_at` through the API, and the lock finds no row for a person who may not
change inspections. Such a function passes all rules, so it must name the workspace itself. The example is for a link that is
`"set": "once"`. If the link can change, lock the old and the new row, in the order of their ids.

- Run it as the login that runs `apply`, after `apply`. `PT409` becomes HTTP 409.
- **The name decides the order.** Postgres runs a row's `BEFORE` triggers by name, and those of the settings are called
  `scalars_0_links` (new links, for [`linked`](#files-and-what-they-are-attached-to)), `scalars_1_rules` and `scalars_2_since`. A name after them, such as `z_...`, runs when the rules hold and the
  time is filled in, and what it changes in its own row isn't checked any more: right for a counter. What a trigger with a name
  before them, such as `a_...`, changes there is checked as if the person had sent it. **So a trigger that sets a link from what the
  person sent needs a name before them,** or they could link to a file that they don't see, and then read it. For a lock on the linked row only
  a name before them will do.
- It binds every login, a program of yours too. Unless it is `SECURITY DEFINER`, it reads other tables with the rights of the person who asks.
- **Write a trigger, not a `CHECK`.** `drift` and `attack` both report a constraint on a model's table that isn't in the
  models, and end with exit 1.
- A trigger that adds rows for the person, without `SECURITY DEFINER`, leaves out `workspace_id` and `created_by`, as nobody may write them. A
  program with the owner's login, and `attack`, then get `sign_in`, as there is no request to take them from. For people only, add
  `WHEN (row_security_active('public.app_inspection'))`, with the table of the trigger, before `EXECUTE`; the program adds those rows itself.
- The functions of the settings are in the schema `scalars_rules`, which is made again as needed: put nothing of yours there.
  `apply`, `rollback` and `drift` leave your triggers alone. So when a field is renamed, change your function too.
- Leave columns out of the `CREATE TRIGGER` line (`UPDATE OF`, `WHEN`): Postgres would then refuse to drop them in a
  later version.

## Reports

A view adds things up, and needs one option, `security_invoker`, so that Postgres reads with the rights of the person who asks:

```sql
CREATE VIEW to_pay WITH (security_invoker = true) AS
  SELECT workspace_id, created_by, sum(amount_cents) AS amount_cents
  FROM app_expense WHERE status = 'approved' GROUP BY workspace_id, created_by;
GRANT SELECT ON to_pay TO app_user;
```

It then shows only rows that they may read, in the workspace of the request, and `attack` and `drift` leave it alone. Without the option it shows
everybody the rows of all workspaces, and both name it. So they do with a materialized view, which can't have the option, and with a
view that has a rule or a trigger, as these may work with the rights of its owner. A view gets around a missing `USAGE` on a schema, so once
there is one, both also name what `app_user` has a right to in schemas that it can't look into. Whether it adds up right is up to you to check.

## Who changed it last, and when

```json
"updated_at": { "type": "date_time", "$db": { "set": "never", "last_change": ["title", "body"] } },
"updated_by": { "type": "string", "nullable": true, "$db": { "set": "never", "last_change": ["title", "body"] } }
```

`last_change` names fields of the same model, or is `"any"`. On a `date_time` it holds when one of them was last changed, on a
`string` the id of who did it. A new row has both at once, so a required `updated_at` needs no `default`.

| Who changes a row | The time | The person |
| --- | --- | --- |
| a person, through the API | now | their id |
| a decision (`then`) | now | who decided |
| a program with the login that owns the tables | now | empty; or what it gives itself, for either |
| a version with a `backfill` | stays | stays |

- Only a different value counts: saving a page as it was changes neither. Links to `many` aren't in the row, so they don't count.
- `"any"` is every field but those with `last_change` or `since`. A model may have several.
- **The person is a plain id.** It stays when they leave the workspace, so `person` can't be beside it.
- `check` refuses: another type; a field that isn't there, or is a link to `many`, or is filled in by the database itself; a
  `string` that is required, or in a model whose access isn't `workspace`; `default`, `since` or `person` beside it; and a missing
  `"set": "never"` where the access is `workspace`. The time also works without access rules.
- Rows that are there stay as they are when the setting is added. A required field needs a `backfill` for them, as always.

**So that nobody overwrites somebody else,** send the time that you read with the change:

```
PATCH /app_page?id=eq.<id>&updated_at=eq.2026-12-29T09:15:02.123456%2B00:00
```

No row comes back when somebody saved in between: read it again, and ask. Send the text as you got it, with `+` as `%2B`; a
JavaScript `Date` drops the last three digits, and then it never matches. It protects only the fields that `last_change` names.

A counter of versions, or a history of them, stays a trigger of yours.

## A first project

You need Postgres 16.16, 17.12, 18.7 or newer. Older ones have known holes in
row rules, and `apply` refuses them (`server_too_old`).

`app_owner` is the login that runs `apply`, and `app_user` the signed-in role.

**1. Prepare the server**, once for each database. Roles belong to the server,
so this needs a login that may make them; read the SQL first:

    scalars-db api-roles --user-role app_user --owner app_owner > api-roles.sql
    psql "$ADMIN_URL" -f api-roles.sql

**2. Apply.** The first time, say who may come in: the signed-in role, whose
tokens to trust, and what this app is called in them.

    export SCALARS_DB_URL=postgres://app_owner:...@localhost:5432/app
    scalars-db apply app.migrations.json \
      --user-role app_user --issuer https://login.example.com --audience my-app

The database remembers all three. Issuer and audience can be given again to
change them; the role can't be changed.

**3. Say what each role may do**, in a file next to the code:

```json
{
  "format": "scalars-roles/1",
  "roles": {
    "manager": { "*": "full", "$members": "full", "$workspace": "write" },
    "agent": {
      "desk:*": { "read": "all", "add": "all", "change": "all", "delete": "own" },
      "crm:*": "read"
    },
    "sales": { "*": "full", "hr:*": "none" }
  }
}
```

| Word | Means |
| --- | --- |
| `read` | read |
| `write` | read, add, change |
| `full` | read, add, change, delete |
| `none` | nothing; takes away what a wider line gives |
| an object | whose rows, for each action: `all`, or `own` for those the person added; `read` can also be [`linked`](#files-and-what-they-are-attached-to) |

In an object, an action that is left out isn't allowed. `add` is only `all`, and
`change` and `delete` can't reach further than `read`. Who has several roles may do
what any of them allows. The links of a record (`many`) belong to the record:
only who may change it can change them.

The closest line counts, and it alone: `domain:model`, then `domain:*`, then
`*`. `$members` is who else is in the workspace, `$workspace` its name. Both
must be named; `*` doesn't reach them. The role `owner` is always there and may
do everything.

    scalars-db roles roles.json           # make it so
    scalars-db roles roles.json --check   # only show what would change

### Files, and what they are attached to

A viewer may open the photo of a report, but not a file that somebody uploaded and attached nowhere. And who asks for help sees the files of their
own tickets. Both are one word for `read`:

```json
"viewer": { "*": "read", "desk:file": { "read": "linked" } },
"asker": {
  "desk:ticket": { "read": "own", "add": "all", "change": "own" },
  "desk:file": { "read": "linked", "add": "all", "delete": "own" }
}
```

- **`linked` is the rows that a row links to which the person may read, and their own.** Every link that is a column or a table of its own counts, to one or to many. One inside a value that is stored as `jsonb`
  doesn't; one stored as `columns` does. When nothing leads
  to a row any more, it is gone for them. So `linked` is more than `own` and less than `all`; a model that no link leads to is the same with `own`.
- `change` and `delete` beside it are `own`, or left out.
- **One link away.** A row that the person sees only by `linked` shows nothing further, unless it is their own.
- **They can only link to rows that they see**, or the id of a file would be enough to read it. Anything else gives `42501` (403), the same
  whether there is such a row or not. A link that somebody else set doesn't stand in the way of other changes. In a list of new rows that link to each other, the row that is linked to comes first. Whoever reads the model by `all` or `own`, or
  not at all, isn't checked: so look at the links that there are before a role goes from `own` to `linked`, as all of them count.
- Linking to a row that somebody else added looks through all that they see, once for each link. For one it is quick; hundreds in one request take seconds
  when tens of thousands of files are attached. Links to their own uploads don't need it.
- It is about the row. Where the contents are stored elsewhere, let that service ask the database as the person whether they see the row, and give a link
  that ends soon: one that was given out works until then.

Run it after each `apply` too. **A `*` line also reaches models that are new**,
as soon as they are applied: when a role must not see a new domain, give its
`none` line right after. A model that went and comes back, or a new one with the
name of an old one, starts closed for every role that had a line for it, until
`roles` runs.

**4. Try to break in**, in CI, with a fresh database each time (steps 1 and 2):

    scalars-db attack app.migrations.json --roles roles.json

It fills the database with orgs, people and rows, tries as each of them what
must fail and what must work, and undoes it all. `0 findings` and exit 0 mean
nothing was open. It refuses a database with rows in it. If it can't think of a
value for a field, it says which; give some in a file with `--samples`:
`{ "crm:customer.tax_id": ["12-345"] }`. A rule on a status that it couldn't try is a line
`warning: ...` (`"warnings"` with `--json`), and the exit code stays 0: read them.

**5. Look for changes made by hand**, now and then, in production:

    scalars-db drift app.migrations.json

It names a rule, right, function or trigger that is missing, extra or changed,
and any view, table or function beside the models that `app_user`, or
`app_user_anon` for people who aren't signed in, reaches. A [report](#reports) is fine. The login needs `CREATE` on the database, in a
project with access rules or [rules on a status](#rules-on-a-status).

## Using it from a program

PostgREST does this by itself: [postgrest.md](postgrest.md). A program of your own does the same three
things in each transaction, after it has checked the token's signature:

```sql
BEGIN;
SELECT set_config('request.jwt.claims', '{"iss":"https://login.example.com","aud":"my-app","sub":"user-1","exp":1893456000}', true),
       set_config('request.headers', '{"x-workspace-id":"0198..."}', true);
SET LOCAL ROLE app_user;
-- queries
COMMIT;
```

A new customer starts with `SELECT * FROM scalars_access.create_org('Acme')`,
which makes an org and its first workspace, with the caller as the owner of
both. `scalars_access.create_workspace(org, name)` adds one. People are rows of
`scalars_access.org_members` and `scalars_access.members`; whoever manages
members can only give rights they have themselves.

`SET LOCAL ROLE` is not a lock: SQL that a stranger wrote could undo it. Never
run text from a user as SQL in such a transaction.

## Errors

From requests:

| Error | HTTP | What to do |
| --- | --- | --- |
| `sign_in` | 401 | no user, or the token ended or has no `exp`, or its issuer or audience isn't the one given to `apply` |
| `choose_workspace` | 400 | send `X-Workspace-Id` with an id |
| `not_allowed_in_workspace` | 403 | not a member, or there is no such workspace |
| `not_allowed` | 403 | a member, whose roles don't allow this. Who may not add, change or delete never learns a status |
| `wrong_status` | 409 | `add`, `change` or `delete` doesn't hold now; the details name the field, its status and those that are allowed |
| `wrong_move` | 409 | `moves` doesn't lead there |
| `not_ready` | 409 | a row below doesn't have what `needs` asks for |
| `changed_meanwhile` | 409 | `matches`: the linked row has another value now. Show it again |
| `not_your_own` | 403 | the linked row is one's own, and `add` asks for somebody else's |
| `needs_read_committed` | 500 | a mistake of the program: a move with `needs` in a transaction of another isolation level |
| Postgres's `42501` | 403 | a field was sent that `set` doesn't allow now, or `id`, `workspace_id` or `created_by`; or a link was added to a record that isn't theirs to change; or `delete` is `"never"` |
| Postgres's `23503` | 409 | the row is still linked, or the link leads nowhere. On Postgres 18 a link to one row with `"on_delete": "restrict"` gives `23001`, which PostgREST answers with 400; leave `on_delete` out to get `23503` there too |
| `unknown_role` | 400 | the role isn't in the roles file; run `roles` |
| `org_needs_owner` | 409 | make somebody else an owner first |

Changing or deleting rows that aren't one's own is no error: 0 rows are touched, as
if they weren't there. A record and its links (`many`) need two statements when
somebody may change only their own.

From the commands:

| Error | What to do |
| --- | --- |
| `api_role_missing` | run the SQL of `api-roles`, or pass `--user-role`; from `api-roles` itself: a name is too long for a role |
| `api_identity_missing` | pass `--issuer` and `--audience` |
| `api_not_prepared` | the signed-in role could walk around the rules; the message says how. Run the SQL of `api-roles` again. Or the database is of an earlier build, with other rules: start a new one |
| `server_too_old` | update Postgres within its major version |
| `access_needs_empty_table` | empty the table, or start in a new database |
| `invalid_roles` | the roles file is wrong; the message says where |
| `role_in_use` | somebody still has a role that the file no longer has |
| `attack_needs_empty` | use a fresh database |
| `attack_needs_sample` | give a value in the samples file |
| `front_needs_an_answer` | give `front` an address, token and workspace that answer with a row |

## What is not protected

- **Postgres's estimates count the rows of all workspaces.** Whoever can ask for
  them learns about how many rows others have, and, by trying, which values.
  PostgREST 18.0 and newer refuse to give them (`db-count-allowed`,
  `db-plan-enabled`: leave both as they are); older ones and other engines may
  not, so refuse them in front: `Prefer: count=planned` and `count=estimated`,
  and the media type for query plans. `count=exact` is safe. A program of your
  own must not pass on `EXPLAIN`.
- **Whoever has the owner's login, or that of the API engine, can be anybody.**
  Both are secrets.
- A function you write that runs with the owner's rights (`SECURITY DEFINER`)
  can go around the rules, and so can a view, but for a [plain one](#reports). `attack` and `drift` name those
  that `app_user` reaches; checking them is up to you.
- Somebody who reads only their own rows can still find out by trying that another row
  of their workspace has a unique value, or an id. Never of another workspace.
- When a record goes, rows that link to it with `cascade` go too, whoever added them.
- `drift` doesn't report triggers you put on the models' own tables, only those it made itself.
- Who may add, change or delete a row can find out the status of the row that it links to by trying, also without the right
  to read that one. Who may add can find out the value that `matches` compares, too.
- A request that is running when somebody is removed still ends normally.
- One org alone can't be restored from a backup.
- A filter on a decimal, or for text inside a text, uses no index beside row
  rules: it reads all rows of the workspace.
- PostgREST can't filter by a field with one of eight names, such as `limit`;
  `check` warns of them. See [postgrest.md](postgrest.md#5-asking).
