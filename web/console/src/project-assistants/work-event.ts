import type * as W from "@clawdline/contract"
import type { Words } from "./words"

/** How a work message reads at a glance: the icon draws the tone, the label names it. */
export type WorkTone = "done" | "failed" | "you" | "running" | "queued" | "review" | "reminder" | "blocked" | "unknown" | "neutral"

export type WorkEventView = {
  taskID: string
  /** The panel that gathers this event: its task, or the message alone when no task is named. */
  panel: string
  kind: W.ProjectAssistantWorkEventKind
  title: string
  round: number
  tone: WorkTone
  label: string
  summary: string
  commit: string
  files: string[]
  keep: string
}

type Parsed = Pick<W.ProjectAssistantWorkEvent, "task_id" | "kind" | "round" | "close_blocker">

// Messages written before work events existed name their task in the id the
// daemon gave them; the formats are fixed in internal/app/projectassistant.
function parseID(message: W.ProjectAssistantMessage): Parsed | undefined {
  const id = message.id
  let m = /^work-result-(.+)-report-(\d+)$/.exec(id)
  if (m) return { task_id: m[1]!, kind: "report", round: Number(m[2]) }
  m = /^work-child-reminder-(.+)-r(\d+)-[0-9a-f]+$/.exec(id)
  if (m) return { task_id: m[1]!, kind: "reminder", round: Number(m[2]) }
  m = /^work-root-reminder-(.+)-[0-9a-f]+$/.exec(id)
  if (m) return { task_id: m[1]!, kind: "reminder" }
  if (id.startsWith("work-close-blocked-")) {
    const task = /task (\S+)\. \//.exec(message.text)?.[1] ?? ""
    const code = /Close blocker \/ [^:]+: (\S+)/.exec(message.text)?.[1] ?? ""
    return { task_id: task, kind: "close_blocked", close_blocker: code }
  }
  m = /^work-result-(.+)$/.exec(id)
  if (m) return { task_id: m[1]!, kind: "result" }
  // An unrecognised work message is still a work event, just one without a task to gather it under.
  return { task_id: "", kind: "result" }
}

/** The worker's own words from an older report: the daemon appended its notes after a blank line. */
export function legacyWorkSummary(text: string): string {
  const cut = text.search(/\n\n(?:Attached report files \/ |Close decision: )/)
  return (cut < 0 ? text : text.slice(0, cut)).trim()
}

const successful = (status: string) => /^(success|ok|done)$/i.test(status.trim())

// The daemon's blocker codes come in families; each family has one plain sentence.
const blockerFamilies: [RegExp, keyof Words][] = [
  [/^work_landing_/, "workCloseBlockedFamily_landing"],
  [/^work_(checkout_|commit_not_on_target)/, "workCloseBlockedFamily_checkout"],
  [/^work_review_/, "workCloseBlockedFamily_review"],
  [/^work_acceptance_/, "workCloseBlockedFamily_acceptance"],
  [/^work_(session_replaced|assignment_changed|task_changed)$/, "workCloseBlockedFamily_changed"],
  [/^work_(execution_not_idle_or_unknown|activity_unreadable)$/, "workCloseBlockedFamily_activity"],
  [/^work_report_/, "workCloseBlockedFamily_report"],
]

function closeBlockedLine(code: string, w: Words): string {
  const key = `workCloseBlocked_${code}` as keyof Words
  if (code && key in w) return w[key]
  const family = blockerFamilies.find(([pattern]) => pattern.test(code))
  return family ? w[family[1]] : w.workCloseBlockedOther.replace("{code}", code || "–")
}

/**
 * Normalizes one work message. A message that carries its own event is read
 * as written; an older one is recovered from its id and the task's current
 * link, which knows only the latest round's outcome.
 */
export function workEventOf(message: W.ProjectAssistantMessage, links: ReadonlyMap<string, W.ProjectAssistantWorkLink>, w: Words): WorkEventView | undefined {
  if (message.kind !== "work") return undefined
  const event: Partial<W.ProjectAssistantWorkEvent> | undefined = message.work ?? parseID(message)
  if (!event?.kind) return undefined
  const link = event.task_id ? links.get(event.task_id) : undefined
  const legacy = !message.work
  const round = Number(event.round ?? 0)
  const title = event.title || link?.title || w.sessionTask
  let status = event.status ?? ""
  if (legacy && event.kind === "report" && link && Number(link.report_round ?? 0) === round) status = link.report_status ?? ""
  const state = event.state ?? (legacy && event.kind === "result" ? link?.state : undefined)
  const roundLabel = round > 0 ? w.workEventRound.replace("{round}", String(round)) : ""
  const join = (...parts: string[]) => parts.filter(Boolean).join(" · ")
  let tone: WorkTone = "neutral", label = "", summary = ""
  switch (event.kind) {
    case "report":
      summary = event.summary ?? legacyWorkSummary(message.text)
      if (!status) { label = join(roundLabel, w.workEventReport); break }
      tone = successful(status) ? "done" : "failed"
      label = join(roundLabel, tone === "done" ? w.workEventReturned : w.workEventNotPassed)
      break
    case "result": {
      summary = event.summary ?? legacyWorkSummary(message.text)
      const reason = event.failure_reason ?? (legacy ? link?.failure_reason : undefined)
      if (state === "completed" || state === "landed") {
        tone = "done"; label = state === "landed" ? w.workEventLanded : w.workEventDone
      } else if (state === "failed") {
        tone = "failed"; label = reason ? w.workEventNotStarted : w.workEventFailed
        if (reason && summary === "failed") summary = w[`workFailure_${reason}` as keyof Words] ?? ""
      } else if (state === "unknown") {
        tone = "unknown"; label = w.workEventUnknown
      }
      break
    }
    case "reminder": {
      const why = event.reminder ?? (legacy ? "idle" : "")
      tone = why === "delivery_unknown" ? "unknown" : "reminder"
      label = w[`workReminder_${why || "idle"}` as keyof Words] ?? w.workReminder_idle
      summary = w.workReminderNote
      break
    }
    case "close_blocked":
      tone = "blocked"; label = w.workCloseBlocked
      summary = closeBlockedLine(event.close_blocker ?? "", w)
      break
  }
  const files = (event.report_files ?? []).map(file => file.name)
  const close = event.close
  const keep = close && close.decision === "keep" && event.kind !== "close_blocked" ? close.reason || w.workKeepSession : ""
  return { taskID: event.task_id ?? "", panel: event.task_id || "message:" + message.id, kind: event.kind, title, round, tone, label, summary, commit: event.commit ?? "", files, keep }
}

/** What the task is doing now, for its live row and the strip above the composer. */
export function workLinkTone(link: W.ProjectAssistantWorkLink): WorkTone {
  switch (link.state) {
    case "accepted": return "queued"
    case "executing": return link.delivery_unknown ? "unknown" : "running"
    case "waiting_for_person": return "you"
    case "awaiting_dispatcher": return "review"
    case "completed": case "landed": return "done"
    case "failed": return "failed"
    default: return "unknown"
  }
}

export type TextPart = { text: string } | { hash: string }

/** Splits long hexadecimal identifiers out of a sentence so they can be drawn short. */
export function hashParts(text: string): TextPart[] {
  const out: TextPart[] = []
  let last = 0
  for (const m of text.matchAll(/\b[0-9a-f]{12,64}\b/g)) {
    if (!/[a-f]/.test(m[0]) || !/\d/.test(m[0])) continue
    if (m.index > last) out.push({ text: text.slice(last, m.index) })
    out.push({ hash: m[0] })
    last = m.index + m[0].length
  }
  if (last < text.length) out.push({ text: text.slice(last) })
  return out
}
