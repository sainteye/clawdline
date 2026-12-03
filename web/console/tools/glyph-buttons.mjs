// Finds buttons whose whole visible content is a symbol character ("×", "↑",
// "+", "⋯", "ⓘ"…). Such a character sits on its font's baseline, so it lands
// off centre wherever the font differs (on iOS it visibly did). Draw it with
// ui/ControlIcon.tsx, or controlIconHTML from ui/control-icon.ts in markup.
// A symbol beside words ("+ New") is text, not an icon, and is allowed.

/** Symbols and punctuation only: no letter, digit or CJK character. */
export const SYMBOL_ONLY = /^[\p{S}\p{P}\s]+$/u

function jsxButtons(ts, file, text) {
  const tsx = /\.(tsx|jsx|js|mjs)$/.test(file)
  const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, tsx ? ts.ScriptKind.TSX : ts.ScriptKind.TS)
  const found = []
  const isButton = (opening) => opening.tagName.getText(sf) === "button" || opening.attributes.properties.some((a) =>
    ts.isJsxAttribute(a) && a.name.getText(sf) === "role" && /["']button["']/.test(a.initializer?.getText(sf) ?? ""))
  const visit = (node) => {
    if (ts.isJsxElement(node) && isButton(node.openingElement)) {
      const leaves = []
      let opaque = false
      const literal = (e) => {
        if (!e) return
        if (ts.isStringLiteral(e) || ts.isNoSubstitutionTemplateLiteral(e)) leaves.push(e.text)
        else if (ts.isConditionalExpression(e)) { literal(e.whenTrue); literal(e.whenFalse) }
        else if (ts.isBinaryExpression(e) && ["&&", "||", "??"].includes(e.operatorToken.getText(sf))) {
          literal(e.right)
          if (e.operatorToken.getText(sf) !== "&&") literal(e.left)
        } else if (ts.isParenthesizedExpression(e)) literal(e.expression)
        else if (ts.isJsxElement(e) || ts.isJsxFragment(e)) children(e)
        else if (ts.isJsxSelfClosingElement(e)) leaves.push("<element>")
        else if (e.kind !== ts.SyntaxKind.NullKeyword && e.kind !== ts.SyntaxKind.FalseKeyword) opaque = true
      }
      const children = (element) => {
        for (const child of element.children) {
          if (ts.isJsxText(child)) { const t = child.text.trim(); if (t) leaves.push(t) }
          else if (ts.isJsxExpression(child)) literal(child.expression)
          else if (ts.isJsxElement(child)) {
            const tag = child.openingElement.tagName.getText(sf)
            if (tag === "svg" || tag === "img") leaves.push("<" + tag + ">")
            else children(child)
          } else if (ts.isJsxSelfClosingElement(child) || ts.isJsxFragment(child)) leaves.push("<element>")
        }
      }
      children(node)
      // Content decided at run time ({label}) cannot be judged here.
      const symbols = leaves.filter((leaf) => SYMBOL_ONLY.test(leaf))
      if (!opaque && symbols.length && symbols.length === leaves.length) {
        found.push({ line: sf.getLineAndCharacterOfPosition(node.getStart(sf)).line + 1, symbols })
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(sf)
  return found
}

function markupButtons(text) {
  const found = []
  for (const match of text.matchAll(/<button\b[^>]*>\s*([^<\s][^<]*?)\s*<\/button>/gu)) {
    const content = match[1]
    if (!content.includes("${") && !/['"]\s*\+/.test(content) && SYMBOL_ONLY.test(content)) {
      found.push({ line: text.slice(0, match.index).split("\n").length, symbols: [content] })
    }
  }
  return found
}

/** Every symbol-only button in one source file, JSX and HTML strings alike. */
export function glyphButtons(ts, file, text) {
  const seen = new Set()
  return [...jsxButtons(ts, file, text), ...markupButtons(text)].filter((hit) => {
    const key = hit.line + "\0" + hit.symbols.join("")
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
}
