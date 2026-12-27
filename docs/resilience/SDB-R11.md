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
