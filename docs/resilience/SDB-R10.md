# SDB-R10: Text with a NUL passes Check and fails halfway through a run

- **Severity:** Medium. The README promises that every refusal comes before the first write. Here earlier revisions are already applied. In the backend it also poisons the run (BE-R03).
- **Status:** open, reproduced.
- **Regression test:** `TestStressNulPassesCheck`, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

`internal/physical/columns.go:188` checks an enum value's length and duplicates, not its bytes. `project.id` and `project.name` are not checked either.

## Reproduction

Enum value `a\u0000b`: check says ok, apply says `invalid message format (SQLSTATE 08P01)`.

    STRESS_KNOWN=1 go test -tags integration,stress -run '^TestStressNulPassesCheck$' -v -count=1 .

## Mitigation

Refuse U+0000 anywhere in the bundle in `jsonx.Decode` (Postgres text cannot hold it).

## Source

- https://www.postgresql.org/docs/current/datatype-json.html
