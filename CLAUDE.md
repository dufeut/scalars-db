# scalars-db

## Common rules in JSON, the rest in SQL

The owner's rule for the whole scalars family: **the JSON covers the rules that many apps need, and never becomes a
programming language.**

- Add a setting when several real apps need it, not because it could be useful. `backend-template` is the yardstick.
- A setting says what is true, with fixed words, names of fields and lists of values. No expressions, "or",
  calculations or loops.
- What doesn't fit stays ordinary SQL or code of the author's. Say so in the docs, and leave it alone in the tools.
- Refuse what isn't known, with a message that says where. Never ignore it without a word.

## Trying an idea: no app, no GUI

The owner's rule (2026-12-31), after a page was built for a test app that didn't need one:

- Try an idea in `Documents/trials/<name>`, never in this repo: a models file, a roles file, and a short script of checks against the API.
  Example: `trials/lending`, `design/` and `lib/rules.mjs`. Reuse its helpers; they start and remove a throwaway Postgres and PostgREST.
- Don't build a page or an app for it, unless the owner asks for one in those words. "Test it with a small app" means the design and its checks.
- `scalars-db` applies and checks a bundle on a database it is given. Don't add a command that starts a local database or API, makes test people or
  runs queries. If several real users ask for that, it is a small tool of its own that calls `scalars-db`.

## Git flow

Always:

1. Start every change on a branch off `main` (`feat/...`, `fix/...`, `docs/...`).
2. Commit there; run the tests the change needs (see `## Testing`, and `docs/HANDOFF.md` for how).
3. Merge into `main` locally, push `main`.
4. Delete the branch, locally and on the remote if it was pushed.

When the work is done, the only branch left is `main`.

## Testing

Always run the unit tests before merging; they need no database:

    go test ./...

Then, before merging to `main`, run integration tests to the scope of the change:

- Docs, comments or non-Go only: unit tests only.
- A behavior-preserving refactor: the integration tests of every affected package, not the
  whole suite, *only when* the golden SQL tests show no diff **and** nothing changes runtime
  behavior outside their coverage (shared execution paths, cross-package contracts). Scope the
  run to cover every affected package, e.g.:

      go test -tags=integration ./internal/sqlplan/...

- Generated SQL, the physical schema, planning, access, attack, drift, history or execution:
  the full integration suite.

Before any release or tag: the full integration suite, unconditionally, whatever the change
and whatever earlier runs showed.

The golden SQL tests establish that the generated SQL is the same, not that runtime behavior
is. A no-diff golden result is necessary but never sufficient on its own to skip the
integration tests a change would otherwise need.

## After a large task

1. Update `docs/HANDOFF.md` so the next session can pick up cold: what was done, current state, open gaps, next steps.
2. Commit it through the git flow above.
3. Tell the user to clear the context (`/clear`) and start the next session from `docs/HANDOFF.md`.
