# SDB-R03: A chain of copied fields costs n^3

- **Severity:** High. 77 kB kept a core busy for more than 75 s. Same reach as SDB-R01.
- **Status:** fixed. One `seen` map per walk, and at most 100 copies are followed (`models/resolve.go`). Unit test: `TestCopyChains`.
- **Regression test:** `TestStressCopyChain`.

## Root cause (before the fix)

`internal/models/resolve.go:136` and `:175`: each hop copies the whole `seen` map, and every field in the chain walks the rest of it, in `Resolve` and again in `IsNullable`.

## Reproduction

Measured: fields `f0: e.f1, f1: e.f2, ...`: 100 fields 77 ms, 400 fields 4.5 s, 1600 fields over 75 s.

    go test -tags integration,stress -run '^TestStressCopyChain$' -v -count=1 .

## Mitigation proposed

Pass one `seen` map down instead of copying it (each call owns its walk), and cache the result per field, or cap the chain at, say, 32 copies.

## Source

- https://cwe.mitre.org/data/definitions/407.html
