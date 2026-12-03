// Functions evaluated inside the page through Runtime.evaluate. Each is
// serialized with Function.prototype.toString, so it must be self-contained.

// The worker serializes this factory alongside the operations that use it.
export function pageLabels() {
  const clean = value => String(value ?? "").replace(/\s+/g, " ").trim()
  const normalize = value => clean(value).toLowerCase()
  const named = el => el.getAttribute("aria-label") || (el.getAttribute("aria-labelledby") || "").split(/\s+/)
    .map(id => document.getElementById(id)?.textContent || "").join(" ").trim()
  const caption = node => {
    const copy = node.cloneNode(true)
    for (const control of copy.querySelectorAll("input,select,textarea,button,[contenteditable],[hidden],[aria-hidden=true]")) control.remove()
    return copy.textContent
  }
  const label = el => clean(named(el) || Array.from(el.labels || [], caption).join(" ").trim() ||
    (el.tagName === "INPUT" && /^(button|submit|reset)$/.test(el.type) ? el.value : "") ||
    el.placeholder || el.innerText || el.title || el.alt || el.name)
  const visible = el => {
    const rect = el.getBoundingClientRect()
    const style = getComputedStyle(el)
    return rect.width > 0 && rect.height > 0 && style.visibility === "visible" && style.display !== "none" && !el.closest("[inert]")
  }
  const inScope = (el, scope) => {
    if (!scope) return true
    for (let parent = el.parentElement; parent; parent = parent.parentElement) {
      if (normalize(named(parent).slice(0, 120)) === normalize(scope)) return true
    }
    return false
  }
  const labelledFile = el => el.type === "file" && (named(el) || Array.from(el.labels || []).some(visible))
  const controls = "a[href],button,input,select,textarea,summary,[role=button],[role=link],[role=tab],[role=menuitem],[role=checkbox],[role=radio],[role=switch],[role=textbox],[contenteditable]:not([contenteditable=false])"
  return { normalize, named, label, visible, inScope, labelledFile, controls }
}

/* Visible text and the elements a person could press or fill. */
export function readPage(textLimit, elementLimit) {
  const { named, label, visible, labelledFile, controls } = pageLabels()
  const elements = []
  for (const el of document.querySelectorAll(controls)) {
    if (elements.length >= elementLimit) break
    if (!visible(el) && !labelledFile(el)) continue
    let within
    for (let ancestor = el.parentElement; ancestor; ancestor = ancestor.parentElement) {
      const scope = named(ancestor)
      if (scope) {
        within = scope.slice(0, 120)
        break
      }
    }
    elements.push({ tag: el.tagName.toLowerCase(), role: el.getAttribute("role") || undefined,
      type: el.type || undefined, label: label(el).slice(0, 120), within })
  }
  const text = (document.body ? document.body.innerText : "").replace(/\n{3,}/g, "\n\n")
  return { url: location.href, title: document.title, text: text.slice(0, textLimit), truncated: text.length > textLimit, elements }
}

/* The centre of the best match for a person's description of an element. */
export function locate(target, within) {
  const { normalize, label, visible, inScope, controls } = pageLabels()
  const want = normalize(target)
  const candidates = []
  for (const el of document.querySelectorAll(controls + ",label,[onclick]")) {
    if (!visible(el) || !inScope(el, within)) continue
    const title = label(el)
    const low = normalize(title)
    // An associated label and its control are one target.
    if (el.tagName === "LABEL" && el.control && visible(el.control) && normalize(label(el.control)) === low) continue
    const score = low === want || normalize(title.slice(0, 120)) === want ? 3 : !within && low.startsWith(want) ? 2 : !within && low.includes(want) ? 1 : 0
    if (score) candidates.push({ el, title, score })
  }
  candidates.sort((a, b) => b.score - a.score || a.title.length - b.title.length)
  const [hit, second] = candidates
  if (!hit) return { found: false, count: 0 }
  if (hit.score === 3 && second?.score === 3) return { found: false, ambiguous: true }
  hit.el.scrollIntoView({ block: "center", inline: "center" })
  const r = hit.el.getBoundingClientRect()
  return { found: true, name: hit.title.slice(0, 120), x: r.left + r.width / 2, y: r.top + r.height / 2, count: candidates.length }
}

/* Geometry for a phone's native keyboard. No field text, value, name or label
   crosses this boundary. Shadow-root fields use the same viewport coordinates. */
export function editableRects(limit) {
  const fields = []
  const visit = (root) => {
    for (const el of root.querySelectorAll("*")) {
      if (fields.length >= limit) return
      if (el.shadowRoot) visit(el.shadowRoot)
      if (fields.length >= limit) return
      const tag = el.tagName, type = String(el.type || "text").toLowerCase()
      if (el.disabled || el.readOnly || !(tag === "TEXTAREA" || el.isContentEditable || (tag === "INPUT" && /^(text|password|search|email|url|tel|number)$/.test(type)))) continue
      const r = el.getBoundingClientRect(), style = getComputedStyle(el)
      if (r.width <= 0 || r.height <= 0 || style.display === "none" || style.visibility === "hidden") continue
      fields.push({ x: r.left, y: r.top, width: r.width, height: r.height, kind: tag === "TEXTAREA" || el.isContentEditable ? "multiline" : type })
    }
  }
  visit(document)
  return fields
}

export function focusedEditableKind() {
  let el = document.activeElement
  while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
  if (!el || el.disabled || el.readOnly) return null
  if (el.tagName === "TEXTAREA" || el.isContentEditable) return "multiline"
  return el.tagName === "INPUT" && /^(text|password|search|email|url|tel|number)$/.test(el.type) ? el.type : null
}

// The focused field's text, for the person's own check that what they sent
// is what the page now holds. A password, one-time code or card field
// answers only its kind: its text never leaves the page. Focus inside a
// closed shadow root or another frame answers no kind, so nothing is
// compared.
export function focusedField(limit) {
  let el = document.activeElement
  while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
  if (!el || el.disabled || el.readOnly) return { kind: null }
  const tag = el.tagName, type = String(el.type || "text").toLowerCase()
  const auto = String(el.getAttribute?.("autocomplete") || "").toLowerCase()
  if ((tag === "INPUT" && type === "password") || /password|one-time-code|cc-/.test(auto)) return { kind: "password" }
  let kind = null, value = ""
  if (tag === "TEXTAREA") { kind = "multiline"; value = String(el.value) }
  else if (tag === "INPUT" && /^(text|search|email|url|tel|number)$/.test(type)) { kind = type; value = String(el.value) }
  else if (el.isContentEditable) { kind = "multiline"; value = String(el.innerText) }
  else return { kind: null }
  if (value.length > limit) return { kind, truncated: true }
  let start = null, end = null
  if (tag === "INPUT" || tag === "TEXTAREA") {
    try { start = el.selectionStart; end = el.selectionEnd } catch {}
  }
  return { kind, value, start, end }
}

// Selects all of the focused field so the next insertion replaces it.
export function selectFocusedField() {
  let el = document.activeElement
  while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
  if (!el || el.disabled || el.readOnly) return false
  if ((el.tagName === "INPUT" || el.tagName === "TEXTAREA") && typeof el.select === "function") { el.select(); return true }
  if (el.isContentEditable) {
    const range = document.createRange(); range.selectNodeContents(el)
    const selection = getSelection(); selection.removeAllRanges(); selection.addRange(range)
    return true
  }
  return false
}

// Targeted operations resolve and act in the same page call. A label must
// identify one candidate inside the named ancestor, if one was supplied.
export async function pageAction(op, args, clipboardLimit, waitMillis) {
  const { normalize, named, label, visible, inScope, labelledFile, controls } = pageLabels()
  const candidates = (selector) => Array.from(document.querySelectorAll(selector)).filter(el =>
    normalize(label(el).slice(0, 120)) === normalize(args.label) && inScope(el, args.within) &&
    (visible(el) || op === "upload" && labelledFile(el)))
  const failure = (error) => ({ error })

  if (op === "wait") {
    const matches = () => {
      if (args.label) return candidates(controls + ",[role=status],[role=alert]").length === 1
      if (!args.within) return normalize(document.body?.innerText).includes(normalize(args.text))
      const sections = Array.from(document.querySelectorAll("[aria-label],[aria-labelledby]"))
        .filter(el => visible(el) && normalize(named(el).slice(0, 120)) === normalize(args.within))
      return sections.length === 1 && normalize(sections[0].innerText).includes(normalize(args.text))
    }
    if (matches()) return { matched: true }
    return await new Promise(resolve => {
      const done = (matched) => {
        observer.disconnect()
        clearInterval(poll)
        clearTimeout(timer)
        resolve({ matched })
      }
      const check = () => { if (matches()) done(true) }
      const observer = new MutationObserver(check)
      observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, characterData: true })
      // Stylesheets and transitions can change visibility without a mutation.
      const poll = setInterval(check, 200)
      const timer = setTimeout(() => done(matches()), waitMillis)
    })
  }

  const textSelector = "textarea,input,[contenteditable]:not([contenteditable=false]),[role=textbox]"
  const selectors = {
    copy: textSelector + ",p,legend,summary,button,a,h1,h2,h3,h4,h5,h6,[role=heading],[role=status]",
    select: "select",
    check: "input[type=checkbox],input[type=radio],[role=checkbox],[role=radio],[role=switch]",
    upload: "input[type=file]",
  }
  const active = () => {
    let el = document.activeElement
    while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
    return el
  }
  let el = active()
  if (args.label) {
    const found = candidates(selectors[op] || textSelector)
    if (found.length === 0) return failure("browser_element_not_found")
    if (found.length > 1) return failure("browser_element_ambiguous")
    el = found[0]
  }

  if (op === "copy" && !args.label && (el === document.body || el === document.documentElement)) {
    const selection = document.getSelection()
    const range = selection?.rangeCount === 1 && selection.getRangeAt(0)
    if (!range || range.collapsed || !visible(range.commonAncestorContainer.parentElement || document.body)) return failure("browser_no_selection")
    const ancestor = range.commonAncestorContainer
    const container = ancestor.nodeType === Node.ELEMENT_NODE ? ancestor : ancestor.parentElement
    if (container?.closest("[contenteditable],input,textarea") || container?.querySelector("[contenteditable],input,textarea")) return failure("browser_no_selection")
    const text = selection.toString()
    return new TextEncoder().encode(text).length > clipboardLimit ? failure("browser_selection_too_large") : { text }
  }
  if (op === "copy" && args.label && !el.matches(textSelector)) {
    if (el.querySelector("[contenteditable],input,textarea")) return failure("browser_no_selection")
    const text = el.innerText
    if (!text) return failure("browser_no_selection")
    return new TextEncoder().encode(text).length > clipboardLimit ? failure("browser_selection_too_large") : { text }
  }
  if (!el || el.matches(":disabled") || el.readOnly || el.closest("[inert],[aria-disabled=true]")) return failure("browser_field_unavailable")

  if (op === "upload") {
    const contents = Uint8Array.from(atob(args.data), character => character.charCodeAt(0))
    const transfer = new DataTransfer()
    transfer.items.add(new File([contents], args.name, { type: args.mime || "" }))
    el.files = transfer.files
    el.dispatchEvent(new Event("input", { bubbles: true, composed: true }))
    el.dispatchEvent(new Event("change", { bubbles: true }))
    return { attached: true, bytes: contents.length }
  }
  if (op === "select") {
    const options = Array.from(el.options).filter(option => normalize(option.label) === normalize(args.option))
    if (!options.length) return failure("browser_element_not_found")
    if (options.length > 1) return failure("browser_element_ambiguous")
    const [option] = options
    if (option.disabled || option.closest("optgroup:disabled")) return failure("browser_field_unavailable")
    if (el.selectedOptions.length === 1 && option.selected) return { verified: true }
    el.selectedIndex = option.index
    el.dispatchEvent(new Event("input", { bubbles: true, composed: true }))
    el.dispatchEvent(new Event("change", { bubbles: true }))
    return { verified: el.isConnected && el.selectedOptions.length === 1 && option.selected }
  }
  if (op === "check") {
    const checked = () => el.tagName === "INPUT"
      ? (el.indeterminate ? null : el.checked)
      : ({ true: true, false: false }[el.getAttribute("aria-checked")] ?? null)
    if (checked() === args.checked) return { verified: true, checked: args.checked }
    if (args.checked === false && (el.type === "radio" || el.getAttribute("role") === "radio")) return failure("browser_field_unavailable")
    el.click()
    return { verified: el.isConnected && checked() === args.checked, checked: checked() }
  }

  // Restrict edit commands to a real editing host. A focused link, iframe,
  // closed shadow root or document body must never turn Clear into page-wide
  // selection or a site shortcut.
  const nativeValue = el.tagName === "INPUT" && /^(email|number|date|datetime-local|time|month|week)$/.test(el.type)
  if (op === "fill" && nativeValue) {
    const previous = el.value
    const expected = args.text ?? ""
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set
    setter.call(el, expected)
    if (expected && el.value === "") {
      setter.call(el, previous)
      return failure("browser_edit_rejected")
    }
    if (previous !== el.value) {
      el.dispatchEvent(new Event("input", { bubbles: true, composed: true }))
      el.dispatchEvent(new Event("change", { bubbles: true }))
    }
    return { verified: el.isConnected && el.value === expected }
  }
  const editable = el.matches("textarea,input") && typeof el.selectionStart === "number" || el.isContentEditable
  if (!editable || el === document.body) return failure("browser_field_unavailable")
  const sensitive = el.type === "password" || /password|one-time-code|cc-/i.test(el.getAttribute("autocomplete") || "")
  if (sensitive && (op === "copy" || op === "cut")) return failure("browser_field_unavailable")
  if (args.label && op === "copy" && active() !== el) return failure("browser_no_selection")
  if (op !== "copy") el.focus({ preventScroll: true })
  if (active() !== el && !el.contains(active())) return failure("browser_field_unavailable")

  const selection = () => el.getRootNode().getSelection?.() || document.getSelection()
  const selectedText = () => {
    if (!el.isContentEditable) return el.value.slice(el.selectionStart, el.selectionEnd)
    const current = selection()
    if (!current?.anchorNode || !el.contains(current.anchorNode) || !el.contains(current.focusNode)) return ""
    return current.toString()
  }
  const selectAll = () => {
    if (!el.isContentEditable) {
      el.select()
      return el.selectionStart === 0 && el.selectionEnd === el.value.length
    }
    const range = el.ownerDocument.createRange()
    range.selectNodeContents(el)
    const current = selection()
    if (!current) return false
    current.removeAllRanges()
    current.addRange(range)
    return true
  }
  const normalizedText = text => text.replace(/\r\n?/g, "\n")
  const value = () => normalizedText(el.isContentEditable ? el.innerText : el.value)
  const insert = (text) => {
    const plain = normalizedText(text)
    if (!el.isContentEditable || !/[\n\t]| {2}|^ | $/.test(plain)) return document.execCommand("insertText", false, text)
    // Chrome can turn a newline into two visible breaks in an editor that
    // uses paragraphs. Insert escaped text with explicit breaks in one edit.
    const span = document.createElement("span")
    span.style.whiteSpace = "pre-wrap"
    const lines = plain.split("\n")
    if (el.contentEditable === "plaintext-only" && plain.endsWith("\n")) lines.push("")
    lines.forEach((line, index) => {
      if (index) span.append(document.createElement("br"))
      span.append(document.createTextNode(line))
    })
    return document.execCommand("insertHTML", false, span.outerHTML)
  }
  if (op === "copy" || op === "cut") {
    const text = selectedText()
    if (!text) return failure("browser_no_selection")
    if (new TextEncoder().encode(text).length > clipboardLimit) return failure("browser_selection_too_large")
    if (op === "cut" && !document.execCommand("delete")) return failure("browser_edit_rejected")
    return { text }
  }
  if (op === "undo" || op === "redo") {
    return document.execCommand(op) ? { applied: true } : failure("browser_edit_rejected")
  }
  if (op === "paste") {
    return insert(args.text) ? { applied: true } : failure("browser_edit_rejected")
  }
  if (op === "select_all") return selectAll() ? { selected: true } : failure("browser_edit_rejected")

  const expected = normalizedText(args.text ?? "")
  if (value() !== expected) {
    if (!selectAll()) return failure("browser_edit_rejected")
    const changed = expected ? insert(args.text) : document.execCommand("delete")
    if (!changed && value() !== expected) return failure("browser_edit_rejected")
  }
  return { verified: el.isConnected && value() === expected }
}
