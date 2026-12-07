#!/usr/bin/env node
// Refresh only after reviewing changed sources and both language versions.
// The receipt is reviewed and refreshed once per release (docs/releasing.md).
// --pending lists what differs from the receipt, with the commits, card ids
// and copy keys behind each difference, and writes nothing.
import fs from "node:fs"
import { execFileSync } from "node:child_process"
import path from "node:path"
import { createHash } from "node:crypto"
import { fileURLToPath } from "node:url"
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
const catalogPath = path.join(root, "web/console/src/pages/transparency/catalog.json")
const catalog = JSON.parse(fs.readFileSync(catalogPath, "utf8"))
const pending = process.argv.includes("--pending")
const before = { sources: catalog.sourceChecks || {}, copy: catalog.copyChecks || {} }
const hash = value => createHash("sha256").update(value).digest("hex")
const reviewedCopy = words => Object.fromEntries(Object.keys(words).filter(key => (key.startsWith("transparency.") || key === "codegraphView.sessionInstructions")).sort().map(key => [key, words[key]]))
const git = (...args) => execFileSync("git", args, { cwd: root, encoding: "utf8", maxBuffer: 256 << 20, stdio: ["ignore", "pipe", "ignore"] }).trim()
const sources = new Set(catalog.cards.flatMap(card => card.sources.map(source => source.path)))
for (const file of [
  "internal/app/orchestrator/dispatchsvc/scheduled.go", "internal/adapters/taskdir/broker.go",
  "internal/app/start.go", "internal/app/squad_launch.go", "internal/adapters/squadfiles/launch.go",
  "internal/adapters/projects/launch.go", "internal/adapters/projects/claude_language.go",
  "internal/app/orchestrator/brokerstate/language.go", "internal/app/orchestrator/dispatchsvc/brief.go",
  "internal/app/orchestrator/dispatchsvc/child_guide.go", "internal/app/orchestrator/dispatchsvc/handoffs.go",
  "internal/app/orchestrator/dispatchsvc/handoff_pack.go", "internal/app/orchestrator/dispatchsvc/policy.go",
  "internal/app/orchestrator/dispatchsvc/policy_projection.go", "internal/app/orchestrator/dispatchsvc/dispatch-policy.md",
  "internal/app/orchestrator/beatsvc/notice.go", "internal/app/orchestrator/beatsvc/session_pause.go",
  "internal/app/orchestrator/dispatchsvc/assignments.go", "internal/app/orchestrator/dispatchsvc/assignment_effects.go",
  "internal/app/orchestrator/dispatchsvc/spawn.go", "internal/app/orchestrator/dispatchsvc/brief_delivery.go",
  "internal/app/orchestrator/dispatchsvc/settlement.go", "internal/app/orchestrator/dispatchsvc/compact.go", "internal/app/work_v2_todos.go",
  "internal/daemon/sessions/start.go", "internal/daemon/orchestratorhttp/coordinator.go",
  "internal/daemon/workv2/work_v2_brief.go", "internal/daemon/assembly_projects_ops.go",
  "internal/adapters/memory/memory.go", "internal/adapters/skillfile/skillfile.go",
  "internal/domain/snippet/default_playbook.go", "internal/config/config.go",
  "skills/clawdline/SKILL.md", "skills/clawdline/guide.md", "skills/clawdline/guide.zh-TW.md",
  "skills/sections.go", "skills/skills.go", "cmd/clawdline/session.go",
]) sources.add(file)
// A conservative superset of the Go guard's AST-discovered provider sinks.
function walk(dir) {
  for (const entry of fs.readdirSync(path.join(root, dir), { withFileTypes: true })) {
    const file = dir + "/" + entry.name
    if (entry.isDirectory()) walk(file)
    else if (file.endsWith(".go") && !file.endsWith("_test.go")) {
      const text = fs.readFileSync(path.join(root, file), "utf8")
      if (text.includes("developer_instructions") || text.includes("--append-system-prompt") || text.includes("injectSteps") || text.includes("session/prompt") || /\bPreInvocationResponse\s*\(/.test(text)) sources.add(file)
    }
  }
}
walk("internal"); walk("cmd")
const missing = [...sources].filter(file => !fs.existsSync(path.join(root, file))).sort()
if (missing.length && !pending) { console.error(`A card cites a missing source; fix the card first:\n${missing.join("\n")}`); process.exit(1) }
catalog.sourceChecks = Object.fromEntries([...sources].filter(file => !missing.includes(file)).sort().map(file => [file, hash(fs.readFileSync(path.join(root, file)))]))
catalog.copyChecks = {}
for (const lang of ["en", "zh-Hant"]) {
  const words = JSON.parse(fs.readFileSync(path.join(root, `web/console/public/catalogs/${lang}.json`), "utf8"))
  const reviewed = reviewedCopy(words)
  // Go encoding/json's HTML escaping, used by the repository guard.
  const encoded = JSON.stringify(reviewed).replace(/[<>&\u2028\u2029]/g, c => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"))
  catalog.copyChecks[lang] = hash(encoded)
}
if (pending) {
  // The review base is the commit the receipt was refreshed on, or else the
  // latest release tag; commits after it carry each change's own explanation.
  let base = catalog.reviewedCommit
  if (!base) try { base = git("describe", "--tags", "--abbrev=0", "--match", "v[0-9]*.[0-9]*.[0-9]*", "--exclude", "*-*", "HEAD") } catch {}
  const commits = file => {
    if (!base) return []
    try {
      return git("log", "--format=%h %s%x1f%(trailers:key=Transparency,valueonly,separator=%x20)", `${base}..HEAD`, "--", file).split("\n").filter(Boolean)
        .map(line => { const [subject, note] = line.split("\x1f"); return "    " + subject + (note ? `\n      Transparency: ${note}` : "") })
    } catch { return ["    (history since the review base is unavailable)"] }
  }
  const citing = file => catalog.cards.filter(card => card.sources.some(source => source.path === file)).map(card => card.id)
  const lines = [`Review base: ${base || "unknown (no reviewedCommit and no release tag)"}`]
  for (const file of missing) lines.push(`missing  ${file}  [cards: ${citing(file).join(", ")}]`)
  const report = (kind, file) => {
    const cards = citing(file)
    lines.push(`${kind.padEnd(8)} ${file}` + (cards.length ? `  [cards: ${cards.join(", ")}]` : ""), ...commits(file))
  }
  for (const [file, sum] of Object.entries(catalog.sourceChecks)) {
    if (!(file in before.sources)) report("added", file)
    else if (before.sources[file] !== sum) report("changed", file)
  }
  for (const file of Object.keys(before.sources)) if (!(file in catalog.sourceChecks)) report("removed", file)
  for (const [lang, sum] of Object.entries(catalog.copyChecks)) {
    if (before.copy[lang] === sum) continue
    const file = `web/console/public/catalogs/${lang}.json`
    let earlier = null
    if (base) try { earlier = reviewedCopy(JSON.parse(git("show", `${base}:${file}`))) } catch {}
    const now = reviewedCopy(JSON.parse(fs.readFileSync(path.join(root, file), "utf8")))
    const keys = earlier ? [...new Set([...Object.keys(earlier), ...Object.keys(now)])].filter(key => earlier[key] !== now[key]).sort() : []
    lines.push(`copy     ${lang}` + (earlier ? `: ${keys.length} key(s) changed since the review base` : ""), ...keys.map(key => `    ${key}`))
  }
  console.log(lines.length > 1 ? lines.join("\n") : "The transparency receipt matches this tree.")
  process.exit(0)
}
try { catalog.reviewedCommit = git("rev-parse", "HEAD") } catch { delete catalog.reviewedCommit }
fs.writeFileSync(catalogPath, JSON.stringify(catalog, null, 2) + "\n")
console.log(`Transparency review receipt: ${sources.size} sources and both languages. Review content before committing.`)
