import { escapeHTML as esc } from "./format-helpers.ts"
import { T } from "../legacy/js/core/i18n.js"
import { toast } from "./util.js"

const strings = T as Record<string, string>

interface ListItem {
  indent: number
  ordered: boolean
  marker: string
  text: string
}

export interface RichTextOptions {
  codeCopy?: boolean
}

/**
 * Enough Markdown to read an assistant answer, escaping every raw character
 * before emitting HTML so arbitrary terminal output never injects tags.
 */
export function richText(text: unknown, { codeCopy = true }: RichTextOptions = {}): string {
  if (!text) return ""
  const lines = String(text).replace(/\r\n?/g, "\n").split("\n")
  const out: string[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()

    if (trimmed.indexOf("```") === 0) {
      const body: string[] = []
      i += 1
      while (i < lines.length && lines[i].trim().indexOf("```") !== 0) { body.push(lines[i]); i += 1 }
      i += 1
      out.push(codeBlockHTML(body.join("\n"), { codeCopy }))
      continue
    }

    if (!trimmed) { i += 1; continue }

    if (isRule(trimmed)) { out.push("<hr>"); i += 1; continue }

    const head = heading(trimmed)
    if (head) {
      const tag = "h" + Math.min(6, head[0] + 2)
      out.push("<" + tag + ">" + inlineMd(head[1]) + "</" + tag + ">")
      i += 1
      continue
    }

    if (looksLikeTableRow(trimmed) && i + 1 < lines.length && isTableSeparator(lines[i + 1].trim())) {
      const rows: string[] = []
      while (i < lines.length && looksLikeTableRow(lines[i].trim())) { rows.push(lines[i].trim()); i += 1 }
      out.push(tableHTML(rows))
      continue
    }

    if (trimmed.charAt(0) === ">") {
      const quoted: string[] = []
      while (i < lines.length && lines[i].trim().charAt(0) === ">") {
        quoted.push(lines[i].trim().slice(1).trim())
        i += 1
      }
      out.push("<blockquote>" + inlineMd(quoted.join(" ")) + "</blockquote>")
      continue
    }

    if (listItem(line)) {
      const block: string[] = []
      while (i < lines.length) {
        if (listItem(lines[i]) || (block.length && lines[i].trim() && !isBlockStart(lines[i]))) {
          block.push(lines[i])
          i += 1
          continue
        }
        if (lines[i].trim()) break
        let next = i + 1
        while (next < lines.length && !lines[next].trim()) next += 1
        if (next >= lines.length || !listItem(lines[next])) break
        i = next
      }
      out.push(listHTML(block))
      continue
    }

    const paragraph = [trimmed]
    const breaks = [/ {2,}$/.test(line)]
    i += 1
    while (i < lines.length) {
      const next = lines[i].trim()
      if (!next || isBlockStart(lines[i])) break
      paragraph.push(next)
      breaks.push(/ {2,}$/.test(lines[i]))
      i += 1
    }
    const joined = paragraph.reduce((acc, piece, index) => {
      if (!index) return piece
      return acc + (breaks[index - 1] ? "\n" : " ") + piece
    }, "")
    out.push("<p>" + inlineMd(joined).replace(/\n/g, "<br>") + "</p>")
  }
  return out.join("")
}

/**
 * A fenced code block and its optional copy button carrying the unescaped
 * snippet in `data-code-copy` with newlines encoded as `&#10;`.
 */
export function codeBlockHTML(code: unknown, { codeCopy = true }: RichTextOptions = {}): string {
  const text = String(code == null ? "" : code)
  const block = '<pre class="code">' + esc(text) + "</pre>"
  if (!text || !codeCopy) return block
  return '<div class="codeblock">' + block +
    '<button type="button" class="codecopy" data-code-copy="' +
    esc(text).replace(/\n/g, "&#10;") + '" title="' + esc(strings.webCodeCopy) +
    '" aria-label="' + esc(strings.webCodeCopy) + '">' +
    '<svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">' +
    '<rect x="5.25" y="1.75" width="9" height="9" rx="2"></rect>' +
    '<rect x="1.75" y="5.25" width="9" height="9" rx="2"></rect></svg></button></div>'
}

/** Copy a code snippet to the clipboard and report success or failure via toast. */
export function copyCodeBlock(text: unknown): Promise<void> {
  if (typeof text !== "string" || !text) return Promise.resolve()
  if (!navigator.clipboard) { toast(strings.webCodeCopyFailed, true); return Promise.resolve() }
  return navigator.clipboard.writeText(text).then(() => {
    toast(strings.webCodeCopied)
  // refusal-ok: a clipboard write that fails is the browser refusing, not a wire refusal with a code to show.
  }).catch(() => { toast(strings.webCodeCopyFailed, true) })
}

function isBlockStart(line: string): boolean {
  const t = line.trim()
  return !t || t.indexOf("```") === 0 || t.charAt(0) === ">" || !!heading(t)
    || !!listItem(line) || isRule(t) || looksLikeTableRow(t)
}

function heading(line: string): [number, string] | null {
  const m = /^(#{1,6})\s+(.*)$/.exec(line)
  return m ? [m[1].length, m[2].trim()] : null
}

function listItem(line: string): ListItem | null {
  let m = /^(\s*)([-*+])\s+(.*)$/.exec(line)
  if (m) return { indent: m[1].length, ordered: false, marker: "", text: m[3] }
  m = /^(\s*)(\d{1,3})\.\s+(.*)$/.exec(line)
  if (m) return { indent: m[1].length, ordered: true, marker: m[2], text: m[3] }
  return null
}

function isRule(line: string): boolean {
  return /^(-{3,}|_{3,}|\*{3,})$/.test(line)
}

function looksLikeTableRow(line: string): boolean {
  return line.indexOf("|") >= 0 && (line.match(/\|/g) || []).length >= 2
}

function isTableSeparator(line: string): boolean {
  return looksLikeTableRow(line) && /^[|\-: ]+$/.test(line)
}

function tableCells(row: string): string[] {
  const parts = row.split("|")
  if (!parts[0].trim()) parts.shift()
  if (parts.length && !parts[parts.length - 1].trim()) parts.pop()
  return parts.map((c) => c.trim())
}

function tableHTML(rows: string[]): string {
  let separator = -1
  for (let r = 0; r < rows.length; r++) { if (isTableSeparator(rows[r])) { separator = r; break } }
  const align = separator >= 0 ? tableCells(rows[separator]).map((spec) => {
    const left = spec.charAt(0) === ":"
    const right = spec.charAt(spec.length - 1) === ":"
    return left && right ? "center" : right ? "right" : left ? "left" : ""
  }) : []

  const grid = rows.filter((row) => !isTableSeparator(row)).map(tableCells)
  if (!grid.length) return ""
  let columns = 0
  grid.forEach((row) => { columns = Math.max(columns, row.length) })
  if (!columns) return ""

  function cell(tag: string, value: string | undefined, c: number): string {
    const style = align[c] ? ' style="text-align:' + align[c] + '"' : ""
    return "<" + tag + style + ">" + inlineMd(value || "") + "</" + tag + ">"
  }
  let html = '<div class="tablewrap"><table>'
  let start = 0
  if (separator === 1) {
    html += "<thead><tr>"
    for (let c = 0; c < columns; c++) html += cell("th", grid[0][c], c)
    html += "</tr></thead>"
    start = 1
  }
  html += "<tbody>"
  for (let g = start; g < grid.length; g++) {
    html += "<tr>"
    for (let k = 0; k < columns; k++) html += cell("td", grid[g][k], k)
    html += "</tr>"
  }
  return html + "</tbody></table></div>"
}

function startAttribute(item: ListItem): string {
  if (!item.ordered) return ""
  const first = parseInt(item.marker, 10)
  return first === 1 || Number.isNaN(first) ? "" : ' start="' + first + '"'
}

function listHTML(block: string[]): string {
  const items: ListItem[] = []
  block.forEach((line) => {
    const item = listItem(line)
    if (item) { items.push(item); return }
    if (items.length) items[items.length - 1].text += " " + line.trim()
  })
  if (!items.length) return ""

  let html = ""
  const stack: Array<{ indent: number; tag: string }> = []
  items.forEach((item) => {
    while (stack.length && item.indent < stack[stack.length - 1].indent) {
      html += "</li></" + stack.pop()!.tag + ">"
    }
    const tag = item.ordered ? "ol" : "ul"
    if (stack.length && item.indent === stack[stack.length - 1].indent
      && stack[stack.length - 1].tag !== tag) {
      html += "</li></" + stack.pop()!.tag + ">"
    }
    if (!stack.length || item.indent > stack[stack.length - 1].indent) {
      html += "<" + tag + startAttribute(item) + ">"
      stack.push({ indent: item.indent, tag })
    } else {
      html += "</li>"
    }
    html += "<li>" + inlineMd(item.text)
  })
  while (stack.length) html += "</li></" + stack.pop()!.tag + ">"
  return html
}

/**
 * Inline Markdown: bold, italic, code spans, strikethrough, autolinks, written
 * links, local file references, and safe bare URLs.
 */
export function inlineMd(text: string): string {
  let s = esc(text)

  const spans: string[] = []
  s = s.replace(/`([^`]*)`/g, (_all: string, code: string) => {
    spans.push(code)
    return "<" + (spans.length - 1) + ">"
  })

  const tags: string[] = []
  function opening(html: string): string { tags.push(html); return "<t" + (tags.length - 1) + ">" }

  s = s
    .replace(/&lt;(https?:\/\/[^\s<]+?)&gt;|\[([^\]\n]+)\]\(([^)\s]+)\)|(\bhttps?:\/\/[^\s<\uFF0C\u3002\u3001\uFF1B\uFF1A\uFF01\uFF1F]+)/g,
      (all: string, autolink: string, label: string, href: string, bare: string) => {
        if (autolink) {
          return safeHref(autolink)
            ? opening('<a href="' + autolink + '" target="_blank" rel="noopener noreferrer">') + autolink + "</a>"
            : all
        }
        if (!bare) {
          return safeHref(href)
            ? opening('<a href="' + href + '" target="_blank" rel="noopener noreferrer">') + label + "</a>"
            : localFileHref(href)
              ? opening('<span class="local-ref" title="' + href + '">') + label + "</span>"
              : all
        }
        const closers = ")]}\uFF09\u300D\u300F\u300B\u3011\u3015"
        const openers = "([{\uFF08\u300C\u300E\u300A\u3010\u3014"
        const enders = ".,;:!?'\u201d\u2019&*_~\u2026"
        let url = bare
        let tail = ""
        const fullWidth = url.search(/[\uFF08\u300C\u300E\u300A\u3010\u3014]/)
        if (fullWidth > 0 && /^[\x00-\x7f]*$/.test(url.slice(0, fullWidth))) {
          tail = url.slice(fullWidth)
          url = url.slice(0, fullWidth)
        }
        while (url.length) {
          const last = url.charAt(url.length - 1)
          if (closers.indexOf(last) >= 0) {
            const open = openers.charAt(closers.indexOf(last))
            if (url.split(open).length >= url.split(last).length) break
          } else if (enders.indexOf(last) < 0) {
            break
          }
          if (/&quot;$/.test(url)) { tail = "&quot;" + tail; url = url.slice(0, -6); continue }
          if (/&#39;$/.test(url)) { tail = "&#39;" + tail; url = url.slice(0, -5); continue }
          if (last === ";" && /&[a-z]+;$/i.test(url)) break
          tail = last + tail
          url = url.slice(0, -1)
        }
        if (!safeHref(url)) return all
        return opening('<a href="' + url + '" target="_blank" rel="noopener noreferrer">') + url + "</a>" + tail
      })
    .replace(/\*\*([^\n]+?)\*\*/g, "<strong>$1</strong>")
    .replace(/~~([^\n]+?)~~/g, "<del>$1</del>")
    .replace(/(^|[\s(])\*([^*\n]*[^\s*\n])\*/g, "$1<em>$2</em>")
    .replace(/(^|[\s(])_([^_\n]*[^\s_\n])_/g, "$1<em>$2</em>")

  s = s.replace(/<t(\d+)>/g, (_all: string, n: string) => tags[Number(n)])
  return s.replace(/<(\d+)>/g, (_all: string, n: string) => "<code>" + spans[Number(n)] + "</code>")
}

function safeHref(href: string): boolean {
  return /^(https?:\/\/|mailto:)/i.test(href.replace(/&amp;/g, "&"))
}

function localFileHref(href: string): boolean {
  const value = href.replace(/&amp;/g, "&")
  return /^\/(Users|private|tmp|var|Volumes|Applications|Library|opt|usr|home)\//.test(value)
    || /^file:\/\/\//i.test(value)
}
