# An API with PostgREST

From a database made as in [access.md](access.md) to an API that a browser can
use, without a program of your own. The database decides who reaches what; what
stands before it only has to know who is asking.

    browser -> Caddy -> PostgREST -> Postgres
                          ^ public keys, by keys.sh
                 sign-in service (Zitadel or another)

The three files of this page are in [`postgrest/`](postgrest/) and are tested
as they are, with PostgREST 18.0, Caddy 2.11.9, Postgres 16 and 18. **Use
PostgREST 18.0 or newer**: older ones give out estimated counts, which tell how
many rows other customers have.

## 1. The sign-in service

It must give out access tokens that are JWTs, signed with a key pair, with
`iss`, `aud`, `sub` and `exp`, for an hour at most. In Zitadel: a project for
the app, whose id is the audience; in the application (or the service user) the
token type **JWT**; and the lifetime under the instance's OIDC settings. Clients
ask for the scope `urn:zitadel:iam:org:project:id:<project id>:aud`.

## 2. The roles

A sign-in service's token doesn't name a database role, so PostgREST takes the
issuer as one. `api-roles` makes it with `--issuer`, exactly as in the token's
`iss`, also a slash at the end:

    scalars-db api-roles --user-role app_user --owner app_owner \
      --issuer https://login.example.com > api-roles.sql
    psql "$ADMIN_URL" -f api-roles.sql

Then make the login that PostgREST uses. Its password is as secret as the
owner's, as whoever has it can claim to be anybody:

```sql
CREATE ROLE app_user_login LOGIN NOINHERIT PASSWORD '...';
GRANT app_user, app_user_anon, "https://login.example.com" TO app_user_login;
REVOKE CONNECT ON DATABASE app FROM PUBLIC;
GRANT CONNECT ON DATABASE app TO app_owner, app_user_login;
```

**The last two lines matter when several apps share a server and an issuer.**
The issuer's role is then the same for all of them, so without these lines the
engine's password of one app would also open the database of the next. Give
`CONNECT` to other logins that need it, such as one for backups. Grant nothing
else to the issuer's role: `drift` doesn't look at it.

Now `apply` and `roles`, as in [access.md](access.md), with the same issuer.

An issuer over 63 bytes can't be a role. Then, or with a gateway that signs
tokens of its own, let the tokens say `"role": "app_user"`, leave `--issuer` out
of `api-roles`, and change one line of `postgrest.conf`:
`jwt-role-claim-key = "$$.role"`.

## 3. The files

| File | What it is for |
| --- | --- |
| [`postgrest.conf`](postgrest/postgrest.conf) | PostgREST's settings. Each says why |
| [`Caddyfile`](postgrest/Caddyfile) | https, a limit for a request's size, and one line that PostgREST can't do: refuse a workspace that is sent twice |
| [`keys.sh`](postgrest/keys.sh) | gets the issuer's public keys, which PostgREST doesn't do itself |

[`docker-compose.front.yml`](../docker-compose.front.yml) puts them together,
with a Zitadel for tests. What matters in it:

- **PostgREST has no port to the outside.** Everybody goes through Caddy.
- `PGRST_DB_URI` and `PGRST_JWT_AUD` come from the environment. **Without
  `PGRST_JWT_AUD` PostgREST takes tokens for any app**; the database still
  refuses them, so nothing opens, but keep both.
- PostgREST reads the keys from a folder. Don't mount the file alone: it is
  replaced, and PostgREST would go on seeing the old one.
- `keys.sh` runs before PostgREST starts, and then every 5 minutes. That must be
  sooner than the issuer uses a new key after publishing it. It takes
  only `https` addresses, follows no redirect, writes only kinds of keys that
  PostgREST can read, and keeps the old ones when the answer is wrong. **Never
  write that file in another way**: PostgREST takes a text that it can't read as a
  shared secret, and the issuer's is public. **Watch
  for its failures**: the API works on, until the issuer changes its key.

After an `apply`, PostgREST sees new models by itself.

## 4. Test it

Two tests, for the two halves. `attack` tries the database, before there are
rows ([access.md](access.md)). `front` asks the API that runs:

    export SCALARS_FRONT_TOKEN=...   # of somebody who is in the workspace
    scalars-db front https://api.example.com/crm_customer \
      --workspace 0198... --other-workspace 0198... --tokens tokens.json

The address must answer that person with at least one row, or refusals would
prove nothing. `front` tries changed tokens, headers that claim to be somebody,
double workspaces and estimated counts, and exits 1 when something is let
through. It only reads. A mistyped `--other-workspace` can't be told from
somebody else's. Some bad tokens can only be made by the issuer; give
those you can get in a file
([schema](../contract/scalars-front-1.schema.json)), and `front` says which it
didn't try. Make them new each time: one that has ended meanwhile, or is wrong
in another way than its name says, is a usage error (exit 2), as its refusal
would prove nothing.

```json
{ "format": "scalars-front/1", "tokens": { "expired": "eyJ...", "other_audience": "eyJ..." } }
```

`scripts/front-zitadel.sh` does all of this page with a real Zitadel, in two
minutes. On 2026-12-28 with Zitadel 4.22.1, PostgREST 18.0, Caddy 2.11.9 and
Postgres 18: 0 failed. Zitadel changed its signing key from RSA to ES256 meanwhile,
and all 50 requests during the change were answered. It can't make tokens without
an end or an audience, or of another issuer; the repository's tests try those
with keys of their own.

## 5. Asking

| | |
| --- | --- |
| Always | `Authorization: Bearer <token>` and `X-Workspace-Id: <id>` |
| A model | `/crm_customer`: the table's name |
| Some rows, some fields | `/desk_ticket?status=eq.open&select=title,number&order=number` |
| With what it links to | `/desk_ticket?select=*,customer:crm_customer(name)`. With two links to the same model, say which: `country:ref_country!country_id(code)` |
| Decimals | `select=credit::text`, as JavaScript rounds long numbers |
| Add | `POST` with JSON. Leave `workspace_id` and `created_by` out. **Send an `id`** unless the project has `"$db": { "id_default": "uuidv7" }` |
| Add several | `POST` with a list. If they don't all give the same fields, name those that any gives, `?columns=title,priority`, and send `Prefer: missing=default`: without it a field left out is `null`, not its default |
| Change, delete | `PATCH`, `DELETE` with a filter. **Without one they reach every row of the workspace that the roles allow** |
| How many | `Prefer: count=exact` |

Orgs, workspaces and members are in the schema `scalars_access`. Name it with
`Accept-Profile: scalars_access` when reading, and `Content-Profile` otherwise.
These need no workspace:

    POST /rpc/create_org      {"name": "Acme"}      a new customer: org and first workspace
    GET  /workspaces                                what a person can choose from
    POST /members             {"workspace_id": "...", "user_id": "...", "roles": ["agent"]}

The errors are those of [access.md](access.md#errors): the name is `message`, and what is wrong is in `details`. A `PATCH` or `DELETE` of
many rows changes none if a [rule on a status](access.md#rules-on-a-status) refuses one. An answer has at most
1,000 rows; ask for the next with `limit` and `offset`.

A value outside a field's limit is refused with 400, `23514` and the name of the check,
`<table>_<column>_check`. For a message that a person can read, check with scalars' `validate`
in the app first.

What doesn't work:

- **Add-or-change in one request** (`Prefer: resolution=merge-duplicates`) by `id` is
  refused with `42501`, as nobody may write `id` or `workspace_id` of a row that
  is there. Send a `POST`, or a `PATCH` for one that exists. It can work by a `unique` field,
  without an `id`: `?on_conflict=workspace_id,code`. Two things to know:
  - Postgres wants the right to write every field of the body both in a new row and in one that is there. With one field
    that has `set`, such as `"set": "once"`, the whole request is refused (`42501`), also when the row is new.
  - A row that is there but isn't the person's to change is refused too (`42501`), where a `PATCH` skips it. One that a
    [rule on a status](access.md#rules-on-a-status) locks gives `wrong_status`, as in a `PATCH`.
- **A field called `limit`, `offset`, `columns` or `on_conflict` as a filter is
  ignored without a word**, also in a `DELETE`. `order`, `select`, `and` and
  `or` give 400. Write `and=(limit.eq.5)`. `scalars-db check` warns of such
  names.
- With `"$db": { "tables": "schema" }` each domain is a schema: list them in
  `db-schemas`, name one with `Accept-Profile`, and links from one to another
  can't be followed.

## What is still open

- A closed account's token works until it ends. Taking the person out of the
  workspace works at once.
- Nothing limits how much one customer asks. A request ends after 10 seconds;
  change it with `ALTER ROLE ... SET statement_timeout` and then `NOTIFY pgrst,
  'reload config'`. What counts is the role that the token stands for: the one
  named like the issuer, or `app_user` when the tokens name it.
- The token is in the browser, where a script on the page can read it. A
  gateway that signs people in with a cookie avoids that.
- `server-cors-allowed-origins` isn't set, so pages of any site may ask. They
  still need a token.
