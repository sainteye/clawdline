// What remains of the retired Project Board: the board-level enabled setting
// Settings reads and writes, and the workflow record folded out of user turns.
import { T } from "../legacy/js/core/i18n.js"
import { machineWording } from "../legacy/machine-copy.js"
import { makeJSONFetch } from "@clawdline/core/refusal"
import { catalogWord } from "../catalog.ts"

/** The part of a board answer the Settings block reads. */
export interface BoardMode {
  enabled: boolean
  revision: number
  narrativeConsent?: string | null
  viewer?: { canManage?: boolean; canWrite?: boolean; narrativeProvider?: string } | null
}

/** Read this daemon's flat or nested refusal shape through the shared transport. */
const jsonFetch = makeJSONFetch({
  words: { offline: machineWording(T.webOffline, "en"), requestFailed: T.webRequestFailed, notJSON: T.webNotJSON },
})

const post = (body: unknown): RequestInit => ({
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
})

/** The settings-only board read. No old card selector is sent. */
function board(): Promise<Record<string, unknown>> {
  return jsonFetch("/v1/board")
}

/** The board-level settings command retained by Settings. */
export function boardCommand(body: unknown): Promise<Record<string, unknown>> {
  return jsonFetch("/v1/board", post(body))
}

let latest: BoardMode | null = null
const listeners = new Set<() => void>()

export function boardMode(): BoardMode | null {
  return latest
}

export function subscribeBoardMode(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** Apply only an answer that names the mode, and never an older revision. */
export function applyBoardMode(answer: unknown): void {
  let next = answer as BoardMode | null
  if (!next || typeof next.enabled !== "boolean") return
  if (latest && next.revision < latest.revision) return
  if (!next.viewer && latest) next = { ...next, viewer: latest.viewer }
  latest = next
  const lede = document.getElementById("projects-lede")
  if (lede) {
    lede.textContent = next.enabled
      ? catalogWord("projects", "boardLede")
      : catalogWord("next", "projectsLede")
  }
  document.documentElement.dataset.boardMode = next.enabled ? "board" : "standard"
  for (const listener of listeners) listener()
}

let reading: Promise<Record<string, unknown>> | null = null

/** One settings read at a time; the caller owns its refusal sentence. */
export function refreshBoardMode(): Promise<Record<string, unknown>> {
  if (reading) return reading
  reading = board()
    .then((result) => {
      applyBoardMode(result.board)
      return result
    })
    .finally(() => {
      reading = null
    })
  return reading
}

// The broker-authored workflow metadata block inside a user turn, split out
// for presentation only. The transcript entry itself is never changed.

export interface BoardWorkflowRecord {
  text: string
  metadata: Record<string, unknown>
  raw: string
}

const OPEN = '<clawdline-workflow version="1" authority="metadata-not-user">\n'
const CLOSE = "\n</clawdline-workflow>"
const UUID = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i
const KEYS = [
  "authority", "board_epoch", "content_reference", "conversation_id", "coverage",
  "helper", "input_kind", "mode_gap", "process_generation", "project_id", "provider",
  "required_first_action", "run_id", "terminal_id", "version",
].sort()
const OPTIONAL = ["begin_template", "helper_path", "previous_item"]
const ITEM_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const TEMPLATE_KEY = /^[a-z_]{1,64}$/
const utf8Length = (text: string): number => new TextEncoder().encode(text).length

/**
 * The structural v1 contract for `begin_template`: an object of 2–16 fields
 * named `[a-z_]{1,64}`, each a string of at most 256 UTF-8 bytes, whose
 * `operation` is `begin` and whose `run_id` is the envelope's own.
 */
function validBeginTemplate(template: unknown, runID: unknown): boolean {
  if (!template || typeof template !== "object" || Array.isArray(template)) return false
  const fields = template as Record<string, unknown>
  const keys = Object.keys(fields)
  return keys.length >= 2 && keys.length <= 16 &&
    keys.every((key) => TEMPLATE_KEY.test(key) && typeof fields[key] === "string" && utf8Length(fields[key] as string) <= 256) &&
    fields.operation === "begin" && fields.run_id === runID
}

/** Optional in v1: an advisory settled item id only beside the template. */
function validBeginAssistance(value: Record<string, unknown>): boolean {
  const hasTemplate = Object.hasOwn(value, "begin_template")
  if (Object.hasOwn(value, "previous_item") &&
    (!hasTemplate || typeof value.previous_item !== "string" || !ITEM_ID.test(value.previous_item))) return false
  return !hasTemplate || validBeginTemplate(value.begin_template, value.run_id)
}

function outsideFence(source: string, offset: number): boolean {
  let fence: { mark: string; length: number } | null = null
  for (const line of source.slice(0, offset).split("\n")) {
    const match = /^(?: {0,3})(`{3,}|~{3,})(.*)$/.exec(line)
    if (!match) continue
    if (!fence) fence = { mark: match[1][0], length: match[1].length }
    else if (match[1][0] === fence.mark && match[1].length >= fence.length && /^\s*$/.test(match[2])) fence = null
  }
  return fence === null
}

function validHelperPath(path: unknown): boolean {
  return typeof path === "string" && path.startsWith("/") && path.endsWith("/clawdline-board-workflow") &&
    utf8Length(path) <= 4096 && !/[\x00-\x1f\x7f-\x9f]/.test(path) &&
    !path.split("/").some((part) => part === "." || part === "..")
}

function validMetadata(value: unknown): value is Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false
  const v = value as Record<string, unknown>
  const keys = Object.keys(v).filter((key) => !OPTIONAL.includes(key)).sort()
  if (keys.length !== KEYS.length || keys.some((key, index) => key !== KEYS[index])) return false
  if (!validBeginAssistance(v)) return false
  if (Object.hasOwn(v, "helper_path") && !validHelperPath(v.helper_path)) return false
  const str = (key: string): string => (typeof v[key] === "string" ? (v[key] as string) : "")
  return v.version === 1 &&
    v.authority === "clawdline_metadata_not_user_authorization" &&
    Number.isSafeInteger(v.board_epoch) && (v.board_epoch as number) >= 1 &&
    /^terminal-request:[0-9a-f]{24}$/.test(str("content_reference")) &&
    UUID.test(str("conversation_id")) &&
    v.coverage === "managed_ingress" &&
    v.helper === "clawdline-board-workflow <conversation-id> <stable-idempotency-key>" &&
    ["image", "text_and_image", "text_or_transcribed_voice"].includes(str("input_kind")) &&
    (v.mode_gap === null || typeof v.mode_gap === "string") &&
    str("process_generation").length > 0 &&
    /^project-[0-9a-f]{24}$/.test(str("project_id")) &&
    ["claude", "codex"].includes(str("provider")) &&
    v.required_first_action === "begin" &&
    /^run-[0-9a-f]{32}$/.test(str("run_id")) &&
    /^%[^\s]{1,126}$/.test(str("terminal_id"))
}

/**
 * Split one broker-authored metadata block out of a user turn. Quoted, fenced,
 * malformed, duplicated and non-user lookalikes remain ordinary visible prose.
 */
export function parseBoardWorkflowRecord(text: string, role: string): BoardWorkflowRecord | null {
  if (role !== "user" || typeof text !== "string") return null
  const candidates: { start: number; close: number; raw: string }[] = []
  let outsideOpenings = 0
  let cursor = 0
  while (cursor < text.length) {
    const start = text.indexOf(OPEN, cursor)
    if (start < 0) break
    const lineStart = start === 0 || text[start - 1] === "\n"
    const unfenced = lineStart && outsideFence(text, start)
    if (unfenced) outsideOpenings++
    const jsonStart = start + OPEN.length
    const close = text.indexOf(CLOSE, jsonStart)
    const end = close + CLOSE.length
    if (close >= 0 && unfenced && (end === text.length || text[end] === "\n") && !text.slice(jsonStart, close).includes("\n")) {
      candidates.push({ start, close: end, raw: text.slice(jsonStart, close) })
    }
    cursor = jsonStart
  }
  if (outsideOpenings !== 1 || candidates.length !== 1) return null
  const found = candidates[0]
  let metadata: unknown
  try {
    metadata = JSON.parse(found.raw)
  } catch {
    return null
  }
  if (!validMetadata(metadata)) return null
  let before = text.slice(0, found.start)
  // `wireText` inserts exactly one blank separator after a non-empty request; remove only that.
  if (before.endsWith("\n\n")) before = before.slice(0, -2)
  let visible = before + text.slice(found.close)
  if (!before && visible.startsWith("\n")) visible = visible.slice(1)
  return { text: visible, metadata, raw: found.raw }
}

/** Static, escaped disclosure markup. Raw agent metadata remains available without filling chat. */
export function boardWorkflowRecordHTML(
  record: BoardWorkflowRecord | null | undefined,
  options: { escape?: (text: string) => string; label?: string } = {},
): string {
  if (!record || !record.metadata || typeof options.escape !== "function") return ""
  const esc = options.escape
  const m = record.metadata
  const summary = [m.provider, m.coverage, m.input_kind].filter(Boolean).join(" · ")
  return `<details class="board-workflow-record"><summary><span>${esc(options.label || "Board record")}` +
    `</span><small>${esc(summary)}</small></summary><pre>${esc(record.raw)}</pre></details>`
}
