# Security & authorization assessment — scalars-db

Date: 2026-12-30. Reviewer: adversarial read of `main` (worktree at
`356d176`), plus automated scanners and live probes against throwaway Postgres
16.16 / 18.7 behind PostgREST 18.0 and Caddy 2.11.9.

**Scope.** The system under test is this repository: a Go core + CLI that turns a
`scalars-migrations/1` bundle into Postgres schema, row-level security, and the
trigger functions behind access rules, status rules and linked rows. The
database is the only policy decision point; PostgREST (or a caller's program) is
the enforcement point in front of it. This is authorized testing of the owner's
own code; nothing here was run against a third party.

## 1. Verdict first

The authorization model is **sound and should be retained.** It is
workspace-scoped RBAC enforced by generated Postgres RLS, with per-row ownership
(`created_by`), one-hop link visibility (`linked`), and status/field rules — all
generated from one declarative choice per model and continuously checked by the
repo's own `attack`, `drift`, `front` and HTTP tests. The adversarial probes
below did not find a way to cross a workspace boundary, forge identity, or
escalate a role. **Do not introduce OpenFGA/SpiceDB/OPA/Cedar/Casbin** — section 4
gives the evidence.

Findings are below, ranked. Most are already documented limits; the one worth
acting on (F1) was a gap in the *verification* guarantee, not a hole in the
rules themselves — and it is fixed in this branch (`Ready` + `attack` now cover
the issuer role, with `TestIssuerRoleIsChecked`).

## 2. Findings

### F1 — `attack`/`drift`/`Ready` never inspect the issuer role, which is the role requests actually run as  (verification gap — act on this)

In the documented sign-in-service deployment (`docs/postgrest.md`),
`jwt-role-claim-key = $$.iss`, so PostgREST does `SET ROLE "<issuer>"` for every
request. `api-roles --issuer` creates that role `NOLOGIN` and grants it
`app_user`; the `TO app_user` policies then apply to it through `INHERIT`. So the
**issuer-named role is the live role of every request.**

But every safety guarantee in the code inspects only `UserRole` (`app_user`) and
`app_user_anon`:

- `access.Ready` / `notReady` (`internal/access/access.go:103`) refuse a
  *dangerous* signed-in role (superuser, `BYPASSRLS`, table ownership, …) — but
  run only against `s.UserRole`.
- `attack.Inventory` and `drift.Compare` (`internal/attack/inventory.go:70,101,109`)
  check `UserRole` and `UserRole_anon`.

**Evidence.** On a fresh DB I gave the issuer role `BYPASSRLS` and a direct
`GRANT SELECT` on a hidden table, then ran the repo's own tools:

```
drift:  Differences: []        (0)
attack: Findings: [],  Tried: 6235
```

Both reported the database clean while RLS was fully bypassed for anyone whose
token carries that issuer. The docs acknowledge half of this ("Grant nothing
else to the issuer's role: `drift` doesn't look at it") but not that `attack`
is equally blind, nor that **a shared issuer across apps on one server means app
B's grant to the issuer role silently defeats app A** — the exact
cross-tenant/trust-boundary case the design otherwise closes.

- **Impact:** total RLS bypass for live requests; invisible to the tools sold as
  the proof the DB is safe. Requires an operator/other-app mistake on the issuer
  role, so not remotely exploitable on its own — but the whole point of this
  architecture is that the DB, not the operator, is the backstop.
- **Reproduce:** `ALTER ROLE "<issuer>" BYPASSRLS;` then `scalars-db drift` /
  `attack` — both pass.
- **Fixed in this branch.** The issuer is known at `apply` time, so `Ready` now
  runs the existing `notReady` hazard check against the issuer role (when a role
  of that name exists — a gateway that mints its own `role` claim has none), and
  `attack` now inventories the issuer role, deduping against the signed-in
  role's findings so a clean issuer role stays silent. `apply`/`rollback` refuse
  a dangerous issuer role with `api_not_prepared`; `attack` reports it. No new
  JSON setting — it strengthens an existing guarantee, fitting the owner's
  "refuse what isn't known, with a message that says where" rule.
  Regression: `TestIssuerRoleIsChecked` (a clean issuer role is ready and raises
  nothing; a `BYPASSRLS` one is refused by `Ready` and found by `attack`), on
  pg16 and pg18.
- **`drift` is deliberately *not* changed.** `drift`'s job is configuration drift
  of generated schema objects (policies, grants, functions), not role
  *attributes*; `BYPASSRLS`/superuser live in `pg_authid`, not the schema. The
  correct layers are `Ready` (apply-time prevention) and `attack` (continuous
  proof), which is where the fix landed.

### F2 — Self-service functions are unthrottled  (documented limit; confirm the mitigation lives in front)

Any valid token can call `scalars_access.create_org` without a workspace or
prior membership. Measured: **200 orgs (each with a workspace and an owner row)
created in 4.9 s** single-threaded. `db-max-rows` bounds reads, not writes;
`statement_timeout` bounds each call, not the count.

- **Impact:** storage/row-count abuse of legitimate functionality by any
  authenticated principal. Not a confidentiality/integrity break.
- **Status:** matches the documented limit "Nothing limits how much one customer
  asks." The right fix is at signup/gateway (rate limit, require an invite/email
  verification before `create_org`), **not** a new DB setting. Worth stating
  explicitly in the contract's threat model so a deployer doesn't assume the DB
  throttles it.

### F3 — Request regex filters compile attacker-controlled patterns in Postgres  (low / bounded)

PostgREST exposes `?col=match.<regex>` → Postgres `~`. The pattern is the
caller's. Most catastrophic-backtracking shapes are cheap in Postgres's NFA
engine (tested: `^(.+)(.+)(.+)(.+)\1\2\3\4x$` over 5 000 rows = ~14 ms), and
`statement_timeout = 10s` + `db-max-rows` bound execution. One shape,
`((a{1,60}){1,60}){1,20}`, makes Postgres reject the automaton with
`invalid memory alloc request size 5185242020` after ~200 ms.

**Measured, not assumed.** The rejection is Postgres's `MaxAllocSize` guard
refusing any single >1 GB request *before* allocating it — the 5 GB is never
taken. Under **16 concurrent clients firing this pattern in a tight loop for
15 s** against a 1 GB / 4-CPU container:

- peak container memory stayed **flat at ~76 MiB**, no OOM, no restart;
- a co-tenant's normal query held at **~1.5 ms throughout**;
- the database kept serving (`alive 5000`).

- **Impact:** a per-request **CPU** nuisance (~200 ms/call), freed on error; not
  a memory-exhaustion or stability threat, and no co-tenant impact. Same
  resource-fairness story as F2, bounded by the prescribed 10 s
  `statement_timeout`.
- **Status:** covered by the documented per-request limit; no filtering
  subsystem warranted. One doc line: a deployer exposing `match.` to untrusted
  callers should keep a conservative `statement_timeout` and a container memory
  limit on the API login (both already standard here).

### F4 — DB accepts tokens with lifetime > 1 h  (by design; confirmed)

The contract says token lifetime MUST NOT exceed an hour, but the DB only
verifies `exp` is in the future (plus iss/aud). A token with `exp` ten years out
was accepted (200). This is deliberate — the DB cannot know the issuer's
intended max — and is the engine/gateway's job. Confirmed, not a defect; left
here so it isn't mistaken for a DB guarantee.

### Non-findings worth recording (things that held up)

- **Tenant isolation:** cross-workspace reads/writes refused (`403
  not_allowed_in_workspace`, identical body for "not a member" vs "no such
  workspace", so existence doesn't leak). `bob` adding `ann` to his org/workspace
  unasked → `409` both times (`guard_org_member`/`guard_member` block it).
- **Schema exposure:** `scalars_api`, `scalars_rules`, `pg_catalog`, `scalars`
  all `406` via `Accept-Profile` — only `public` and `scalars_access` reachable.
- **Identity:** `alg:none`, stripped signature, swapped payload, wrong
  issuer/audience, expired, no-`exp`, future `nbf` all rejected (401), by the
  repo's HTTP tests and the `front` tool.
- **Estimated counts / query plans:** refused (`PGRST130` / `406`), so planner
  row estimates don't leak other workspaces' sizes.
- **govulncheck:** 22 stdlib advisories reachable only via Go 1.26.3 toolchain
  (fixed in 1.26.4/.6) — none in scalars-db's own logic; rebuild on a patched Go.
  No vulnerable module calls. **Trivy:** 0 package vulns; Dockerfile runs as
  root (distroless `nonroot` base is used at runtime via the final stage — the
  HIGH is the builder stage, low concern) and lacks `HEALTHCHECK`. **Gitleaks:**
  3 hits, all dummy test JWTs/credentials in `*_test.go` and
  `scripts/front-zitadel.sh` (throwaway Zitadel) — no real secrets.

## 3. Testing infrastructure (reproducible, isolated — reuse, don't rebuild)

This repo already ships its adversarial harness; a sprawling ZAP/Burp/Metasploit
lab would be unjustified for a library that emits SQL. The isolated env is:

1. **The DB attacker — `scalars-db attack bundle.json --roles roles.json`.**
   Fills a throwaway DB with orgs/people/rows, acts as each the way the engine
   does, compares against the roles file, rolls back. Add F1's issuer-role case.
2. **The front prober — `scalars-db front <url> --tokens tokens.json`.** Bad
   tokens, forged identity headers, double workspace, estimated counts.
3. **Full HTTP stack — `docker-compose.front.yml`** (Postgres + Zitadel +
   PostgREST + Caddy + `keys.sh`), driven by `scripts/front-zitadel.sh`.
4. **Static scanners — reuse `Open-Source-Notes/stacks/app-security-check`**
   (Trivy fs vuln+misconfig, Gitleaks, digest-pinned) + `govulncheck` in CI.

Isolation rules I followed and recommend: throwaway containers only
(`--cpus`/`--memory` capped, data in tmpfs, loopback-only published port that
Docker assigns); never the shared `scalars-db-pg16/18` dev servers (a parallel
run there hit `too many clients` — a harness artifact, not a bug); each test
builds and drops its own database.

## 4. Authorization architecture — retain, don't replace

The brief asks whether to adopt a Zanzibar-style engine. **No**, and the owner's
own research already concluded this (`Open-Source-Notes/.drafts/AuthZ.md`,
`docs/research/2026-12-28-multi-tenant-access.md`: "Shared tables, rules in
Postgres — keep: ours are generated and attacked by a test").

| Concern | scalars-db today | OpenFGA / SpiceDB (ReBAC) | Fit |
| --- | --- | --- | --- |
| Model | workspace RBAC + owner + 1-hop linked + status | arbitrary relation graphs | product is workspace-scoped; no deep sharing graph to model |
| Consistency | in the same DB txn as the data | separate store, can disagree/lag | RLS cannot be bypassed or fall out of step |
| Enforcement | Postgres RLS (can't be forgotten) | app must call Check() at every path | no missed-check class of bug |
| Ops | none beyond Postgres | a PDP service to run, scale, secure | adds the trust boundary the design removed |
| Proof | `attack`/`drift`/`front` on real SQL | model tests, not your live schema | already have continuous proof |
| Owner's rule | common rules in JSON, rest in SQL | a second policy language | a ReBAC engine *is* the "JSON becomes a programming language" failure mode |

Adopting an external engine would add an out-of-band decision point that can
disagree with the data it guards — the precise failure the "rules in Postgres"
decision was made to avoid — plus a service to operate, for a relationship model
the product doesn't need. A Zanzibar model earns its complexity when you have
cross-object sharing graphs (docs shared to users shared to groups nested in
folders); a managed-Postgres-per-workspace product does not. **No PoC is
warranted** (deliverable 6): building one would be the speculative scope the
owner rejects, and there is no deficiency for it to remedy.

If future requirements add genuine cross-workspace sharing graphs, revisit —
but as new `$db` relations generated into SQL, keeping the DB the single PDP,
before reaching for an external engine.

## 5. Second opinion — what a follow-up review got right and wrong

A second reviewer (working from this report, not the code) agreed with retain
and with F1. Checked against the source, its other points split three ways:

**Right / adopted.** F1 is architectural, not cosmetic (acted on); the
transactional-consistency argument for RLS over an external PDP is the real
reason to retain; F2's consequences (vacuum/backup/index growth) and
"IP-only rate-limiting is insufficient for authenticated abuse" are fair
threat-model detail now folded into the roadmap.

**Already covered (it couldn't see the code).** Much of its "Critical/High
missing" list is implemented and tested:

- *SECURITY DEFINER* — every generated definer function already pins
  `SET search_path = pg_catalog, pg_temp` (pg_temp last) and fully-qualifies
  objects; `drift` recreates and compares their bodies; `attack` flags any
  reachable definer function outside the model. Residue is the operator's own
  functions, which the docs flag and the tools report.
- *FORCE ROW LEVEL SECURITY* — a non-issue: requests never run as the table
  owner, so RLS applies without `FORCE`.
- *Connection pooling / role & claim leakage* — tested by
  `TestHTTPOneConnection` (two workspaces over one pooled connection ×100, plus
  an unauthenticated request in between gets 401); enforcement is `SET LOCAL
  ROLE` + transaction-scoped `set_config`.
- *JWT alg/claims/key rotation* — covered by the HTTP suite, `front`, and
  `TestHTTPKeys` + `front-zitadel.sh` (a live RSA→ES256 rotation with in-flight
  requests).
- *Revocation* — specified and documented (running request completes; removal
  takes effect at once).
- *"Verify role inheritance recursively"* — `notReady` already uses
  `pg_has_role(…, 'MEMBER')`, which is transitive, so the F1 fix catches
  inherited `BYPASSRLS`/superuser too. Its `NOINHERIT` worry is fail-*safe*
  here: a `NOINHERIT` issuer→signed-in grant loses table access, failing closed.

**Overreach / corrected by evidence.**

- It feared F3's "~5 GB allocation could destabilize the container." Measured:
  the request is rejected by `MaxAllocSize` before allocation; 16 concurrent
  bombs left memory flat at 76 MiB with no co-tenant impact (F3 above).
- It proposed a generic `EffectiveRoles` struct + `VerifyRoles` framework and
  promoting a SECURITY-DEFINER audit to P0. Both are more machinery than the
  problem needs and are the speculative scope to avoid. The *idea* (one shared
  role inventory) is right; the minimal realisation — thread the issuer role
  into the existing checks — is what shipped. It also lumped `drift` into the
  F1 fix; `drift` is the wrong layer (schema objects, not role attributes).

Net: its headline ("you've shown the rules work under test, not that every
effective identity and privileged path is covered") is half right — the
effective-identity half was the real F1 gap (now closed); the privileged-path
half is mostly already under continuous verification.

## 6. Prioritized roadmap

1. **F1 — issuer role through `Ready` + `attack`. Done in this branch**, with
   `TestIssuerRoleIsChecked` on pg16/pg18. `drift` intentionally untouched.
2. **F2 — document the no-throttle self-service limit** in the contract threat
   model (three controls: identity-level rate limit, per-identity org quota,
   infra resource limits), pointing deployers at gateway rate-limiting /
   invite-gated `create_org`. Docs only — the DB gets no new setting.
3. **govulncheck/Trivy in CI** (both run clean today); pin the Go toolchain to a
   patched 1.26.x; add a non-root `USER` to the Dockerfile builder stage to
   clear the Trivy HIGH.
4. **F3 — one line in `docs/postgrest.md`**: if `match.` filters are exposed to
   untrusted callers, keep a conservative `statement_timeout` and a container
   memory limit on the API login.
5. **No new authz infrastructure.** Retain the model.

## Appendix — what was run

- Scanners: `trivy fs --scanners vuln,misconfig`, `gitleaks git`,
  `govulncheck ./...`.
- Baseline: `go test ./...`, `-tags=http`, `-tags=integration` (all green on
  throwaway DBs; the sole FAIL was `too many clients` from parallel runs sharing
  the dev server — passes alone).
- Live probes (throwaway Postgres behind PostgREST/Caddy): token-claim variants,
  schema-profile access, unasked membership, org roster, `create_org` rate,
  issuer-role BYPASSRLS vs `attack`/`drift`, cross-tenant regex-filter noise, and
  a 16-client regex compile-bomb against a 1 GB/4-CPU container (memory flat at
  76 MiB, co-tenant steady, no instability).
- Fix verification: `go test ./...`, the full `-tags=integration` suite on
  throwaway pg16 + pg18, and `-tags=http` (TestHTTPWork/Refusals/Front) on
  pg18 — all green, plus the new `TestIssuerRoleIsChecked`.
