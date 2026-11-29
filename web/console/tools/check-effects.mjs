#!/usr/bin/env node
// web/console/tools/check-effects.mjs [--tighten] — reads, polls, clocks and
// subscriptions go through the shared hooks, so the console's count of
// hand-written effects and timers only goes down.
//
// On 2026-11-29 the console had 883 `useEffect` and 159 `useLayoutEffect`
// calls and 84 `setInterval` calls. An effect that reads or polls has to
// abort, drop late answers, skip hidden pages and keep its dependency list
// right, and each new one was copied from whichever old one was nearest.
// `web/console/src/reads/hooks.ts` has `useRead`, `useEvery`, `useNow` and `useStore`;
// `usePoll` (`useFleet.ts`) and `useChannel` (`bus/use-channel.ts`) cover
// the rest. Effects remain right for focus, measuring, observers and
// third-party widgets, which is why this is a ratchet and not a ban.
//
// web/effect-baseline.txt holds, per production file, how many effect calls
// (`useEffect`, `useLayoutEffect`, `React.useEffect`, ...) and how many
// `setInterval` calls it has. A listed file's counts may not grow. A file not
// listed may have effects (a new component may need to focus something) but
// no `setInterval`: a clock is `useNow`, a poll `useRead` or `usePoll`.
// --tighten lowers counts, removes files that have none, and records files
// not yet listed at what they have; it never raises a listed count.
//
// Production files under web/console/src only.
// Exit: 0 clean, 1 a violation, 2 could not check.
import { existsSync, readFileSync, writeFileSync } from "node:fs"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { loadTypeScript, scanWebFiles } from "../../../tools/check-web-code-shape.mjs"

const here = dirname(fileURLToPath(import.meta.url))
const EFFECTS = new Set(["useEffect", "useLayoutEffect", "useInsertionEffect"])
const TIMER_OWNERS = new Set(["window", "globalThis", "self"])

function calledName(ts, node) {
  const callee = node.expression
  if (ts.isIdentifier(callee)) return { name: callee.text, owner: null }
  if (ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression)) {
    return { name: callee.name.text, owner: callee.expression.text }
  }
  return null
}

/** The effect and interval calls in one source text, each as `line: what`. */
export function effectsIn(ts, fileName, text) {
  const kind = fileName.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  const sf = ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true, kind)
  const effects = []
  const intervals = []
  const visit = (node) => {
    if (ts.isCallExpression(node)) {
      const called = calledName(ts, node)
      const line = () => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1
      if (called && EFFECTS.has(called.name) && (called.owner === null || called.owner === "React")) effects.push(`${line()}: ${called.name}`)
      if (called?.name === "setInterval" && (called.owner === null || TIMER_OWNERS.has(called.owner))) intervals.push(`${line()}: setInterval`)
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return { effects, intervals }
}

/** `path\teffects\tintervals` lines into path → { effects, intervals }. */
export function parseEffectBaseline(text) {
  const baseline = new Map()
  for (const line of text.split("\n")) {
    if (!line.trim() || line.startsWith("#")) continue
    const [path, effects, intervals] = line.split("\t")
    baseline.set(path, { effects: Number(effects), intervals: Number(intervals) })
  }
  return baseline
}

const HOOKS = "a read is useRead or usePoll, a loader on a pace useEvery, a clock useNow, a store useStore, a bus message useChannel (web/console/src/reads/hooks.ts)"

/** Problems comparing found (path → { effects, intervals } line lists) with the baseline. */
export function effectProblems(found, baseline) {
  const problems = []
  for (const [path, lines] of found) {
    const allowed = baseline.get(path)
    if (!allowed) {
      if (lines.intervals.length) problems.push(`${path}: ${lines.intervals.length} setInterval in a file the baseline does not list; ${HOOKS}:\n    ${lines.intervals.join("\n    ")}`)
      continue
    }
    if (lines.effects.length > allowed.effects) problems.push(`${path}: ${lines.effects.length} effects, baseline ${allowed.effects}; ${HOOKS}:\n    ${lines.effects.join("\n    ")}`)
    if (lines.intervals.length > allowed.intervals) problems.push(`${path}: ${lines.intervals.length} setInterval, baseline ${allowed.intervals}; ${HOOKS}:\n    ${lines.intervals.join("\n    ")}`)
  }
  for (const [path, allowed] of baseline) {
    const now = found.get(path) ?? { effects: [], intervals: [] }
    if (now.effects.length < allowed.effects || now.intervals.length < allowed.intervals) {
      problems.push(`${path}: baseline ${allowed.effects} effects and ${allowed.intervals} setInterval but ${now.effects.length} and ${now.intervals.length} found; lower it with --tighten`)
    }
  }
  return problems
}

/** The baseline --tighten writes: listed counts lowered, never raised; unlisted files recorded. */
export function tightenedBaseline(found, baseline) {
  const rows = []
  for (const [path, lines] of [...found].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) {
    const allowed = baseline.get(path)
    const effects = allowed ? Math.min(allowed.effects, lines.effects.length) : lines.effects.length
    const intervals = allowed ? Math.min(allowed.intervals, lines.intervals.length) : 0
    if (effects || intervals) rows.push(`${path}\t${effects}\t${intervals}`)
  }
  return rows
}

function main() {
  const webDir = resolve(here, "..", "..")
  const baselinePath = join(webDir, "effect-baseline.txt")
  let ts, files, baselineText
  try {
    ts = loadTypeScript(webDir)
    files = scanWebFiles(webDir, ["console"])
    baselineText = existsSync(baselinePath) ? readFileSync(baselinePath, "utf8") : ""
  } catch (error) {
    console.error(`check-effects: could not check: ${error.message}`)
    process.exit(2)
  }
  const found = new Map()
  for (const file of files) {
    const lines = effectsIn(ts, file.path, readFileSync(file.abs, "utf8"))
    if (lines.effects.length || lines.intervals.length) found.set(file.path, lines)
  }
  const baseline = parseEffectBaseline(baselineText)
  if (process.argv.includes("--tighten")) {
    const header = baselineText.split("\n").filter((line) => line.startsWith("#"))
    writeFileSync(baselinePath, [...header, ...tightenedBaseline(found, baseline), ""].join("\n"))
    return
  }
  const problems = effectProblems(found, baseline)
  if (problems.length) {
    console.error(problems.join("\n"))
    process.exit(1)
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main()
