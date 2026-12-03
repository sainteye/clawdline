#!/usr/bin/env node
// node web/console/tools/check-glyph-buttons.mjs — no console button shows a
// bare symbol character as its icon; see glyph-buttons.mjs for why.
// Exit: 0 clean, 1 a violation, 2 could not check.
import { readdirSync, readFileSync } from "node:fs"
import { createRequire } from "node:module"
import path from "node:path"
import { fileURLToPath } from "node:url"
import { glyphButtons } from "./glyph-buttons.mjs"

const console_ = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
let ts
try { ts = createRequire(path.join(console_, "..", "package.json"))("typescript") }
catch (error) { console.error(`check-glyph-buttons: typescript is unavailable (${error.message}); run npm run deps in web/`); process.exit(2) }

const files = []
const walk = (dir) => {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name)
    if (entry.isDirectory()) { if (entry.name !== "node_modules") walk(file) }
    else if (/\.(tsx|ts|jsx|js|mjs)$/.test(entry.name) && !/\.(test|e2e|fixture)\.|\.d\.ts$/.test(entry.name)) files.push(file)
  }
}
walk(path.join(console_, "src"))
if (!files.length) { console.error("check-glyph-buttons: no source files found"); process.exit(2) }

const problems = []
for (const file of files) {
  for (const hit of glyphButtons(ts, file, readFileSync(file, "utf8"))) {
    problems.push(`${path.relative(path.join(console_, "..", ".."), file)}:${hit.line}: button shows ${hit.symbols.map((s) => JSON.stringify(s)).join(" / ")} as text`)
  }
}
if (problems.length) {
  console.error(problems.join("\n"))
  console.error(`check-glyph-buttons: ${problems.length} button(s) draw their icon with a text character, which sits off centre in other fonts. Use <ControlIcon name="…"/> (ui/ControlIcon.tsx) or controlIconHTML (ui/control-icon.ts).`)
  process.exit(1)
}
console.log(`check-glyph-buttons: ${files.length} files, no symbol-only buttons`)
