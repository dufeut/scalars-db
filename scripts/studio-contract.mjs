// Exports bundles with Studio's own code from hostile project contents and
// checks each with scalars-db: both sides must agree on the checksums.
//
//   node scripts/studio-contract.mjs <schema-studio dir> <esbuild module dir> <scalars-db binary>
//
// Nothing is written outside a temporary directory.
import { execFileSync } from "node:child_process"
import { mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { createRequire } from "node:module"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { pathToFileURL } from "node:url"

const [studio, esbuildDir, bin] = process.argv.slice(2)
const known = process.env.STRESS_KNOWN === "1"
const { buildSync } = createRequire(join(esbuildDir, "x.js"))("esbuild")
const dir = mkdtempSync(join(tmpdir(), "studio-contract-"))
let failed = 0
try {
  const entry = join(dir, "studio.mjs")
  buildSync({
    stdin: {
      contents: `export * from "./src/core/bundle"; export * from "./src/core/commands"; export * from "./src/core/project"
        export { webCryptoSha256 } from "./src/adapters/web-crypto-hash"`,
      resolveDir: studio, loader: "ts",
    },
    bundle: true, format: "esm", platform: "node", outfile: entry, logLevel: "error", tsconfigRaw: "{}",
    // The studio's workspace package, from the same checkout.
    alias: { "@workspace/scalars-loader": join(studio, "../scalars-loader/src/index.ts") },
  })
  const s = await import(pathToFileURL(entry).href)
  const types = new Set(["string", "int", "float", "enum", "email", "json"])

  async function bundle({ name = "P", message = "one", values = ["a", "b"], backfill = "x", field = "note" }) {
    let n = 0
    const env = { id: () => `id-${++n}`, now: () => new Date(Date.UTC(2026, 0, 1, 0, 0, ++n)).toISOString() }
    const chk = { scalarsVersion: "0.10.0", hasProblems: false }
    let p = s.createProject(name, env)
    const push = (make) => { p = s.pushStep(p, make(s.workingFile(p)), env) }
    push((f) => s.addDomain(f, "app"))
    push((f) => s.addModel(f, "app", "item"))
    push((f) => s.addField(f, "app", "item", "kind", { type: "enum", values }))
    p = s.commit(p, message, chk, env)
    push((f) => s.addField(f, "app", "item", field, "string", { backfill }))
    p = s.commit(p, "two", chk, env)
    return s.serializeBundle(await s.buildBundle(p, null, p.versions.at(-1).id, s.webCryptoSha256, types))
  }

  const cases = {
    "plain": {},
    "emoji and combining marks": { message: "é e\u0301 \u{1F600} 漢字", values: ["\u{1F600}", "e\u0301", "é"], backfill: "\u{10FFFF}" },
    "line separators and escapes": { message: "a\u2028b\u2029c\t\n\"\\/\u007f", backfill: "\u2028<&>" },
    "html": { message: "<script>&amp;</script>", values: ["<", ">", "&"] },
    "quotes in enum values": { values: ["it's", "a\"b", "back\\slash", "$1", "$$"] },
    "keys that mean something to js": { field: "constructor" },
    "a long message": { message: "x".repeat(100_000) },
    "empty message": { message: "" },
    "lone surrogate in the message": { message: "cut \ud83d", issue: "SDB-R11" },
    "lone surrogate in a value": { values: ["ok", "\udc00"], issue: "SDB-R11" },
    "NUL in a value": { values: ["ok", "a\u0000b"], refuse: true, issue: "SDB-R10" },
  }
  for (const [name, c] of Object.entries(cases)) {
    if (c.issue && !known) { console.log(`skip ${name}: known issue ${c.issue}`); continue }
    const file = join(dir, "b.json")
    let error = ""
    try {
      writeFileSync(file, await bundle(c))
      execFileSync(bin, ["check", file], { stdio: "pipe" })
    } catch (e) {
      error = String(e.stderr ?? e).trim()
    }
    const ok = c.refuse ? error.includes("invalid_bundle") : error === ""
    if (!ok) failed++
    console.log(`${ok ? "ok  " : "FAIL"} ${name}${error ? ": " + error.split("\n")[0].slice(0, 220) : ""}`)
  }
} finally {
  rmSync(dir, { recursive: true, force: true })
}
process.exit(failed ? 1 : 0)
