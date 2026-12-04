// The + beside a Project heading whose Project has no team charter: offered only
// when the Project has none, its machine can write one and the roster is not
// sorting; never beside an existing charter; and a click creates once.
import { test } from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"
import type { CharterSummary } from "./charter-api.ts"

if (typeof document === "undefined") Object.defineProperty(globalThis, "document", { configurable: true, value: { getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener: () => {}, createElement: () => ({ style: {}, setAttribute() {}, appendChild() {}, addEventListener() {} }), documentElement: { style: {}, setAttribute() {}, lang: "zh-Hant", dir: "ltr" }, body: { appendChild() {}, classList: { add() {}, remove() {}, toggle() {}, contains: () => false } } } })
const { outputFiles } = await build({ stdin: { contents: 'export {CharterCreate,CharterCreateButton,CharterRosterEntry,charterCreatable,createCharterOnce} from "./CharterRosterRow";export {activateCatalog} from "../catalog";export {CharterRefusal} from "./charter-api"', resolveDir: fileURLToPath(new URL(".", import.meta.url)), loader: "ts" }, bundle: true, platform: "node", format: "cjs", packages: "external", write: false, jsx: "automatic", loader: { ".css": "empty" } })
const compiled: { exports: Record<string, any> } = { exports: {} }
new Function("require", "module", "exports", outputFiles[0].text)(createRequire(import.meta.url), compiled, compiled.exports)
const { CharterCreate, CharterCreateButton, CharterRosterEntry, charterCreatable, createCharterOnce, activateCatalog, CharterRefusal } = compiled.exports
const zh: Record<string, string> = JSON.parse(readFileSync(new URL("../../public/catalogs/zh-Hant.json", import.meta.url), "utf8"))
activateCatalog(zh, "zh-Hant")

const summary = (version: number): CharterSummary => ({ project: { machine_id: "studio", project_id: "p1" }, version, pending_proposals: 0, open_conflicts: 0, bots: 3, readers_current: 3, names: ["Lead", "Review", "Test"] })
const create = async () => {}

test("a Project without a charter on a writable machine offers the +, an icon with a label and no text", () => {
  assert.equal(charterCreatable(true, summary(0), create), true)
  const html = renderToStaticMarkup(React.createElement(CharterCreateButton, { summary: summary(0), busy: false, onSelect: () => {} }))
  assert.match(html, /aria-label="建立團隊章程"/)
  assert.match(html, /title="建立團隊章程"/)
  assert.match(html, /<svg/)
  assert.equal(html.replace(/<[^>]*>/g, ""), "")
  const busy = renderToStaticMarkup(React.createElement(CharterCreateButton, { summary: summary(0), busy: true, onSelect: () => {} }))
  assert.match(busy, /disabled=""/)
  assert.match(busy, new RegExp(`aria-label="${zh["teamCharter.creating"]}"`))
})

test("a Project with a charter shows its charter row and no +", () => {
  assert.equal(charterCreatable(true, summary(2), create), false)
  const html = renderToStaticMarkup(React.createElement(CharterRosterEntry, { shown: true, summary: summary(2), selected: false, onOpen: () => {}, dismiss: () => {} }))
  assert.match(html, /pa-charter-row/)
  assert.doesNotMatch(html, /pa-charter-create/)
})

test("sorting, a machine that cannot write, or an unread listing offers no +", () => {
  assert.equal(charterCreatable(false, summary(0), create), false)
  assert.equal(charterCreatable(true, summary(0), undefined), false)
  assert.equal(charterCreatable(true, undefined, create), false)
})

test("only a machine whose roster answered writable offers the + in the heading", () => {
  const heading = (writers?: Set<string>, version = 0) => renderToStaticMarkup(React.createElement(CharterCreate, { shown: true, summary: summary(version), onCreate: create, writers, dismiss: () => {} }))
  assert.match(heading(new Set(["studio"])), /class="pa-charter-create"/)
  assert.equal(heading(new Set(["notebook"])), "")
  assert.equal(heading(undefined), "")
  assert.equal(heading(new Set(["studio"]), 1), "")
})

test("a click creates the charter once, ignores a second click in flight, and shows a refusal", async () => {
  const calls: CharterSummary[] = [], shown: (boolean | string)[][] = []
  const pending: (() => void)[] = [], finish = () => { for (const resolve of pending) resolve() }
  const onCreate = (value: CharterSummary) => { calls.push(value); return new Promise<void>(resolve => { pending.push(resolve) }) }
  const inFlight = { current: false }, show = (busy: boolean, error: string, created?: boolean) => shown.push(created === undefined ? [busy, error] : [busy, error, created])
  const first = createCharterOnce(summary(0), onCreate, inFlight, show)
  const second = createCharterOnce(summary(0), onCreate, inFlight, show)
  finish(); await Promise.all([first, second])
  assert.equal(calls.length, 1)
  assert.deepEqual(calls[0].project, { machine_id: "studio", project_id: "p1" })
  assert.deepEqual(shown, [[true, ""], [false, "", true]])
  assert.equal(inFlight.current, false)

  shown.length = 0
  await createCharterOnce(summary(0), async () => { throw new CharterRefusal("version_conflict") }, inFlight, show)
  assert.deepEqual(shown, [[true, ""], [false, zh["teamCharter.conflict"]]])
  assert.equal(inFlight.current, false)
})
