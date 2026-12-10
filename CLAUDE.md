# scalars-db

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
