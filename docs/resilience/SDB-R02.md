# SDB-R02: Nested value models stored as columns multiply without limit

- **Severity:** High. A bundle of about 8 kB exhausts memory. Same reach as SDB-R01.
- **Status:** fixed. A table is refused as soon as it passes 1600 columns or 1600 expanded values (`physical/build.go`, `checkSize`). The walk that places renames and backfills in nested jsonb values multiplied too; it stops at 100,000 places (`sqlplan/hint.go`). Unit tests: `TestValueExpansionLimited`, `TestNestedPlacesLimited`.
- **Regression test:** `TestStressValueModelExpansion`.

## Root cause (before the fix)

`internal/physical/columns.go:107`: `store: columns` expands a value model's fields in place. Two fields per level double the columns at each level; only cycles are refused.

## Reproduction

Measured: 16 levels 0.29 s; 18 levels 1.2 s and 114 MB; 20 levels 4.2 s and 441 MB of live heap. It doubles per level, so 24 levels need about 7 GB (extrapolated, not run).

    go test -tags integration,stress -run '^TestStressValueModelExpansion$' -v -count=1 .

## Mitigation proposed

Count columns while building and refuse a table past 1600, which is Postgres's own limit, so no usable bundle is lost.

## Source

- https://en.wikipedia.org/wiki/Billion_laughs_attack
- https://www.postgresql.org/docs/current/limits.html
