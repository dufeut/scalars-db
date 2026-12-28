# Access rules, unique fields and model settings: design

Date: 2026-12-28. Status: `scalars` 0.12.0 and `unique` are built. **The part about
access was revised on 2026-12-28 after research
(`docs/research/2026-12-28-multi-tenant-access.md`) and waits for the owner's review.**
What changed is listed under "Revision". Nothing of access is built.

Three repositories change: `scalars` (emails, kinds of models, files with `$db`),
`scalars-gui` (Studio: the settings) and `scalars-db` (everything in the database).

**Two parts below will change if the owner agrees to
`docs/research/2026-12-28-access-contract.md`:** workspaces instead of companies, and a
contract for any gateway instead of "The gateway in front".

## Why

The owner wants to turn models into complete APIs with the least effort, for
their own apps, with strong separation between the companies that use them.
PostgREST makes an API from tables without code per app, but is only as safe as
the rules inside Postgres. Written by hand, one forgotten rule shows one
company's data to another. So they are generated from one choice per model.

## Revision

After the research, asked for by the owner:

1. The company boundary is a wall of its own, which no other rule can open.
2. A company's row is known by company and id together.
3. Enums are stored as text with a check in projects with access.
4. Old versions of Postgres are refused.
5. Nothing gets into the API by accident, and `drift` reports what did.
6. PostgREST accepts only passes of our own gateway, not Zitadel's tokens.
7. The attack test is built before the rules.
8. "Only my own rows" has its place in the roles file, but is not built yet.
9. Who changed members and roles is recorded from the start.

## Goals

- One choice per model says who may reach it. Leaving it out is safe.
- No company can read, change or link to another company's rows, or learn of
  them from an error.
- A field, or several together, can be unique: per company where there are any.
- Emails are always lowercase.
- Roles are the author's own, and change without a migration.
- Projects that don't use this keep the same SQL and checksums.

## Non-goals

- Customers' databases in Studio (`scalars-backend`). The owner's own apps only.
- Turning access rules on, or changing a model's choice, once its table has rows.
- Roles that each company defines for itself, rules per row ("only my own
  tickets") or per field. The first two are prepared, see "Roles".
- History of changes, except to members and roles. Limits on requests, backups,
  company single sign-on.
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
| project | `access` | `none`, `company` |
| **model (new level)** | `access` | `company`, `shared`, `private`, `companies`, `members` |
| **model (new level)** | `unique` | a list; each entry is a field, or a list of fields that are unique together |

```json
{
  "$db": { "access": "company", "id_default": "uuidv7" },
  "org": {
    "company": { "$db": { "access": "companies" }, "name": "string" },
    "member": {
      "$db": { "access": "members" },
      "company": { "type": "link", "to": "company", "$db": { "on_delete": "cascade" } },
      "user_id": "string",
      "roles": { "type": "array", "items": "string", "$db": { "store": "array" } }
    }
  },
  "ref": { "country": { "$db": { "access": "shared", "unique": ["code"] }, "code": "country" } },
  "sales": {
    "customer": { "$db": { "unique": ["email"] }, "email": "email" },
    "invoice": {
      "$db": { "unique": ["code", ["year", "number"]] },
      "code": "string",
      "year": "int32",
      "number": "int32"
    }
  }
}
```

### Access of a model

| Choice | Who gets in |
| --- | --- |
| `company` | members of the company, as far as their roles allow |
| `shared` | everybody signed in reads; nobody changes |
| `private` | nobody |
| `companies` | one sees the companies one is in; changing the name takes a role; new ones through `create_company`; nobody deletes |
| `members` | as `company`, with the extra rules under "Handing out roles" |

"Nobody" is about the API. The owner's own login does everything, as today.

With the project's `access` at `company`, `check` refuses:

- not exactly one `companies` and one `members` model
- a `companies` model without a `name`, or with another required field
- a `members` model without a required link to it named `company`, a required
  `user_id` string and required `roles` as above, or with another required field
- a field whose column would be named `org_id`
- a model `access` while the project's is `none`, or on a model that is not a table
- a link that would leak or can't be checked: from `shared` to anything but
  `shared`, from `company` to `private` or `companies`, from `private` to `company`
  or `members` (a private row has no company, and an id alone no longer names a row)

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
    "hr":         { "hr:*": "full", "org:member": "full" },
    "viewer":     { "*": "read" }
  }
}
```

    scalars-db roles <file> --db <url>            apply it
    scalars-db roles <file> --db <url> --check    show what would change

- `read`; `write` is read, add and change; `full` is also delete. Or a list, such as
  `["read", "add"]` for somebody who reports but never edits.
- The closest line counts: `sales:invoice`, then `sales:*`, then `*`.
- `*` leaves out `companies` and `members`, so nobody hands out roles by accident.
  They must be named.
- **`owner` always exists, may do everything, and can't be changed.** Whoever makes a
  company gets it.
- **A person can have several roles** and may do what any of them allows. A sales
  person who also does the wages has `sales` and `hr`.
- What no role names, only owners can do. So a new model starts closed, and `roles`
  and `apply` list the models that no role reaches.
- A name of a role or a model that doesn't exist is refused. So is removing a role
  that people still have, with how many.
- Renaming a model renames it here in the same transaction. The file has to follow;
  until then `roles` refuses the old name.

**"Only my own rows" is prepared.** It will be written `"sales:customer": "write own"`.
Until it is built, `roles` refuses the word `own` with a message that says so. To whom a
row belongs is decided with the first app that needs it. It becomes one more condition
in the rule for the roles; the wall stays as it is.

**Handing out roles** needs the right on `members`, and then:

- one gives only roles whose every right one has. HR can't make a sales lead,
  nor touch the row of one.
- only an owner makes or changes an owner.
- nobody changes their own row, so one owner alone can't leave a company without any.

**Every change of a member is recorded**, whoever makes it, also by the owner's login:
when, in which company, by whom, whose row, and the roles before and after. It is written
by a trigger in the same transaction into `scalars_api.member_log`. The API can't read,
change or delete it, and it stays when the company is deleted. It holds user ids, no
names or emails. How long it is kept, and a screen to read it, come with the first app.

**Later, without changing any rule:** roles that each company defines for itself. The
table with the rights then gets a company, empty for the author's own roles. And a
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
- Per company on `company` models, over the whole table elsewhere.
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
3. A database per company. The strongest, but every migration and API runs once
   per company. Remains possible for one large customer, with the same models.

**How `scalars-db` makes them**

1. **As a part of the physical schema (chosen):** `org_id`, links, uniques and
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
   per company are possible later.
2. Fixed roles written into the rules. A little faster, but every change is a
   migration of every table.
3. Rights in the models file, as `$db`. One file less, but every change is a new
   version of the models.
4. Roles in Zitadel's tokens. A change arrives when the token ends, and there they
   don't differ by company.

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

With `access: company`, for each `company` model:

1. `org_id uuid NOT NULL`, linked to the companies table with `ON DELETE CASCADE`,
   default `scalars_api.org()`, so a client never sends it.
2. `PRIMARY KEY (org_id, id)`, and no second index. The same id can exist in two
   companies, so "duplicate" tells nothing about another one. Later, tables can be split
   by company without changing any row.
3. Links to another `company` model, and to `members`, hold the company too:
   `FOREIGN KEY (org_id, customer_id) REFERENCES ... (org_id, id)`. **Needed:
   Postgres doesn't apply row rules when it checks a link.** With `set_null`:
   `ON DELETE SET NULL (customer_id)`, or it would empty `org_id`. `members` has
   `PRIMARY KEY (company_id, id)` for this, and `UNIQUE (company_id, user_id)`: a person is
   in a company once.
4. Row rules on, of two sorts:
   - **the wall**, one `RESTRICTIVE` rule for everything: `org_id = (SELECT scalars_api.org())`
   - **the roles**, one ordinary rule for each of read, add, change and delete:
     `org_id = (SELECT scalars_api.org_can('sales:customer', 'change'))`

   Ordinary rules are added up with OR, so a careless one opens the table. The wall must
   hold as well, whatever else there is. In brackets, so that each runs once for each
   statement, not once for each row.
5. Rights for the signed-in role: to read and delete, and to add and change the
   author's columns only. Never `org_id`, and `id` only when adding. **So "add or change"
   in one request (upsert, `PUT`) is refused**: PostgREST would need to change `id`.
6. **Enums as text with a check** of the values. Beside row rules Postgres uses no index
   for a filter on an enum: 18 ms against 0.3 ms among 200,000 rows. A new value changes
   the check. Projects without access keep enum types.

**`org()` checks that the person is a member.** Comparing with the header alone is no wall:
in a test, a careless rule and the id of another company in the header showed that
company's rows. With the check it was a 403.

`companies` and `members` get a wall too, on `id` and `company_id`: the companies one is in.

**The table of a `many` link** gets all of this too, with links that hold the
company on both sides. Who may change the record may change its links. Not in the
trial, so it needs tests of its own.

**Every table gets row rules on,** also `private` ones, in the transaction that
creates it. Without rights and rules nobody gets in, so forgetting is safe.

Rules never name the author's fields, so Postgres never refuses to drop or change
one because of a rule (seen in a first test with hand-written rules). The links
and `roles` of `members` are the exception, and those can't change.

### Functions

In a schema `scalars_api`, installed like `scalars` and not in the API:

- `sub()`: the user, from the token's claims
- `org()`: the company in the header `X-Org-Id`, if the user is a member. A company that
  doesn't exist and one that the user isn't in give the same answer.
- `org_can(model, action)`: the same, if one of the user's roles there allows this.
  For both, otherwise **an error, never nothing or everything**:
  `sign_in` (401), `choose_company` (400), `not_allowed_in_company` (403). It
  looks in `members` each time, so removing somebody works at once.
- `may_give(roles)`: the rules under "Handing out roles"
- `my_orgs()`

And `create_company(name)` in `public`, in the API: makes a company with the
caller as owner. Functions with the owner's rights set an empty `search_path`,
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
`--user-role` the first time, keeps it in the schema `scalars_db`, and refuses
with `api_role_missing` when it is not there.

The same SQL takes from everybody the right to run functions made from then on, and to
make temporary tables in this database. `apply` refuses when that has not been done,
or when the signed-in role is a superuser, has `BYPASSRLS`, or owns a table.

**`drift` reports what the models don't know:** rules, tables, views, functions and
rights that let the signed-in role in.

**The rules trust whoever logs in as PostgREST to say who the user is.** Someone
with that login can claim to be anybody, so its password is as secret as the
database owner's, and no app may use it.

### The gateway in front

Nobody reaches PostgREST directly. `api-gateway`, which exists, stands before it:

    browser or phone → api-gateway → PostgREST → Postgres
                       who is it?                what may they do here?

**The gateway says who somebody is; the database decides what they may do.** The gateway
doesn't look at companies or roles, so a mistake in it can't mix up two companies for an
honest user, and rights are always read together with the data.

It already signs people in, keeps the sessions, notices closed accounts within about 5
minutes, checks the tokens of phones, and lets nobody call themselves someone else.
Missing, and to be designed and built **in that repository**:

1. **A pass of its own.** For an app that asks for it, the gateway puts a signed token on
   each request: the user's id, this app, the signed-in role, valid for one minute.
   PostgREST knows only the gateway's public key. In a test it refused a token signed by
   another key, a pass for another app, and one that had ended.
2. **Requests from other sites.** Browsers now sign in with a cookie, which a browser also
   sends for a page on a neighbouring address. So a change with a cookie must come from
   the app's own address, or is refused.
3. **Changing its key** without a pause: PostgREST knows the old and the next one at once
   (tested).
4. Limits on requests, by person and by company. Later.

This replaces three things of the first design: the signed-in role named like the
issuer, checking the audience ourselves, and a job for Zitadel's keys.

What it costs: when the gateway is down, so is the API, so two of them run with their
sessions in Postgres. And whoever has its key can be anybody, as with PostgREST's login.

The database only needs the user's id in a checked token. So the rules don't depend on the
gateway, and the attack test runs without it.

**Where companies live:** in each app's database, as models. `api-gateway/DRAFT.md` puts
companies and members in the gateway, and `docs/vision/` there in a service of their own.
Rules in the database need them beside the data. If one list for all apps is wanted later,
that service writes into these two tables, and the rules stay as they are.

### PostgREST

A page in `docs/` with the settings from the trial (version 18):

- `db-schemas = public` with `$db.tables: prefix`. PostgREST follows no links
  between schemas, so `check` warns about `schema`.
- the public keys of the gateway as `jwt-secret`, and `jwt-aud` with the name of the app.
  A token *without* an audience is accepted by PostgREST, so only the gateway's keys may
  be in there, never Zitadel's.
- reachable only from the gateway, on a private network
- `db-max-rows`, and a `statement_timeout` on the signed-in role
- how to give it the gateway's next key: it doesn't fetch keys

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
- Project settings: "Companies". Turning it on offers to add the two models.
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

The last needs an answer to "which company do these rows belong to?", so it waits
for the first app that needs it.

## How we know that it works

**The attack test.** From the trial: two companies with rows in every table, and
one tries everything on the other's.

    scalars-db attack <bundle> --db <url>

It runs at an empty test database that is at the bundle's version, and refuses one
with rows. It makes rows from the examples that `scalars` has for each type, acts
as each role in the file, tries what it may and may not do, and compares every row
of the other company before and after. It
exits 1 if one thing gets through. Every app runs it in its CI. It also fails for
everything that `drift` and `apply` look for, above.

**It is built first,** and must fail on a database whose rules are missing. The rules are
done when it passes.

**In this repository's own tests**, besides:

- over HTTP, with a real PostgREST: expired, unsigned and changed passes, passes for
  another app, Zitadel's own tokens, wrong and double company headers
- **a careless rule** (`USING (true)`) on every table, with the id of the other company in
  the header: still nothing gets through
- one connection used by two companies in turn, and a member removed between two requests
- whether estimated counts tell something about another company
- a filter on an enum uses its index
- **the 16 deliberate breaks of the trial**, each of which the attack must notice
- one break counts double: a rule for adding that lets everything through was
  **not** noticed at first, because the test asked for the new row back and the
  reading rule hid the hole. Every write is tried with and without that.
- each revision up and down again, with an attack after each, on Postgres 16 and 18
- a run killed between any two statements never leaves a table more open
- golden SQL for projects without `access` stays byte for byte the same

## What the trial showed (2026-12-28)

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
  company. The same for searching inside a text.
- A private model can't link to a company's rows in the first version.
- A request that is running when somebody is removed ends normally; the time limit
  bounds it.
- A hole in Postgres or in the generator reaches all companies at once. Before companies
  that the owner doesn't know come in, somebody from outside tries to break it.
- One company alone can't be restored from a backup. That needs an export per company,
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
4. **The gateway's pass** and requests from other sites, in `api-gateway`, with a design of
   its own. Can be done beside 3.
5. **The PostgREST page,** with a test through all of it: a real Zitadel, the gateway,
   PostgREST. No app goes live before this.

Then one real, small app, to see whether this is faster than `backend-template`.

## Decided by the owner

- `unique` for one field and for several together
- every setting under `$db`, on models too
- emails always in lowercase
- roles that can be configured later
- `$kind`: `table` (writing it is optional), `embedded`, and `virtual` for models that are only checked
- for the owner's own apps
- the changes 1 to 5 and 7 to 9 under "Revision" (2026-12-28)

**Waits for the owner:** the gateway in front (6), and companies in each app's database.

## Calls made here, not by the owner

1. Only the role `owner` is built in. Everything else about roles is in the author's file.
2. One gives only rights one has.
3. The list of companies and their members are models of the author's, marked as such.
4. `access` can't change on a table with rows in the first version.
5. A virtual model can't be stored in any way, also not by copying one field.
6. A person is in a company once, and private models don't link to a company's rows.
7. The names: `org_id`, `X-Org-Id`, `scalars_api`, `attack`.

## Left to the builder

How rules appear in `physical.Schema` and in `drift`'s output, names of
constraints and rules, the words of messages, and how rows for the attack are made
for fields with settings.
