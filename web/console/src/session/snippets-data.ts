// Snippets: which rows a session sees, in which two groups, what a row's line
// says, which controls may be drawn, what each request's body is, and the
// markup of the list itself. `session/Snippets.tsx` owns the markup around the
// list and the presses. Nothing here reads `document`, `window` or
// `localStorage`, so the module imports into a bare Node process.
import { publish } from "../bus/bus.ts"
import { COMPOSE_APPEND, OPEN_SNIPPETS, SNIPPET_PROJECT_KNOWN } from "../bus/channels.ts"
import { escapeHTML as esc } from "../lib/format-helpers.ts"
import { T } from "../legacy/js/core/i18n.js"
export { failureSentence } from "../lib/failure-text.ts"

/** One stored snippet, as `GET /v1/snippets` answers it. */
export interface Snippet {
  id: string
  title: string
  body: string
  scope: "global" | "project" | "playbook" | "clawdfather"
  /** Absent on a global snippet — never null; see `snippetCreateBody`. */
  project?: string
  /** Origin of an imported Playbook. The launch message remains independent. */
  source?: PlaybookSource
  /** Present while the shipped starter Playbook has not been edited. */
  builtin?: "zero_review" | "cross_surface_review" | "board_drive"
  position: number
  created_at: number
  updated_at: number
  /** Relay snapshot rows carry the machine that published them. */
  machine?: string
}

export interface PlaybookSource {
  kind: "skill" | "command"
  file_id: string
  place_id: string
  scope: "project" | "global"
  name: string
  version: string
}

/** The project the machine resolved for one session, beside its list. */
export interface SnippetProject {
  key: string
  label: string
}

export interface SnippetAnswer {
  project?: SnippetProject
  snippets: Snippet[]
}

export type SnippetGroupScope = "project" | "global"

/** The two groups the sheet draws, and what it calls the project. */
export interface SnippetModel {
  project: SnippetProject | null
  groups: { scope: SnippetGroupScope; rows: Snippet[] }[]
  count: number
}

/** A snippet being written: an existing row's fields, or a blank one's. */
export interface SnippetDraft {
  id: string
  title: string
  body: string
  scope: SnippetGroupScope
  project: string
}

/** Which of the five routes a transport has. This console has all five. */
export interface SnippetControls {
  read: boolean
  create: boolean
  update: boolean
  remove: boolean
  order: boolean
}

/** What this device and this transport may do, together. */
export interface SnippetMay {
  create: boolean
  update: boolean
  remove: boolean
  order: boolean
  menu: boolean
}

export interface SnippetStarter {
  key: string
  title: string
  body: string
  scope: "global"
}

export interface SnippetListOptions {
  controls?: SnippetControls
  readOnly?: boolean
  loading?: boolean
  error?: string
  menuFor?: number
}

type Fields = Record<string, string>

// controlIconHTML("more") from ui/control-icon.ts, drawn so it stays centred (check-glyph-buttons.mjs).
const MORE_ICON = '<svg class="control-icon" width="1em" height="1em" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="M3.5 8h.01M8 8h.01M12.5 8h.01"></path></svg>'

/** The store's limits, in its own unit: UTF-8 bytes of `title` and `body`. */
const TITLE_MAX = 200
const BODY_MAX = 4000

/** Tell the session header that `snippetProjectFor` has a new answer (`SNIPPET_PROJECT_KNOWN`). */
export function announceSnippetProject(): void {
  publish(SNIPPET_PROJECT_KNOWN)
}

/** `#session-snippets` and `#detail-snippets`: open the sheet on the session on screen. */
export function requestSnippets(): void {
  publish(OPEN_SNIPPETS)
}

/** Put text on the end of what is in the composer. It never sends: the send button stays the only thing that sends. */
export function appendToComposer(text: string): void {
  if (!text) return
  publish(COMPOSE_APPEND, { text })
}

/**
 * Which controls the sheet may draw once the transport's routes and this
 * device's write switch have both been asked. `menu` exists only when it would
 * have something in it.
 */
export function snippetActions(controls: Partial<SnippetControls> | null | undefined, readOnly?: boolean): SnippetMay {
  const can = controls && typeof controls === "object" ? controls : {}
  const may = readOnly !== true
  const update = may && !!can.update
  const remove = may && !!can.remove
  const order = may && !!can.order
  return { create: may && !!can.create, update, remove, order, menu: update || remove || order }
}

// The project the machine resolved for the one session the header draws.
// Only the read's own `project` field is kept, never the sheet's `cwd`
// fallback; nothing is stored, and a reload asks again.
let resolvedFor = ""
let resolvedProject: SnippetProject | null = null

/** Keep what the machine answered about one session, or forget it when it answered nothing. */
export function rememberSnippetProject(sessionID: string, project: SnippetProject | null | undefined): void {
  const id = typeof sessionID === "string" ? sessionID : ""
  if (!id) return
  const key = project && typeof project === "object" && typeof project.key === "string" ? project.key : ""
  resolvedFor = id
  resolvedProject = key ? { key, label: typeof project?.label === "string" && project.label ? project.label : labelForKey(key) } : null
}

/** What the machine last said this session's project is, or null while nothing has. */
export function snippetProjectFor(sessionID: string): SnippetProject | null {
  const id = typeof sessionID === "string" ? sessionID : ""
  return id && id === resolvedFor ? resolvedProject : null
}

/** The tail of a path, for a project whose answer carried no label of its own. */
function labelForKey(key: string): string {
  const parts = String(key || "").replace(/\/+$/, "").split("/")
  return parts[parts.length - 1] || String(key || "")
}

/** The order the person put them in, then arrival order; never the title. */
function inOrder(rows: Snippet[]): Snippet[] {
  return rows
    .map((row, index) => ({
      row,
      index,
      position: typeof row?.position === "number" && isFinite(row.position) ? row.position : Number.MAX_SAFE_INTEGER,
    }))
    .sort((a, b) => a.position - b.position || a.index - b.index)
    .map((entry) => entry.row)
}

/**
 * This session's snippets in the two groups the sheet draws: this project
 * first, then every project. The scope key is resolved on the machine; the
 * relay, which has no such answer, compares `context.project` with
 * `row.project` by equality only, and drops rows another machine published.
 */
export function snippetGroups(
  answer: SnippetAnswer | null,
  context: { machine?: string | null; project?: string | null },
): SnippetModel {
  const reply: Partial<SnippetAnswer> = answer && typeof answer === "object" ? answer : {}
  const where = context && typeof context === "object" ? context : {}
  const stated = reply.project && typeof reply.project === "object" ? reply.project : null
  const key = stated && typeof stated.key === "string" && stated.key ? stated.key : typeof where.project === "string" ? where.project : ""
  const label = stated && typeof stated.label === "string" && stated.label ? stated.label : labelForKey(key)
  const rows = Array.isArray(reply.snippets) ? reply.snippets : []
  const mine = rows.filter(
    (row) =>
      !!row && typeof row === "object" && typeof row.body === "string" && !!row.body &&
      !(where.machine && typeof row.machine === "string" && row.machine !== where.machine),
  )
  const project = inOrder(mine.filter((row) => row.scope === "project" && !!key && row.project === key))
  const global = inOrder(mine.filter((row) => row.scope === "global"))
  return {
    project: key ? { key, label } : null,
    groups: [
      { scope: "project", rows: project },
      { scope: "global", rows: global },
    ],
    count: project.length + global.length,
  }
}

/** Every row the sheet drew, in the order it drew them — what a press index means. */
export function snippetOrder(model: SnippetModel | null): Snippet[] {
  const groups = model && Array.isArray(model.groups) ? model.groups : []
  return groups.flatMap((group) => (Array.isArray(group.rows) ? group.rows : []))
}

/** The line under the title: the first non-empty line of the body, cut at 140 characters. */
export function snippetSummary(body: string | null | undefined): string {
  const first = String(body ?? "").split("\n").map((line) => line.trim()).find((line) => line) ?? ""
  return first.length > 140 ? first.slice(0, 139) + "…" : first
}

/** The title a row shows; a record without one says what it will insert. */
export function snippetTitle(row: Pick<Snippet, "title" | "body"> | null | undefined): string {
  const given = row && typeof row.title === "string" ? row.title.trim() : ""
  return given || snippetSummary(row?.body)
}

/** How many bytes a string is once it is UTF-8; a lone surrogate counts as U+FFFD. */
export function byteLength(text: string | null | undefined): number {
  const value = String(text ?? "")
  let bytes = 0
  for (let i = 0; i < value.length; i++) {
    const unit = value.charCodeAt(i)
    if (unit < 0x80) bytes += 1
    else if (unit < 0x800) bytes += 2
    else if (unit >= 0xd800 && unit <= 0xdbff && i + 1 < value.length && (value.charCodeAt(i + 1) & 0xfc00) === 0xdc00) {
      bytes += 4
      i += 1
    } else bytes += 3
  }
  return bytes
}

/** The beginning of a string that fits in `limit` bytes, ellipsis included, cut between characters. */
function cutToBytes(text: string, limit: number): string {
  const value = String(text ?? "")
  if (byteLength(value) <= limit) return value
  const room = limit - byteLength("…")
  let out = ""
  for (const step of value) {
    if (byteLength(out) + byteLength(step) > room) break
    out += step
  }
  return out + "…"
}

/** The text a field holds, without the whitespace a textarea collects at either end. */
function trimmed(value: unknown): string {
  return String(value ?? "").replace(/^\s+|\s+$/g, "")
}

/** What the editor starts with: an existing row, or a blank one. Scope defaults to every project. */
export function snippetDraft(
  row: Snippet | null,
  context?: { title?: string; body?: string; scope?: string; project?: string },
): SnippetDraft {
  const seed = context && typeof context === "object" ? context : {}
  const base = row && typeof row === "object" ? row : null
  const scope = base ? base.scope : seed.scope
  return {
    id: base && typeof base.id === "string" ? base.id : "",
    title: base && typeof base.title === "string" ? base.title : String(seed.title ?? ""),
    body: base && typeof base.body === "string" ? base.body : String(seed.body ?? ""),
    scope: scope === "project" ? "project" : "global",
    project: base && typeof base.project === "string" ? base.project : String(seed.project ?? ""),
  }
}

/** Why this draft cannot be saved yet, or `""`. */
export function snippetDraftProblem(draft: Partial<SnippetDraft> | null | undefined): "" | "empty" | "long" | "scope" {
  const made = draft && typeof draft === "object" ? draft : {}
  const title = trimmed(made.title)
  const body = trimmed(made.body)
  if (!title || !body) return "empty"
  if (byteLength(title) > TITLE_MAX || byteLength(body) > BODY_MAX) return "long"
  if (made.scope === "project" && !trimmed(made.project)) return "scope"
  return ""
}

/**
 * `POST /v1/snippets`: title, body, scope, and `project` if and only if the
 * scope is project — the store's key set is exact. Null for a draft that is
 * not ready.
 */
export function snippetCreateBody(draft: Partial<SnippetDraft>): Fields | null {
  if (snippetDraftProblem(draft) !== "") return null
  const body: Fields = { title: trimmed(draft.title), body: trimmed(draft.body), scope: String(draft.scope) }
  if (draft.scope === "project") body.project = trimmed(draft.project)
  return body
}

/** A starter press inserts its text; `create` is null when the transport cannot write. */
export function starterPress(
  starter: { title: string; body: string; scope: "global" } | null,
  options: { mayCreate: boolean },
): { body: string; create: Fields | null } | null {
  if (!starter || !trimmed(starter.body)) return null
  return { body: trimmed(starter.body), create: options?.mayCreate ? snippetCreateBody(starter) : null }
}

/** `PATCH /v1/snippets/:id`: the fields that changed; scope and project move together. */
export function snippetPatchBody(draft: SnippetDraft, row: Snippet): Fields | null {
  if (snippetDraftProblem(draft) !== "") return null
  const was: Partial<Snippet> = row && typeof row === "object" ? row : {}
  const wasScope = was.scope === "project" ? "project" : "global"
  const wasProject = typeof was.project === "string" ? was.project : ""
  const title = trimmed(draft.title)
  const body = trimmed(draft.body)
  const patch: Fields = {}
  if (title !== was.title) patch.title = title
  if (body !== was.body) patch.body = body
  if (draft.scope !== wasScope || (draft.scope === "project" && trimmed(draft.project) !== wasProject)) {
    patch.scope = draft.scope
    if (draft.scope === "project") patch.project = trimmed(draft.project)
  }
  return patch
}

/** The row menu's scope item, or null when there is nowhere to move the row. */
export function snippetScopeSwap(
  row: Snippet | null,
  projectKey: string,
): { scope: SnippetGroupScope; project?: string } | null {
  if (!row || typeof row !== "object") return null
  if (row.scope === "project") return { scope: "global" }
  if (row.scope !== "global") return null
  const key = trimmed(projectKey)
  return key ? { scope: "project", project: key } : null
}

/** One row swapped with its neighbour inside its own group, or null when the move runs off the end. */
export function snippetReorder(rows: Snippet[], id: string, delta: number): Snippet[] | null {
  const list = Array.isArray(rows) ? rows.slice() : []
  const from = list.findIndex((row) => row && row.id === id)
  const to = from + (delta < 0 ? -1 : 1)
  if (from < 0 || to < 0 || to >= list.length) return null
  ;[list[from], list[to]] = [list[to], list[from]]
  return list
}

/** `POST /v1/snippets/order`: one scope and its complete order; a row without an id voids it. */
export function snippetOrderBody(
  scope: SnippetGroupScope,
  projectKey: string,
  rows: Snippet[],
): { scope: string; project?: string; order: string[] } | null {
  const order = (Array.isArray(rows) ? rows : []).map((row) => (row && typeof row.id === "string" ? row.id : ""))
  if (!order.length || order.includes("")) return null
  if (scope === "project") {
    const key = trimmed(projectKey)
    return key ? { scope: "project", project: key, order } : null
  }
  return scope === "global" ? { scope: "global", order } : null
}

/** The two the design was written from, offered on an empty list as one press each. */
export function snippetStarters(): SnippetStarter[] {
  return [
    { key: "commit", title: T.webSnippetStarterCommitTitle, body: T.webSnippetStarterCommitBody, scope: "global" },
    { key: "report", title: T.webSnippetStarterReportTitle, body: T.webSnippetStarterReportBody, scope: "global" },
  ]
}

/** A draft made out of something the person already sent: the whole message is the body. */
export function snippetDraftFromText(text: string): SnippetDraft {
  const body = trimmed(text)
  return snippetDraft(null, { title: cutToBytes(snippetSummary(body), TITLE_MAX), body, scope: "global" })
}

/** One button in a row's own `⋯`. */
function menuItem(attribute: string, index: number, label: string, extra = ""): string {
  return `<button class="snippet-act${extra}" type="button" ${attribute}="${index}">${esc(label)}</button>`
}

function note(text: string, extra = "", attrs = ""): string {
  return `<p class="snippets-note${extra}"${attrs}>${esc(text)}</p>`
}

/** Two empty states: a device that can write is offered the starters; one that cannot is told where snippets come from. */
function emptyHTML(may: SnippetMay): string {
  if (!may.create) return note(T.webSnippetsEmpty)
  const starters = snippetStarters().map(
    (starter, at) =>
      `<button class="snippet-starter" type="button" data-snippet-starter="${at}">` +
      `<span class="snippet-row-title">${esc(starter.title)}</span>` +
      `<span class="snippet-row-line">${esc(snippetSummary(starter.body))}</span></button>`,
  )
  return note(T.webSnippetsEmptyNew) + `<div class="snippet-starters">${starters.join("")}</div>`
}

function rowMenuHTML(row: Snippet, index: number, at: number, count: number, may: SnippetMay, projectKey: string): string {
  const swap = snippetScopeSwap(row, projectKey)
  const items: string[] = []
  if (may.update) items.push(menuItem("data-snippet-edit", index, T.webSnippetEdit))
  if (may.order && at > 0) items.push(menuItem("data-snippet-up", index, T.webSnippetUp))
  if (may.order && at < count - 1) items.push(menuItem("data-snippet-down", index, T.webSnippetDown))
  if (may.update && swap) {
    items.push(menuItem("data-snippet-scope", index, swap.scope === "global" ? T.webSnippetToGlobal : T.webSnippetToProject))
  }
  if (may.remove) items.push(menuItem("data-snippet-delete", index, T.webSnippetDelete, " danger"))
  return `<div class="snippet-menu" role="menu">${items.join("")}</div>`
}

function rowHTML(row: Snippet, index: number, open: boolean, may: SnippetMay, readOnly: boolean): string {
  const summary = snippetSummary(row.body)
  let out =
    `<div class="snippet-line${open ? " open" : ""}">` +
    `<button class="snippet-row" type="button" data-snippet="${index}"${readOnly ? " disabled" : ""}>` +
    `<span class="snippet-row-title">${esc(snippetTitle(row))}</span>` +
    (summary ? `<span class="snippet-row-line">${esc(summary)}</span>` : "") +
    "</button>"
  if (may.menu) {
    out +=
      `<button class="snippet-more" type="button" data-snippet-more="${index}" aria-haspopup="menu" ` +
      `aria-expanded="${open ? "true" : "false"}" aria-label="${esc(T.webSnippetMore)}">${MORE_ICON}</button>`
  }
  return out + "</div>"
}

/**
 * The whole list, as markup. Every writing control is drawn from
 * `snippetActions`, or not drawn; the row menu opens inside the list under its
 * row. While the answer is on its way the sheet says it is reading rather than
 * claiming the list is empty.
 */
export function snippetsListHTML(model: SnippetModel | null, options: SnippetListOptions): string {
  const opts = options && typeof options === "object" ? options : {}
  const may = snippetActions(opts.controls, opts.readOnly)
  if (opts.loading) return note(T.webReading, "", ' role="status"')
  if (opts.error) return note(opts.error)
  if (!model || !snippetOrder(model).length) return emptyHTML(may)
  const openMenu = typeof opts.menuFor === "number" ? opts.menuFor : -1
  const projectKey = model.project ? model.project.key : ""
  const out: string[] = opts.readOnly ? [note(T.webSnippetsReadOnly, " snippets-read-only")] : []
  let index = 0
  for (const group of model.groups) {
    const rows = Array.isArray(group.rows) ? group.rows : []
    if (!rows.length) continue
    const heading = group.scope === "project" ? T.webSnippetsThisProject : T.webSnippetsEveryProject
    const where = group.scope === "project" && model.project ? model.project.label : ""
    out.push('<section class="snippet-group">')
    out.push(
      `<h3 class="snippet-group-title">${esc(heading)}` +
        (where ? `<span class="snippet-group-where">${esc(where)}</span>` : "") +
        "</h3>",
    )
    rows.forEach((row, at) => {
      const open = may.menu && index === openMenu
      out.push(rowHTML(row, index, open, may, !!opts.readOnly))
      if (open) out.push(rowMenuHTML(row, index, at, rows.length, may, projectKey))
      index += 1
    })
    out.push("</section>")
  }
  return out.join("")
}
