import assert from "node:assert/strict"
import { test } from "node:test"
import postcss from "postcss"
import { weightedResets } from "./element-resets.mjs"

const hits = (css) => {
  const found = []
  postcss.parse(css).walkRules((rule) => found.push(...weightedResets(rule.selectors, rule.nodes.filter((node) => node.type === "decl"))))
  return found
}

test("a reset of several block elements under a class is refused", () => {
  assert.deepEqual(hits(".surface h1,.surface h2,.surface p { margin:0; }"), [".surface h1", ".surface h2", ".surface p"])
  assert.deepEqual(hits(".surface h3, .surface p { margin: 0; color: red }"), [".surface h3", ".surface p"])
  assert.deepEqual(hits(".surface :is(h3, p) { margin-block: 0 }"), [".surface h3", ".surface p"])
  assert.deepEqual(hits("@media (max-width: 700px) { .surface ul, .surface ol { padding: 0 } }"), [".surface ul", ".surface ol"])
  assert.deepEqual(hits(".surface[data-open] h3, .surface > p { margin: 0px 0 }"), [".surface[data-open] h3", ".surface > p"])
})

test("element-specificity resets and a component's own rules pass", () => {
  assert.deepEqual(hits(":where(.surface) h1, :where(.surface) p { margin: 0 }"), [])
  assert.deepEqual(hits(":where(.surface) :is(h1, p) { margin: 0 }"), [])
  assert.deepEqual(hits("h1, h2, p { margin: 0 }"), [])
  assert.deepEqual(hits(".card h3 { margin: 0 }"), [])
  assert.deepEqual(hits(".card h3, .panel h3 { margin: 0 }"), [])
  assert.deepEqual(hits(".card h3, .card p { margin: 0 0 8px }"), [])
  assert.deepEqual(hits(".card h3, .card p { font-size: 14px }"), [])
  assert.deepEqual(hits(".card .title, .card .note { margin: 0 }"), [])
})
