# scalars-access/1

**Draft, 2026-12-28. It can still change.** The database's part (B to E) is built, with the test
`attack`, and so is the test `front`, but for its cookie and cross-site tries; `external` is not. It stays a draft until two different fronts pass
the test in F. Why it is as it is: `docs/research/2026-12-28-access-contract.md`.

What each part between a user and the data must do, so that each can be replaced. MUST, SHOULD
and MAY as in RFC 2119.

    identity provider → gateway → API engine → database

| Part | Decides | Must not decide |
| --- | --- | --- |
| Gateway, may be left out | who is it? | workspaces, roles, rights |
| API engine | is the token good? | rights |
| Database | is this person in this workspace, and what may they do? | |

## A. Who it is: gateway → API engine

A signed token in `Authorization: Bearer`.

| | |
| --- | --- |
| Signature | MUST be asymmetric (ES256, RS256 or EdDSA), with a `kid`. Never `none`, never a shared secret |
| `iss`, `aud`, `sub`, `exp` | MUST be there. `aud` names this app. `sub` never changes and is never given to another person |
| Lifetime | SHOULD be a minute when a gateway makes it; MUST NOT be over an hour |
| Keys | MUST be published as a JWK Set. Old and next key overlap during a change |
| Roles, rights, workspaces in the token | MAY be there, and are ignored |
| Issuers | exactly one per app. With two, the same `sub` could be two people |

Who makes the token is open. **Two ways fulfil it:**

- **Issuing:** the gateway signs people in and signs a token of its own. For browsers with a
  cookie. Ours would do this.
- **Forwarding:** the token of the identity provider passes through. Any proxy can do it, or none.
  The client then holds the token itself, and closed accounts work until it ends.

A gateway that signs people in with a cookie MUST also refuse changes that come from other sites.

## B. Where: which workspace

`X-Workspace-Id`, an id, once. **It is a wish, never proof.** The gateway MUST refuse it twice
and MUST NOT need to know whether the person is a member.

## C. What reaches the database: API engine → Postgres

In each transaction, and only for it (`SET LOCAL`):

| Setting | Holds |
| --- | --- |
| `role` | the signed-in role, with no rights of its own beyond the rules |
| `request.jwt.claims` | the checked claims, as JSON |
| `request.headers` | the headers, as JSON, names in small letters |

These are PostgREST's names, so it needs no adapter. A program of our own sets the three and is
under the same rules. The engine MUST have checked the token: the database can't check signatures.

**No estimates.** Postgres's planner counts the rows of all workspaces, whatever the rules say. The
gateway or the engine MUST refuse `Prefer: count=planned` and `count=estimated`, and MUST NOT give
out query plans.

**`READ COMMITTED`.** The transaction MUST have this isolation level, Postgres's default, where a status needs something of the rows below it.
At another one the database refuses that move.

**The database checks `iss`, `aud` and `exp` again**, against what was set at `apply`. PostgREST checks no
issuer, and accepts a token without an audience or an end.

## D. What they may do

- Each model's `access`, in the bundle.
- The rights of each role, in `scalars-roles/1`. The actions are `read`, `add`, `change`, `delete`,
  each for all rows or only for those the person added (`created_by`, their `sub`). `read` may also be `linked`: rows that a row
  links to which the person may read, and those they added. Then they can only link to rows of that model that they see (`42501`, 403).
- Whoever serves the contents of a file MUST ask the database as the person whether they see its row, and SHOULD give a link that ends soon.
- When something can be done, in the bundle too: rules on a status. They hold for every role, `owner` too, and are looked at
  after the rights, so nobody without the right to add, change or delete learns a status.
- Closed unless allowed. The wall holds whatever the roles say.

## Who is in which workspace

Four tables in the schema `scalars_access`: `orgs`, `org_members`, `workspaces`, `members`. They are
in the app's own database, and the same in every app. One source manages them:

- **`local`:** the app, through its API. The default.
- **`external`** (described, not built): a central service. The API then only reads them.

An external service MUST:

- write with a login of its own that reaches these four tables and nothing else
- write what belongs together in one transaction, orgs and org members before workspaces and members
- repeat until it succeeded, in the order the changes were made. Writing the same twice changes nothing
- count a person as removed only when every app has it. Until then they still get in there

It MUST NOT be asked by the app for each request. So an app works while the service is down.

## E. Answers

| Code | HTTP | When |
| --- | --- | --- |
| `sign_in` | 401 | no user, or issuer, audience or end are wrong |
| `choose_workspace` | 400 | no workspace, or it is not an id |
| `not_allowed_in_workspace` | 403 | not a member, or it doesn't exist: the same answer |
| `not_allowed` | 403 | a member, without the right |
| `unknown_role` | 400 | a role given to a member that the app does not have |
| `org_needs_owner` | 409 | the last owner of an org would be gone |
| `wrong_status` | 409 | the row or the one it links to has a status that doesn't allow this |
| `wrong_move` | 409 | the status can't become this one |
| `not_ready` | 409 | a row below lacks what the status needs |
| `changed_meanwhile` | 409 | the linked row has another value than the one that was sent |
| `not_your_own` | 403 | the linked row was added by the same person |
| `needs_read_committed` | 500 | the engine or a function of the app chose another isolation level: a mistake of the program |

The code is the error's message. From `wrong_status` on, its detail names the model and the field. For
the first three it also names the status there is and those that are allowed. No other value is ever in it.

## F. How one proves it

A contract that nobody can test is only advice. Two tests, usable on their own:

1. **The database:** `scalars-db attack`.
2. **The front:** `scalars-db front`, a test that is pointed at an address and tries bad tokens, missing audience,
   wrong issuer, double headers, a header that claims to be somebody, and a request for estimated
   counts. Not built yet: a change from another site, which only matters for a gateway with cookies.
   A key change is tested beside it, by `scripts/front-zitadel.sh`. It knows nothing of the gateway behind the address.

As in Kubernetes' Gateway API: a small core that everybody must pass, extras named apart, and
a result that counts for one version of the contract.
