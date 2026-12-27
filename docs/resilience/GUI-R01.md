# GUI-R01: Studio exports bundles with half an emoji, which never verify

- **Severity:** Low. It takes text cut in the middle of an emoji (a paste, a script), but a committed version cannot be edited, so every later bundle that includes it is refused.
- **Status:** open, reproduced through Studio's own code. The bug is in scalars-gui; it is filed here because the test needs both sides.
- **Regression test:** `scripts/studio-contract.mjs`, the "lone surrogate" cases, skipped until `STRESS_KNOWN=1` or the fix.

## Root cause

scalars-gui `packages/schema-studio/src/core/canonical.ts:14`: `JSON.stringify` writes a lone surrogate as `\ud83d`, and that text is hashed. Go's JSON decoder replaces it with U+FFFD, so the checksum differs. RFC 8785 allows only valid Unicode.

## Reproduction

Commit with the message `cut \ud83d`, export, `scalars-db check`: `checksum_mismatch`.

    STRESS_KNOWN=1 node scripts/studio-contract.mjs <schema-studio> <node_modules with esbuild> <scalars-db binary>

## Mitigation

In scalars-gui, clean text with `toWellFormed()` when a step or a message is made, and throw in `canonicalJson` when `isWellFormed()` is false. scalars-db could refuse such text as `invalid_bundle` instead of blaming the checksum.

## Source

- https://www.rfc-editor.org/rfc/rfc8785
