# Access as a contract, not as a part of our gateway

Date: 2026-12-28. Status: **proposal for the owner, nothing decided or built.** It comes
from two questions: can access work with any gateway, and why companies and not workspaces?

**Measured** = tried here with Postgres 18, PostgREST 18.0 and Caddy 2.11.9 in throwaway
containers. The rest is from the sources at the end, or marked as our own judgement.

## Conclusion

1. **Yes, make it a contract.** The rules already need only two facts: a checked user and
   the workspace that was asked for. The section "The gateway in front" of the design becomes
   one way to fulfil the contract, not a part of the platform.
2. **Yes, workspaces.** They become the wall. An org groups workspaces and people.
3. Keep it small: one page of rules, and a test that says whether somebody follows them. No
   plug-in system, no libraries, no service to ask for permission.

## The parts, and what each may know

    identity provider → gateway → API engine → database
    Zitadel, others     any       PostgREST,    the rules
                                  own programs

| Part | Decides | Must not decide |
| --- | --- | --- |
| Gateway | who is it? | workspaces, roles, rights |
| API engine | is the token good? | rights |
| **Database** | is this person in this workspace, and what may they do? | |

The database is the only place that decides about rights. So any part before it can be
replaced, and a mistake there isn't a way into other workspaces for an honest user.

## The contract: `scalars-access/1` (draft)

MUST, SHOULD and MAY as in RFC 2119.

### A. Who it is: gateway → API engine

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

### B. Where: which workspace

`X-Workspace-Id`, an id, once. **It is a wish, never proof.** The gateway MUST refuse it twice
and MUST NOT need to know whether the person is a member.

### C. What reaches the database: API engine → Postgres

In each transaction, and only for it (`SET LOCAL`):

| Setting | Holds |
| --- | --- |
| `role` | the signed-in role, with no rights of its own beyond the rules |
| `request.jwt.claims` | the checked claims, as JSON |
| `request.headers` | the headers, as JSON, names in small letters |

These are PostgREST's names, so it needs no adapter. A program of our own sets the three and is
under the same rules. The engine MUST have checked the token: the database can't check signatures.

**The database checks `iss` and `aud` again**, against what was set at `apply`. PostgREST checks no
issuer, and accepts a token without an audience.

### D. What they may do

- Each model's `access`, in the bundle.
- The rights of each role, in `scalars-roles/1`. The actions are `read`, `add`, `change`, `delete`.
- Closed unless allowed. The wall holds whatever the roles say.

### E. Answers

| Code | HTTP | When |
| --- | --- | --- |
| `sign_in` | 401 | no user, or issuer or audience are wrong |
| `choose_workspace` | 400 | no workspace, or it is not an id |
| `not_allowed_in_workspace` | 403 | not a member, or it doesn't exist: the same answer |
| `not_allowed` | 403 | a member, without the right |

### F. How one proves it

A contract that nobody can test is only advice. Two tests, usable on their own:

1. **The database:** `scalars-db attack`, as designed.
2. **The front:** a test that is pointed at an address and tries bad tokens, missing audience,
   wrong issuer, double headers, a header that claims to be somebody, a change from another site,
   and a key change. It knows nothing of the gateway behind the address.

As in Kubernetes' Gateway API: a small core that everybody must pass, extras named apart, and
a result that counts for one version of the contract.

**Our own gateway gets no special treatment.** It is done when it passes the same test.

## Measured: one set of rules, three fronts

| | own workspace | another's | none | no audience | other issuer |
| --- | --- | --- | --- | --- | --- |
| token signed by "a gateway" (ES256) → PostgREST | row | 403 | 400 | 401 | 401 |
| Caddy, forwarding "a provider's" token (RS256) → PostgREST | row | 403 | – | 401 | – |
| a program with only a database connection | row | refused | – | – | – |

– : not tried. After the program's transaction ended, the next one on the same connection had
no user and was refused. With the workspace header sent twice, PostgREST took the first; nothing
leaked, but the parts of a chain could read it differently, hence rule B.

The tokens were made by a script, not by a real gateway or Zitadel.

## Standards

| Standard | Use |
| --- | --- |
| JWT and its best practices (RFC 7519, 8725) | **followed.** RFC 8725 demands the check of the audience, and its absence is a refusal |
| JWT access tokens (RFC 9068) | **the model for A.** It also demands `client_id`, `jti`, `iat` and a type; we ask for less, so that more providers fit |
| JWK Set (RFC 7517), OpenID Connect | **used** for keys and for signing in |
| Transaction Tokens (IETF draft 11, July 2026) | **the same idea as "issuing":** a short token of our own inside, instead of the outer one. Not a standard yet, and it uses a header of its own and forbids use as an access token, so PostgREST can't take it. Look again when it is an RFC |
| AuthZEN 1.0 (final, January 2026) | a standard question to a permission service: subject, action, resource. **Not now**, as our database doesn't get asked, it enforces. Our words map onto it, so an address that answers it can be added |

**Others do the same.** Pomerium, Google's IAP, Cloudflare Access and Amazon's load balancer give
the app behind them a signed token of their own. But each in a header of its own, so
they need a small step that moves it to `Authorization`. Envoy checks and forwards tokens but
makes none. Supabase accepts tokens of other issuers by the same means: public keys and a few claims.

## Why workspaces

- **Your apps already work so.** In `backend-template`, 85 links go to a workspace and 8 to an org.
  `api-gateway/DRAFT.md` has the same two levels.
- **One level more costs the wall nothing.** It is one id on each row either way.
- **It fits more cases:** a company with branches or clients that must not see each other. Who
  needs only one gets one workspace, and never sees the word.
- WorkOS, OpenFGA and others put an org on top, with workspaces below.

What it changes in the design:

| Before | After |
| --- | --- |
| `org_id` on every row, key `(org_id, id)` | `workspace_id`, key `(workspace_id, id)` |
| `X-Org-Id` | `X-Workspace-Id` |
| `access: company` | `access: workspace` |
| models `companies`, `members` | `orgs`, `org_members`, `workspaces`, `members` |
| roles in a company | roles from the file, **in a workspace**; in an org only `owner`, `admin` and `member` |

Taken over from `backend-template`: a workspace member is always a member of its org, by a
link; leaving the org is leaving its workspaces; an org's owner manages workspaces but
**doesn't see what is in them** without joining; the last owner can't leave.

**What it costs:** data shared by all workspaces of an org, such as one price list for all branches,
needs a third kind, `access: org`. Not in the first version. It can be added without changing
existing rows; only tables that link to such data get the org's id as well.

The org is who pays. A plan therefore belongs to the org, not to the workspace.

## What this costs, and what we leave out

- **A contract is a promise.** Changing it later breaks others. So it stays a draft until two fronts
  pass the test, and only then is called `1`.
- More to write: the test of the front, and the page itself. Judgement: small, as the attack
  over HTTP was planned anyway.
- Left out: libraries for gateways, plug-ins, other databases than Postgres, several issuers,
  permission questions over HTTP. Each has a place, none a user yet.
- Hasura has its own way to pass the user, and would need an adapter. Not tried.

**Where it lives:** `scalars-db/contract/`, beside `scalars-migrations/1`, as text, a schema for the
roles file and examples. A repository of its own when somebody else implements it.

## If approved, the order

1. The design gets workspaces and points to the contract.
2. The attack test, then the rules, roles and Studio, as planned.
3. The test of the front, with two fronts: plain Caddy with Zitadel, and `api-gateway` once it
   signs its own token. The second has a design of its own, there.

So the platform is usable before our gateway changes at all.

## Sources

- RFC 9068: https://www.rfc-editor.org/rfc/rfc9068.html
- RFC 8725: https://www.rfc-editor.org/rfc/rfc8725.html
- Transaction Tokens: https://datatracker.ietf.org/doc/draft-ietf-oauth-transaction-tokens/
- AuthZEN 1.0: https://openid.net/specs/authorization-api-1_0.html
- PostgREST, transactions: https://docs.postgrest.org/en/stable/references/transactions.html
- Pomerium: https://www.pomerium.com/docs/capabilities/getting-users-identity
- Google IAP: https://docs.cloud.google.com/iap/docs/signed-headers-howto
- Cloudflare Access: https://developers.cloudflare.com/cloudflare-one/access-controls/applications/http-apps/authorization-cookie/validating-json/
- Amazon's load balancer: https://docs.aws.amazon.com/elasticloadbalancing/latest/application/listener-authenticate-users.html
- Envoy: https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/jwt_authn_filter
- Supabase: https://supabase.com/docs/guides/auth/third-party/overview
- Gateway API, conformance (from a search summary): https://gateway-api.sigs.k8s.io/concepts/conformance
- Orgs and workspaces (from a search summary): https://workos.com/guide/a-guide-to-organization-modeling.md, https://openfga.dev/docs/use-cases/multi-tenant-saas
