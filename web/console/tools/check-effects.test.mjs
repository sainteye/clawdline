import assert from "node:assert/strict"
import { dirname, resolve } from "node:path"
import test from "node:test"
import { fileURLToPath } from "node:url"
import { loadTypeScript } from "../../../tools/check-web-code-shape.mjs"
import { effectProblems, effectsIn, exceptionProblems, parseEffectBaseline, tightenedBaseline } from "./check-effects.mjs"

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
    asyncEffects: [],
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
  assert.deepEqual(tightenedBaseline(now, baseline), ["web/a/Clock.tsx\t2\t1\t0"])
  const lower = parseEffectBaseline("web/a/Clock.tsx\t1\t0\n")
  assert.deepEqual(tightenedBaseline(now, lower), ["web/a/Clock.tsx\t1\t0\t0"], "a listed count is never raised")
  assert.deepEqual(tightenedBaseline(found("web/a/New.tsx", CLOCK), new Map()), ["web/a/New.tsx\t2\t0\t0"], "a new file starts at its effects, never at an interval or a read")
})

// A page that read its row by hand before 2026-11-29, and one that reached
// the read through a loader it defined.
const READ = `export function Row({id}) {
  const [row, setRow] = useState(null)
  useEffect(() => {
    const control = new AbortController()
    fetch("/v1/rows/" + id, {signal: control.signal}).then((r) => r.json()).then(setRow)
    return () => control.abort()
  }, [id])
  useEffect(() => { document.title = String(id) }, [id])
  return row
}`
const LOADER = `export function Rows() {
  const load = useCallback(async () => { setRows(await api.rows()) }, [])
  useEffect(() => { load() }, [load])
  useLayoutEffect(() => { measure() }, [])
  function measure() {}
}`

test("an effect that starts a read is counted, directly or through a loader of the same file", () => {
  assert.deepEqual(effectsIn(ts, "Row.tsx", READ).asyncEffects, ["3: useEffect starts asynchronous work"])
  assert.deepEqual(effectsIn(ts, "Rows.tsx", LOADER).asyncEffects, ["3: useEffect starts asynchronous work"])
  assert.deepEqual(effectsIn(ts, "Clock.tsx", CLOCK).asyncEffects, [], "a clock and an empty layout effect start no request")
})

test("a new file may not start a read in an effect, and a listed file may not add one", () => {
  const fresh = effectProblems(found("web/a/Row.tsx", READ), new Map())
  assert.equal(fresh.length, 1)
  assert.match(fresh[0], /1 effects start asynchronous work in a file the baseline does not list; an effect may not start a read/)
  const listed = effectProblems(found("web/a/Row.tsx", READ), parseEffectBaseline("web/a/Row.tsx\t2\t0\t0\n"))
  assert.match(listed.join("\n"), /1 effects start asynchronous work, baseline 0/)
  assert.deepEqual(effectProblems(found("web/a/Row.tsx", READ), parseEffectBaseline("web/a/Row.tsx\t2\t0\t1\n")), [])
})

test("--tighten records a row's asynchronous effects once and never raises them", () => {
  const before = parseEffectBaseline("web/a/Row.tsx\t2\t0\n")
  assert.deepEqual(effectProblems(found("web/a/Row.tsx", READ), before), [], "a row without the column allows any number")
  assert.deepEqual(tightenedBaseline(found("web/a/Row.tsx", READ), before), ["web/a/Row.tsx\t2\t0\t1"])
  assert.deepEqual(tightenedBaseline(found("web/a/Row.tsx", READ), parseEffectBaseline("web/a/Row.tsx\t2\t0\t0\n")), ["web/a/Row.tsx\t2\t0\t0"])
  assert.deepEqual(tightenedBaseline(found("web/a/New.tsx", READ), new Map()), ["web/a/New.tsx\t2\t0\t0"], "a new file is never recorded with a read")
})

// A save in an effect, as SignedInBlock had before useRead.
const SAVE = `export function Row({id}) {
  const [row, setRow] = useState(null)
  useEffect(() => { void save(id).then(setRow) }, [id])
  return row
}`
const marked = (text, line, marker) => {
  const lines = text.split("\n")
  const indent = lines[line - 1].match(/^\s*/)[0]
  lines.splice(line - 1, 0, indent + marker)
  return lines.join("\n")
}
const exceptions = (text) => exceptionProblems("web/a/Row.tsx", text, effectsIn(ts, "web/a/Row.tsx", text))

test("asynchronous work left in an effect or a setInterval names its exception on the line above", () => {
  const missing = exceptions(SAVE)
  assert.equal(missing.length, 1)
  assert.match(missing[0], /web\/a\/Row.tsx:3: an effect that starts asynchronous work has no exception/)
  assert.deepEqual(exceptions(marked(SAVE, 3, "// effect-exception(write): saving the row is the change this effect exists for")), [])
  assert.match(exceptions(CLOCK).join("\n"), /web\/a\/Row.tsx:5: a setInterval has no exception/)
  assert.deepEqual(exceptions(marked(CLOCK, 5, "// effect-exception(timer): a DOM clock that runs while hidden")), [])
})

test("an exception needs a known category and a reason, and one with nothing under it is stale", () => {
  assert.match(exceptions(marked(SAVE, 3, "// effect-exception(later): we will fix it")).join("\n"), /unknown category "later"/)
  assert.match(exceptions(marked(SAVE, 3, "// effect-exception(write):")).join("\n"), /needs a reason/)
  const moved = marked(`export function Row() {\n  const r = useRead("row", read)\n  return r.data\n}`, 2, "// effect-exception(write): saving the row is the change")
  assert.match(exceptions(moved).join("\n"), /web\/a\/Row.tsx:2: an exception with no asynchronous effect or setInterval under it; delete it/)
})
