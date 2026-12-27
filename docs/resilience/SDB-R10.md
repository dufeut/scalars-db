# SDB-R10: Text with a NUL passes Check and fails halfway through a run

- **Severity:** Medium. The README promises that every refusal comes before the first write. Here earlier revisions are already applied. In the backend it also poisons the run (BE-R03).
- **Status:** fixed. `jsonx.Decode` refuses U+0000 in any text or key. Unit test: `TestDecodeBounds`.
- **Regression test:** `TestStressNulPassesCheck`.

## Root cause (before the fix)

`internal/physical/columns.go:188` checks an enum value's length and duplicates, not its bytes. `project.id` and `project.name` are not checked either.

## Reproduction

Enum value `a\u0000b`: check says ok, apply says `invalid message format (SQLSTATE 08P01)`.

    go test -tags integration,stress -run '^TestStressNulPassesCheck$' -v -count=1 .

## Mitigation proposed

Refuse U+0000 anywhere in the bundle in `jsonx.Decode` (Postgres text cannot hold it).

## Source

- https://www.postgresql.org/docs/current/datatype-json.html
