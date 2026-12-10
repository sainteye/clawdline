import assert from "node:assert/strict"
import { existsSync, readFileSync } from "node:fs"
import path from "node:path"
import test from "node:test"
import { activateCatalog, resetCatalogForTest } from "../../catalog.ts"
import type { Snippet } from "../../session/snippets-data.ts"
import type { ProjectPlace } from "../work/api.js"
import {
  findExistingOfficialPlaybook,
  nextOfficialImportKey,
  officialPersonaLabel,
  officialPlaybooks,
  resolveOfficialImportTarget,
} from "./official-playbooks.ts"

const catalog = (tag: "en" | "zh-Hant") =>
  JSON.parse(readFileSync(path.resolve(import.meta.dirname, `../../../public/catalogs/${tag}.json`), "utf8")) as Record<string, string>

const personaCatalogDir = path.resolve(import.meta.dirname, "../../../../../internal/domain/persona/catalog")
const utf8Bytes = (text: string) => new TextEncoder().encode(text).length
const hasCJK = (text: string) => /[\u4e00-\u9fff]/u.test(text)

test("officialPlaybooks resolves localized titles, summaries, bodies, and role names within wire limits", () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "document")
  Object.defineProperty(globalThis, "document", { configurable: true, value: { documentElement: { lang: "en", setAttribute() {} } } })
  try {
    for (const tag of ["en", "zh-Hant"] as const) {
      assert.equal(activateCatalog(catalog(tag), tag), tag)
      const list = officialPlaybooks()
      assert.deepEqual(list.map((item) => item.id), [
        "focused_single_card",
        "milestone_architecture_audit",
        "cross_surface_review",
        "zero_review",
        "board_drive",
      ])
      for (const item of list) {
        assert.ok(item.title.trim().length > 0, `${tag} ${item.id} title`)
        assert.ok(item.summary.trim().length > 0, `${tag} ${item.id} summary`)
        assert.ok(item.body.trim().length > 0, `${tag} ${item.id} body`)
        assert.ok(utf8Bytes(item.title) <= 200, `${tag} ${item.id} title exceeds 200 bytes: ${utf8Bytes(item.title)}`)
        assert.ok(utf8Bytes(item.body) <= 4000, `${tag} ${item.id} body exceeds 4000 bytes: ${utf8Bytes(item.body)}`)
        if (tag === "zh-Hant") {
          assert.ok(hasCJK(item.title), `zh-Hant ${item.id} title must be localized`)
          assert.ok(hasCJK(item.summary), `zh-Hant ${item.id} summary must be localized`)
          if (item.id !== "board_drive") assert.ok(hasCJK(item.body), `zh-Hant ${item.id} body must be localized`)
        }
        for (const roleID of item.personas) {
          assert.ok(existsSync(path.join(personaCatalogDir, `${roleID}.md`)), `missing official persona file for ${roleID}`)
          const label = officialPersonaLabel(roleID)
          assert.notEqual(label, roleID, `${tag} role label for ${roleID} should resolve from builtinPersona catalog`)
        }
      }
      const focused = list.find((item) => item.id === "focused_single_card")!
      assert.ok(focused.body.includes("--kind plan_review"), `${tag} focused_single_card must use --kind plan_review`)
      if (tag === "en") {
        assert.equal(officialPersonaLabel("refactor-engineer"), "Refactor Engineer")
        assert.equal(officialPersonaLabel("architecture-auditor"), "Architecture Auditor")
      } else {
        assert.equal(officialPersonaLabel("refactor-engineer"), "聚焦重構工程師")
        assert.equal(officialPersonaLabel("architecture-auditor"), "架構健檢師")
      }
    }
  } finally {
    resetCatalogForTest()
    if (previous) Object.defineProperty(globalThis, "document", previous)
    else Reflect.deleteProperty(globalThis, "document")
  }
})

test("resolveOfficialImportTarget handles local, Cloud empty places, and cross-machine project selection", () => {
  const placeA = { id: "a", path: "/repo/a", label: "A", icon: null, machine: "mac-a" } as unknown as ProjectPlace
  const placeB = { id: "b", path: "/repo/b", label: "B", icon: null, machine: "mac-b" } as unknown as ProjectPlace

  assert.deepEqual(
    resolveOfficialImportTarget({ isCloud: false, targetGlobal: true, currentPlace: null, targetPlace: null }),
    { ok: true, machine: "", projectPath: "", targetPlace: null },
  )
  assert.deepEqual(
    resolveOfficialImportTarget({ isCloud: true, targetGlobal: true, currentPlace: null, targetPlace: null }),
    { ok: false, reason: "machine_unavailable" },
  )
  assert.deepEqual(
    resolveOfficialImportTarget({ isCloud: true, targetGlobal: true, currentPlace: placeA, targetPlace: placeB }),
    { ok: true, machine: "mac-a", projectPath: "", targetPlace: placeA },
  )
  assert.deepEqual(
    resolveOfficialImportTarget({ isCloud: true, targetGlobal: false, currentPlace: placeA, targetPlace: placeB }),
    { ok: true, machine: "mac-b", projectPath: "/repo/b", targetPlace: placeB },
  )
  assert.deepEqual(
    resolveOfficialImportTarget({ isCloud: false, targetGlobal: false, currentPlace: null, targetPlace: null }),
    { ok: false, reason: "project_unavailable" },
  )
})

test("findExistingOfficialPlaybook matches builtin key or title within the chosen scope only", () => {
  const rows: Snippet[] = [
    { id: "1", title: "Zero-Based Review", body: "x", scope: "playbook", builtin: "zero_review", position: 100, created_at: 1, updated_at: 1 },
    { id: "2", title: "Focused", body: "y", scope: "playbook", project: "/repo/a", position: 200, created_at: 1, updated_at: 1 },
  ]
  assert.equal(findExistingOfficialPlaybook(rows, { id: "zero_review", title: "歸零審查" }, true, "")?.id, "1")
  assert.equal(findExistingOfficialPlaybook(rows, { id: "zero_review", title: "歸零審查" }, false, "/repo/a"), null)
  assert.equal(findExistingOfficialPlaybook(rows, { id: "focused_single_card", title: "Focused" }, false, "/repo/a")?.id, "2")
  assert.equal(findExistingOfficialPlaybook(rows, { id: "focused_single_card", title: "Focused" }, true, ""), null)
})

test("nextOfficialImportKey reuses the same key across identical retries and mints a fresh key on payload change", () => {
  let n = 0
  const mint = () => `key-${++n}`
  const first = nextOfficialImportKey(null, "sig-a", mint)
  assert.deepEqual(first, { signature: "sig-a", key: "key-1" })
  assert.deepEqual(nextOfficialImportKey(first, "sig-a", mint), { signature: "sig-a", key: "key-1" })
  assert.deepEqual(nextOfficialImportKey(first, "sig-b", mint), { signature: "sig-b", key: "key-2" })
})
