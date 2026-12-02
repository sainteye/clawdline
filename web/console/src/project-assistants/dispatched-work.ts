import type * as W from "@clawdline/contract"
import type {Words} from "./words"
import {hasExecutingDispatch} from "./working.ts"

/** Mirrors capacity.MaximumBotDispatchedStripRows (bots.dispatched_strip_rows). */
export const DispatchedStripRows = 5
/** Mirrors projectassistant.MaxWorkContinuations (bots.work_continuations). */
const MaxWorkContinuations = 3

export type DispatchedKind = "needsYou" | "running" | "queued" | "awaitingDispatcher"
export type DispatchedRow = {link: W.ProjectAssistantWorkLink; kind: DispatchedKind}

function kindOf(link: W.ProjectAssistantWorkLink): DispatchedKind | null {
  if (link.state === "waiting_for_person") return "needsYou"
  if (link.state === "awaiting_dispatcher") return "awaitingDispatcher"
  if (link.state === "executing") return "running"
  if (link.state === "accepted") return "queued"
  return null
}

const rank: Record<DispatchedKind, number> = {needsYou: 0, awaitingDispatcher: 1, running: 2, queued: 2}

/** Active dispatched Sessions by latest state: needs you, then running
 * or queued (longest first). */
export function dispatchedRows(links: readonly W.ProjectAssistantWorkLink[]): DispatchedRow[] {
  const latest = new Map<string, W.ProjectAssistantWorkLink>()
  for (const link of links) latest.set(link.id, link)
  const started = (row: DispatchedRow) => {
    const at = row.link.started_at ? Date.parse(row.link.started_at) : NaN
    return Number.isFinite(at) ? at : Infinity
  }
  return [...latest.values()].flatMap(link => {
    const kind = kindOf(link)
    return kind ? [{link, kind}] : []
  }).sort((a, b) => rank[a.kind] - rank[b.kind] || started(a) - started(b))
}

export function dispatchedCounts(rows: readonly DispatchedRow[]) {
  const awaitingDispatcher = rows.filter(row => row.kind === "awaitingDispatcher").length
  return {
    running: rows.filter(row => row.kind === "running" || row.kind === "queued").length,
    needsYou: rows.filter(row => row.kind === "needsYou").length,
    ...(awaitingDispatcher ? {awaitingDispatcher} : {}),
  }
}

export type DispatchedCounts = ReturnType<typeof dispatchedCounts>

/** The strip's line and list. The counts are the roster row's own
 * dispatched_work, which the daemon counts over every work link the Bot holds
 * (countDispatchedWork); the chat has loaded only a page of its own-chat links,
 * so it lists what it has and says how many more there are. An older source
 * without dispatched_work falls back to the loaded links. */
export function dispatchedStrip(links: readonly W.ProjectAssistantWorkLink[], work: W.ProjectAssistantDispatchedWork | undefined) {
  const all = dispatchedRows(links)
  const n = (v: unknown) => typeof v === "number" && Number.isSafeInteger(v) && v > 0 ? v : 0
  const awaitingDispatcher = n(work?.awaiting_dispatcher)
  const counts: DispatchedCounts = work
    ? {running: n(work.running), needsYou: n(work.needs_you), ...(awaitingDispatcher ? {awaitingDispatcher} : {})}
    : dispatchedCounts(all)
  const total = counts.running + counts.needsYou + (counts.awaitingDispatcher ?? 0)
  const rows = total > 0 ? all.slice(0, Math.min(DispatchedStripRows, total)) : []
  return {counts, rows, more: Math.max(0, total - rows.length), showWorking: hasExecutingDispatch(work)}
}

export function dispatchedMoreLabel(shownCount: number, more: number, w: Words) {
  if (more <= 0) return ""
  const template = shownCount > 0 ? w.dispatchedStripMore : w.dispatchedStripViewInSessions
  return template.replace("{count}", String(more))
}

export function workFollowUpLabel(link: W.ProjectAssistantWorkLink, w: Words, now: number) {
  if (link.state === "awaiting_dispatcher") {
    const deadline = Date.parse(link.review_deadline ?? "")
    if (deadline <= now) return w.workReportTimedOut
    if ((link.report_round ?? 0) > MaxWorkContinuations) return w.workFollowUpLimit
    return w.awaiting_dispatcher
  }
  return undefined
}

export function dispatchedReason(row: DispatchedRow, w: Words, now = Date.now()) {
  switch (row.kind) {
    case "needsYou": return w.dispatchedStateNeedsYou
    case "running": return row.link.delivery_unknown ? w.dispatchedStateDeliveryUnknown : w.dispatchedStateRunning
    case "queued": return w.dispatchedStateQueued
    case "awaitingDispatcher": return workFollowUpLabel(row.link, w, now)
  }
}
