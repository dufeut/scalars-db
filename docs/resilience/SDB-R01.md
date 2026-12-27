# SDB-R01: A 9-byte number costs 25 ms of CPU in Check

- **Severity:** High. Through the backend, any signed-in user can hold a core for as long as they like: cost grows with the number of such values and a body may be 32 MB. For the CLI alone it is low (you check your own bundle).
- **Status:** fixed. `jsonx.Decode` refuses numbers over 100 characters or with an exponent past 400, and runs before the schema validation. Unit test: `TestDecodeBounds`.
- **Regression test:** `TestStressHugeExponents`.

## Root cause (before the fix)

`internal/bundle/bundle.go:86`: the JSON Schema validator turns every number under an `integer` rule into a `big.Rat`. `1e1000000` becomes a million-digit integer. `rewrites[].at.path` accepts any number of them. The later int32 limit (`bundle.go` `integer`, `models/step.go` `asInt`) comes too late.

## Reproduction

Measured: 1 value 25 ms, 10 values 260 ms, 100 values (a 1.6 kB bundle) 2.6 s.

    go test -tags integration,stress -run '^TestStressHugeExponents$' -v -count=1 .

## Mitigation proposed

Before `sch.Validate`, walk the decoded value once and refuse any number whose text is longer than about 32 bytes or whose exponent is beyond +/-400 (no double can hold it). Go caps the exponent at 1e6 itself, which is not low enough.

## Source

- https://go.dev/issue/50699 (CVE-2022-23772, the same function)
