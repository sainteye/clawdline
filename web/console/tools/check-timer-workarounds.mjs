#!/usr/bin/env node
// web/console/tools/check-timer-workarounds.mjs [--tighten] — the console does
// not order its own work by waiting for the browser.
//
// Two frames of `requestAnimationFrame`, or a `setTimeout` with no delay, run
// a callback "later" without saying what it waits for. In this console that
// was most often a component that had not mounted its listener yet: the
// voice copilot waited two frames before asking a Session's sheet to open,
// which worked while the next frames happened to be enough. Say what is
// awaited instead: a request the receiver takes when it is ready, a
// synchronous render (`flushSync`), or an effect that runs after commit.
//
// Some uses do wait for the browser itself: a painted frame before a CSS
// transition or a navigation snapshot, or a revoked download URL after the
// click has been handled. Those that existed when this guard was written are
// in web/timer-workaround-baseline.txt, and a file's count may not grow;
// --tighten lowers counts and removes files, never raises them.
//
// Production files under web/console/src and web/core/src only.
// Exit: 0 clean, 1 a violation, 2 could not check.
import { existsSync, readFileSync, writeFileSync } from "node:fs"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { loadTypeScript, scanWebFiles } from "../../../tools/check-web-code-shape.mjs"

const here = dirname(fileURLToPath(import.meta.url))

function isCallTo(ts, node, name) {
  return ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === name
}

function containsCallTo(ts, node, name) {
  let found = false
  const visit = (n) => {
    if (found) return
    if (isCallTo(ts, n, name)) { found = true; return }
    ts.forEachChild(n, visit)
  }
  ts.forEachChild(node, visit)
  return found
}

function isZero(ts, node) {
  return ts.isNumericLiteral(node) && Number(node.text) === 0
}

// A state setter may be called `setTimeout` too (`Routines.tsx`); the timer's
// first argument is a function.
function isCallback(ts, node) {
  return !!node && (ts.isArrowFunction(node) || ts.isFunctionExpression(node) || ts.isIdentifier(node) || ts.isPropertyAccessExpression(node))
}

/** Each timer workaround in one source text, as `line: what`. */
export function workaroundsIn(ts, fileName, text) {
  const kind = fileName.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  const sf = ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true, kind)
  const out = []
  const visit = (node) => {
    if (isCallTo(ts, node, "requestAnimationFrame") && node.arguments[0] && containsCallTo(ts, node.arguments[0], "requestAnimationFrame")) {
      out.push(`${sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1}: two animation frames`)
      return
    }
    if (isCallTo(ts, node, "setTimeout") && isCallback(ts, node.arguments[0]) && (node.arguments.length < 2 || isZero(ts, node.arguments[1]))) {
      out.push(`${sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1}: setTimeout without a delay`)
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return out
}

/** Problems comparing found counts (path → lines) with the baseline (path → count). */
export function workaroundProblems(found, baseline) {
  const problems = []
  for (const [path, lines] of found) {
    const allowed = baseline.get(path) ?? 0
    if (lines.length > allowed) {
      problems.push(`${path}: ${lines.length} timer workarounds, baseline ${allowed}. Say what the callback waits for instead (see this guard's header):\n    ${lines.join("\n    ")}`)
    }
  }
  for (const [path, allowed] of baseline) {
    const now = found.get(path)?.length ?? 0
    if (now < allowed) problems.push(`${path}: baseline ${allowed} but ${now} found; lower it with --tighten`)
  }
  return problems
}

export function parseBaseline(text) {
  const baseline = new Map()
  for (const line of text.split("\n")) {
    if (!line.trim() || line.startsWith("#")) continue
    const [path, count] = line.split("\t")
    baseline.set(path, Number(count))
  }
  return baseline
}

function main() {
  const webDir = resolve(here, "..", "..")
  const baselinePath = join(webDir, "timer-workaround-baseline.txt")
  let ts, files, baselineText
  try {
    ts = loadTypeScript(webDir)
    files = scanWebFiles(webDir, ["console", "core"])
    baselineText = existsSync(baselinePath) ? readFileSync(baselinePath, "utf8") : ""
  } catch (error) {
    console.error(`check-timer-workarounds: could not check: ${error.message}`)
    process.exit(2)
  }
  const found = new Map()
  for (const file of files) {
    const lines = workaroundsIn(ts, file.path, readFileSync(file.abs, "utf8"))
    if (lines.length) found.set(file.path, lines)
  }
  const baseline = parseBaseline(baselineText)
  if (process.argv.includes("--tighten")) {
    const header = baselineText.split("\n").filter((line) => line.startsWith("#"))
    const kept = [...baseline].filter(([path]) => found.has(path)).map(([path, allowed]) => `${path}\t${Math.min(allowed, found.get(path).length)}`)
    writeFileSync(baselinePath, [...header, ...kept, ""].join("\n"))
    return
  }
  const problems = workaroundProblems(found, baseline)
  if (problems.length) {
    console.error(problems.join("\n"))
    process.exit(1)
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main()
