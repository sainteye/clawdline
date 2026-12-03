import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { glyphButtons } from "./glyph-buttons.mjs"

const ts = createRequire(new URL("../../package.json", import.meta.url))("typescript")
const lines = (text, file = "x.tsx") => glyphButtons(ts, file, text).map((hit) => hit.line)

test("a button whose content is only a symbol is refused, in JSX and in markup", () => {
  assert.deepEqual(lines(`const a = <button aria-label="Close">×</button>`), [1])
  assert.deepEqual(lines(`const a = <button>{open ? "−" : "+"}</button>`), [1])
  assert.deepEqual(lines(`const a = <button><span aria-hidden="true">↑</span></button>`), [1])
  assert.deepEqual(lines(`const a = <div role="button">⋯</div>`), [1])
  assert.deepEqual(lines(`const s = '<button class="x" aria-label="' + t + '">×</button>'`, "x.js"), [1])
})

test("drawn icons, words beside a symbol and run-time labels pass", () => {
  assert.deepEqual(lines(`const a = <button><ControlIcon name="close"/></button>`), [])
  assert.deepEqual(lines(`const a = <button><svg viewBox="0 0 1 1"/></button>`), [])
  assert.deepEqual(lines(`const a = <button>+ New</button>`), [])
  assert.deepEqual(lines(`const a = <button>{label}</button>`), [])
  assert.deepEqual(lines(`const a = <button>新增 ＋</button>`), [])
  assert.deepEqual(lines(`const s = '<button>' + controlIconHTML("close") + '</button>'`, "x.js"), [])
})
