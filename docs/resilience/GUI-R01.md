# GUI-R01: Studio exports bundles with half an emoji, which never verify

- **Severity:** Low. It takes text cut in the middle of an emoji (a paste, a script), but a committed version cannot be edited, so every later bundle that includes it is refused.
- **Status:** fixed in scalars-gui (`wellFormed` in `packages/schema-studio/src/core/canonical.ts`). It is filed here because the test needs both sides.
- **Regression test:** `scripts/studio-contract.mjs`, the "lone surrogate" cases.

## Root cause (before the fix)

`JSON.stringify` writes a lone surrogate as `\ud83d`, and that text is hashed. Go's JSON decoder replaces it with U+FFFD, so the checksum differs. RFC 8785 allows only valid Unicode.

## Reproduction

Commit with the message `cut \ud83d`, export, `scalars-db check`: `checksum_mismatch`.

    node scripts/studio-contract.mjs <schema-studio> <node_modules with esbuild> <scalars-db binary>

## Mitigation

Studio replaces half characters with U+FFFD in the whole project when it exports and hashes, as Go's decoder does. Cleaning only new text would have left committed versions stuck. No such bundle ever verified, so no database holds an old checksum of one.

## Source

- https://www.rfc-editor.org/rfc/rfc8785
