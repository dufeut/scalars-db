# SDB-R11: Planning cost grows between n^2 and n^3 with the steps of a revision, and ignores the context

- **Severity:** Low. Real first commits have tens of models. It matters when a large schema is imported, and in the backend's 30 s inline plan, which could not stop it.
- **Status:** fixed for adds, by options 1 to 3 below. Steps that rename, change, remove or backfill still cost steps x tables, but less than before, and planning stops when the context ends.
- **Regression test:** `TestStressPlanManySteps`; `TestAddsTogetherMatchOneByOne` compares the resulting schemas.

## Root cause (before the fix)

Each step cloned the models file, built the physical schema twice (before and after) and compared every table, so the cost was steps x tables. Studio writes a step per model and per field. `Plan` never looked at `ctx`.

## Reproduction

    go test -tags stress -run '^TestStressPlanManySteps$' -v -count=1 .

## Options

1. **Do the same work once** (done): tables are looked up through a map, and a step's after schema is the next one's before.
2. **Check `ctx` between steps** (done).
3. **Plan runs of plain adds as one step** (done): `add_domain`, `add_model` and `add_field` without a backfill. Also better SQL: one `CREATE TABLE` with its columns, not an `ALTER TABLE` per field.
4. **Rebuild and compare only the tables a step touches** (not done): value models, copied enums and links make one step change other tables, and a missed one is wrong SQL. Only if a real project needs it.

| Planning alone, 2026-12-27 | Before | After |
| --- | --- | --- |
| 100 models x 10 fields, 1101 steps | 1.2 s | about 0.02 s |
| 800 models, a step each | 4.9 s | about 0.02 s |
| 100 models x 10 fields, each with a backfill | not measured | 1.5 s |

## Source

- https://cwe.mitre.org/data/definitions/407.html
