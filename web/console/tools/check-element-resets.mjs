import { readdir, readFile } from "node:fs/promises"
import path from "node:path"
import { fileURLToPath } from "node:url"
import postcss from "postcss"
import { weightedResets } from "./element-resets.mjs"

const source = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../src")
const pinned = JSON.parse(await readFile(path.join(source, "legacy/MANIFEST.json"), "utf8"))
const pinnedCSS = new Set(Object.keys(pinned.css).map((name) => path.join(source, "legacy", name)))
const css = []
async function collect(dir) {
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name)
    if (entry.isDirectory()) await collect(file)
    else if (entry.name.endsWith(".css")) css.push(file)
  }
}
await collect(source)
if (!css.length) throw new Error(`No CSS files found in ${source}`)

const violations = []
for (const file of css) {
  // The copied CSS is pinned by check-legacy-css.sh and cannot be rewritten here.
  if (pinnedCSS.has(file)) continue
  postcss.parse(await readFile(file, "utf8"), { from: file }).walkRules((rule) => {
    const hits = weightedResets(rule.selectors, rule.nodes.filter((node) => node.type === "decl"))
    if (hits.length) violations.push(`${path.relative(process.cwd(), file)}:${rule.source.start.line} ${hits.join(", ")}`)
  })
}
if (violations.length) {
  console.error("A reset of several block elements must stay at element specificity, or it removes the spacing a component sets.\n" +
    "Write the scope inside :where(), for example `:where(.surface) h3, :where(.surface) p { margin: 0 }`:\n" + violations.join("\n"))
  process.exitCode = 1
} else {
  console.log(`Checked ${css.length} CSS files: no block-element reset outweighs a component rule`)
}
