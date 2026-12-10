import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import path from "node:path"
import test from "node:test"
import { activateCatalog, resetCatalogForTest } from "../catalog.ts"
import { roleKindWord } from "./role-kind-words.ts"

const catalog = (tag: "en" | "zh-Hant") =>
  JSON.parse(readFileSync(path.resolve(import.meta.dirname, `../../public/catalogs/${tag}.json`), "utf8")) as Record<string, string>

test("roleKindWord resolves refactor from English and Traditional Chinese catalogs", () => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "document")
  Object.defineProperty(globalThis, "document", { configurable: true, value: { documentElement: { lang: "en", setAttribute() {} } } })
  try {
    assert.equal(activateCatalog(catalog("en"), "en"), "en")
    assert.equal(roleKindWord("refactor"), "Refactor")
    assert.equal(activateCatalog(catalog("zh-Hant"), "zh-Hant"), "zh-Hant")
    assert.equal(roleKindWord("refactor"), "重構")
  } finally {
    resetCatalogForTest()
    if (previous) Object.defineProperty(globalThis, "document", previous)
    else Reflect.deleteProperty(globalThis, "document")
  }
})
