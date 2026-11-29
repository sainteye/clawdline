import { strict as assert } from "node:assert"
import { existsSync, readFileSync } from "node:fs"
import { test } from "node:test"
import { sourceLine } from "./source-line.mjs"

const repo = new URL("../../../../../", import.meta.url)
const catalog = JSON.parse(readFileSync(new URL("./catalog.json", import.meta.url), "utf8"))

test("every catalog source names its place by symbol, and each symbol occurs once", () => {
  for (const card of catalog.cards) {
    for (const source of card.sources) {
      assert.deepEqual(Object.keys(source).filter(key => key !== "path" && key !== "symbol"), [],
        `${card.id} ${source.path}: a source is {path, symbol?}; a line number moves with every edit above it`)
      const file = new URL(source.path, repo)
      assert.ok(existsSync(file), `${card.id} cites a missing source ${source.path}`)
      if (source.symbol === undefined) continue
      assert.notEqual(sourceLine(source.path, readFileSync(file, "utf8"), source.symbol), null,
        `${card.id}: ${source.path} has no single declaration or heading named ${source.symbol}`)
    }
  }
})

test("a source without a symbol is the whole file", () => {
  assert.equal(sourceLine("a.go", "package a\n", undefined), 1)
})

test("Go functions, methods and specs inside a block resolve; a struct field does not", () => {
  const text = [
    "package a",
    "",
    "type Store struct {",
    "\tLimit int",
    "}",
    "",
    "const (",
    "\tLimit = 3",
    "\tOther = 4",
    ")",
    "",
    "func (s *Store) Save(x int) {}",
    "func (List[T]) Len() int { return 0 }",
    "func Open[T any]() {}",
  ].join("\n")
  assert.equal(sourceLine("a.go", text, "Store"), 3)
  assert.equal(sourceLine("a.go", text, "Limit"), 8)
  assert.equal(sourceLine("a.go", text, "Store.Save"), 12)
  assert.equal(sourceLine("a.go", text, "List.Len"), 13)
  assert.equal(sourceLine("a.go", text, "Open"), 14)
  assert.equal(sourceLine("a.go", text, "Save"), null, "a method is named with its receiver")
})

test("script declarations and Markdown headings resolve; a missing or repeated name is null", () => {
  const script = "import x from 'y'\nexport async function load() {}\nconst words = {}\nexport type Words = {}\n"
  assert.equal(sourceLine("a.ts", script, "load"), 2)
  assert.equal(sourceLine("a.tsx", script, "words"), 3)
  assert.equal(sourceLine("a.ts", script, "missing"), null)
  const markdown = "# Guide\n\n## Steps\n\n```\n## Steps\n```\n"
  assert.equal(sourceLine("a.md", markdown, "Steps"), 3, "a heading inside a code fence is not a heading")
  assert.equal(sourceLine("a.md", "## Same\n## Same\n", "Same"), null)
  assert.equal(sourceLine("a.json", "{}", "key"), null, "only code and Markdown carry symbols")
})
