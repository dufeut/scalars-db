# Access between companies: research before the plan

Date: 2026-12-28. Status: **the owner agreed to the seven changes and to both
proposals at the end; the design is revised, nothing is built.** This document
tests the approved design (`docs/superpowers/specs/2026-12-28-access-and-unique-design.md`)
against published practice and against small experiments.

**Measured** = tried here, on Postgres 18.7 and PostgREST 18.0 in throwaway
containers. **Read** = on the page itself. **Second-hand** = from a search summary.

## Conclusion

The foundation holds: shared tables, a company on every row, rules enforced by
Postgres and generated from one choice, rights as data. Odoo, Salesforce, Citus and
Supabase each use parts of it. Seven things should change before a plan, and two
questions are the owner's.

## Which architecture

| Option | Good at | Costs | For us |
| --- | --- | --- | --- |
| **Shared tables, rules in Postgres** | cheap, one migration, holds for every caller | rules are easy to get wrong by hand; one company can slow others | **keep**: ours are generated and attacked by a test |
| Shared tables, checks in the app | free choice of logic, easy to test | one forgotten check is a leak; every app again | no: the goal is no code per app |
| A schema per company | clear separation | every migration once per company | no; Microsoft lists a table set per company as an antipattern |
| A database per company | strongest; own backup, region and key | every migration and API once per company | later, for a customer who needs and pays for it; same models |
| A central permission service (Zanzibar, OpenFGA) | sharing single things between people, many services | another system, and its answers must be kept in step with the data | no; look again when things are shared one by one |
| Rules in Hasura | good rule editor | holds only for what goes through Hasura | no |

Arguments against us, and the answer:

- Microsoft: many products avoid row rules because of their complexity [7]. True of
  hand-written ones; ours come from three choices, so there is one pattern to verify.
- Figma left checks tied to the database: they were 20% of its load, and rules and
  queries could not change apart [8]. Figma shares files one by one, with
  inheritance. We ask one question per statement.
- OWASP prefers attributes and relations over plain roles, and calls plain roles
  poorly suited to many companies [2]. Ours are held *per company*, which answers
  half of it. The other half is "only my own rows": see question A.

## What was right

- **The company in the header is only a wish.** OWASP: a selector, never proof; check
  the membership every time [1]. We do.
- **Rights in the database, not in the token.** Supabase and WorkOS put roles in the
  token [6][11]: a removed person keeps them until it ends. Ours are read with
  the data in one snapshot, which also avoids Zanzibar's "new enemy" problem (an old
  permission applied to new content) for reads [9].
- **The company inside every link.** Postgres skips row rules when it checks links and
  uniques [3]. Citus uses the same composite links [10].
- **The rule runs once per statement.** Supabase measured 179 ms against 9 ms, and in
  worse cases 11,000 against 7 [5].
- **Closed by default.** The Lovable leak (CVE-2025-48757) was missing rules; its later
  scanner looked only for whether a rule existed, not whether it was right [12].

## What should change

### 1. The company boundary becomes a wall of its own

Postgres adds ordinary rules up with OR. So one careless rule, written by hand later,
opens a table to every company. **Measured:** with the design as it is, adding
`USING (true)` showed all companies' rows. With the boundary as a `RESTRICTIVE` rule,
which is ANDed, the same mistake showed none. The cost was not measurable (newest 20
of 200,000 rows: 0.07 ms against 0.09).

Odoo has this very shape: global rules must all hold, group rules add up [13].
Figma: deny wins over allow [8].

**Proposal:** one restrictive rule "this row is of your company", and beside it one
rule per action for the roles.

### 2. The key of a company's row is (company, id)

The design has `id` as key and a second index on `(org_id, id)`. One index can do both.

- **Measured:** 33 MB instead of 45 MB on 400,000 rows, and one index less to write.
- **Measured:** the same id can exist in two companies, so the limit we had accepted
  ("duplicate" tells that an id exists elsewhere) is gone.
- **Measured:** reading, adding, changing, links and nested reads work in PostgREST.
- Citus requires it, and Notion regrets not having had it from the start [10][14]. It
  keeps the way open to split tables by company. Changing it later means every table.

### 3. Filtering on a choice is slow under row rules

Postgres uses an index beside a row rule only for comparisons marked as safe
("leakproof"). Text, whole numbers, dates and uuids are. **Enums and decimals are not.**

**Measured**, 80 of 200,000 rows by status, with a fitting index:

| | time |
| --- | --- |
| without row rules | 0.4 ms |
| with, status as enum | **18 ms** |
| with, status as text | 0.3 ms |

It grows with the size of the company. Our first trial missed it, as it had no such
filter. **Proposal:** in projects with access, store an enum as text with a check.
Decimals stay slow to filter; accept that and write it down.

### 4. A minimum Postgres version, checked

Row rules have had holes of their own: CVE-2024-10976, CVE-2025-8713, CVE-2026-14666,
and in the latest release CVE-2026-120154 (`ON CONFLICT` reads hidden rows) and
CVE-2026-116311 (`DROP OWNED` removes restrictive rules) [4]. Fixed in **18.7, 17.12,
16.16**; RDS has them (second-hand).

**Proposal:** `apply` with access refuses older versions, and `attack` too. Our own
test server for 16 runs 16.14.

### 5. Only what is meant to be in the API is in it

**Measured:** in the exposed schema, a table made by hand with a grant and without
rules, and a function with the owner's rights, both answered through the API at once.
Postgres lets everybody run a new function unless told otherwise [3].

**Proposal:**
- take away the right of everybody to run new functions, and to make temporary tables
- `drift` reports extra rules, tables, views, functions and grants, always, not only
  the attack test
- PostgREST advises views in a schema of their own over tables [15]. Not now: it
  doubles the objects, and addresses stay the same when views come later. Private
  tables stay without any right.

### 6. PostgREST must be told more

- **Measured:** with `jwt-aud` set, a token **without** an audience is accepted. Ours
  must check that it is there. PostgREST's page describes no check of the issuer
  [15], so the trick with the role name stays, with a test.
- **Measured:** "add or change" (upsert) is refused, because PostgREST then also
  writes the id. It works with that right. **Proposal:** leave it off; it is also the
  statement of the newest hole.
- It does not fetch new signing keys [15]. Zitadel advises to publish a key at least
  its cache time before using it (5 minutes in its cloud) [16]. This needs a small job
  and a test, or the API stops on the day the key changes.
- Error texts: a company one is not in and one that doesn't exist must answer the same.

### 7. The attack test comes first, not last

The design builds it after the rules. OWASP asks to compare the expected tables with
those in the database, and to test one connection used by two companies [1].
**Proposal:** part 3 starts with the attack test on an unsafe database, which must
fail, and then builds the rules until it passes. Add to it: every finding above, and
a check that the API's role is no owner, no superuser and has no `BYPASSRLS`.

## A layer in front (asked by the owner afterwards)

Better, and `api-gateway` is already most of it. Our own
reasoning, not taken from a source: the layer in front says who somebody is, and the data
still guards itself, so a mistake in one of them is not yet a leak.

**Measured**, PostgREST with only the gateway's keys: passes of the current and of the next
key work; a token of the sign-in service, a pass for another app and an ended one get 401.
So this replaces most of point 6.

**Measured**, and a correction to point 1: a wall that compares only with the header does
**not** hold. A careless rule and another company's id in the header showed its row. When
the wall also checks the membership, it was a 403.

## What stays a risk

- **Who has PostgREST's login can claim to be anybody.** Keep it in a secret store, not
  reachable from outside, and changeable without downtime.
- **One company can slow the others.** Limits on time and rows help. Salesforce limits
  each company [17]; requests per company belong in the gateway. Not needed yet.
- **A request that is running when a person is removed ends normally.** The time limit
  is its bound.
- **A bug in Postgres or in our generator hits all companies at once.** That is the price
  of shared tables. Against it: updates, the attack test, and somebody from outside to
  try before strangers' companies come in.
- **Restoring one company alone** is hard in shared tables [7]. It needs an export per
  company before the first paying one.

## Growth

A single database first. The order when it gets tight: a larger machine, tables split by
company, large companies in a database of their own. Points 2 and the company on every
row are what makes this possible later; nothing else has to be built now. Notion's
advice was to split earlier than one thinks [14].

## Questions for the owner

**A. "Only my own rows", now or later?** For example, a salesperson sees only their own
customers. Business apps like Odoo have it, and the design left it out.
Proposal: agree on how it is written now (`"sales:customer": "write own"`), build it
with the first app that needs it. The wall of point 1 doesn't change by it.

**B. A record of who changed members and roles, now or later?** OWASP asks for
it [1]. Proposal: in the first version for members and roles only, since what
was not recorded can't be recovered. For all other data later.

## Not settled

- The AWS guides on shared tables could not be opened; what we know of them is
  second-hand and agrees with the above.
- Whether PostgREST's *estimated* counts tell something about other companies. Test it.
- `many` links, a real Zitadel, tables with rows, Postgres 16: still untried.
- Timings are of one PC with one user. Only their proportions mean something.

## Sources

1. OWASP, Multi-Tenant Security: https://cheatsheetseries.owasp.org/cheatsheets/Multi_Tenant_Security_Cheat_Sheet.html
2. OWASP, Authorization: https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html
3. PostgreSQL, row security: https://www.postgresql.org/docs/current/ddl-rowsecurity.html and functions: https://www.postgresql.org/docs/current/sql-createfunction.html
4. PostgreSQL, security: https://www.postgresql.org/support/security/ (versions of older entries come from a summary)
5. Supabase, performance of row rules: https://supabase.com/docs/guides/troubleshooting/rls-performance-and-best-practices-Z5Jjwv
6. Supabase, roles in tokens: https://supabase.com/docs/guides/database/postgres/custom-claims-and-role-based-access-control-rbac
7. Microsoft, storage for many tenants: https://learn.microsoft.com/en-us/azure/architecture/guide/multitenant/approaches/storage-data
8. Figma, permissions: https://www.figma.com/blog/how-we-rolled-out-our-own-permissions-dsl-at-figma/
9. Google, Zanzibar: https://www.usenix.org/system/files/atc19-pang.pdf
10. Citus, many tenants: https://docs.citusdata.com/en/stable/use_cases/multi_tenant.html
11. WorkOS, roles: https://workos.com/docs/rbac/configuration
12. Matt Palmer, CVE-2025-48757: https://mattpalmer.io/posts/statement-on-CVE-2025-48757/
13. Odoo, security: https://www.odoo.com/documentation/19.0/developer/reference/backend/security.html (partly from a summary)
14. Notion, sharding: https://www.notion.com/blog/sharding-postgres-at-notion
15. PostgREST: https://docs.postgrest.org/en/stable/references/auth.html and https://docs.postgrest.org/en/stable/explanations/schema_isolation.html
16. Zitadel, signing keys: https://zitadel.com/docs/guides/integrate/login/oidc/webkeys
17. Salesforce, architecture: https://architect.salesforce.com/docs/architect/fundamentals/guide/platform-multitenant-architecture.html
