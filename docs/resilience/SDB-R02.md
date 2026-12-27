# SDB-R02: Nested value models stored as columns multiply without limit

- **Severity:** High. A bundle of about 8 kB exhausts memory. Same reach as SDB-R01.
- **Status:** open, reproduced.
- **Regression test:** `TestStressValueModelExpansion`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/physical/columns.go:107`: `store: columns` expands a value model's fields in place. Two fields per level double the columns at each level; only cycles are refused.

## Reproduction

Measured: 16 levels 0.29 s; 18 levels 1.2 s and 114 MB; 20 levels 4.2 s and 441 MB of live heap. It doubles per level, so 24 levels need about 7 GB (extrapolated, not run).

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressValueModelExpansion$' -v -count=1 .

## Mitigation

Count columns while building and refuse a table past 1600, which is Postgres's own limit, so no usable bundle is lost.

## Source

- https://en.wikipedia.org/wiki/Billion_laughs_attack
- https://www.postgresql.org/docs/current/limits.html
