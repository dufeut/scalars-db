# SDB-R11: Planning cost grows between n^2 and n^3 with the steps of a revision, and ignores the context

- **Severity:** Low. Real first commits have tens of models. It matters when a large schema is imported, and in the backend's 30 s inline plan, which cannot stop it.
- **Status:** open, reproduced.
- **Regression test:** `TestStressPlanManySteps`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/sqlplan/plan.go:88` and `:102`: each step clones the models file and builds the physical schema twice. `Plan` and `Check` never look at `ctx`.

## Reproduction

Measured, one `add_model` step per model: 200 models 0.27 s, 400 models 1.2 s, 800 models 7.2 s.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressPlanManySteps$' -v -count=1 .

## Mitigation

Reuse the previous step's `after` schema as the next step's `before` (halves it), and check `ctx.Err()` between steps and revisions.

## Source

- https://cwe.mitre.org/data/definitions/407.html

## Options, measured 2026-12-27

Every step clones the models file, builds the whole physical schema twice
(before and after) and compares every table, so the cost is steps x tables.
Studio writes a step per model and per field.

| Case | Today | With 1 (prototype) |
| --- | --- | --- |
| 50 models x 10 fields, 551 steps | 0.33 s | 0.17 s |
| 100 models x 10 fields, 1101 steps | 1.2 s | 0.72 s |
| 800 models, a step each | 4.9 s | 2.0 s |
| 800 models in one `add_domain` | 0.07 s | |

1. **Do the same work once.** Look tables up through a map (`Schema.Table`
   scans a list; a third of the time), and use a step's after schema as the
   next one's before. About 20 lines, the SQL stays the same.
2. **Check `ctx` between steps**, so that a deadline or Ctrl-C ends planning.
3. **Plan runs of plain adds as one step** (`add_domain`, `add_model`,
   `add_field` without a backfill). Close to linear, and better SQL: one
   `CREATE TABLE` with its columns, not a table and an `ALTER TABLE` per
   field. But the SQL of existing bundles changes, and an error can no longer
   name its step without replanning.
4. **Rebuild and compare only the tables a step touches.** Linear for every
   kind of step, but value models, copied enums and links make one step change
   other tables; a missed one is wrong SQL.

Suggested: 1 and 2. Then 3, for the better SQL more than for the speed. 4 only
if a real project needs it.
