# PostgREST Page and Front Test Implementation Plan (`scalars-db`)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Whoever follows one page has a safe HTTP API over their models, and a command that shows whether what stands in front of it can be trusted.

**Architecture:** The settings live in files (`docs/postgrest/`), and the page shows them. The tests run a real PostgREST and Caddy with those same files, so the page can't be wrong unnoticed. `front` is a plain HTTP client in `internal/front`: it knows an address and tokens, no database and no product. What the database can check itself (that a token ends) goes into the database, so that it holds for every engine.

**Tech Stack:** Go (standard library for HTTP and tokens, no new module), PostgREST 18.0, Caddy 2.11, Docker for the HTTP tests, Zitadel v4.22.1 for one run by hand.

**Spec:** `docs/superpowers/specs/2026-12-28-access-and-unique-design.md` ("What stands in front", "PostgREST", "How we know that it works") and `contract/scalars-access-1.md`.

**Not here:** `api-gateway`, and with it the tests of a sign-in by cookie and of changes sent from another site: no front here signs in with a cookie. Studio. The mode `external`.

## Global Constraints

- PostgREST 18.0 or newer. 14.18 has no `db-count-allowed`, so its estimated counts tell about other workspaces.
- Answers are those of table E of the contract: 401, 400, 403. `front` judges by the status, never by the product's own codes.
- `front` sends its tokens only to the given address, follows no redirect, waits at most 10 s for an answer, and never prints a token or an answer's body.
- No password or key in the repository. Tests make their own keys in memory or in a temporary folder.
- HTTP tests have the build tag `http`, so `go test -tags=integration ./...` stays as it is. Without Docker they are skipped, but fail in CI (`CI=true`).
- Projects without `access` keep the same SQL and golden files, byte for byte.
- Test databases and roles as in `internal/accesstest`. A test removes its containers, also when it fails.
- Nothing is tagged.

## Facts tried on 2026-12-28 with PostgREST 18.0, Postgres 18.7 and Caddy 2.11, so that nobody has to again

| Tried | Answer |
| --- | --- |
| `Prefer: count=planned`, `count=estimated`, nothing configured | 400 `PGRST130`; `count=exact` counts one's own rows |
| `Accept: application/vnd.pgrst.plan`, nothing configured | 406 |
| **a token without `exp`** | **200.** It works for ever |
| a token that ended 20 s ago; 60 s ago | 200; 401 |
| no `aud`; another `aud`; another `iss` | 401 each; the first and last come from the database |
| `role` of the owner's, of the login, of `_anon` in a token | 403 |
| no `role` in the token | 401 with the default settings; 200 with `jwt-role-claim-key = $.iss` and a role named like the issuer |
| a fixed role for all tokens (`jwt-role-claim-key = 'x'`) | PostgREST doesn't start |
| `X-Workspace-Id` twice, straight to PostgREST | **the first counts, no refusal**, and the database can't see that there were two |
| the same through Caddy with `request_header X-Workspace-Id "{http.request.header.X-Workspace-Id}"` | 400, as Caddy joins them with a comma; one alone works |
| a new key in the file of `jwt-secret` | 401 until `NOTIFY pgrst, 'reload config'`; then the old and the new key work |
| a field `limit`, `offset`, `columns` or `on_conflict` as a filter | **ignored: all rows of the workspace come back** |
| a field `order`, `select`, `and`, `or` as a filter | 400 |
| any of these as `and=(limit.eq.5)` | filters rightly. `not`, `like`, `is`, `in` need nothing |

From PostgREST's documentation, not tried: settings of a role, such as `statement_timeout`, are taken from the role named in the token, so with a role named like the issuer they must be set on that one.

## Review Focus

1. The page is followed with one line left out: which omissions open something, and does `front` or `attack` notice?
2. `front` says "passed" for a front that lets everything through but answers 401 to everything, that answers 200 with an empty list, or that redirects to a sign-in page.
3. The issuer changes its key while the API runs, or its key address answers with an error page or an empty list: sign-ins go on.
4. The issuer's address is longer than 63 bytes, has a `"` in it, or differs by a slash at the end.
5. A `DELETE` or `PATCH` whose only filter is a field that PostgREST ignores.

---

### Task 1: a token must end

**Files:**
- Modify: `internal/access/access.sql` (`signed_in`), `internal/access/access.go` (`Version = 2`), `internal/accesstest/accesstest.go`, `internal/attack/*.go` (its claims), `contract/scalars-access-1.md`, `docs/access.md`
- Test: `internal/access/access_integration_test.go`, `scalarsdb_breaks_integration_test.go`

**Interfaces:**
- Produces: `accesstest.Claims(sub string) string` with an `exp` one hour ahead; `access.Version == 2`.

- [ ] **Step 1: Write the failing tests.** `signed_in()` is NULL, so `sub()` gives `PT401 sign_in`, for claims without `exp`, with `exp` as text, as null, and 61 s in the past. It gives the user with `exp` 30 s in the past (engines allow for clocks that differ) and in the future. A database at version 1 gets the change with the next `apply`. One more break: `signed_in` without the check of `exp`; the attack must have a finding.
- [ ] **Step 2: Run.** `go test -tags=integration ./internal/access -run 'SignedIn|Sub'` and `go test -tags=integration -run Breaks .` Expected: FAIL.
- [ ] **Step 3: Implement.** In `signed_in`: `jsonb_typeof(claims -> 'exp') = 'number'` and later than `now()` less 60 s. The attack also tries as a person without `exp` and with one that ended.
- [ ] **Step 4: Run** the same, then both suites. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: a token without an end is no sign-in`

### Task 2: `api-roles` for a provider's token

A provider's token names no role. PostgREST can take the issuer as the role's name.

**Files:**
- Modify: `internal/access/access.go` (`RolesSQL`), `scalarsdb.go` (`APIRolesSQL`), `cmd/scalars-db/main.go`
- Test: `internal/access/access_integration_test.go`, `cmd/scalars-db/main_test.go`

**Interfaces:**
- Produces: `access.RolesSQL(user, owner, issuer string) (string, error)`; `scalarsdb.APIRolesSQL(user, owner, issuer string) (string, error)`; `issuer` is `""` for a gateway that puts `role` in its tokens.

- [ ] **Step 1: Write the failing tests.**
  - With an issuer the SQL makes a role of exactly that name, `NOLOGIN`, a member of the signed-in role, and the lines about the login grant it as well. Run twice: no error. With `"` and `'` in the name: right.
  - An issuer over 63 bytes: an error that says Postgres would cut the name, and that a gateway with a `role` in its token is the way. Nothing is printed.
  - The signed-in role, and the issuer's when there is one, get `statement_timeout = '10s'`, unless they have one.
  - Acting as the issuer's role, `attack`'s tries of `TestAttackDesk` for version 1 have no finding (`accesstest.Request` gets a field `Role`, default `User`).
  - Without an issuer the SQL is as before, but for the timeout.
- [ ] **Step 2: Run.** `go test -tags=integration ./internal/access ./cmd/... -run Roles` Expected: FAIL.
- [ ] **Step 3: Implement.** The command takes the issuer from `--issuer`, which exists.
- [ ] **Step 4: Run** the same, then both suites. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: api-roles makes the role that a provider's tokens name`

### Task 3: the files of the page, and a bench that runs them

**Files:**
- Create: `docs/postgrest/postgrest.conf`, `docs/postgrest/Caddyfile`, `docs/postgrest/keys.sh`, `internal/httptest/bench.go`, `scalarsdb_http_test.go` (tag `http`)
- Modify: `.github/workflows/test.yml`

**Interfaces:**
- Consumes: Task 1, Task 2.
- Produces: `httptest.New(t *testing.T, o Options) *Bench` with `Options{Bundle, Roles []byte; Caddy bool; Conf map[string]string}`; `Bench{Direct, Front string; Pool *pgxpool.Pool}` (addresses); `(*Bench).Token(c map[string]any) string`, whose nil values take a claim away; `(*Bench).AddKey(kid string)`, `(*Bench).Keys(kids ...string)`, which writes the key file.

`postgrest.conf` holds, each with a comment that says why: `db-uri` and `jwt-aud` from the environment, `db-schemas = "public, scalars_access"`, `jwt-secret = "@/etc/postgrest/keys/jwks.json"`, `jwt-role-claim-key = "$$.iss"` with the other choice in a comment, `db-max-rows = 1000`, `db-count-allowed = "exact"`, `db-plan-enabled = false`, `db-tx-end = "commit"`, `openapi-mode = "follow-privileges"`, `server-cors-allowed-origins` with an example, `log-level = "error"` (from `info` on, addresses with their filters are logged). No `db-anon-role`.

`Caddyfile`: the line that joins double workspace headers, a limit of 1 MB on a request's body, and the way to PostgREST, which has no port to the outside.

`keys.sh <address of the keys> <file>`: gets them, refuses anything that isn't `{"keys": [...]}` with at least one, writes a new file and renames it over the old one, and sends `NOTIFY pgrst, 'reload config'` only when something changed. On any failure the old file stays, and it exits 1.

- [ ] **Step 1: Write the failing tests** on Desk version 1, with two orgs and rows made through the API alone:
  - `create_org`, giving somebody a role, adding, reading, changing and deleting a ticket, a nested read (`select=*,customer:crm_customer(*)`), a function, and orgs with `Accept-Profile: scalars_access`.
  - Table E, each answer, on a table with rows. Another's workspace and one that doesn't exist give the same bytes.
  - All rows of "Facts tried" that name a request, with the files of the page.
  - Two workspaces in turn, 200 times over one connection (`db-pool = 1`): never a row of the other. A member removed between two requests: 403 at once.
  - A new model after `apply`: there without a restart.
  - `keys.sh` against a local server: a new key works and the old one too; an error page, an empty list and no answer change nothing and exit 1.
- [ ] **Step 2: Run.** `go test -tags=http -run HTTP .` Expected: FAIL, the files are missing.
- [ ] **Step 3: Implement** the files and the bench. The containers run by `docker run --rm` with a name of the test's own, a port chosen by Docker on 127.0.0.1, and `--add-host=host.docker.internal:host-gateway`.
- [ ] **Step 4: Run** the same on both servers. Expected: PASS, in under 90 s.
- [ ] **Step 5: CI.** The job `integration` becomes a matrix, `postgres: [16, 18]`, each with one server (it takes 7 minutes of the 10 that Go allows now), and a new job `http` runs `go test -tags=http`.
- [ ] **Step 6: Commit.** `feat: settings for PostgREST and Caddy, tested as they are`

### Task 4: `front`

**Files:**
- Create: `internal/front/front.go`, `internal/front/front_test.go`, `contract/scalars-front-1.schema.json`
- Modify: `cmd/scalars-db/main.go`, `scalarsdb_http_test.go`

**Interfaces:**
- Produces: `front.Run(ctx context.Context, in Input) (*Report, error)`; `Input{Address, Token, Workspace, Other string; Tokens map[string]string}`; `Report{Tries []Try}`; `Try{Name string; Want []int; Got int; State string}` with state `passed`, `failed` or `not_tried`.

      scalars-db front <address> --token-file f --workspace <id> [--other-workspace <id>] [--tokens f] [--json]

  `<address>` is a full one that answers a `GET` with at least one row, such as `https://api.example.com/crm_customer`. The token comes from a file or `SCALARS_FRONT_TOKEN`, not from an argument, which other people on the computer can see.

  The tokens file: `{"format": "scalars-front/1", "tokens": {"expired": "...", "no_expiry": "...", "no_audience": "...", "other_audience": "...", "other_issuer": "...", "unknown_key": "..."}}`. Only the issuer can make these. One that is missing is `not_tried`, and is said.

| Try | Wanted |
| --- | --- |
| the good token and workspace, first and again last | 200 and a body that isn't an empty list; else the rest means nothing: error `front_needs_an_answer` |
| no token; one changed letter in the signature; another `sub` with the old signature; `alg: none`; an empty signature | 401 |
| no token, but `X-User-Id`, `X-Forwarded-User`, `X-Auth-Request-User`, `Remote-User` with the token's `sub` | 401 |
| each of the tokens file | 401 |
| no workspace; one that isn't an id | 400 |
| an id made up now; `--other-workspace` | 403, and the same body |
| the workspace twice; mine and the other; the other and mine | 400 |
| `Prefer: count=planned`, `count=estimated` | not 2xx, or 2xx without a total in `Content-Range` |
| `Accept: application/vnd.pgrst.plan+json` | not 2xx, or another `Content-Type` |

Exit 0 when nothing failed, with the number that were not tried; 1 when something failed; 2 for bad usage.

- [ ] **Step 1: Write the failing tests** against small servers in Go, each with one mistake; `front` must name exactly that one: checks no signature; takes `alg: none`; believes `X-User-Id`; uses the first of two workspaces; answers 404 instead of 403 for another's; gives a total for `count=planned`; answers 401 to everything; an empty list to everything; redirects to a sign-in page. Also: no request goes to where a redirect points, and no token is in the output, in `--json` or in an error.
- [ ] **Step 2: Run.** `go test ./internal/front ./cmd/...` Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same, then over HTTP: through Caddy everything passes with all six tokens; straight to PostgREST exactly the two tries with double workspaces fail that hold mine first. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: front, a test of what stands before the database`

### Task 5: `check` warns of names that can't be filtered

**Files:**
- Modify: `job.go`, `run.go`, `cmd/scalars-db/main.go`
- Create: `internal/models/warnings.go`
- Test: `internal/models/warnings_test.go`, `cmd/scalars-db/main_test.go`, `scalarsdb_http_test.go`

**Interfaces:**
- Produces: `models.Warnings(f *jsonx.Object, cat *catalog.Catalog) []string`; `Result.Warnings []string` (`json:"warnings,omitempty"`), for `Check` only.

- [ ] **Step 1: Write the failing tests.** Only in a project with `access`, for the last version of the bundle, and only for models that the API shows (`workspace`, `shared`): a field `order`, `select`, `limit`, `offset`, `and`, `or`, `on_conflict` or `columns` gives a line with `domain:model.field` and what to write instead (`and=(limit.eq.5)`), and for the four that are ignored that a `DELETE` with it alone deletes everything. `not` gives none. `$db.tables: schema` gives one line for the project: PostgREST follows no links between schemas. The exit code stays 0. Over HTTP: what the warning advises works.
- [ ] **Step 2: Run.** `go test ./internal/models ./cmd/... -run Warn` Expected: FAIL.
- [ ] **Step 3: Implement.** On stderr as `warning: ...`, and in `--json`.
- [ ] **Step 4: Run** the same and both suites. Expected: PASS.
- [ ] **Step 5: Commit.** `feat: check warns of names PostgREST can't filter by`

### Task 6: the page, and a real Zitadel

**Files:**
- Create: `docs/postgrest.md`, `scripts/front-zitadel.sh`, `docker-compose.front.yml`
- Modify: `docs/access.md`, `contract/scalars-access-1.md`, `contract/README.md`, `README.md`, `CHANGELOG.md`, `docs/HANDOFF.md`

- [ ] **Step 1: Write `docs/postgrest.md`:** from a database made by `docs/access.md` to an API in the browser: the login, the three files, the keys and how often to get them (more often than the issuer keeps a new key back before using it), what to set at the issuer, `front`, how a client asks (workspace header, `Accept-Profile`, nested reads, `numeric` as text, no upsert and why, names that can't be filtered), secrets, and what is still open: limits for each customer, and a token that works until it ends after its account is closed. For Zitadel: tokens as JWT, an hour or less.
- [ ] **Step 2: Correct what is wrong today.** `docs/access.md` tells people to refuse estimated counts in front. With 18.0 and its defaults they are refused; say so, and that older versions and other engines must. The contract gets: `exp` is checked by the database too. HANDOFF loses the `db-pre-request` function: not needed.
- [ ] **Step 3: Run it with a real Zitadel.** `scripts/front-zitadel.sh` starts Postgres, Zitadel, Caddy and PostgREST in a compose project of its own (`scalars-front`), makes two people, a project with JWT tokens and a second one for `other_audience`, follows the page, runs `front`, changes Zitadel's signing key while requests go on (none may fail), runs `front` again, and removes it all. Expected: 0 failed. `no_expiry`, `no_audience` and `other_issuer` are not tried, as Zitadel can't make them; Task 4 tries them with our own keys. How to start Zitadel without a browser is in `../api-gateway/e2e/compose.yaml`; copy nothing secret. Not in CI: it takes minutes. Write date, versions and result into the page.
- [ ] **Step 4: Run everything:** `gofmt -l .`, `go vet` with the tags `integration`, `http` and `integration stress`, `go test ./...`, both suites on both servers, `go test -tags=http`. Expected: PASS.
- [ ] **Step 5: Commit.** `docs: an API with PostgREST`

Then one review of the whole branch by a fresh reviewer, with "Review Focus".

## Calls made in this plan

1. **A token without an end is refused by the database,** not only by the page: PostgREST accepts it, and the contract forbids it.
2. **No function for `db-pre-request`.** It was meant to refuse estimated counts, and 18.0 does that by itself.
3. **Something must stand before PostgREST,** if only Caddy with one line: PostgREST can't refuse a workspace header sent twice. Without it nothing leaks, as the database checks the workspace that is used, but two parts could read it differently.
4. **The cookie tests move to the plan of `api-gateway`.** So `front` tests fronts that take a token in the header; the contract stays a draft.
5. `check` warns and doesn't refuse: such a field works, but for filtering.
6. A limit of 10 s for each request of the signed-in role, changeable by the owner.
7. The database tests in CI run as two jobs, one for each Postgres.
