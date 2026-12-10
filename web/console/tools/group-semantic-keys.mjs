// Reproducible screen/flow inventory for catalog entries outside the semantic
// risk union. Like the risk inventory it is derived on demand and not
// committed; `--out <file>` writes it for a reviewer to read.
import fs from "node:fs"
import path from "node:path"
import { fileURLToPath } from "node:url"
import { readEnglish, semanticRiskInventory } from "./semantic-risk-keys.mjs"

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..")
const read = name => JSON.parse(fs.readFileSync(path.join(root, name), "utf8"))
const english = readEnglish()
const risk = new Set(semanticRiskInventory(english).union)
const sourceByKey = new Map()
for (const file of ["literal-inventory.json", "visible-inventory.json", "template-inventory.json"]) {
  for (const item of read(file)) if (!sourceByKey.has(item.id)) sourceByKey.set(item.id, item.file)
}
const namedSources = {
  botCall: "src/project-assistants/bot-call-words.ts",
  botExchange: "src/project-assistants/exchange-words.ts",
  botRoutineControls: "src/project-assistants/routine-words.ts",
  codegraphView: "src/codegraph/CodeGraphViewer.tsx",
  transparency: "src/pages/transparency/catalog.json",
  promo: "src/pages/plan/promo.ts",
  planSimulation: "src/pages/plan/billing.ts",
  builtinPersona: "src/builtin-display-source.json", builtinSkill: "src/builtin-display-source.json",
  admin: "src/cloud/admin/words.ts", playbook: "src/playbook-words.ts", ops: "src/pages/ops/words.ts",
  notifications: "src/pages/notifications.tsx", dispatchPolicy: "src/pages/settings/window/DispatchPolicyPane.tsx",
  transcript: "src/session/Transcript.tsx",
  bar: "src/bar/words.ts", legacy: "src/legacy/js/core/i18n.js", next: "src/next-strings.ts",
  projects: "src/pages/projects/project-list.ts", settings: "src/pages/settings/window/copy.ts",
  officialPlaybooks: "src/pages/playbook/official-playbook-words.ts",
  roleKind: "src/overlays/role-kind-words.ts",
  squad: "src/pages/Squad.tsx",
  documents: "src/pages/documents/documents-model.ts, src/pages/documents/fullscreen.ts and src/session/video-preview.ts",
  ui: "src/ui-language", work: "src/pages/work/words.ts",
  worktree: "src/pages/projects/pinned-worktree-copy.json",
  http: "internal/productcopy/http_refusals/en.json",
}
function groupFor(key) {
  const [domain, name] = key.split(".", 2)
  if (domain === "builtinPersona" || domain === "builtinSkill") return "Squad / builtin metadata"
  const file = sourceByKey.get(key)
  if (file) {
    const base = path.basename(file).replace(/\.(tsx?|jsx?)$/u, "")
    if (file.includes("/projects/") && /^project-files|ProjectFiles$/u.test(base)) return "Projects / files"
    if (file.includes("/work/") && base === "WorkV2") return "Work / Board"
    if (file.startsWith("src/pages/projects/")) {
      if (/Sync/u.test(base)) return "Projects / sync"
      if (/Unify|unify/u.test(base)) return "Projects / unify"
      if (/Setup|setup/u.test(base)) return "Projects / setup"
      return "Projects / other controls"
    }
    if (file.startsWith("src/pages/work/")) return "Work / other controls"
    if (file.startsWith("src/session/")) return /Interventions|Todos/u.test(base) ? `Session / ${base}` : "Session / other controls"
    if (file.startsWith("src/pages/settings/")) return "Settings / controls"
    if (file.startsWith("src/pages/squad/")) return "Squad / controls"
    if (file.startsWith("src/machine/")) return "Machine / dashboard"
    return `Console / ${base}`
  }
  const prefix = domain === "legacy" ? /^web([A-Z][a-z]+)/u.exec(name)?.[1] : /^[a-z]+/u.exec(name)?.[0]
  const allowed = {
    legacy: new Set(["Info", "Coord", "Schedule", "Plan", "Project", "Ledger", "Snippet", "Cloud", "Command", "Door", "Keys", "Start", "Fail", "Git", "Notice", "Settings", "Voice"]),
    next: new Set(["terminal", "cloud", "persona", "schedule", "archive", "end", "image", "restore", "send", "signed", "bg", "default", "projects", "links"]),
    work: new Set(["usage", "digest", "op", "document", "proposal", "todo"]),
  }
  return `${domain} / ${allowed[domain]?.has(prefix) ? prefix : "other"}`
}
const groups = new Map()
for (const key of Object.keys(english).sort()) {
  if (key === "lang" || key === "dir" || risk.has(key)) continue
  const name = groupFor(key)
  if (!groups.has(name)) groups.set(name, { name, keys: [], sources: new Set() })
  const group = groups.get(name)
  group.keys.push(key)
  group.sources.add(sourceByKey.get(key) || namedSources[key.split(".")[0]])
}
const result = {
  version: 1,
  englishContentKeys: Object.keys(english).length - 2,
  riskKeys: risk.size,
  nonRiskCount: [...groups.values()].reduce((n, group) => n + group.keys.length, 0),
  groups: [...groups.values()].sort((a, b) => a.name.localeCompare(b.name)).map(group => ({
    name: group.name, count: group.keys.length, sources: [...group.sources].sort(), keys: group.keys,
  })),
}
const out = process.argv.indexOf("--out")
if (out > 0) fs.writeFileSync(process.argv[out + 1], JSON.stringify(result, null, 2) + "\n")
console.log(JSON.stringify({ groups: result.groups.length, risk: result.riskKeys, nonRisk: result.nonRiskCount }))
