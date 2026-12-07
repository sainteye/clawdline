#!/usr/bin/env node
// tools/check-web-code-shape.mjs [--web <dir>] [--tighten] — the console's
// TypeScript keeps its layers and its functions reviewable.
//
// The same two ratchets as internal/config/codeshape_test.go applies to Go,
// for the same reason: work added one small increment at a time piles every
// new case into the nearest function, and reaches across a layer because that
// is the shortest path.
//
// Layers (docs/plan.md §3.1): `contract` holds generated types and imports
// nothing outside itself. `core` is shared with a future React Native app, so
// it imports only itself and `@clawdline/contract`: no React, no console code,
// no stylesheet or bundler query import, no `import.meta`. Its DOM-free `lib`
// is enforced separately by type-checking it with its own tsconfig. There were
// no violations when this guard was written, so there is no layer baseline.
//
// Functions: a function with more than MAX_STATEMENTS statements or
// MAX_BRANCHES branches (if, case, loops, `?:`) is measured from its outermost
// function, closures included, so a component's handlers count toward the
// component. Statements, not lines, are counted: JSX and literal tables are
// expressions. Those over a limit when the guard was written are in
// web/function-size-baseline.txt and may not grow; a shrunken or vanished one
// must be lowered or removed. --tighten rewrites the baseline but only removes
// entries and lowers numbers, so growth is a hand edit visible in review.
//
// Files: a production file over MAX_FILE_LINES lines is one every agent must
// read a large part of before changing it, and where parallel work collides.
// Those over it when this guard was written are in web/file-size-baseline.txt
// with a ceiling: the file may not grow past it, and a new file may not pass
// the limit. A shrink does not fail, because nearly every edit of a large file
// changes its length and a list that followed each one would be another
// hand-synced list. A listed file that is gone or now fits must leave the
// list; --tighten also lowers each ceiling to the current length.
// internal/config/codeshape_test.go applies the same rule to Go.
//
// Legacy imports: modern production files under web/console/src/ (outside
// web/console/src/legacy/) may not add new direct code imports into
// web/console/src/legacy/ (including legacy/js/ and all legacy/*-bridge.ts
// modules; static stylesheet/asset imports are excluded). Existing edges are
// recorded in web/legacy-imports-baseline.txt; removed edges must leave the
// list (--tighten only removes gone edges and never adds new ones).
//
// Production files only: *.test.*, *.e2e.* and generated files are skipped.
//
// Exit: 0 clean, 1 a violation, 2 could not check.
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs"
import { createRequire } from "node:module"
import { dirname, join, posix, relative, resolve, sep } from "node:path"
import { fileURLToPath } from "node:url"

export const MAX_STATEMENTS = 100
export const MAX_BRANCHES = 40
export const MAX_FILE_LINES = 1000

const here = dirname(fileURLToPath(import.meta.url))
const SOURCE = /\.(?:ts|tsx|mts|js|jsx|mjs)$/
const NOT_PRODUCTION = /\.(?:test|e2e)\.[cm]?[jt]sx?$|\.d\.ts$/
const SKIP_DIRS = new Set(["node_modules", "dist", "build", "testdata", "fixtures"])

export function loadTypeScript(webDir) {
  const require = createRequire(join(webDir, "package.json"))
  return require("typescript")
}

/** The workspace a web-relative path belongs to: contract, core, console. */
export function workspaceOf(webRelative) {
  return webRelative.split("/")[0]
}

/** Why one module specifier is not allowed from a file, or "". */
export function importProblem(fromWebRelative, specifier) {
  const ws = workspaceOf(fromWebRelative)
  if (ws !== "core" && ws !== "contract") return ""
  if (specifier.startsWith(".")) {
    const target = join(dirname(fromWebRelative), specifier).split(sep).join("/")
    if (target !== ws && !target.startsWith(ws + "/")) return `reaches outside ${ws}/ to ${target}`
    if (/\.(?:css|scss|svg|png)$|\?/.test(specifier)) return `imports a bundler asset (${specifier})`
    return ""
  }
  if (ws === "core" && (specifier === "@clawdline/contract" || specifier.startsWith("@clawdline/contract/"))) return ""
  return ws === "core"
    ? `imports ${specifier}; core imports only itself and @clawdline/contract`
    : `imports ${specifier}; contract imports nothing outside itself`
}

function isFunctionLike(ts, n) {
  return ts.isFunctionDeclaration(n) || ts.isFunctionExpression(n) || ts.isArrowFunction(n) ||
    ts.isMethodDeclaration(n) || ts.isConstructorDeclaration(n) || ts.isGetAccessorDeclaration(n) ||
    ts.isSetAccessorDeclaration(n)
}

function nameOf(ts, n) {
  if (n.name && (ts.isIdentifier(n.name) || ts.isStringLiteral(n.name) || ts.isPrivateIdentifier(n.name))) return n.name.text
  if (ts.isConstructorDeclaration(n)) return "constructor"
  return ""
}

/** A stable name for an outermost function: its own name, else the names it is assigned to. */
function functionKey(ts, fn) {
  const parts = []
  const own = nameOf(ts, fn)
  if (own) parts.push(own)
  for (let p = fn.parent; p && !ts.isSourceFile(p); p = p.parent) {
    if (ts.isClassDeclaration(p) || ts.isClassExpression(p)) parts.push(p.name ? p.name.text : "class")
    else if (ts.isVariableDeclaration(p) && ts.isIdentifier(p.name)) parts.push(p.name.text)
    else if ((ts.isPropertyAssignment(p) || ts.isPropertyDeclaration(p)) && p.name && ts.isIdentifier(p.name)) parts.push(p.name.text)
    else if (ts.isExportAssignment(p)) parts.push("default")
  }
  if (parts.length === 0) return "anonymous"
  return parts.reverse().filter((x, i, a) => i === 0 || x !== a[i - 1]).join(".")
}

/** Counts statements and branches inside a function, closures included. */
export function measureFunction(ts, fn) {
  let statements = 0
  let branches = 0
  const visit = (n) => {
    if (n.kind >= ts.SyntaxKind.FirstStatement && n.kind <= ts.SyntaxKind.LastStatement) statements++
    if (ts.isIfStatement(n) || ts.isCaseClause(n) || ts.isForStatement(n) || ts.isForInStatement(n) ||
      ts.isForOfStatement(n) || ts.isWhileStatement(n) || ts.isDoStatement(n) || ts.isConditionalExpression(n)) branches++
    ts.forEachChild(n, visit)
  }
  if (fn.body) ts.forEachChild(fn.body, visit)
  // A concise arrow body is one expression: it can still hold `?:` branches.
  if (fn.body && !ts.isBlock(fn.body)) visit(fn.body)
  return { statements, branches }
}

export function isGenerated(text) {
  return /^\/\/ Code generated .* DO NOT EDIT\./m.test(text.slice(0, 500))
}

const LEGACY_STATIC_ASSET = /\.(?:css|scss|less|svg|png|jpe?g|webp|gif|ico|woff2?|ttf|md|txt)$/i
const CODE_EXT = /\.[cm]?[jt]sx?$/i
// Matches Vite's default resolve.extensions order so disk resolution agrees with
// what Vite actually bundles when multiple index/file extensions coexist.
const VITE_RESOLVE_EXTS = [".mjs", ".js", ".mts", ".ts", ".jsx", ".tsx", ".json"]
const TS_ESM_EXT_MAP = {
  ".js": [".ts", ".tsx", ".mts"],
  ".jsx": [".tsx"],
  ".mjs": [".mts"],
  ".cjs": [".cts"],
}

function statKind(absPath) {
  try {
    const st = statSync(absPath)
    if (st.isFile()) return "file"
    if (st.isDirectory()) return "dir"
  } catch {}
  return ""
}

function isLegacyPath(target) {
  return target === "console/src/legacy" || target.startsWith("console/src/legacy/")
}

function normalizeSpecifierPath(fromWebRelative, rawPath) {
  const clean = rawPath.split(/[?#]/, 1)[0]
  if (clean.startsWith(".")) {
    return posix.normalize(posix.join(dirname(fromWebRelative).split(sep).join("/"), clean))
  }
  if (clean.startsWith("/src/")) {
    return posix.normalize("console" + clean)
  }
  return ""
}

function resolveLegacyOnDisk(webDir, target) {
  const kind = statKind(join(webDir, target))
  if (kind === "file") return target
  if (kind === "dir") {
    for (const ext of VITE_RESOLVE_EXTS) {
      const idx = target + "/index" + ext
      if (statKind(join(webDir, idx)) === "file") return idx
    }
  }
  // Extensionless or dot-named specifier (e.g. `foo` -> `foo.jsx` / `foo.json`).
  for (const ext of VITE_RESOLVE_EXTS) {
    if (statKind(join(webDir, target + ext)) === "file") return target + ext
  }
  // TS-ESM virtual extension mapping (e.g. `bridge.js` -> `bridge.ts`).
  const extMatch = CODE_EXT.exec(target)
  if (extMatch) {
    const stem = target.slice(0, -extMatch[0].length)
    for (const mapped of TS_ESM_EXT_MAP[extMatch[0].toLowerCase()] ?? []) {
      if (statKind(join(webDir, stem + mapped)) === "file") return stem + mapped
    }
  }
  return ""
}

/**
 * Returns the repo-relative target path (e.g. "web/console/src/legacy/...")
 * if a modern console production file directly imports a code/data module under
 * web/console/src/legacy/ (including legacy/index.*, legacy/js/, legacy/*-bridge.ts,
 * and JSON modules), else "". Static stylesheets/media assets are ignored after
 * resolving the real target on disk (so a directory like `named.json/index.ts`
 * cannot disguise itself behind an extension). Handles relative and Vite
 * root-relative `/src/...` paths and aligns extension/directory resolution with
 * Vite + TS-ESM rules.
 */
export function legacyImportTarget(fromWebRelative, specifier, webDir = null) {
  if (!fromWebRelative.startsWith("console/src/") || fromWebRelative.startsWith("console/src/legacy/")) return ""
  const raw = normalizeSpecifierPath(fromWebRelative, specifier)
  if (!raw || !isLegacyPath(raw)) return ""
  let resolved = ""
  if (webDir) {
    resolved = resolveLegacyOnDisk(webDir, raw)
  }
  let target = resolved
  if (!target) {
    if (raw === "console/src/legacy") {
      target = "console/src/legacy/index.js"
    } else if (LEGACY_STATIC_ASSET.test(raw)) {
      return ""
    } else if (CODE_EXT.test(raw) || /\.json$/i.test(raw)) {
      target = raw
    } else {
      target = raw + ".js"
    }
  }
  if (!isLegacyPath(target) || LEGACY_STATIC_ASSET.test(target)) return ""
  return "web/" + target
}

/**
 * Returns a repo-relative pattern label if a Vite `import.meta.glob(...)` or
 * dynamic template `import(\`...\`)` pattern from a modern console file can
 * target `web/console/src/legacy/`, else "".
 */
export function legacyDynamicPatternTarget(fromWebRelative, pattern) {
  if (!fromWebRelative.startsWith("console/src/") || fromWebRelative.startsWith("console/src/legacy/")) return ""
  if (!pattern || pattern.startsWith("!")) return ""
  const clean = pattern.split(/[?#]/, 1)[0]
  if (!clean.startsWith(".") && !clean.startsWith("/src/")) return ""
  // Split at the first glob metacharacter to check both static prefix and glob segments.
  const metaAt = clean.search(/[*?[{]/)
  const staticPrefix = metaAt >= 0 ? clean.slice(0, metaAt) : clean
  if (staticPrefix && staticPrefix !== "." && staticPrefix !== "./") {
    const normalized = normalizeSpecifierPath(fromWebRelative, staticPrefix.replace(/\/+$/, ""))
    if (normalized && isLegacyPath(normalized)) {
      if (LEGACY_STATIC_ASSET.test(clean)) return ""
      return "web/" + normalizeSpecifierPath(fromWebRelative, clean)
    }
  }
  // Catch broad globs anchored above or inside console/src/ that match legacy/ (e.g. `./**/legacy/**` or `../**`).
  const full = normalizeSpecifierPath(fromWebRelative, clean)
  if (full && !LEGACY_STATIC_ASSET.test(clean) && (isLegacyPath(full) || /(?:^|\/)legacy(?:\/|$)/.test(full))) {
    return "web/" + full
  }
  return ""
}

/**
 * Reads one source text. Returns the import problems, legacy/ import edges,
 * and every outermost function keyed by "path<TAB>name"; a repeated name gets
 * "#2", "#3".
 */
export function scanSource(ts, repoRelative, webRelative, text, webDir = null) {
  const kind = /\.tsx$|\.jsx$/.test(repoRelative) ? ts.ScriptKind.TSX : /\.m?js$/.test(repoRelative) ? ts.ScriptKind.JS : ts.ScriptKind.TS
  const sf = ts.createSourceFile(repoRelative, text, ts.ScriptTarget.Latest, true, kind)
  const imports = []
  const legacyImports = new Set()
  const functions = new Map()
  const seen = new Map()
  const where = (n) => `${repoRelative}:${sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1}`
  const checkSpecifier = (n, lit) => {
    if (!lit || !ts.isStringLiteralLike(lit)) return
    const why = importProblem(webRelative, lit.text)
    if (why) imports.push(`${where(n)} ${why}`)
    const legacyTarget = legacyImportTarget(webRelative, lit.text, webDir)
    if (legacyTarget) legacyImports.add(`${repoRelative}\t${legacyTarget}`)
  }
  const checkDynamicArg = (arg) => {
    if (!arg) return
    const unwrapped = unwrapExpr(ts, arg)
    if (!unwrapped) return
    if (ts.isStringLiteralLike(unwrapped)) {
      checkSpecifier(arg, unwrapped)
      return
    }
    if (ts.isTemplateExpression(unwrapped)) {
      const head = unwrapped.head.text
      const tail = unwrapped.templateSpans.map((s) => s.literal.text).join("*")
      const legacyTarget = legacyDynamicPatternTarget(webRelative, `${head}*${tail}`)
      if (legacyTarget) legacyImports.add(`${repoRelative}\t${legacyTarget}`)
    }
  }
  const checkGlobArg = (arg) => {
    if (!arg) return
    const unwrapped = unwrapExpr(ts, arg)
    if (!unwrapped) return
    if (ts.isStringLiteralLike(unwrapped)) {
      const legacyTarget = legacyDynamicPatternTarget(webRelative, unwrapped.text)
      if (legacyTarget) legacyImports.add(`${repoRelative}\t${legacyTarget}`)
    } else if (ts.isArrayLiteralExpression(unwrapped)) {
      for (const el of unwrapped.elements) checkGlobArg(el)
    }
  }
  const isImportMetaGlob = (expr) =>
    ts.isPropertyAccessExpression(expr) &&
    expr.name.text === "glob" &&
    ts.isMetaProperty(expr.expression) &&
    expr.expression.keywordToken === ts.SyntaxKind.ImportKeyword
  const ws = workspaceOf(webRelative)
  // inside is true below an outermost function: nested functions are counted
  // as part of it, and the walk continues only to read imports.
  const visit = (n, inside) => {
    if ((ts.isImportDeclaration(n) || ts.isExportDeclaration(n)) && n.moduleSpecifier) checkSpecifier(n, n.moduleSpecifier)
    else if (ts.isImportTypeNode(n) && ts.isLiteralTypeNode(n.argument)) checkSpecifier(n, n.argument.literal)
    else if (ts.isCallExpression(n) && (n.expression.kind === ts.SyntaxKind.ImportKeyword ||
      (ts.isIdentifier(n.expression) && n.expression.text === "require"))) checkDynamicArg(n.arguments[0])
    else if (ts.isCallExpression(n) && isImportMetaGlob(n.expression)) checkGlobArg(n.arguments[0])
    else if (ts.isMetaProperty(n) && n.keywordToken === ts.SyntaxKind.ImportKeyword && (ws === "core" || ws === "contract")) {
      imports.push(`${where(n)} uses import.meta, which is bundler and host specific`)
    }
    const outermost = !inside && isFunctionLike(ts, n) && n.body
    if (outermost) {
      let name = functionKey(ts, n)
      const count = (seen.get(name) || 0) + 1
      seen.set(name, count)
      if (count > 1) name += "#" + count
      functions.set(`${repoRelative}\t${name}`, measureFunction(ts, n))
    }
    ts.forEachChild(n, (c) => visit(c, inside || Boolean(outermost)))
  }
  visit(sf, false)
  return { imports, legacyImports, functions }
}

function walk(dir, out) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.name.startsWith(".")) continue
    const path = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (!SKIP_DIRS.has(entry.name)) walk(path, out)
    } else if (SOURCE.test(entry.name) && !NOT_PRODUCTION.test(entry.name)) {
      out.push(path)
    }
  }
}

/** Production source files of the named workspaces, sorted: repository-relative `path`, absolute `abs`. */
export function scanWebFiles(webDir, workspaces = ["contract", "core", "console"]) {
  const repo = resolve(webDir, "..")
  const files = []
  for (const ws of workspaces) {
    const src = join(webDir, ws, "src")
    if (existsSync(src)) walk(src, files)
  }
  return files.sort().map((abs) => ({ abs, path: relative(repo, abs).split(sep).join("/") }))
}

export function scanWeb(ts, webDir) {
  const imports = []
  const legacyImports = new Set()
  const functions = new Map()
  const lines = new Map()
  let scanned = 0
  for (const { abs: path, path: repoRelative } of scanWebFiles(webDir)) {
    const text = readFileSync(path, "utf8")
    if (isGenerated(text)) continue
    scanned++
    lines.set(repoRelative, text.split("\n").length - 1)
    const r = scanSource(ts, repoRelative, relative(webDir, path).split(sep).join("/"), text, webDir)
    imports.push(...r.imports)
    for (const edge of r.legacyImports) legacyImports.add(edge)
    for (const [k, v] of r.functions) functions.set(k, v)
  }
  return { imports, legacyImports, functions, lines, scanned }
}

const over = (s) => s.statements > MAX_STATEMENTS || s.branches > MAX_BRANCHES

/** Compares measured functions with baseline lines; tightened only removes and lowers. */
export function functionProblems(found, baseline) {
  const problems = []
  const unfixed = []
  const tightened = []
  const listed = new Set()
  for (const line of baseline) {
    const f = line.split("\t")
    const st = Number(f[2])
    const br = Number(f[3])
    if (f.length !== 4 || !Number.isInteger(st) || !Number.isInteger(br)) {
      const msg = `a function baseline line is not path<TAB>name<TAB>statements<TAB>branches: ${line}`
      problems.push(msg); unfixed.push(msg)
      continue
    }
    const key = f[0] + "\t" + f[1]
    const at = `${f[0]} ${f[1]}`
    if (listed.has(key)) { problems.push(`listed twice in the function baseline: ${at}`); continue }
    listed.add(key)
    const now = found.get(key)
    if (!now) { problems.push(`the function baseline names a function that is gone, take its line out: ${at}`); continue }
    if (!over(now)) { problems.push(`${at} now fits the limits (${now.statements} statements, ${now.branches} branches), take its line out`); continue }
    if (now.statements > st || now.branches > br) {
      const msg = `${at} grew to ${now.statements} statements and ${now.branches} branches; its baseline is ${st} and ${br}. Split out the new case instead of adding it here`
      problems.push(msg); unfixed.push(msg)
    } else if (now.statements < st || now.branches < br) {
      problems.push(`${at} shrank to ${now.statements} statements and ${now.branches} branches; lower its baseline from ${st} and ${br} (--tighten)`)
    }
    tightened.push(`${f[0]}\t${f[1]}\t${Math.min(st, now.statements)}\t${Math.min(br, now.branches)}`)
  }
  const fresh = []
  for (const [key, s] of found) {
    if (over(s) && !listed.has(key)) {
      fresh.push(`${key.replace("\t", " ")} has ${s.statements} statements and ${s.branches} branches; the limits are ${MAX_STATEMENTS} and ${MAX_BRANCHES}. Split it into functions that can each be read on their own`)
    }
  }
  fresh.sort()
  return { problems: problems.concat(fresh), unfixed: unfixed.concat(fresh), tightened }
}

/** Compares production file lengths with their ceilings; tightened only removes and lowers. */
export function fileProblems(found, baseline) {
  const problems = []
  const unfixed = []
  const tightened = []
  const listed = new Set()
  for (const line of baseline) {
    const f = line.split("\t")
    const ceiling = Number(f[1])
    if (f.length !== 2 || !Number.isInteger(ceiling)) {
      const msg = `a file baseline line is not path<TAB>lines: ${line}`
      problems.push(msg); unfixed.push(msg)
      continue
    }
    if (listed.has(f[0])) { problems.push(`listed twice in the file baseline: ${f[0]}`); continue }
    listed.add(f[0])
    const now = found.get(f[0])
    if (now === undefined) { problems.push(`the file baseline names a file that is gone, take its line out: ${f[0]}`); continue }
    if (now <= MAX_FILE_LINES) { problems.push(`${f[0]} now has ${now} lines, within the limit of ${MAX_FILE_LINES}; take its line out of the file baseline`); continue }
    if (now > ceiling) {
      const msg = `${f[0]} grew to ${now} lines; its ceiling is ${ceiling}. Put the new code in a file of its own, named for what it owns, instead of adding it here`
      problems.push(msg); unfixed.push(msg)
    }
    tightened.push(`${f[0]}\t${Math.min(ceiling, now)}`)
  }
  const fresh = []
  for (const [path, n] of found) {
    if (n > MAX_FILE_LINES && !listed.has(path)) fresh.push(`${path} has ${n} lines; a file may have at most ${MAX_FILE_LINES}. Split it by what each part owns`)
  }
  fresh.sort()
  return { problems: problems.concat(fresh), unfixed: unfixed.concat(fresh), tightened }
}

/** Compares direct imports from modern console files into legacy/ against the baseline; tightened only removes gone edges. */
export function legacyImportProblems(found, baseline) {
  const problems = []
  const unfixed = []
  const tightened = []
  const listed = new Set()
  for (const line of baseline) {
    const f = line.split("\t")
    if (f.length !== 2 || !f[0] || !f[1]) {
      const msg = `a legacy import baseline line is not from<TAB>target: ${line}`
      problems.push(msg); unfixed.push(msg)
      continue
    }
    const key = f[0] + "\t" + f[1]
    if (listed.has(key)) { problems.push(`listed twice in the legacy import baseline: ${f[0]} -> ${f[1]}`); continue }
    listed.add(key)
    if (!found.has(key)) {
      problems.push(`the legacy import baseline names an edge that is gone, take its line out (--tighten): ${f[0]} -> ${f[1]}`)
      continue
    }
    tightened.push(key)
  }
  const fresh = []
  for (const key of found) {
    if (!listed.has(key)) {
      const [from, target] = key.split("\t")
      fresh.push(`${from} adds a new direct import of ${target}; promote the helper into web/console/src/lib/ or a typed feature module instead of expanding legacy/ coupling`)
    }
  }
  fresh.sort()
  return { problems: problems.concat(fresh), unfixed: unfixed.concat(fresh), tightened }
}

function unwrapExpr(ts, expr) {
  let cur = expr
  while (cur && (
    ts.isParenthesizedExpression(cur) ||
    ts.isAsExpression(cur) ||
    ts.isSatisfiesExpression(cur) ||
    ts.isTypeAssertionExpression(cur)
  )) {
    cur = cur.expression
  }
  return cur
}

function readPageMetaObject(ts, obj) {
  const meta = { id: null, drawer: undefined, requiresApiLevel: undefined, loadTarget: null, errors: [] }
  for (const prop of obj.properties) {
    if (!ts.isPropertyAssignment(prop)) continue
    const key = nameOf(ts, prop)
    const init = unwrapExpr(ts, prop.initializer)
    if (!init) continue
    if (key === "id") {
      if (ts.isStringLiteralLike(init)) meta.id = init.text
      else meta.errors.push("id must be a string literal")
    } else if (key === "drawer") {
      if (init.kind === ts.SyntaxKind.TrueKeyword || init.kind === ts.SyntaxKind.FalseKeyword) {
        meta.drawer = init.kind === ts.SyntaxKind.TrueKeyword
      } else if (!(ts.isIdentifier(init) && init.text === "undefined")) {
        meta.errors.push("drawer must be a boolean literal")
      }
    } else if (key === "requiresApiLevel") {
      if (ts.isNumericLiteral(init)) {
        meta.requiresApiLevel = Number(init.text)
      } else if (!(ts.isIdentifier(init) && init.text === "undefined")) {
        meta.errors.push("requiresApiLevel must be a numeric literal")
      }
    } else if (key === "load") {
      const findImport = (n) => {
        if (ts.isCallExpression(n) && n.expression.kind === ts.SyntaxKind.ImportKeyword && n.arguments[0]) {
          const arg = unwrapExpr(ts, n.arguments[0])
          if (arg && ts.isStringLiteralLike(arg)) {
            meta.loadTarget = arg.text
            return
          }
        }
        ts.forEachChild(n, findImport)
      }
      findImport(init)
    }
  }
  return meta
}

/**
 * Verifies web/console/src/pages/catalog.ts stays in exact sync with every
 * top-level `export const page` under web/console/src/pages/*.tsx.
 */
export function pageCatalogProblems(ts, webDir) {
  const pagesDir = join(webDir, "console", "src", "pages")
  const catalogPath = join(pagesDir, "catalog.ts")
  if (!existsSync(pagesDir) || !existsSync(catalogPath)) return []
  const problems = []
  const exported = new Map()
  for (const entry of readdirSync(pagesDir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    if (!entry.isFile() || !entry.name.endsWith(".tsx") || NOT_PRODUCTION.test(entry.name)) continue
    const abs = join(pagesDir, entry.name)
    const sf = ts.createSourceFile(entry.name, readFileSync(abs, "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
    for (const stmt of sf.statements) {
      if (!ts.isVariableStatement(stmt)) continue
      const isExport = stmt.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword)
      if (!isExport) continue
      for (const decl of stmt.declarationList.declarations) {
        if (!ts.isIdentifier(decl.name) || decl.name.text !== "page" || !decl.initializer) continue
        const init = unwrapExpr(ts, decl.initializer)
        if (!init || !ts.isObjectLiteralExpression(init)) {
          problems.push(`web/console/src/pages/${entry.name}: exported page must be an object literal`)
          continue
        }
        const meta = readPageMetaObject(ts, init)
        for (const err of meta.errors) problems.push(`web/console/src/pages/${entry.name}: ${err}`)
        if (!meta.id) { problems.push(`web/console/src/pages/${entry.name}: exported page has no string literal id`); continue }
        exported.set(meta.id, { file: entry.name, drawer: meta.drawer, requiresApiLevel: meta.requiresApiLevel })
      }
    }
  }
  const catalogText = readFileSync(catalogPath, "utf8")
  const catSf = ts.createSourceFile("catalog.ts", catalogText, ts.ScriptTarget.Latest, true, ts.ScriptKind.TS)
  const registered = new Map()
  const record = (meta, sourceLabel, requireLoad) => {
    for (const err of meta.errors) problems.push(`web/console/src/pages/catalog.ts: ${sourceLabel} ${meta.id ? `"${meta.id}" ` : ""}${err}`)
    if (!meta.id) { problems.push(`web/console/src/pages/catalog.ts: ${sourceLabel} entry has no string literal id`); return }
    if (requireLoad && !meta.loadTarget) {
      problems.push(`web/console/src/pages/catalog.ts: ${sourceLabel} entry "${meta.id}" must load its module with a string-literal import()`)
    }
    if (registered.has(meta.id)) { problems.push(`web/console/src/pages/catalog.ts: duplicate page id "${meta.id}"`); return }
    const expectedFile = meta.loadTarget ? meta.loadTarget.replace(/^\.\//, "").replace(/\.[jt]sx?$/, ".tsx") : null
    registered.set(meta.id, { file: expectedFile, drawer: meta.drawer, requiresApiLevel: meta.requiresApiLevel })
  }
  for (const stmt of catSf.statements) {
    if (!ts.isVariableStatement(stmt)) continue
    for (const decl of stmt.declarationList.declarations) {
      if (!ts.isIdentifier(decl.name) || !decl.initializer) continue
      const init = unwrapExpr(ts, decl.initializer)
      if (!init) continue
      if (decl.name.text === "LAZY_PAGE_DESCRIPTORS" && ts.isArrayLiteralExpression(init)) {
        for (const rawEl of init.elements) {
          const el = unwrapExpr(ts, rawEl)
          if (el && ts.isObjectLiteralExpression(el)) record(readPageMetaObject(ts, el), "LAZY_PAGE_DESCRIPTORS", true)
        }
      } else if (decl.name.text === "PAGE_MODULES" && ts.isObjectLiteralExpression(init)) {
        for (const prop of init.properties) {
          if (!ts.isPropertyAssignment(prop)) continue
          const propInit = unwrapExpr(ts, prop.initializer)
          if (propInit && ts.isObjectLiteralExpression(propInit)) {
            record(readPageMetaObject(ts, propInit), "PAGE_MODULES", false)
          }
        }
      }
    }
  }
  for (const [id, page] of exported) {
    const entry = registered.get(id)
    if (!entry) {
      problems.push(`web/console/src/pages/${page.file} exports page "${id}" which is missing from web/console/src/pages/catalog.ts`)
      continue
    }
    if (entry.file && entry.file !== page.file) {
      problems.push(`web/console/src/pages/catalog.ts loads "${id}" from ${entry.file}, but page "${id}" is exported by ${page.file}`)
    }
    if (entry.drawer !== page.drawer) {
      problems.push(`web/console/src/pages/catalog.ts has drawer=${entry.drawer} for "${id}", but ${page.file} exports drawer=${page.drawer}`)
    }
    if (entry.requiresApiLevel !== page.requiresApiLevel) {
      problems.push(`web/console/src/pages/catalog.ts has requiresApiLevel=${entry.requiresApiLevel} for "${id}", but ${page.file} exports requiresApiLevel=${page.requiresApiLevel}`)
    }
  }
  for (const [id] of registered) {
    if (!exported.has(id)) {
      problems.push(`web/console/src/pages/catalog.ts registers "${id}" which is not exported by any web/console/src/pages/*.tsx`)
    }
  }
  return problems
}

export function readBaseline(path) {
  const header = []
  const lines = []
  let inHeader = true
  for (const line of readFileSync(path, "utf8").split("\n")) {
    if (line.startsWith("#")) { if (inHeader) header.push(line); continue }
    inHeader = false
    if (line.trim()) lines.push(line)
  }
  return { header, lines }
}

function main() {
  const args = process.argv.slice(2)
  const webAt = args.indexOf("--web")
  const webDir = resolve(webAt >= 0 && args[webAt + 1] ? args[webAt + 1] : join(here, "..", "web"))
  const baselineFile = join(webDir, "function-size-baseline.txt")
  const fileBaselineFile = join(webDir, "file-size-baseline.txt")
  const legacyBaselineFile = join(webDir, "legacy-imports-baseline.txt")
  let ts
  try {
    ts = loadTypeScript(webDir)
  } catch (err) {
    console.error(`check-web-code-shape: cannot load typescript from ${webDir} (${err.message}); run: cd web && npm run deps`)
    return 2
  }
  const { imports, legacyImports, functions, lines: fileLines, scanned } = scanWeb(ts, webDir)
  if (scanned < 300 || functions.size < 2000) {
    console.error(`check-web-code-shape: read ${scanned} files and ${functions.size} functions; it is not reading the tree`)
    return 2
  }
  for (const file of [baselineFile, fileBaselineFile, legacyBaselineFile]) {
    if (!existsSync(file)) {
      console.error(`check-web-code-shape: ${file} is missing`)
      return 2
    }
  }
  const { header, lines } = readBaseline(baselineFile)
  const funcs = functionProblems(functions, lines)
  const fileBaseline = readBaseline(fileBaselineFile)
  const files = fileProblems(fileLines, fileBaseline.lines)
  const legacyBaseline = readBaseline(legacyBaselineFile)
  const legacy = legacyImportProblems(legacyImports, legacyBaseline.lines)
  const catalogProblems = pageCatalogProblems(ts, webDir)
  const tighten = args.includes("--tighten")
  if (tighten) {
    writeFileSync(baselineFile, header.join("\n") + "\n" + funcs.tightened.sort().join("\n") + "\n")
    writeFileSync(fileBaselineFile, fileBaseline.header.join("\n") + "\n" + files.tightened.sort().join("\n") + "\n")
    writeFileSync(legacyBaselineFile, legacyBaseline.header.join("\n") + "\n" + legacy.tightened.sort().join("\n") + "\n")
    console.log(`check-web-code-shape: rewrote ${relative(process.cwd(), baselineFile)} with ${funcs.tightened.length} functions, ${relative(process.cwd(), fileBaselineFile)} with ${files.tightened.length} files, and ${relative(process.cwd(), legacyBaselineFile)} with ${legacy.tightened.length} legacy edges`)
  }
  const all = imports
    .map((p) => "layer: " + p)
    .concat(
      catalogProblems.map((p) => "catalog: " + p),
      tighten
        ? funcs.unfixed.concat(files.unfixed, legacy.unfixed)
        : funcs.problems.concat(files.problems, legacy.problems),
    )
  for (const p of all) console.error(p)
  if (all.length) {
    console.error(`check-web-code-shape: ${all.length} problem(s); see the header of tools/check-web-code-shape.mjs`)
    return 1
  }
  console.log(`check-web-code-shape: ${scanned} files, ${functions.size} functions, ${lines.length} on the function baseline, ${fileBaseline.lines.length} on the file baseline, ${legacyBaseline.lines.length} on the legacy import baseline`)
  return 0
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = main()
}
