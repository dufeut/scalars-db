# scalars-db

## Common rules in JSON, the rest in SQL

The owner's rule for the whole scalars family: **the JSON covers the rules that many apps need, and never becomes a
programming language.**

- Add a setting when several real apps need it, not because it could be useful. `backend-template` is the yardstick.
- A setting says what is true, with fixed words, names of fields and lists of values. No expressions, "or",
  calculations or loops.
- What doesn't fit stays ordinary SQL or code of the author's. Say so in the docs, and leave it alone in the tools.
- Refuse what isn't known, with a message that says where. Never ignore it without a word.

## Git flow

Always:

1. Start every change on a branch off `main` (`feat/...`, `fix/...`, `docs/...`).
2. Commit there; run the unit and integration tests (see `docs/HANDOFF.md`).
3. Merge into `main` locally, push `main`.
4. Delete the branch, locally and on the remote if it was pushed.

When the work is done, the only branch left is `main`.

## After a large task

1. Update `docs/HANDOFF.md` so the next session can pick up cold: what was done, current state, open gaps, next steps.
2. Commit it through the git flow above.
3. Tell the user to clear the context (`/clear`) and start the next session from `docs/HANDOFF.md`.
