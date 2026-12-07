// Pure, explicit-parameter TypeScript derivation helpers migrated from
// legacy/js/view/derive.js. Every function takes sessions, tasks, and copy
// explicitly and never reads the mutable global singleton S.

import { escapeAttr, fillTemplate } from "../lib/format-helpers.ts"

const SESSION_WORK_STATES: Readonly<Record<string, true>> = {
  ready: true,
  working: true,
  holding: true,
  waiting_you: true,
  waiting_session: true,
  unknown: true,
  milestone_complete: true,
  work_complete: true,
}

export interface DeriveCopy {
  readonly sessionWorkSelfStated?: string
  readonly sessionWorkOwed?: string
  readonly sessionWorkAwaitingMore?: string
  readonly sessionWorkAwaitingAcceptance?: string
  readonly sessionWorkComplete?: string
  readonly sessionWorkReported?: string
  readonly sessionWorkMilestone?: string
  readonly sessionWorkAcceptanceUnknown?: string
  readonly sessionWorkReady?: string
  readonly sessionWorkHolding?: string
  readonly sessionWorkUnknown?: string
  readonly sessionTurnEndedUnreported?: string
  readonly sessionWorkIdleUnreported?: string
  readonly webTaskRoot?: string
  readonly webTaskTasks?: string
  readonly webTaskRunning?: string
  readonly webTaskDone?: string
  readonly webTaskFailed?: string
}

export interface DeriveTaskLike {
  readonly id?: string
  readonly state?: string
  readonly title?: string
  readonly created?: number
  readonly finishedAt?: number | null
  readonly callback_intent?: string
  readonly child?: { readonly terminalId?: string | null } | null
  readonly root?: { readonly terminalId?: string | null } | null
}

export interface RootAssignmentLike {
  readonly ownership: "independent_root"
  readonly id: string
  readonly label: string
  readonly state?: string
}

export interface DeriveSessionLike {
  readonly id?: string
  readonly state?: string
  readonly provider_block?: string
  readonly work_state?: string
  readonly work_provenance?: string
  readonly work_note?: string
  readonly work_moved_by?: string
  readonly work_person_needed?: boolean
  readonly coordination?: {
    readonly waitingOn?: readonly unknown[]
    readonly waitedOnBy?: readonly unknown[]
  } | null
  readonly disposition?: {
    readonly scope?: string
    readonly taskId?: string
    readonly evidence?: string
    readonly title?: string
  } | null
  readonly acceptance?: {
    readonly state?: string
    readonly title?: string
    readonly count?: number
  } | null
  readonly owed?: {
    readonly note?: string
    readonly since?: number
    readonly person_needed?: boolean
  } | null
  readonly activity?: { readonly known?: boolean } | null
  readonly root_assignment?: unknown
}

export interface WorkStateProjection {
  readonly state: string
  readonly failedClosed: boolean
}

export interface SessionReceiptCopy {
  readonly label: string
  readonly detail: string
  readonly acceptance: string
}

export interface FeatureRootChip {
  readonly text: string
  readonly title: string
  readonly live: boolean
  readonly childCount: number
}

/**
 * Separate flex child for decorative platform emoji beside localized status
 * copy so iOS line-height clipping never shaves the glyph top.
 */
export function sessionStatusGlyphHTML(icon: string, copy: string): string {
  return (
    '<span class="session-status-glyph" aria-hidden="true">' +
    escapeAttr(icon) +
    '</span><span class="session-status-label">' +
    escapeAttr(copy) +
    "</span>"
  )
}

/** Still going: queued, spawning, or briefed. */
export function taskLive(t: DeriveTaskLike | null | undefined): boolean {
  return !!t && (t.state === "queued" || t.state === "spawning" || t.state === "briefed")
}

/** Whether a task still decides where its child's row sits in the list. */
export function taskShaping(
  t: DeriveTaskLike | null | undefined,
  sessions: readonly { readonly id?: string }[] | null | undefined,
): boolean {
  if (taskLive(t)) return true
  if (!t || !t.finishedAt || !t.child || !t.child.terminalId) return false
  const id = t.child.terminalId
  return Array.isArray(sessions) && sessions.some((s) => s.id === id)
}

/** The task a session is the child of; live tasks beat finished, freshest wins. */
export function taskOfChild<T extends DeriveTaskLike>(
  id: string,
  tasks: readonly T[] | null | undefined,
): T | null {
  if (!Array.isArray(tasks)) return null
  let best: T | null = null
  for (const t of tasks) {
    if (!t || !t.child || t.child.terminalId !== id) continue
    if (!best) {
      best = t
      continue
    }
    if (taskLive(t) && !taskLive(best)) {
      best = t
      continue
    }
    if (taskLive(best) && !taskLive(t)) continue
    if ((t.created || 0) >= (best.created || 0)) best = t
  }
  return best
}

/** The tasks a session is the root of, among tasks still shaping the list. */
export function tasksOfRoot<T extends DeriveTaskLike>(
  id: string | undefined,
  tasks: readonly T[] | null | undefined,
  sessions: readonly { readonly id?: string }[] | null | undefined,
): T[] {
  if (!id || !Array.isArray(tasks)) return []
  return tasks.filter((t) => taskShaping(t, sessions) && t.root?.terminalId === id)
}

/** One word for where a task got to (cancelled and timed out fold into failed). */
export function taskWord(t: DeriveTaskLike | null | undefined, copy: DeriveCopy): string {
  if (taskLive(t)) return copy.webTaskRunning ?? ""
  return t && t.state === "success" ? (copy.webTaskDone ?? "") : (copy.webTaskFailed ?? "")
}

/** Broker-proved independent Feature Root assignment, or null. */
export function rootAssignmentOf(
  session: DeriveSessionLike | null | undefined,
): RootAssignmentLike | null {
  const value = session?.root_assignment
  if (!value || typeof value !== "object" || Array.isArray(value)) return null
  const r = value as Record<string, unknown>
  if (
    r.ownership !== "independent_root" ||
    typeof r.id !== "string" ||
    !r.id ||
    typeof r.label !== "string" ||
    !r.label
  ) {
    return null
  }
  return {
    ownership: "independent_root",
    id: r.id,
    label: r.label,
    state: typeof r.state === "string" ? r.state : undefined,
  }
}

/** Executable Feature Root chip decision, or null when terminal/absent. */
export function featureRootChip(
  session: DeriveSessionLike | null | undefined,
  tasks: readonly DeriveTaskLike[] | null | undefined,
  sessions: readonly { readonly id?: string }[] | null | undefined,
  copy: DeriveCopy,
): FeatureRootChip | null {
  const root = rootAssignmentOf(session)
  if (!root || root.state === "failed" || root.state === "inactive") return null
  const live = tasksOfRoot(session?.id, tasks, sessions).filter(taskLive)
  const text = (copy.webTaskRoot ?? "") + " · " + live.length
  let title = root.label + " · " + String(root.state)
  if (live.length) {
    title +=
      "\n" +
      (copy.webTaskTasks ?? "") +
      ": " +
      live.map((task) => task.title || task.id || "").join(" · ")
  }
  return { text, title, live: true, childCount: live.length }
}

/** Bounded account of a Session-authored peer handoff, or "" when incomplete. */
export function selfReportedPeerWaitCopy(
  session: DeriveSessionLike | null | undefined,
  copy: DeriveCopy,
): string {
  if (
    !session ||
    session.work_provenance !== "self" ||
    !session.work_note ||
    !session.work_moved_by ||
    session.work_person_needed !== false
  ) {
    return ""
  }
  return session.work_moved_by + " · " + session.work_note + " · " + (copy.sessionWorkSelfStated ?? "")
}

/**
 * Safety-precedence work-state projection, repeated client-side so partial or
 * mixed-version frames fail closed to unknown rather than showing conflicting states.
 */
export function projectSessionWorkState(
  rawSession: DeriveSessionLike | null | undefined,
  tasks: readonly DeriveTaskLike[] | null | undefined,
  sessions: readonly { readonly id?: string }[] | null | undefined,
): WorkStateProjection {
  const s = rawSession || {}
  if (s.provider_block === "model_capacity") return { state: "waiting_you", failedClosed: false }
  if (s.state === "waiting") return { state: "waiting_you", failedClosed: false }
  if (s.state === "working") return { state: "working", failedClosed: false }
  const coordination = s.coordination || {}
  if ((coordination.waitingOn || []).length || (coordination.waitedOnBy || []).length) {
    return { state: "waiting_session", failedClosed: false }
  }
  if (s.state === "unknown") return { state: "unknown", failedClosed: false }
  if (!s.work_state || !SESSION_WORK_STATES[s.work_state]) {
    return { state: "unknown", failedClosed: true }
  }
  if (s.work_state === "waiting_you" || s.work_state === "working") {
    return { state: "unknown", failedClosed: true }
  }
  if (s.work_state === "waiting_session") {
    const declaredWait =
      s.work_provenance === "self" &&
      !!s.work_note &&
      !!s.work_moved_by &&
      s.work_person_needed === false
    return declaredWait || tasksOfRoot(s.id, tasks, sessions).some(taskLive)
      ? { state: "waiting_session", failedClosed: false }
      : { state: "unknown", failedClosed: true }
  }
  if (s.work_state === "holding" && s.work_provenance !== "self") {
    return { state: "unknown", failedClosed: true }
  }
  if (s.work_state === "milestone_complete" || s.work_state === "work_complete") {
    const disposition = s.disposition || {}
    const taskMilestone =
      s.work_state === "milestone_complete" &&
      disposition.scope === "task" &&
      !!disposition.taskId &&
      disposition.evidence === "authenticated_task_delivery"
    const sessionMilestone =
      s.work_state === "milestone_complete" &&
      disposition.scope === "session" &&
      disposition.evidence === "authenticated_session_delivery"
    const taskClosure =
      s.work_state === "work_complete" &&
      disposition.scope === "task" &&
      !!disposition.taskId &&
      disposition.evidence === "broker_verified_target_landing"
    const sessionClosure =
      s.work_state === "work_complete" &&
      disposition.scope === "session" &&
      disposition.evidence === "broker_verified_target_landing"
    if (!taskMilestone && !sessionMilestone && !taskClosure && !sessionClosure) {
      return { state: "unknown", failedClosed: true }
    }
  }
  return { state: s.work_state, failedClosed: false }
}

function owedAge(since: number | undefined, nowSec: number): string {
  if (!since) return ""
  const seconds = Math.floor(nowSec) - since
  if (seconds < 3600) return ""
  if (seconds < 172800) return Math.floor(seconds / 3600) + "h"
  return Math.floor(seconds / 86400) + "d"
}

export function owedBadgeHTML(
  session: DeriveSessionLike | null | undefined,
  copy: DeriveCopy,
  nowSec: number = Date.now() / 1000,
): string {
  const owed = session?.owed
  if (!owed || typeof owed !== "object" || Array.isArray(owed)) return ""
  let text = owed.note || copy.sessionWorkOwed || ""
  const age = owedAge(owed.since, nowSec)
  if (age) text += " · " + age
  return (
    '<span class="session-work-owed" data-person-needed="' +
    (owed.person_needed === false ? "no" : "yes") +
    '" title="' +
    escapeAttr(text) +
    '">' +
    sessionStatusGlyphHTML("📥", text) +
    "</span>"
  )
}

export function sessionReceiptCopy(
  session: DeriveSessionLike | null | undefined,
  state: string,
  copy: DeriveCopy,
): SessionReceiptCopy {
  const disposition = session?.disposition || {}
  const own = disposition.scope === "session"
  const acceptance =
    own && session?.acceptance && typeof session.acceptance === "object"
      ? session.acceptance
      : null
  let kind =
    acceptance &&
    (acceptance.state === "pending" ||
      acceptance.state === "none" ||
      acceptance.state === "unknown")
      ? acceptance.state
      : ""
  if (kind === "pending" && acceptance?.title) {
    const more =
      (acceptance.count ?? 0) > 1
        ? " · " + fillTemplate(copy.sessionWorkAwaitingMore, { n: acceptance.count })
        : ""
    return {
      label: copy.sessionWorkAwaitingAcceptance ?? "",
      detail: acceptance.title + more,
      acceptance: kind,
    }
  }
  if (own && kind !== "none") kind = "unknown"
  const label =
    state === "work_complete"
      ? (copy.sessionWorkComplete ?? "")
      : own
        ? (copy.sessionWorkReported ?? "")
        : (copy.sessionWorkMilestone ?? "")
  let detail = disposition.title || ""
  if (kind === "unknown") {
    detail = (detail ? detail + " · " : "") + (copy.sessionWorkAcceptanceUnknown ?? "")
  }
  return { label, detail, acceptance: kind }
}

export function sessionWorkStateHTML(
  session: DeriveSessionLike | null | undefined,
  tasks: readonly DeriveTaskLike[] | null | undefined,
  sessions: readonly { readonly id?: string }[] | null | undefined,
  copy: DeriveCopy,
  nowSec: number = Date.now() / 1000,
): string {
  const projected = projectSessionWorkState(session, tasks, sessions)
  let said = ""
  if (projected.state === "milestone_complete" || projected.state === "work_complete") {
    const receipt = sessionReceiptCopy(session, projected.state, copy)
    const title = receipt.detail ? receipt.label + " · " + receipt.detail : receipt.label
    const count = projected.state === "work_complete" ? 2 : 1
    let checks = ""
    for (let i = 0; i < count; i++) {
      checks += '<span class="session-work-check" aria-hidden="true"></span>'
    }
    said =
      '<span class="session-work-completion" data-work-state="' +
      projected.state +
      '" data-acceptance="' +
      receipt.acceptance +
      '"><span class="session-work-mark" role="img" aria-label="' +
      escapeAttr(title) +
      '" title="' +
      escapeAttr(title) +
      '">' +
      checks +
      '</span><span class="session-work-copy"' +
      ' data-work-state="' +
      projected.state +
      '" aria-hidden="true">' +
      escapeAttr(title) +
      "</span></span>"
  } else if (projected.state === "ready" || projected.state === "holding") {
    const icon = projected.state === "ready" ? "📭" : "🔜"
    let text =
      session?.work_note ||
      (projected.state === "ready" ? (copy.sessionWorkReady ?? "") : (copy.sessionWorkHolding ?? ""))
    if (session?.work_provenance === "self") {
      text += " · " + (copy.sessionWorkSelfStated ?? "")
    }
    said =
      '<span class="session-work-copy" data-work-state="' +
      projected.state +
      '" title="' +
      escapeAttr(text) +
      '">' +
      sessionStatusGlyphHTML(icon, text) +
      "</span>"
  } else if (projected.state === "unknown") {
    let unknownCopy = copy.sessionWorkUnknown ?? ""
    if (session && session.state === "idle" && !projected.failedClosed) {
      unknownCopy = session.activity?.known
        ? (copy.sessionTurnEndedUnreported ?? "")
        : (copy.sessionWorkIdleUnreported ?? "")
    }
    said =
      '<span class="session-work-copy" data-work-state="unknown" title="' +
      escapeAttr(unknownCopy) +
      '">' +
      escapeAttr(unknownCopy) +
      "</span>"
  }
  return said + owedBadgeHTML(session, copy, nowSec)
}
