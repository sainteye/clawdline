#!/usr/bin/env node
// web/console/tools/check-raw-events.mjs [--tighten] — console parts talk
// through the typed message bus (web/console/src/bus), not raw DOM events.
//
// Until 2026-11-29 components that did not import each other dispatched
// `CustomEvent`s named "clawdline:*" and listened in their own effects: 39
// names, each detail cast by hand, three request shapes rewritten each time,
// and one race between a request and a receiver that had not mounted yet
// (commit 951118e42). Now a channel in `bus/channels.ts` names the message,
// `publish` / `request` / a mailbox send it, and `useChannel` / `subscribe`
// receive it. Outside the bus module a production file may not:
//
// - construct a `CustomEvent` at all;
// - construct an `Event` named "clawdline:*";
// - add, remove or dispatch a listener for a "clawdline:*" name.
//
// A name counts when it is a "clawdline:" string or template, a constant
// declared as one in any scanned file, or a bus channel's `.name`. What was
// not migrated when this guard was written is in web/raw-event-baseline.txt,
// and a file's count may not grow; --tighten lowers counts and removes files,
// never raises them.
//
// Production files under web/console/src and web/core/src only.
// Exit: 0 clean, 1 a violation, 2 could not check.
import { existsSync, readFileSync, writeFileSync } from "node:fs"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { loadTypeScript, scanWebFiles } from "../../../tools/check-web-code-shape.mjs"
import { parseBaseline } from "./check-timer-workarounds.mjs"

const here = dirname(fileURLToPath(import.meta.url))
const BUS_DIR = "web/console/src/bus/"
const PREFIX = "clawdline:"
const LISTENER_CALLS = new Set(["addEventListener", "removeEventListener"])

function sourceFile(ts, fileName, text) {
  const kind = fileName.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  return ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true, kind)
}

function literalText(ts, node) {
  if (!node) return null
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text
  if (ts.isTemplateExpression(node)) return node.head.text
  return null
}

/** Names of constants declared as a "clawdline:" string in one source text. */
export function channelConstantsIn(ts, fileName, text) {
  const names = new Set()
  const visit = (node) => {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && literalText(ts, node.initializer)?.startsWith(PREFIX)) names.add(node.name.text)
    ts.forEachChild(node, visit)
  }
  visit(sourceFile(ts, fileName, text))
  return names
}

/** Each raw event use in one source text, as `line: what`. `constants` are names known to hold a channel string. */
export function rawEventsIn(ts, fileName, text, constants = new Set()) {
  const sf = sourceFile(ts, fileName, text)
  const fromBus = new Set()
  for (const statement of sf.statements) {
    if (!ts.isImportDeclaration(statement) || !/(^|\/)bus\//.test(statement.moduleSpecifier.text)) continue
    const bindings = statement.importClause?.namedBindings
    if (bindings && ts.isNamedImports(bindings)) for (const el of bindings.elements) fromBus.add(el.name.text)
  }
  const local = channelConstantsIn(ts, fileName, text)
  const isChannelName = (node) => {
    if (!node) return false
    if (literalText(ts, node)?.startsWith(PREFIX)) return true
    if (ts.isIdentifier(node)) return local.has(node.text) || constants.has(node.text)
    return ts.isPropertyAccessExpression(node) && node.name.text === "name" && ts.isIdentifier(node.expression) && fromBus.has(node.expression.text)
  }
  const out = []
  const at = (node) => sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1
  const visit = (node) => {
    if (ts.isNewExpression(node) && ts.isIdentifier(node.expression)) {
      if (node.expression.text === "CustomEvent") out.push(`${at(node)}: new CustomEvent`)
      else if (node.expression.text === "Event" && isChannelName(node.arguments?.[0])) out.push(`${at(node)}: new Event on a clawdline: name`)
    }
    if (ts.isCallExpression(node)) {
      const callee = ts.isPropertyAccessExpression(node.expression) ? node.expression.name.text : ts.isIdentifier(node.expression) ? node.expression.text : ""
      if (LISTENER_CALLS.has(callee) && isChannelName(node.arguments[0])) out.push(`${at(node)}: ${callee} on a clawdline: name`)
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return out
}

/** Problems comparing found counts (path → lines) with the baseline (path → count). */
export function rawEventProblems(found, baseline) {
  const problems = []
  for (const [path, lines] of found) {
    const allowed = baseline.get(path) ?? 0
    if (lines.length > allowed) {
      problems.push(`${path}: ${lines.length} raw events, baseline ${allowed}. Use a channel in web/console/src/bus/channels.ts with publish/request/useChannel instead:\n    ${lines.join("\n    ")}`)
    }
  }
  for (const [path, allowed] of baseline) {
    const now = found.get(path)?.length ?? 0
    if (now < allowed) problems.push(`${path}: baseline ${allowed} but ${now} found; lower it with --tighten`)
  }
  return problems
}

function main() {
  const webDir = resolve(here, "..", "..")
  const baselinePath = join(webDir, "raw-event-baseline.txt")
  let ts, files, baselineText
  try {
    ts = loadTypeScript(webDir)
    files = scanWebFiles(webDir, ["console", "core"])
      .filter((file) => !file.path.startsWith(BUS_DIR))
      .map((file) => ({ ...file, text: readFileSync(file.abs, "utf8") }))
    baselineText = existsSync(baselinePath) ? readFileSync(baselinePath, "utf8") : ""
  } catch (error) {
    console.error(`check-raw-events: could not check: ${error.message}`)
    process.exit(2)
  }
  const constants = new Set()
  for (const file of files) for (const name of channelConstantsIn(ts, file.path, file.text)) constants.add(name)
  const found = new Map()
  for (const file of files) {
    const lines = rawEventsIn(ts, file.path, file.text, constants)
    if (lines.length) found.set(file.path, lines)
  }
  const baseline = parseBaseline(baselineText)
  if (process.argv.includes("--tighten")) {
    const header = baselineText.split("\n").filter((line) => line.startsWith("#"))
    const kept = [...baseline].filter(([path]) => found.has(path)).map(([path, allowed]) => `${path}\t${Math.min(allowed, found.get(path).length)}`)
    writeFileSync(baselinePath, [...header, ...kept, ""].join("\n"))
    return
  }
  const problems = rawEventProblems(found, baseline)
  if (problems.length) {
    console.error(problems.join("\n"))
    process.exit(1)
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main()
