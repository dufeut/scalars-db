# Access rules, unique fields and model settings: design

Date: 2026-12-28. Status: `scalars` 0.12.0 and `unique` are built. Access is built in
`scalars-db` as described here, with `docs/access.md` and `docs/postgrest.md`. **"Revision 2"
changes its JSON; approved by the owner, and built but for `access: org`.** Where the two
differ, Revision 2 counts.

Three repositories change: `scalars` (emails, kinds of models, files with `$db`),
`scalars-gui` (Studio: the settings) and `scalars-db` (everything in the database).

## Why

The owner wants to turn models into complete APIs with the least effort, for
their own apps, with strong separation between the customers who use them.
PostgREST makes an API from tables without code per app, but is only as safe as
the rules inside Postgres. Written by hand, one forgotten rule shows one
customer's data to another. So they are generated from one choice per model.

## Revision

After the research, asked for by the owner:

1. **Workspaces instead of companies.** A workspace holds the data and is the wall. An org
   groups people and workspaces, and is who pays.
2. The wall is a rule of its own, which no other rule can open.
3. A row is known by workspace and id together.
4. Enums are stored as text with a check in projects with access.
5. Old versions of Postgres are refused.
6. Nothing gets into the API by accident, and `drift` reports what did.
7. **Any gateway can stand in front.** What it must do is a contract, `scalars-access/1`, with
   a test. Our own gateway is one that follows it.
8. The attack test is built before the rules.
9. "Only my own rows" has its place in the roles file, but is not built yet.
10. Who changed members and roles is recorded from the start.
11. **Orgs, workspaces and members are tables of the platform, not models of the author's**, the
    same in every app. So a central service can fill them later, and no rule changes.

## Revision 2: the JSON, held against real apps

Before Studio gets an interface for it, the JSON was compared with every rule of the 13 apps in
`backend-template`. Who is in a workspace and what a role may do can be written. This can't:

| The apps need | How often |
| --- | --- |
| only one's own rows: members delete what they made, admins anything | 36 of 45 rules for deleting |
| a field that is given once and then fixed, such as a reply's ticket | about 20 models |
| what depends on a status: delete an inspection only while it is a draft | about 10 models |
| what depends on the linked row: nobody decides on their own expense; a customer sees the replies to their own ticket | 2 apps |

The first two are added now. Nothing is released with access, so nobody's files break.

### Whose rows: the roles file

A line's value is one of the short words, as before, or an object. **The object replaces the list.**

```json
"agent": {
  "crm:*": "read",
  "desk:*": { "read": "all", "add": "all", "change": "all", "delete": "own" }
}
```

- The values are `all` and `own`. An action that is left out isn't allowed. `add` is only `all`.
- `own` is what the person themselves added. Decided by the owner on 2026-12-28: always who
  created the row. A model that names another field, such as who a ticket is assigned to, can
  come later without breaking this.
- `change` and `delete` can't reach further than `read`: `"read": "own", "change": "all"` is refused.
- Of several roles, the widest counts for each action.
- Whoever hands out roles needs `all` to give `all`; with `own` one can only give `own`.
- `$members` and `$workspace` know only `all`.

### Who added a row: `created_by`

Each table with `access: workspace` gets a column `created_by`, beside `workspace_id`. Postgres fills
it from the token's `sub`; nobody can send or change it, and the API shows it. It is empty for rows
that a program of the owner's adds, so those are nobody's own. It isn't a link: it stays when the
person leaves. A field of the author's with that name is refused.

### Given once: a setting of the field

`"$db": { "set": "once" }`, on any field of a model that the API can write. The words are those of the
app builder in `backend-template`:

| `set` | When adding | Later |
| --- | --- | --- |
| left out | yes | yes |
| `once` | yes | no |
| `later` | no, it starts empty | yes |
| `never` | no | no: only the database or a program of the owner's |

It holds for every role, also `owner`, so it belongs to the model and not to the roles. A required
field can't be `later` or `never`, as there are no default values. It isn't for `many` links. Changing it needs a migration, which only
changes rights and touches no rows.

### Rows of the whole org: `access: org`

A fourth choice for a model, beside `workspace`, `shared` and `private`. It needs no new idea: the
workspace of a request already says which org it is.

| `access` | Whose rows | Example |
| --- | --- | --- |
| `workspace` (default) | one workspace's | tickets, invoices |
| `org` | the org's; all its workspaces see the same | price list, products |
| `shared` | everybody's, nobody changes them | countries |
| `private` | nobody's through the API | keys |

- The table gets `org_id` in place of `workspace_id`. The wall is the org.
- Roles are those the person has in the workspace of the request. **`*` and `domain:*` give no
  right to such a model; it must be named**, as with `$members`. Otherwise `"*": "full"` in one small
  workspace would change the rows of all the others.
- A row of a workspace can link to one of its own org. The other way round is refused, as it would
  show one workspace's row to the others. `unique` counts within the org.
- `person: member` means a member of the org there.

**Reserved now, built when an app needs it.** None of the 13 apps has such data, and one of
their rules is that nothing crosses workspaces. Until then `apply` refuses the word with a message
that says so. Adding it later changes no existing row. Between workspaces and organizations nothing
else is planned: no groups of workspaces, no org inside an org.

### Not now, on purpose

- **What depends on a status.** It is about how work moves on, holds for all roles, and grows easily
  into a language of its own. It gets a design of its own, in the model and not in the roles.
- **What depends on the linked row.** `others` ("not my own") was considered and doesn't solve it: a
  decision about an expense is a row of its own, so the rule is about whose expense it is.

Both need a function of the author's until then, or a program.

### How we know that it is enough

The access of `tickets`, `expenses` and `inspections`, which have the hardest rules, is written in
this JSON (`internal/bundletest/apps/`), applied and attacked: 0 findings. Beside it,
`scalarsdb_apps_integration_test.go` holds the rules as `backend-template` has them, 98 cases from
its permission files. 85 come out the same. These can't be written:

| Rule of the app | What happens instead | Why |
| --- | --- | --- |
| an expense is edited only until it is approved, and only a decision approves it | its author can edit it always, and set any status | status |
| only a draft or rejected expense, a draft inspection and its answers, can be deleted | whoever may delete can always | status |
| nobody decides on their own expense | admins can | linked row |
| who asked sees the public replies to their own ticket, and answers there | they see no replies | linked row |
| the owner edits no expense or reply of somebody else, and deletes no expense of theirs and no decision | `owner` may do everything, but for fields with `set` | on purpose |

These apps also have triggers (`*_rules.sql`) that refuse more. None can be written here, and all but
one depend on a status or a linked row:

- a submitted expense changes only once it is a draft again; an approved one never
- a decision is only on a submitted expense and with its amount; a payment only on an approved one
- a finished inspection and its answers don't change; it finishes only when every answer has a result
- no inspection from an archived template
- `solved_at` and `finished_at` follow the status. That one is no rule but a value to fill in

What the check taught that nobody had asked for: a setting for a first value was missing. It is built since
(`2026-12-29-default-design.md`). Lists and views that these apps made by hand, and
files, were not part of it.

**Since 2026-12-29** the first three rows of the table and these triggers are written too, as rules on a status
(`2026-12-29-status-rules-design.md`). Two things differ: an inspection without answers can be finished, and editing a
rejected expense takes two requests. The test now has 152 cases, also from the triggers; 143 come out the same.

`attack` tries `own`, `created_by` and `set`, and notices each when it is broken on purpose.

## Goals

- One choice per model says who may reach it. Leaving it out is safe.
- Nobody can read, change or link to the rows of a workspace they aren't in, or learn of
  them from an error. Also not between two workspaces of one org.
- Works behind any gateway that follows the contract, and without one.
- A field, or several together, can be unique: per workspace where there are any.
- Emails are always lowercase.
- Roles are the author's own, and change without a migration.
- Projects that don't use this keep the same SQL and checksums.

## Non-goals

- Customers' databases in Studio (`scalars-backend`). The owner's own apps only.
- Turning access rules on, or changing a model's choice, once its table has rows.
- Roles that each org defines for itself, rules per row ("only my own
  tickets") or per field. The first two are prepared, see "Roles".
- History of changes, except to members and roles. Limits on requests, backups,
  single sign-on per customer, invitations by email.
- Data that all workspaces of an org share: designed in Revision 2 (`access: org`), not built.
- A central service for orgs. How it would write is in the contract; only `local` is built.
- Libraries or plug-ins for gateways, several identity providers for one app.
- Running PostgREST or creating passwords.

## Anti-goals

- A table that is open because somebody forgot something.
- A moment during a migration in which a rule is missing.
- Rules that stop Postgres from changing or dropping the author's fields.

## What the author sets

**Every setting lives under `$db`, the only key for settings** (decided by the
owner): on the project, on a model and on a field. The kind of a model is not a
setting but what it is, so it has its own key, `$kind` (below), which `scalars` reads.

`scalars` skips `$db`, and `scalars-db` refuses what it doesn't know in it, as it
does now. A default is never written. New settings, such as `index`, get a name in
`$db` and no key of their own.

| Level | Key | Values, default first |
| --- | --- | --- |
| project | `access` | `none`, `workspace` |
| **model (new level)** | `access` | `workspace`, `shared`, `private` |
| field | `person` | `member`; not set by default |
| **model (new level)** | `unique` | a list; each entry is a field, or a list of fields that are unique together |

```json
{
  "$db": { "access": "workspace", "id_default": "uuidv7" },
  "ref": { "country": { "$db": { "access": "shared", "unique": ["code"] }, "code": "country" } },
  "sales": {
    "customer": { "$db": { "unique": ["email"] }, "email": "email" },
    "invoice": {
      "$db": { "unique": ["code", ["year", "number"]] },
      "code": "string",
      "seller": { "type": "string", "nullable": true, "$db": { "person": "member" } },
      "year": "int32",
      "number": "int32"
    }
  }
}
```

### Access of a model

| Choice | Who gets in |
| --- | --- |
| `workspace` | members of the workspace, as far as their roles allow |
| `shared` | everybody signed in reads; nobody changes |
| `private` | nobody |

"Nobody" is about the API. The owner's own login does everything, as today.

With the project's `access` at `workspace`, `check` refuses:

- a field whose column would be named `workspace_id`
- a model `access` while the project's is `none`, or on a model that is not a table
- a link that would leak or can't be checked. A `workspace` model links to `workspace` and
  `shared`; `shared` only to `shared`; `private` to anything but `workspace` (it has no
  workspace, and an id alone no longer names a row).
- `person` on anything but a string of a `workspace` model, or on a list

**A person, such as "assigned to",** is a string with `"person": "member"`. It holds the user's
id, and Postgres checks that they are in the workspace. Being named in a record must never
keep somebody from being removed. So the field is emptied when they go, and must be allowed to be
empty; or it says `"on_delete": "cascade"`, and the record goes too. Who must know later who did
something stores the id in a plain string as well.

### Orgs and workspaces

Four tables in a schema of their own, `scalars_access`, made by `scalars-db` and the same in every
app. They follow the owner's other apps (`backend-template`):

| Table | Holds |
| --- | --- |
| `orgs` | `id`, `name` |
| `org_members` | `org_id`, `user_id`, `role` |
| `workspaces` | `id`, `org_id`, `name` |
| `members` | `workspace_id`, `user_id`, `roles`, and `org_id`, filled by the database |

More about an org, such as a logo or a tax number, goes into a model of the author's.

**Who manages them is one setting of the database.** `local`: the app, through its API. This is
the default and the only one built. `external`: a central service, and the API only reads. The
tables and every rule are the same, so changing over later touches no app.

- A person is in orgs, an org has workspaces, and the data is in a workspace.
- **A member of a workspace is always a member of its org.** The database holds this with a
  link, so leaving the org is leaving all its workspaces at once.
- In an org there are three fixed roles: `owner`, `admin`, `member`. They are about people and
  workspaces, never about data. **An org's owner doesn't see what is in a workspace without
  being in it.** They can add themselves, and that is recorded.
- In a workspace the roles are those of the author's file, below.
- `create_org(name)` makes the org, a first workspace of the same name, and the caller owner
  of both. So who needs only one never sees the word.

| | sees | adds and changes | removes |
| --- | --- | --- | --- |
| org | its members | the name: owner, admin | nobody |
| org member | the org's members | owner; admin, but nothing about an owner | the same; anybody themselves |
| workspace | its members; the org's owner and admin | the org's owner and admin; the name also with the right on `$workspace` | nobody |
| member | the workspace's members; the org's owner and admin | the org's owner and admin; others with the right on `$members` | the same; anybody themselves |

- **An org always has an owner.** The last one can't leave or step down, also when two try at
  the same moment.
- A person is in an org once, and in a workspace once.
- Orgs and workspaces are deleted with the owner's login only, since all data goes with them.

### Roles

**A rule asks "may this person do this here?", never "is this an admin?".** What each
role may do is data in the database, so changing it is not a migration and works
from the next request.

The author keeps it in a file beside the bundle:

```json
{
  "format": "scalars-roles/1",
  "roles": {
    "manager":    { "*": "full" },
    "sales":      { "sales:*": "write", "stock:product": "read" },
    "sales_lead": { "sales:*": "full" },
    "hr":         { "hr:*": "full", "$members": "full" },
    "viewer":     { "*": "read" }
  }
}
```

    scalars-db roles <file> --db <url>            apply it
    scalars-db roles <file> --db <url> --check    show what would change

- `read`; `write` is read, add and change; `full` is also delete. Or an object
  (Revision 2), for somebody who reports but never edits. `none` takes away what a wider
  line gives. `change` and `delete` need `read`: Postgres changes only rows one may see.
- The closest line counts: `sales:invoice`, then `sales:*`, then `*`.
- `$members` is who may add people and hand out roles, `$workspace` who may change its name.
  `*` leaves them out, so nobody hands out roles by accident.
- **`owner` always exists, may do everything, and can't be changed.** Whoever makes a
  workspace gets it.
- **A person can have several roles** and may do what any of them allows. A sales
  person who also does the wages has `sales` and `hr`.
- What no role names, only owners can do. So a new model starts closed, and `roles`
  and `apply` list the models that no role reaches.
- A name of a role or a model that doesn't exist is refused. So is removing a role
  that people still have, with how many.
- Renaming a model renames it here in the same transaction. The file has to follow;
  until then `roles` refuses the old name.

**"Only my own rows"**: see Revision 2.

**Handing out roles in a workspace** needs the right on `$members`, and then:

- one gives only roles whose every right one has. HR can't make a sales lead,
  nor touch the row of one.
- only an owner makes or changes an owner.
- nobody changes their own row, except to leave.

These don't bind the org's owner and admin: they may give any role in its workspaces, also to
themselves. So a workspace without an owner can be put right. **It also means that they can
get at its data whenever they want; what protects a workspace from them is the record, not a
wall.**

**Every change of a member is recorded**, whoever makes it, also by the owner's login:
when, in which org and workspace, by whom, whose row, and the roles before and after. It is written
by a trigger in the same transaction into `scalars_api.member_log`. The API can't read,
change or delete it, and it stays when the org is deleted. It holds user ids, no
names or emails. How long it is kept, and a screen to read it, come with the first app.

**Later, without changing any rule:** roles that each org defines for itself. The
table with the rights then gets an org, empty for the author's own roles. And a
screen in Studio that writes the file.

### Unique

- All of a model's uniques are in one list, so there is one way to write each. A
  field can be in as many entries as needed: `["code", ["room", "start"], ["room", "code"]]`.
- Refused: any `unique` on a model that is not a table, a field that doesn't exist, the same field twice in
  an entry, the same
  entry twice (whatever the order of its fields), and a list of one field.
- The order of the fields in an entry is their order in the index.
- **Renaming a field renames it in the list, in the same step,** in Studio and when
  `scalars-db` replays the steps. Removing a field that is in the list is refused by
  Studio until the entry is changed, since fewer fields make it stricter.
- Per workspace on `workspace` models, over the whole table elsewhere.
- Rows with an empty value never clash, as is usual in Postgres.
- For plain types, enums and single links. Refused on lists, embedded values,
  types stored as `jsonb`, and links with `one`, which are unique already.
- Capital letters count: only emails are always lowercase.
- Adding it to a table with duplicates stops **before anything is changed**,
  with a new error `duplicate_values`: the field and how many values, never the
  values. Rows written after that check make the revision fail and roll back.
- Adding it locks the table while the index is built, as for a link today.
- A very long text (about 2,700 bytes and up) can't be in such an index;
  Postgres then refuses the row. Studio says so on `text` types.

## Approaches

**Where the rules live**

1. **In Postgres, made by `scalars-db` (chosen).** They hold for every request,
   whatever calls the API.
2. In Hasura's settings. Live updates, but a second set of rules to keep in step,
   that covers only what goes through Hasura.
3. A database per customer. The strongest, but every migration and API runs once
   per customer. Remains possible for one large customer, with the same models.

**How `scalars-db` makes them**

1. **As a part of the physical schema (chosen):** `workspace_id`, links, uniques and
   rules are built in `internal/physical` beside columns, so the existing diff,
   plan, rollback, `drift` and resume see them, in the same transaction.
2. A separate script after each migration. The trial did this. A link added by a
   migration is an ordinary one until the script has run, and `drift` reports
   every rule as a change by hand.

**Where the settings are written**

1. **All under `$db`, uniques as a list on the model (chosen by the owner).** One key
   to know, and one place per model. Renames have to change the list.
2. `unique` on fields, and group names for fields together. Renames change nothing,
   but one has to read every field to see what is unique together.
3. Facts about the data, such as `unique`, in the format of `scalars` under a key of
   their own, and storage in `$db`. Other tools could read them without `$db`, but
   there would be two keys for settings, and `scalars` can check neither.

**Roles**

1. **Rights as data, asked for by every rule (chosen).** Changes at once, and roles
   per org are possible later.
2. Fixed roles written into the rules. A little faster, but every change is a
   migration of every table.
3. Rights in the models file, as `$db`. One file less, but every change is a new
   version of the models.
4. Roles in Zitadel's tokens. A change arrives when the token ends, and there they
   don't differ by workspace.

**Who holds the wall**

1. **The workspace (chosen by the owner).** Fits companies with branches or clients that must
   not see each other, and is how the owner's other apps work.
2. The company alone. One level less, but such a company would need several accounts.

**Where orgs and members are**

1. **Tables of the platform in each app's database (chosen by the owner),** which a central service
   can fill later. Fields of one's own need a model beside them.
2. Models of the author's. Free to shape, but each app has others, they can be renamed or broken,
   and no central service could rely on them.
3. A database of their own that each app asks. One list, but no links, a second call for each
   request, and all apps stop with it.

**What stands in front**

1. **A contract that any gateway can follow (chosen by the owner).** Costs a page of rules and
   a test, and is a promise that is hard to change.
2. Our own gateway as a part of the platform. Less to write, but everybody has to use it.

**Emails in lowercase** are not a setting but a rule of the type, about one value, so
they belong in `scalars`. `country` has the same with capital letters.

## Kinds of models

`$kind` replaces `"$value": true`, as "value" says little and a third kind joins:

| `$kind` | Id | Table | For |
| --- | --- | --- | --- |
| `table` (default) | yes | yes | customers, invoices |
| `embedded` | no | none of its own, it is saved inside another model | an address |
| `virtual` | no | never | what is only checked: a sign-up form, the input of an operation |

```json
"address": { "$kind": "embedded", "street": "string", "city": "string" },
"sign_up": {
  "$kind": "virtual",
  "email": "user.email",
  "password": { "type": "string", "length": 200 },
  "home": "address"
}
```

| A field in a model that is | can hold an embedded one | can hold a virtual one | can link to a table |
| --- | --- | --- | --- |
| a table | yes | **no** | yes |
| embedded | yes | **no** | yes |
| virtual | yes | yes | yes, only the form of the id is checked |

- **Writing `"$kind": "table"` is optional** and means the same as leaving it out
  (decided by the owner). Studio leaves it out, also when it opens a file that has it,
  so that the same models always give the same checksum.
- **Nothing can link to an embedded or virtual model:** they have no id.
- `validate` and `patch` treat a virtual model like an embedded one. A form marked
  `$value` works today, without a table. New is that nobody can store it by accident,
  such as a password as it was typed.
- Copying one field of a virtual model into another kind (`"sign_up.password"`) is
  refused too, or the rule could be walked around.
- A virtual model takes no `$db`, and makes no SQL. A version that changes only
  virtual models is recorded as applied, with nothing to run.
- Changing a kind: `table` to another drops the table, so it needs
  `--confirm-destroy`. Between the other two there is nothing in the database to change.

No backward compatibility (decided by the owner): nobody uses this yet. `$value` is
refused like any unknown name, without help or conversion.

Errors: `not_value` becomes `not_embedded`, `not_entity` becomes `not_table`, and
`virtual_stored` is new. An unknown kind is refused.

## What is generated

With `access: workspace`, for each `workspace` model:

1. `workspace_id uuid NOT NULL`, linked to the workspaces table with `ON DELETE CASCADE`,
   default `scalars_api.workspace()`, so a client never sends it.
2. `PRIMARY KEY (workspace_id, id)`, and no second index. The same id can exist in two
   workspaces, so "duplicate" tells nothing about another one. Later, tables can be split
   by workspace without changing any row.
3. Links to another `workspace` model hold the workspace too:
   `FOREIGN KEY (workspace_id, customer_id) REFERENCES ... (workspace_id, id)`. **Needed:
   Postgres doesn't apply row rules when it checks a link.** With `set_null`:
   `ON DELETE SET NULL (customer_id)`, or it would empty `workspace_id`.
4. Row rules on, of two sorts:
   - **the wall**, one `RESTRICTIVE` rule for everything: `workspace_id = (SELECT scalars_api.workspace())`
   - **the roles**, one ordinary rule for each of read, add, change and delete:
     `workspace_id = (SELECT scalars_api.can('sales:customer', 'change'))`

   Ordinary rules are added up with OR, so a careless one opens the table. The wall must
   hold as well, whatever else there is. In brackets, so that each runs once for each
   statement, not once for each row.
5. Rights for the signed-in role: to read and delete, and to add and change the
   author's columns only. Never `workspace_id`, and `id` only when adding. **So "add or change"
   in one request (upsert, `PUT`) is refused**: PostgREST would need to change `id`.
6. **Enums as text with a check** of the values. Beside row rules Postgres uses no index
   for a filter on an enum: 18 ms against 0.3 ms among 200,000 rows. A new value changes
   the check. Projects without access keep enum types.

**`workspace()` checks that the person is a member.** Comparing with the header alone is no wall:
in a test, a careless rule and the id of another workspace in the header showed that
workspace's rows. With the check it was a 403.

**The four tables of "Orgs and workspaces"** get a wall too. As one asks for them before
choosing a workspace, it doesn't look at the header but at the row: is it of an org or a
workspace that the person is in, or whose org they manage?

- The keys are `(org_id, user_id)` and `(workspace_id, user_id)`.
- `members.org_id` can't be written by a client; a trigger fills it from the workspace. With it,
  two links hold "in the workspace, so in the org": `(workspace_id, org_id)` to `workspaces`,
  and `(org_id, user_id)` to `org_members` with `ON DELETE CASCADE` (tested).
- Who may give which role is checked by a trigger, for the signed-in role only. Rules can't
  compare a row with what it was before.

**A person field** is linked with `(workspace_id, seller)` to `(workspace_id, user_id)` of
`members`, `ON DELETE SET NULL (seller)` or `CASCADE`.

**The table of a `many` link** gets all of this too, with links that hold the
workspace on both sides. Who may change the record may change its links. Not in the
trial, so it needs tests of its own.

**Every table gets row rules on,** also `private` ones, in the transaction that
creates it. Without rights and rules nobody gets in, so forgetting is safe.

Rules never name the author's fields, so Postgres never refuses to drop or change
one because of a rule (seen in a first test with hand-written rules).

### Functions

In a schema `scalars_api`, installed like `scalars` and not in the API:

- `sub()`: the user, from the checked claims. **It also compares issuer and audience** with
  what `apply` was told, since PostgREST checks no issuer and accepts a token without an
  audience. Without a user, or if they differ: `sign_in` (401).
- `workspace()`: the one in the header `X-Workspace-Id`, if the user is a member. Without the
  header, or if it is no id: `choose_workspace` (400). Not a member, or there is no such
  workspace: `not_allowed_in_workspace` (403), the same answer.
- `can(model, action)`: the same, if one of the user's roles there allows this. Otherwise
  `not_allowed` (403).

  All three give **an error, never nothing or everything**, and look in `members` each time,
  so removing somebody works at once.
- `may_give(roles)`: the rules under "Handing out roles"
- `my_orgs()`, `my_workspaces()` and `my_managed_orgs()`, for the four tables

And in `scalars_access`, in the API: `create_org(name)` and `create_workspace(org, name)`, which make
the caller an owner. Functions with the owner's rights set an empty `search_path`,
and only the signed-in role may run them.

### The server and its roles

**Version:** `apply` with access, and `attack`, refuse Postgres older than 18.7, 17.12 or
16.16 (`server_too_old`), and 15 and below altogether. Older ones have holes in the row
rules themselves. A table in the code holds the versions, and grows with new holes.

Roles belong to the whole server, so `apply` never makes them. A new command
prints the SQL to run once, without passwords:

    scalars-db api-roles --user-role <name>

It makes the signed-in role, a role for people who aren't signed in, which gets no
rights, and says how to make the login for PostgREST. `apply` takes the name with
`--user-role` the first time, keeps it in `scalars_api.settings`, and refuses
with `api_role_missing` when it is not there.

The same SQL takes from everybody the right to run functions made from then on, and to
make temporary tables in this database. (For functions only the whole database works; taking it
away for one schema does nothing, as tried.) `apply` refuses when that has not been done,
or when the signed-in role is a superuser, has `BYPASSRLS`, or owns a table.

**`drift` reports what the models don't know:** rules, tables, views, functions and
rights that let the signed-in role in.

**Who is trusted:** `apply` takes `--issuer` and `--audience` the first time, keeps them in
`scalars_api.settings`, and refuses with `api_identity_missing` when they are not there. Giving them again
changes them, without a migration.

**The rules trust whoever logs in as PostgREST to say who the user is.** Someone
with that login can claim to be anybody, so its password is as secret as the
database owner's, and no app may use it.

### What stands in front: the contract

`contract/scalars-access-1.md` says what each part must do, so that each can be replaced:

    identity provider → gateway → API engine → database
    Zitadel, others     any       PostgREST,    the rules
                                  own programs

- **A gateway says who somebody is.** It hands on a signed token: its own, or that of the
  identity provider. There may be none at all.
- **The API engine checks the signature** and sets three values for the transaction: the
  role, the claims and the headers.
- **The database decides everything about workspaces and rights,** and trusts no other part
  with it.

In a test, one set of rules gave the same answers behind three fronts: a token signed as by a
gateway, plain Caddy forwarding a sign-in token, and a program without PostgREST. The tokens
came from a script, not from a real gateway or Zitadel.

**A test for the front,** which knows only an address:

    scalars-db front <address> --token <good token> --workspace <id>

It tries tokens that are changed or have no signature, the workspace header twice, and headers
that claim to be somebody. What needs other tokens (ended, without audience, of another issuer)
it reads from a file, since only who issues them can make them. **Where a cookie signs in**, a
change sent from another site as well.

The contract stays a **draft until two fronts pass**: Caddy with Zitadel, and `api-gateway`.
`api-gateway` gets no special treatment. What it lacks (a token of its own, refusing changes
from other sites, changing its key) has a design of its own, in that repository.

**Where orgs live:** in each app's database, because Postgres can't link to rows of another one,
and asking another database on each request is slow and stops every app with it. A central
service later writes into these tables. This settles what `api-gateway/DRAFT.md` and its `docs/vision/` left open.

### PostgREST

A page in `docs/` with the settings from the trial (version 18):

- `db-schemas = public, scalars_access` with `$db.tables: prefix`. A client asks for orgs and
  members with the header `Accept-Profile: scalars_access`. PostgREST follows no links
  between schemas, so `check` warns about `schema`.
- the public keys of the issuer as `jwt-secret`, and `jwt-aud` with the name of the app
- the role: the claim `role` where a gateway of ours signs. A provider's token has none, so
  there `jwt-role-claim-key = $.iss`, and a role named like the issuer, member of the
  signed-in role (tested).
- not reachable around the gateway, where there is one that signs people in
- `db-max-rows`, and a `statement_timeout` on the signed-in role
- how to give it the issuer's next key: it doesn't fetch keys

`apply` ends with `NOTIFY pgrst, 'reload schema'` when the project has access
rules.

## `scalars`

One new minor version, since the first part breaks what worked.

**Files with `$db` load.** Today they are refused (`bad_name` on the project and on a
model, `unknown_setting` on a field), so Studio takes `$db` out first. From now on
`$db` is skipped at these three places, in every language, whatever is in it. It is
not reported by `fields()` and changes nothing in `validate`. Other names with `$`
stay refused, so a typing mistake is noticed.

**`$kind`** instead of `$value`, with the three kinds, in all four languages.
`fields()` or its like says the kind of a model.

**Emails are lowercase:**

- `normalize` becomes `trim`, `lowercase`.
- the pattern refuses `A` to `Z`, in every language and in Postgres, as `country`
  refuses small letters. So an app that skips `normalize` gets an error, and never
  two accounts for one address.
- Only `A` to `Z` are refused. Other capitals, as in `É@example.com`, become small
  in `normalize`; Postgres can't be asked the same on every server.

## Studio

- `set_db` gets the level `model`. The checksums of existing versions don't change.
- `$db` values can be lists, not only text: in the steps, the bundle's schema and
  Studio's catalogue. Only `unique` uses it.
- `$db` no longer has to be taken out before `scalars` sees a file.
- Project settings: "Workspaces". 
- On a string of such a model: "A person of the workspace".
- On a model: who may reach it, as three choices with a sentence each.
- Three kinds of models: "Model", "Embedded" and "Virtual", instead of "entity" and
  "value", also in the steps (`set_model_kind`).
- On a field: a "Unique" switch. On a model: "Unique together", a list of
  combinations. Both edit the list of the model.
- Which links are refused shows at once, as other problems do.
- As always, no SQL in that repository.

The format stays `scalars-migrations/1`: older versions of `scalars-db` refuse
such a bundle (`unsupported_setting`, or `invalid_bundle` for the new step)
before they change anything. `contract/` and Studio's copy change together.

## Changing it later

| Change | First version |
| --- | --- |
| New model, new field, new link, renames | works, with its rules, in one transaction |
| `unique` on or off | works |
| what a role may do, new roles | `scalars-db roles`, no migration |
| `access` of the project or a model, table empty | works |
| the same with rows | refused before anything is changed: `access_needs_empty_table` |

The last needs an answer to "which workspace do these rows belong to?", so it waits
for the first app that needs it.

## How we know that it works

**The attack test.** Two orgs, one of them with two workspaces, with rows in every table, and
one tries everything on the other's.

    scalars-db attack <bundle> --db <url>

It runs at an empty test database that is at the bundle's version, and refuses one
with rows. It makes rows from the examples that `scalars` has for each type, acts
as each role in the file, tries what it may and may not do, and compares every row
of the other workspaces before and after. It
exits 1 if one thing gets through. Every app runs it in its CI. It also fails for
everything that `drift` and `apply` look for, above.

**It is built first,** and must fail on a database whose rules are missing. The rules are
done when it passes.

**In this repository's own tests**, besides:

- over HTTP, with a real PostgREST: expired, unsigned and changed passes, passes for
  another app or of another issuer, wrong and double workspace headers
- **a careless rule** (`USING (true)`) on every table, with the id of the other workspace in
  the header: still nothing gets through
- one connection used by two workspaces in turn, and a member removed between two requests
- the org's owner, who is not in the workspace, gets none of its rows
- leaving the org ends every workspace of it at once, and two last owners who leave at the
  same moment leave one
- somebody whom records link to can be removed
- whether estimated counts tell something about another workspace
- a filter on an enum uses its index
- **the 16 deliberate breaks of the trial**, each of which the attack must notice
- one break counts double: a rule for adding that lets everything through was
  **not** noticed at first, because the test asked for the new row back and the
  reading rule hid the hole. Every write is tried with and without that.
- each revision up and down again, with an attack after each, on Postgres 16 and 18
- a run killed between any two statements never leaves a table more open
- golden SQL for projects without `access` stays byte for byte the same

## What the trial showed (2026-12-28)

It had companies, one level, where there are now workspaces.

Throwaway code, PostgREST 18.0, Postgres 18, a ticket app of 7 models, made by
Studio's own code into a bundle:

- 124 of 124 checks passed, 156 of 156 after a second revision, also after going back
- all 16 breaks noticed, after the fix above
- 1,000 companies, 500,000 tickets, one PC: the newest 20 took 0.08 ms with rules,
  0.04 ms with an ordinary filter; 2.5 ms over HTTP; about 1,180 requests a second
  for 16 users at once
- adding 1,000 rows in one request: 112 ms

A second trial, for the roles: people with two roles, handing out too much, unknown
roles, changing one's own row and removing the owner all did as described; a new line
in the table worked at once. The newest 20 of 300,000 rows took 0.10 ms, against
0.07 ms with fixed roles, with 1,000 rights in the table.

Not tried: a real Zitadel, `many` links, tables that have rows already, Postgres 16.

## Limits we accept

- A filter on a decimal uses no index beside row rules, so it reads all rows of the
  workspace. The same for searching inside a text.
- A private model can't link to a workspace's rows in the first version.
- A request that is running when somebody is removed ends normally; the time limit
  bounds it.
- A hole in Postgres or in the generator reaches all customers at once. Before customers
  that the owner doesn't know come in, somebody from outside tries to break it.
- One org alone can't be restored from a backup. That needs an export per org,
  before the first one that pays.
- A function written by hand can go around the rules if it has the owner's rights.
  The attack test names it; checking it is up to its author.
- A field named `order`, `select`, `limit`, `offset`, `and`, `or`, `not`, `on_conflict`
  or `columns` can't be filtered in PostgREST. `check` warns.
- PostgREST's answer to a bad value names the type, not the field. Apps check with
  `scalars` first.
- Large numbers are JSON numbers; ask for them as text (`select=total::text`).

## Order of the work

Each part works alone, and gets its own plan and approval.

1. **`scalars`:** emails in lowercase, `$kind`, files with `$db` load. Then the other two
   move to it **together**, since older versions don't know `$kind`. Done.
2. **Unique:** the setting, the check for duplicates, Studio. Useful without the rest.
   Done.
3. **Access,** in this order: the attack test, failing; the rules until it passes; roles
   and the record of members; Studio.
4. **The PostgREST page and the test of the front,** passed with Caddy and a real Zitadel. No app
   goes live before this.
5. **`api-gateway` follows the contract,** with a design of its own, there. Can be done beside 3.
   When it passes, the contract is no longer a draft.

Then one real, small app, to see whether this is faster than `backend-template`.

## Decided by the owner

- `unique` for one field and for several together
- every setting under `$db`, on models too
- emails always in lowercase
- roles that can be configured later
- `$kind`: `table` (writing it is optional), `embedded`, and `virtual` for models that are only checked
- for the owner's own apps
- everything under "Revision": the changes after the research, workspaces instead of
  companies, a contract instead of our own gateway, and orgs and members as tables of the
  platform that a central service can fill later (2026-12-28)

## Calls made here, not by the owner

1. Only the role `owner` is built in. Everything else about roles is in the author's file.
2. One gives only rights one has.
3. A person field holds the user's id, and is a setting on a string, so `scalars` needs no change.
4. `access` can't change on a table with rows in the first version.
5. A virtual model can't be stored in any way, also not by copying one field.
6. Private models don't link to a workspace's rows.
7. The fixed roles in an org, and who may do what there, taken from `backend-template` without
   its `viewer`.
8. The API deletes no org and no workspace, unlike `backend-template`.
9. The names: `workspace_id`, `X-Workspace-Id`, `scalars_api`, `scalars_access`, `attack`, `front`.

## Left to the builder

How rules appear in `physical.Schema` and in `drift`'s output, names of
constraints and rules, the words of messages, and how rows for the attack are made
for fields with settings.
