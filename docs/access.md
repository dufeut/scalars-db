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
- `"$db": { "set": "once" }` on a field says when it is given. It holds for every
  role, also `owner`; a program of yours can still write the field.

  | `set` | With a new row | Later |
  | --- | --- | --- |
  | left out | yes | yes |
  | `once` | yes | no |
  | `later` | no | yes |
  | `never` | no | no: for a trigger or a program of yours |

  `later` and `never` need a field that is nullable or has a
  [`default`](../README.md#first-values): `"$db": { "default": "open", "set": "later" }`.
  A `created_at` is a `date_time` with `"$db": { "default": "now", "set": "never" }`.
  `set` isn't for links with `many`, nor for fields inside an
  embedded model.
- The word `org` is reserved for `access`, and refused for now.
- Turning access on, or changing it for a model, is refused while the table has
  rows (`access_needs_empty_table`): nobody could say whose they are. If the app
  writes some while the revision runs, it stops there: empty the table and run
  `apply` again.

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
| an object | whose rows, for each action: `all`, or `own` for those the person added |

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
`{ "crm:customer.tax_id": ["12-345"] }`.

**5. Look for changes made by hand**, now and then, in production:

    scalars-db drift app.migrations.json

It names a rule, right, function or trigger that is missing, extra or changed,
and any view, table or function beside the models that `app_user`, or
`app_user_anon` for people who aren't signed in, reaches.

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
| `not_allowed` | 403 | a member, whose roles don't allow this |
| Postgres's `42501` | 403 | a field was sent that `set` doesn't allow now, or `id`, `workspace_id` or `created_by`; or a link was added to a record that isn't theirs to change |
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
| `api_not_prepared` | the signed-in role could walk around the rules; the message says how. Run the SQL of `api-roles` again. Or the database is of an earlier build, before `created_by`: start a new one |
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
  can go around the rules, and so can a view. `attack` and `drift` name those
  that `app_user` reaches; checking them is up to you.
- Somebody who reads only their own rows can still find out by trying that another row
  of their workspace has a unique value, or an id. Never of another workspace.
- When a record goes, rows that link to it with `cascade` go too, whoever added them.
- `drift` doesn't report triggers you put on the models' own tables.
- A request that is running when somebody is removed still ends normally.
- One org alone can't be restored from a backup.
- A filter on a decimal, or for text inside a text, uses no index beside row
  rules: it reads all rows of the workspace.
- PostgREST can't filter by a field with one of eight names, such as `limit`;
  `check` warns of them. See [postgrest.md](postgrest.md#5-asking).
