// A scoped reset such as `.surface h3, .surface p { margin: 0 }` carries its scope's class
// specificity. It then ties with, or beats, a component's own `.card h3 { margin: 0 0 8px }`
// and silently removes the spacing. A reset belongs at element specificity:
// `:where(.surface) h3, :where(.surface) p { margin: 0 }`.
const blocks = new Set(["h1", "h2", "h3", "h4", "h5", "h6", "p", "ul", "ol", "li", "dl", "dd", "figure", "blockquote", "pre"])
const spacing = /^(margin|padding)(-(top|bottom|left|right|block|inline)(-(start|end))?)?$/
const zero = /^(0(px|rem|em)?\s*)+$/

function withoutWhere(selector) {
  let out = "", depth = 0
  for (let i = 0; i < selector.length; i++) {
    if (!depth && selector.startsWith(":where(", i)) { depth = 1; i += 6; continue }
    if (depth) { if (selector[i] === "(") depth++; else if (selector[i] === ")") depth--; continue }
    out += selector[i]
  }
  return out
}

/** The selectors of one rule that reset a bare block element from above element specificity. */
export function weightedResets(selectors, declarations) {
  if (!declarations.some(({ prop, value }) => spacing.test(prop) && zero.test(value.trim()))) return []
  // `.surface :is(h3, p)` is the same reset written once.
  const spelled = selectors.flatMap((selector) => {
    const grouped = selector.trim().match(/^(.*?)(?::is|:where)\(([a-z0-9,\s]+)\)$/)
    return grouped ? grouped[2].split(",").map((element) => `${grouped[1]}${element.trim()}`) : [selector]
  })
  const bare = spelled.map((selector) => {
    const weighed = withoutWhere(selector).trim()
    const last = weighed.split(/[\s>+~]+/).pop()
    return { selector, element: blocks.has(last), weighted: /[.#\[]|(^|[^:]):[a-z]/.test(weighed) }
  }).filter((entry) => entry.element)
  // One element under one component is that component's own rule, not a reset of the surface.
  if (new Set(bare.map((entry) => withoutWhere(entry.selector).trim().split(/[\s>+~]+/).pop())).size < 2) return []
  return bare.filter((entry) => entry.weighted).map((entry) => entry.selector)
}
