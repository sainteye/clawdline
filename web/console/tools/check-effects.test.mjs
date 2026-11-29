import assert from "node:assert/strict"
import { dirname, resolve } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"
import { loadTypeScript } from "../../../tools/check-web-code-shape.mjs"
import { effectProblems, effectsIn, parseEffectBaseline, tightenedBaseline } from "./check-effects.mjs"

const ts = loadTypeScript(resolve(dirname(fileURLToPath(import.meta.url)), "..", ".."))

// BackgroundDuration's clock before 2026-11-29.
const CLOCK = `export function BackgroundDuration({live}) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!live) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [live])
  React.useLayoutEffect(() => {}, [])
  return now
}`

const found = (path, text) => new Map([[path, effectsIn(ts, path, text)]])

test("effects, however they are reached, and timers on the page are counted", () => {
  assert.deepEqual(effectsIn(ts, "Clock.tsx", CLOCK), {
    effects: ["3: useEffect", "8: useLayoutEffect"],
    intervals: ["5: setInterval"],
  })
})

test("a method of something else called setInterval or useEffect is not the page's", () => {
  const text = `scheduler.setInterval(tick, 5); store.useEffect(); const pace = { setInterval: (fn, ms) => setInterval(fn, ms) }`
  assert.deepEqual(effectsIn(ts, "store.ts", text).intervals, ["1: setInterval"])
  assert.deepEqual(effectsIn(ts, "store.ts", text).effects, [])
})

test("an effect put back into a listed file is red, and so is a new file's first setInterval", () => {
  const baseline = parseEffectBaseline("# header\nweb/a/Clock.tsx\t1\t0\n")
  const problems = effectProblems(found("web/a/Clock.tsx", CLOCK), baseline)
  assert.equal(problems.length, 2)
  assert.match(problems[0], /2 effects, baseline 1/)
  assert.match(problems[1], /1 setInterval, baseline 0/)
  const fresh = effectProblems(found("web/a/New.tsx", CLOCK), baseline)
  assert.equal(fresh.filter((p) => p.startsWith("web/a/New.tsx")).length, 1, "a new file may have effects but no interval")
  assert.match(fresh[0], /setInterval in a file the baseline does not list/)
})

test("a file that lost effects asks for --tighten, which lowers and never raises", () => {
  const baseline = parseEffectBaseline("web/a/Clock.tsx\t5\t1\nweb/a/Gone.tsx\t2\t0\n")
  const now = found("web/a/Clock.tsx", CLOCK)
  assert.match(effectProblems(now, baseline).join("\n"), /web\/a\/Gone.tsx: baseline 2 effects .* lower it with --tighten/)
  assert.match(effectProblems(now, baseline).join("\n"), /web\/a\/Clock.tsx: baseline 5 effects/)
  assert.deepEqual(tightenedBaseline(now, baseline), ["web/a/Clock.tsx\t2\t1"])
  const lower = parseEffectBaseline("web/a/Clock.tsx\t1\t0\n")
  assert.deepEqual(tightenedBaseline(now, lower), ["web/a/Clock.tsx\t1\t0"], "a listed count is never raised")
  assert.deepEqual(tightenedBaseline(found("web/a/New.tsx", CLOCK), new Map()), ["web/a/New.tsx\t2\t0"], "a new file starts at its effects, never at an interval")
})
