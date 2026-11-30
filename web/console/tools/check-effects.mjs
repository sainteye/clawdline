#!/usr/bin/env node
// web/console/tools/check-effects.mjs [--tighten | --list] — reads, polls, clocks and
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
// (`useEffect`, `useLayoutEffect`, `React.useEffect`, ...) it has, how many
// `setInterval` calls, and how many of its effects start asynchronous work (an
// await, a promise continuation, an AbortController or an async function,
// directly or through a function of the same file the effect calls). A listed
// file's counts may not grow. A file not listed may have effects (a new
// component may need to focus something) but no `setInterval` and no effect
// that starts asynchronous work: a clock is `useNow`, a read or poll `useRead`
// or `usePoll`, and a change is made by the event that causes it. On
// 2026-11-29, 249 effects in 135 files started asynchronous work; before then
// a new file could add any number of them.
// --tighten lowers counts, removes files that have none, and records files
// not yet listed at what they have; it never raises a listed count.
//
// Since 2026-11-30 every effect that starts asynchronous work and every
// setInterval also names why it is not a shared hook, on the line above it:
// `// effect-exception(<category>): <reason>` (EXCEPTION_CATEGORIES). One
// without it, with an unknown category or no reason, or an exception with
// nothing under it, is red. The counts above still only fall, so the
// exceptions can only go away. --list prints them all for review.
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

// Whether a function starts asynchronous work: an await, a promise
// continuation, an AbortController or an async function anywhere inside it.
function startsAsyncWork(ts, root) {
  let found = false
  const visit = (node) => {
    if (found) return
    if (ts.isAwaitExpression(node)) found = true
    else if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression) && ["then", "catch", "finally"].includes(node.expression.name.text)) found = true
    else if (ts.isNewExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === "AbortController") found = true
    else if (ts.isFunctionLike(node) && node.modifiers?.some((m) => m.kind === ts.SyntaxKind.AsyncKeyword)) found = true
    else ts.forEachChild(node, visit)
  }
  visit(root)
  return found
}

// Functions named in this file, so an effect that calls `load()` is judged by
// what load does. A hook wrapping a function (`useCallback(async () => …)`)
// counts as that function.
function namedFunctions(ts, sf) {
  const functions = new Map()
  const visit = (node) => {
    if (ts.isFunctionDeclaration(node) && node.name) functions.set(node.name.text, node)
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const init = node.initializer
      if (ts.isArrowFunction(init) || ts.isFunctionExpression(init)) functions.set(node.name.text, init)
      else if (ts.isCallExpression(init) && init.arguments[0] && ts.isFunctionLike(init.arguments[0])) functions.set(node.name.text, init.arguments[0])
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return functions
}

/**
 * The effect and interval calls in one source text, each as `line: what`, and
 * the effects among them that start asynchronous work — a read, a poll or a
 * request — directly or through a function of this file that they call.
 */
export function effectsIn(ts, fileName, text) {
  const kind = fileName.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  const sf = ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true, kind)
  const functions = namedFunctions(ts, sf)
  const effects = []
  const intervals = []
  const asyncEffects = []
  const callsAsyncFunction = (callback) => {
    let found = false
    const visit = (node) => {
      if (found) return
      if (ts.isCallExpression(node) && ts.isIdentifier(node.expression)) {
        const target = functions.get(node.expression.text)
        if (target && target !== callback && startsAsyncWork(ts, target)) found = true
      }
      if (!found) ts.forEachChild(node, visit)
    }
    visit(callback)
    return found
  }
  const visit = (node) => {
    if (ts.isCallExpression(node)) {
      const called = calledName(ts, node)
      const line = () => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1
      if (called && EFFECTS.has(called.name) && (called.owner === null || called.owner === "React")) {
        effects.push(`${line()}: ${called.name}`)
        const callback = node.arguments[0]
        if (callback && (startsAsyncWork(ts, callback) || callsAsyncFunction(callback))) asyncEffects.push(`${line()}: ${called.name} starts asynchronous work`)
      }
      if (called?.name === "setInterval" && (called.owner === null || TIMER_OWNERS.has(called.owner))) intervals.push(`${line()}: setInterval`)
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return { effects, intervals, asyncEffects }
}

/**
 * `path\teffects\tintervals\tasync` lines into path → { effects, intervals,
 * asyncEffects }. A row written before the async column existed allows any
 * number until --tighten records the count it has.
 */
export function parseEffectBaseline(text) {
  const baseline = new Map()
  for (const line of text.split("\n")) {
    if (!line.trim() || line.startsWith("#")) continue
    const [path, effects, intervals, asyncEffects] = line.split("\t")
    baseline.set(path, { effects: Number(effects), intervals: Number(intervals), asyncEffects: asyncEffects === undefined ? Infinity : Number(asyncEffects) })
  }
  return baseline
}

const READS = "an effect may not start a read, poll or request: a read is useRead or usePoll (web/console/src/reads/hooks.ts), and a change belongs in the event handler that causes it"
const HOOKS = "a read is useRead or usePoll, a loader on a pace useEvery, a clock useNow, a store useStore, a bus message useChannel (web/console/src/reads/hooks.ts)"

/** Problems comparing found (path → { effects, intervals } line lists) with the baseline. */
export function effectProblems(found, baseline) {
  const problems = []
  for (const [path, lines] of found) {
    const allowed = baseline.get(path)
    const asyncEffects = lines.asyncEffects ?? []
    if (!allowed) {
      if (lines.intervals.length) problems.push(`${path}: ${lines.intervals.length} setInterval in a file the baseline does not list; ${HOOKS}:\n    ${lines.intervals.join("\n    ")}`)
      if (asyncEffects.length) problems.push(`${path}: ${asyncEffects.length} effects start asynchronous work in a file the baseline does not list; ${READS}:\n    ${asyncEffects.join("\n    ")}`)
      continue
    }
    if (asyncEffects.length > allowed.asyncEffects) problems.push(`${path}: ${asyncEffects.length} effects start asynchronous work, baseline ${allowed.asyncEffects}; ${READS}:\n    ${asyncEffects.join("\n    ")}`)
    if (lines.effects.length > allowed.effects) problems.push(`${path}: ${lines.effects.length} effects, baseline ${allowed.effects}; ${HOOKS}:\n    ${lines.effects.join("\n    ")}`)
    if (lines.intervals.length > allowed.intervals) problems.push(`${path}: ${lines.intervals.length} setInterval, baseline ${allowed.intervals}; ${HOOKS}:\n    ${lines.intervals.join("\n    ")}`)
  }
  for (const [path, allowed] of baseline) {
    const now = found.get(path) ?? { effects: [], intervals: [], asyncEffects: [] }
    const asyncNow = (now.asyncEffects ?? []).length
    if (now.effects.length < allowed.effects || now.intervals.length < allowed.intervals || (Number.isFinite(allowed.asyncEffects) && asyncNow < allowed.asyncEffects)) {
      const reads = Number.isFinite(allowed.asyncEffects) ? `, and ${allowed.asyncEffects} asynchronous effects but ${asyncNow}` : ""
      problems.push(`${path}: baseline ${allowed.effects} effects and ${allowed.intervals} setInterval but ${now.effects.length} and ${now.intervals.length} found${reads}; lower it with --tighten`)
    }
  }
  return problems
}

/**
 * What may stay in an effect or a setInterval, named on the line above it:
 * `// effect-exception(<category>): <reason>`. A read is not among them.
 */
export const EXCEPTION_CATEGORIES = {
  write: "a write or other change the effect exists to make",
  stream: "a stream, subscription or listener",
  boot: "a one-time startup or registration side effect",
  "dynamic-import": "loading a module",
  "object-url": "owning an object URL",
  "hidden-poll": "a poll that must run while the page is hidden",
  "edited-state": "a read merged into state that writes or the person also change",
  "needs-hook": "a read whose timing useRead cannot express without changing requests",
  timer: "a timer inside a non-React module, class or shared clock",
  other: "anything else, said in the reason",
}
const EXCEPTION = /^\s*\/\/ effect-exception\(([^)]*)\):(.*)$/

/**
 * Each asynchronous effect and setInterval of one file, judged by the line
 * above it: an exception with a known category and a reason, or a problem.
 * An exception line with nothing under it is stale.
 */
export function exceptionProblems(path, text, lines) {
  const source = text.split("\n")
  const problems = []
  const covered = new Set()
  const check = (entry, what) => {
    const line = Number(entry.split(":")[0])
    covered.add(line - 1)
    const above = EXCEPTION.exec(source[line - 2] ?? "")
    if (!above) {
      problems.push(`${path}:${line}: ${what} has no exception; ${what.startsWith("a setInterval") ? HOOKS : READS}. If it is not a read, say why on the line above: // effect-exception(<${Object.keys(EXCEPTION_CATEGORIES).join("|")}>): <reason>`)
      return
    }
    const [, category, reason] = above
    if (!(category in EXCEPTION_CATEGORIES)) problems.push(`${path}:${line - 1}: unknown category "${category}"; use one of ${Object.keys(EXCEPTION_CATEGORIES).join(", ")}`)
    if (reason.trim().length < 12) problems.push(`${path}:${line - 1}: the exception needs a reason, in a sentence`)
  }
  for (const entry of lines.asyncEffects ?? []) check(entry, "an effect that starts asynchronous work")
  for (const entry of lines.intervals) check(entry, "a setInterval")
  source.forEach((text, index) => {
    if (EXCEPTION.test(text) && !covered.has(index + 1)) problems.push(`${path}:${index + 1}: an exception with no asynchronous effect or setInterval under it; delete it`)
  })
  return problems
}

/** Every exception in the console, for review: path, line, category, reason. */
export function exceptionList(path, text) {
  return text.split("\n").flatMap((line, index) => {
    const found = EXCEPTION.exec(line)
    return found ? [`${path}\t${index + 1}\t${found[1]}\t${found[2].trim()}`] : []
  })
}

/** The baseline --tighten writes: listed counts lowered, never raised; unlisted files recorded. */
export function tightenedBaseline(found, baseline) {
  const rows = []
  for (const [path, lines] of [...found].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) {
    const allowed = baseline.get(path)
    const effects = allowed ? Math.min(allowed.effects, lines.effects.length) : lines.effects.length
    const intervals = allowed ? Math.min(allowed.intervals, lines.intervals.length) : 0
    const asyncEffects = allowed ? Math.min(allowed.asyncEffects, (lines.asyncEffects ?? []).length) : 0
    if (effects || intervals || asyncEffects) rows.push(`${path}\t${effects}\t${intervals}\t${asyncEffects}`)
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
  const exceptions = []
  const listed = []
  for (const file of files) {
    const text = readFileSync(file.abs, "utf8")
    const lines = effectsIn(ts, file.path, text)
    if (lines.effects.length || lines.intervals.length) found.set(file.path, lines)
    exceptions.push(...exceptionProblems(file.path, text, lines))
    listed.push(...exceptionList(file.path, text))
  }
  if (process.argv.includes("--list")) {
    console.log(listed.join("\n"))
    return
  }
  const baseline = parseEffectBaseline(baselineText)
  if (process.argv.includes("--tighten")) {
    const header = baselineText.split("\n").filter((line) => line.startsWith("#"))
    writeFileSync(baselinePath, [...header, ...tightenedBaseline(found, baseline), ""].join("\n"))
    return
  }
  const problems = [...effectProblems(found, baseline), ...exceptions]
  if (problems.length) {
    console.error(problems.join("\n"))
    process.exit(1)
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main()
