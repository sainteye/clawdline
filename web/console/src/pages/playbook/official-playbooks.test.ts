import assert from "node:assert/strict"
import { existsSync, readFileSync } from "node:fs"
import path from "node:path"
import test from "node:test"
import { activateCatalog, resetCatalogForTest } from "../../catalog.ts"
import { officialPersonaLabel, officialPlaybooks } from "./official-playbooks.ts"

const catalog = (tag: "en" | "zh-Hant") =>
  JSON.parse(readFileSync(path.resolve(import.meta.dirname, `../../../public/catalogs/${tag}.json`), "utf8")) as Record<string, string>

const personaCatalogDir = path.resolve(import.meta.dirname, "../../../../../internal/domain/persona/catalog")
const utf8Bytes = (text: string) => new TextEncoder().encode(text).length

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
        for (const roleID of item.personas) {
          assert.ok(existsSync(path.join(personaCatalogDir, `${roleID}.md`)), `missing official persona file for ${roleID}`)
          const label = officialPersonaLabel(roleID)
          assert.notEqual(label, roleID, `${tag} role label for ${roleID} should resolve from builtinPersona catalog`)
        }
      }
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
