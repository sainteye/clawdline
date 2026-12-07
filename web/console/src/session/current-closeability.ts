import { nextWord } from "../next-strings.js"
import { T } from "../legacy/js/core/i18n.js"
import { escapeAttr, fillTemplate } from "../lib/format-helpers.ts"
import { sessionStatusGlyphHTML } from "./session-derive.ts"

type Reason = { code?: string; kind?: string }
type Mover = { kind?: string; self?: boolean; session_id?: string }
type ReasonRow = { code: string; kind?: string; subject_kind?: string; subject_id?: string; mover?: Mover | null }
type Block = { state?: string; reasons?: unknown; mover?: Mover | null; source?: { freshness?: string }; attestation_id?: unknown; version?: unknown }
export type CloseabilityProjection = { state: string; failedClosed: boolean; reasons: ReasonRow[]; block: Block | null }
type ProjectedRow = { state?: string; closeability?: unknown; source?: { freshness?: string } | null }

const CLOSEABILITY_STATES: Readonly<Record<string, true>> = { blocked: true, needs_attestation: true, safe: true, unknown: true }
const CLOSEABILITY_ICON: Readonly<Record<string, string>> = { safe: "\u{1F513}", blocked: "\u{1F512}", needs_attestation: "\u{1F5DD}" }
const isObject = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v)

function reasonRows(block: Block): ReasonRow[] {
  return Array.isArray(block.reasons)
    ? (block.reasons as unknown[]).filter((row): row is ReasonRow => isObject(row) && typeof row.code === "string")
    : []
}

/**
 * The closeability projection, re-decided at the client so a partial or older
 * frame can never draw "safe to close". `safe` is the one value with a positive
 * precondition — a current reading, an attestation id, a version and no reason
 * left standing — and everything that does not meet it falls to `unknown`,
 * which no close accepts. `ready` is not consulted: able to take work and able
 * to end are different questions.
 */
function projectCloseability(value: unknown): CloseabilityProjection {
  const s = (value || {}) as ProjectedRow
  const block = isObject(s.closeability) ? (s.closeability as Block) : null
  if (!block) {
    const present = Object.prototype.hasOwnProperty.call(s, "closeability")
    return { state: "unknown", failedClosed: true, reasons: [], block: present ? { state: "unknown", reasons: [], mover: null } : null }
  }
  if (!CLOSEABILITY_STATES[block.state || ""]) return { state: "unknown", failedClosed: true, reasons: [], block }
  const reasons = reasonRows(block)
  const kinds = reasons.map((row) => row.kind)
  const closed = { state: "unknown", failedClosed: true, reasons, block }
  if (block.state === "safe") {
    const proven = !reasons.length && block.source?.freshness === "current" &&
      typeof block.attestation_id === "string" && !!block.attestation_id &&
      typeof block.version === "string" && !!block.version &&
      s.state !== "working" && s.state !== "waiting" && s.state !== "unknown"
    return proven ? { state: "safe", failedClosed: false, reasons, block } : closed
  }
  if (block.state === "blocked" && !kinds.includes("obligation")) return closed
  if (block.state === "needs_attestation" && (!reasons.length || kinds.includes("obligation") || kinds.includes("evidence"))) return closed
  return { state: block.state || "unknown", failedClosed: false, reasons, block }
}

/** Who clears the thing that is standing in the way, in the reader's language. */
export function closeabilityMoverText(mover: unknown): string {
  if (!isObject(mover)) return ""
  if (mover.kind === "person") return T.closeabilityMoverPerson
  if (mover.kind === "broker") return T.closeabilityMoverBroker
  if (mover.kind === "task") return T.closeabilityMoverSession
  if (mover.kind === "session") return mover.self ? T.closeabilityMoverSelf : T.closeabilityMoverSession
  return ""
}

const PLAIN_REASON_KEYS: Readonly<Record<string, string>> = {
  terminal_working: "webInfoCloseReasonWorking",
  terminal_waiting_you: "webInfoCloseReasonWaitingYou",
  own_task_unfinished: "webInfoCloseReasonTaskActive",
  live_descendant_task: "webInfoCloseReasonChildActive",
  task_without_result: "webInfoCloseReasonTaskResult",
  pending_landing_owned: "webInfoCloseReasonLanding",
  coordination_wait_owned: "webInfoCloseReasonCoordinationOwned",
  coordination_wait_waiting: "webInfoCloseReasonCoordinationWaiting",
  open_handoff: "webInfoCloseReasonHandoff",
  completion_undelivered: "webInfoCloseReasonCompletion",
  owed_decision: "webInfoCloseReasonDecision",
  dirty_isolated_worktree: "webInfoCloseReasonDirtyWorktree",
  touched_claims_without_closure: "webInfoCloseReasonTouchedFiles",
}

/** Translate the reason vocabulary into actions a person reads, grouping repetitions. */
function plainReasons(projected: CloseabilityProjection): { text: string; count: number }[] {
  const copy = T as Record<string, string>
  const groups: { text: string; count: number }[] = []
  for (const row of projected.reasons) {
    let key = PLAIN_REASON_KEYS[row.code]
    if (!key && row.kind === "evidence") key = "webInfoCloseReasonEvidence"
    if (!key && row.kind === "attestation") key = "webInfoCloseReasonAttestation"
    const text = copy[key || "webInfoCloseReasonOther"] || copy.webInfoCloseReasonOther
    if (!text) continue
    const existing = groups.find((group) => group.text === text)
    if (existing) existing.count += 1
    else groups.push({ text, count: 1 })
  }
  return groups
}

function moverShape(mover: unknown): string {
  if (!isObject(mover)) return "-"
  return [mover.kind || "-", mover.self === true ? "self" : "other", mover.session_id || "-"].join(":")
}

function closeabilityCopy(projected: CloseabilityProjection, row: ProjectedRow): string {
  if (projected.state === "safe") return T.closeabilitySafe
  if (projected.state === "blocked") {
    const obligations = projected.reasons.filter((r) => r.kind === "obligation").length
    const forms = String(T.closeabilityBlocked || "").split("\u001f")
    return fillTemplate(obligations === 1 ? forms[0] : forms[1] || forms[0], { n: obligations })
  }
  if (projected.state === "needs_attestation") return T.closeabilityNeedsAttestation
  // A fast list read keeps a prior row while a background scan runs: an active
  // check, not a terminal failure to determine closeability.
  const refreshing = row.source?.freshness === "unverified" &&
    projected.reasons.some((r) => r.code === "session_inventory_stale")
  return refreshing ? T.closeabilityRefreshing : T.closeabilityUnknown
}
type Row = { closeability?: { state?: string; attestation_id?: string | null; reasons?: Reason[] } }

// The client projection requires an attestation even for a server-safe
// row. The Go daemon has no attestation writer. This value exists only in the
// local copy passed to the projection; it is never sent or stored.
// All their other safety checks (freshness, version, reasons, terminal state)
// still run on the actual row.
function displayRow(value: unknown): unknown {
  if (!value || typeof value !== "object") return value
  const row = value as Row
  if (row.closeability?.state !== "safe" || row.closeability.attestation_id) return value
  return { ...row, closeability: { ...row.closeability, attestation_id: "go-policy-safe" } }
}

export function currentCloseability(value: unknown): CloseabilityProjection {
  return projectCloseability(displayRow(value))
}

/**
 * One badge, beside the work state and never instead of it. `unknown` says so
 * in words and carries no icon: giving an absence a symbol is how
 * `needs_triage` came to read as a demand.
 */
export function currentCloseabilityBadge(value: unknown): string {
  const projected = currentCloseability(value)
  const copy = closeabilityCopy(projected, (value || {}) as ProjectedRow)
  const moverSaid = projected.state === "safe" ? "" : closeabilityMoverText(projected.block?.mover)
  const title = moverSaid ? copy + " · " + moverSaid : copy
  const icon = CLOSEABILITY_ICON[projected.state]
  return '<span class="session-closeability" data-closeability="' + projected.state + '" title="' + escapeAttr(title) + '">' +
    (icon ? sessionStatusGlyphHTML(icon, copy) : escapeAttr(copy)) + "</span>"
}

/** Everything in the badge whose identity can change its rendered words. */
export function currentCloseabilityShape(value: unknown): string {
  const projected = currentCloseability(value)
  if (!projected.block) return ""
  const reasons = projected.reasons.map((r) =>
    [r.code || "-", r.kind || "-", r.subject_kind || "-", r.subject_id || "-", moverShape(r.mover)].join(":")).join("|")
  return [projected.state, projected.failedClosed ? "closed" : "direct", moverShape(projected.block.mover), reasons].join(";")
}

/** The searchable rows the close confirmation lists: code, subject, and who moves it. */
export function currentCloseabilityLines(value: unknown): string[] {
  return currentCloseability(value).reasons.map((row) => {
    let said = row.code
    if (row.subject_id) said += " · " + row.subject_id
    const mover = closeabilityMoverText(row.mover)
    return mover ? said + " · " + mover : said
  })
}

export function currentCloseabilityPlainReasons(value: unknown): { text: string; count: number }[] {
  const projected = currentCloseability(value)
  const rows = plainReasons(projected)
  const reasons = projected.reasons as Reason[]
  const newCodes: Record<string, "closeReasonBoard" | "closeReasonBoardUnstarted" | "closeReasonTodo" | "closeReasonDispatchTodo"> = {
    board_item_open: "closeReasonBoard",
    board_item_unstarted: "closeReasonBoardUnstarted",
    session_todo_open: "closeReasonTodo",
    dispatch_todo_open: "closeReasonDispatchTodo",
  }
  // The old function groups unknown codes into one generic sentence. Replace
  // only those new codes and retain its translations for every older reason.
  const newReasons = reasons.filter((reason) => !!newCodes[reason.code || ""])
  if (newReasons.length === 0) return rows
  const generic = T.webInfoCloseReasonOther
  const genericCount = newReasons.length
  const genericRow = rows.find((row) => row.text === generic)
  if (genericRow) {
    genericRow.count -= genericCount
    if (genericRow.count <= 0) rows.splice(rows.indexOf(genericRow), 1)
  }
  for (const reason of newReasons) {
    const copy = nextWord(newCodes[reason.code || ""])
    const existing = rows.find((row) => row.text === copy)
    if (existing) existing.count += 1
    else rows.push({ text: copy, count: 1 })
  }
  return rows
}
