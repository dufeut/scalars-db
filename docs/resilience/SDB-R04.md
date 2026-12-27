# SDB-R04: Two bundles with one checksum can write different numbers

- **Severity:** Low. Studio cannot write such a number, so it takes a hand-made bundle. The checksum is documented as a chain check, not a signature.
- **Status:** fixed. `jsonx.Decode` refuses any number the checksum's rounding would change, decimals too. Unit test: `TestDecodeBounds`.
- **Regression test:** `TestStressChecksumCoversNumbers`.

## Root cause (before the fix)

`internal/bundle/checksum.go:51` hashes the RFC 8785 form, which rounds numbers to doubles. `run.go:392` binds the digits as written.

## Reproduction

Backfill `9007199254740993` and `9007199254740992`: same checksum, different SQL.

    go test -tags integration,stress -run '^TestStressChecksumCoversNumbers$' -v -count=1 .

## Mitigation proposed

In the walk added for SDB-R01, refuse integers beyond 2^53 (I-JSON's range).

## Source

- https://www.rfc-editor.org/rfc/rfc8785
