import assert from "node:assert/strict"
import { dirname, resolve } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"
import { loadTypeScript } from "../../../tools/check-web-code-shape.mjs"
import { parseBaseline, workaroundProblems, workaroundsIn } from "./check-timer-workarounds.mjs"

const ts = loadTypeScript(resolve(dirname(fileURLToPath(import.meta.url)), "..", ".."))

test("two frames before asking a listener that may not exist yet is found", () => {
  // The copilot's Snippet sheet request before 2026-11-29.
  const text = `export async function open() {
  await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
  document.dispatchEvent(new CustomEvent("ask"))
}`
  assert.deepEqual(workaroundsIn(ts, "open.ts", text), ["2: two animation frames"])
})

test("a zero or missing delay is found; a real delay, one frame and a setter named setTimeout are not", () => {
  const text = `const a = () => setTimeout(() => move(1), 0)
const b = () => setTimeout(flush)
const c = () => setTimeout(() => retry(), 250)
const d = () => requestAnimationFrame(() => paint())
const e = (setTimeout: (n: number) => void) => setTimeout(Number("3600"))`
  assert.deepEqual(workaroundsIn(ts, "timers.tsx", text), ["1: setTimeout without a delay", "2: setTimeout without a delay"])
})

test("a file may not exceed its baseline, and a shrunken count must be lowered", () => {
  const baseline = parseBaseline("# header\nweb/a.ts\t1\nweb/b.ts\t2\n")
  const found = new Map([["web/a.ts", ["3: two animation frames", "9: setTimeout without a delay"]], ["web/b.ts", ["1: two animation frames"]], ["web/new.ts", ["5: setTimeout without a delay"]]])
  const problems = workaroundProblems(found, baseline)
  assert.equal(problems.length, 3)
  assert.match(problems[0], /^web\/a\.ts: 2 timer workarounds, baseline 1/)
  assert.match(problems[1], /^web\/new\.ts: 1 timer workarounds, baseline 0/)
  assert.match(problems[2], /^web\/b\.ts: baseline 2 but 1 found/)
  assert.deepEqual(workaroundProblems(new Map([["web/a.ts", ["1: two animation frames"]]]), parseBaseline("web/a.ts\t1")), [])
})
