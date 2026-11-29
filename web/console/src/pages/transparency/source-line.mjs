// Finds the line a transparency source names. A source names a file and,
// optionally, a symbol: a top-level Go declaration (`Name`, or `Type.Method`
// for a method), a top-level TypeScript/JavaScript declaration, or a Markdown
// heading's text. The catalog stores the symbol, never a line number: a line
// moved with every edit above it, and 799 of 1,963 commits in November 2026
// changed catalog.json for that reason alone. clawdline.com computes each link's
// line from the file at the revision it publishes, with this same function.
//
// Returns the 1-based line, 1 for a source without a symbol, or null when the
// symbol does not occur exactly once.

const escape = value => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")

function goLines(lines, symbol) {
  const hits = []
  const dot = symbol.indexOf(".")
  if (dot > 0) {
    const type = escape(symbol.slice(0, dot)), method = escape(symbol.slice(dot + 1))
    const re = new RegExp(`^func \\((?:\\w+ )?\\*?${type}(?:\\[[^\\]]*\\])?\\) ${method}[\\[(]`)
    lines.forEach((line, i) => { if (re.test(line)) hits.push(i + 1) })
    return hits
  }
  const name = escape(symbol)
  const top = new RegExp(`^(?:func ${name}[\\[(]|(?:type|var|const) ${name}\\b)`)
  const spec = new RegExp(`^\\t${name}\\b`)
  let block = false
  lines.forEach((line, i) => {
    if (block) {
      if (line === ")") block = false
      else if (spec.test(line)) hits.push(i + 1)
      return
    }
    if (/^(?:type|var|const) \($/.test(line)) block = true
    else if (top.test(line)) hits.push(i + 1)
  })
  return hits
}

function scriptLines(lines, symbol) {
  const re = new RegExp(`^(?:export )?(?:default )?(?:declare )?(?:async )?(?:function\\*?|const|let|var|class|interface|type|enum) ${escape(symbol)}\\b`)
  const hits = []
  lines.forEach((line, i) => { if (re.test(line)) hits.push(i + 1) })
  return hits
}

function markdownLines(lines, symbol) {
  const hits = []
  let fence = false
  lines.forEach((line, i) => {
    if (/^(```|~~~)/.test(line)) fence = !fence
    else if (!fence && /^#{1,6} /.test(line) && line.replace(/^#{1,6} /, "").trim() === symbol) hits.push(i + 1)
  })
  return hits
}

/** @param {string} path @param {string} text @param {string | undefined} symbol @returns {number | null} */
export function sourceLine(path, text, symbol) {
  if (!symbol) return 1
  const lines = text.split("\n")
  const hits = path.endsWith(".go") ? goLines(lines, symbol)
    : /\.(?:ts|tsx|mjs|cjs|js)$/.test(path) ? scriptLines(lines, symbol)
    : path.endsWith(".md") ? markdownLines(lines, symbol)
    : []
  return hits.length === 1 ? hits[0] : null
}
