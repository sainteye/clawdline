import type { ProjectAssistantReadTraceSummary, ProjectAssistantTrace } from "@clawdline/contract"
import { plainPreview } from "./BotRow"
import type { Words } from "./words"

/** Bounds shared with internal/domain/capacity (console.thread_progress_*). */
export const threadProgressBounds = {
  // No new step for this long marks a running clone as possibly stuck.
  stuckSeconds: 300,
  // Steps listed under the progress card before "show all".
  recentSteps: 3,
} as const

export type StepKind = "read" | "change" | "check" | "command" | "search" | "web" | "thought" | "plan" | "message" | "tool"
export type StepOutcome = "running" | "passed" | "failed" | "done"

export interface PlainStep {
  kind: StepKind
  /** One line in the person's words; never a raw shell command. */
  text: string
  outcome: StepOutcome
  /** Optional longer text for the expanded row (tool output, thought, plan). */
  detail?: string
}

const fill = (template: string, value: string) => template.replace("{name}", value)

function lastSegment(path: string) {
  const clean = path.replace(/[`"']/g, "").trim()
  const parts = clean.split(/[\\/]/).filter(Boolean)
  return parts.at(-1) ?? clean
}

const checkPattern = /\b(test|tests|check\.sh|check|vet|lint|tsc|typecheck|build|e2e|pytest|jest|vitest|gofmt)\b/i

/** Names a check without its arguments: "go test", "npm run check", "check.sh". */
function checkName(command: string) {
  const words = command.replace(/^[`$\s]+|`+$/g, "").trim().split(/\s+/)
  const named = words.find(word => /check\.sh|heavy\.sh/.test(word))
  if (named) return lastSegment(named)
  const head = words.slice(0, words[0] === "npm" || words[0] === "pnpm" || words[0] === "yarn" ? 3 : 2)
  return head.filter(word => !word.startsWith("-") && !word.includes("/")).join(" ") || words[0] || ""
}

function toolOutcome(status: string, complete: boolean, body: string): StepOutcome {
  if (status === "failed") return "failed"
  if (status === "completed") return /\b(FAIL|failed|error)\b/.test(body) && !/\bok\b|\bPASS\b|passed/.test(body) ? "failed" : "passed"
  return complete ? "done" : "running"
}

/** Says what one recorded step did in plain words: which file it read or
 * changed, which check ran and how it ended. Raw commands stay out of view. */
export function plainStep(trace: ProjectAssistantTrace, w: Words): PlainStep {
  const text = trace.text.trim()
  const category = trace.category
  if (category === "agent_thought_chunk" || category === "thought")
    return { kind: "thought", text: plainPreview(text).slice(0, 140), outcome: trace.complete ? "done" : "running", detail: text }
  if (category === "plan") return { kind: "plan", text: planSummary(text, w), outcome: trace.complete ? "done" : "running", detail: planDetail(text) }
  if (category === "agent_message_chunk")
    return { kind: "message", text: plainPreview(text).slice(0, 140), outcome: "done", detail: text }
  const [rawTitle = "", ...lines] = text.split("\n")
  const first = lines[0]?.trim() ?? ""
  const status = /^(completed|failed|in_progress|pending)$/.test(first) ? (lines.shift(), first) : ""
  const body = lines.join("\n").trim()
  const title = rawTitle.trim()
  const done = toolOutcome(status, trace.complete, body)
  const plain = done === "passed" ? "done" : done
  const read = /^(?:read|open file|view|cat)\s+(.+)$/i.exec(title)
  if (read) return { kind: "read", text: fill(w.threadStepRead, lastSegment(read[1])), outcome: plain, detail: body || undefined }
  const change = /^(?:edit|multiedit|write|create|update|apply patch|patch|delete)\s+(.+)$/i.exec(title)
  if (change) return { kind: "change", text: fill(w.threadStepChanged, lastSegment(change[1])), outcome: plain, detail: body || undefined }
  if (/^(?:grep|glob|find|search|rg)\b/i.test(title)) return { kind: "search", text: w.threadStepSearch, outcome: plain, detail: body || undefined }
  if (/^(?:web search|fetch|web fetch|browse|browser)\b/i.test(title)) return { kind: "web", text: w.threadStepWeb, outcome: plain, detail: body || undefined }
  const shell = /^(?:`(.+)`|(?:shell|terminal|bash|command|run)[: ]+(.+))$/i.exec(title)
  if (shell) {
    const command = (shell[1] ?? shell[2] ?? "").trim()
    if (checkPattern.test(command)) {
      const name = checkName(command)
      const said = done === "running" ? w.threadStepCheckRunning : done === "failed" ? w.threadStepCheckFailed : w.threadStepCheckPassed
      return { kind: "check", text: fill(said, name), outcome: done, detail: body || undefined }
    }
    const program = lastSegment(command.split(/\s+/)[0] ?? "")
    return { kind: "command", text: fill(w.threadStepCommand, program), outcome: plain, detail: body || undefined }
  }
  return { kind: "tool", text: plainPreview(title).slice(0, 120) || w.traceTool, outcome: plain, detail: body || undefined }
}

function planDetail(text: string) {
  try {
    const items: unknown = JSON.parse(text)
    if (Array.isArray(items)) return items.filter(item => !!item && typeof item.content === "string")
      .map(item => `- ${item.status === "completed" ? "✓" : item.status === "in_progress" ? "…" : "○"} ${item.content}`).join("\n")
  } catch {/* Older plan traces are ordinary text. */}
  return text
}

function planSummary(text: string, w: Words) {
  try {
    const items: unknown = JSON.parse(text)
    if (Array.isArray(items)) {
      const entries = items.filter((item): item is { content: string; status: string } => !!item && typeof item.content === "string")
      const current = entries.find(item => item.status === "in_progress") ?? entries.find(item => item.status === "pending")
      const done = entries.filter(item => item.status === "completed").length
      return w.threadPlanSummary.replace("{done}", String(done)).replace("{total}", String(entries.length))
        + (current ? ` · ${current.content}` : "")
    }
  } catch {/* Older plan traces are ordinary text. */}
  return plainPreview(text).slice(0, 140)
}

function time(value?: string) {
  const at = value ? Date.parse(value) : NaN
  return Number.isFinite(at) ? at : undefined
}

export interface ProgressFacts {
  /** Newest first, only steps that belong in the timeline. */
  steps: ProjectAssistantReadTraceSummary[]
  current?: ProjectAssistantReadTraceSummary
  /** The latest thinking or plan step, for the short summary line. */
  intent?: ProjectAssistantReadTraceSummary
  doneCount: number
  /** Milliseconds since the newest step changed; undefined for undated history. */
  lastActivityAt?: number
  currentStartedAt?: number
  stuck: boolean
}

/** What the progress card states about a running turn, from its trace summaries. */
export function progressFacts(rows: readonly ProjectAssistantReadTraceSummary[], now: number, eligible: (row: ProjectAssistantReadTraceSummary) => boolean): ProgressFacts {
  const steps = rows.filter(eligible)
  const current = steps.find(row => row.category !== "agent_thought_chunk" && row.category !== "thought" && row.category !== "plan") ?? steps[0]
  const intent = steps.find(row => row.category === "plan" || row.category === "agent_thought_chunk" || row.category === "thought")
  const doneCount = steps.filter(row => row.complete).length
  const dated = steps.map(row => time(row.updated_at) ?? time(row.started_at)).filter((at): at is number => at !== undefined)
  const lastActivityAt = dated.length ? Math.max(...dated) : undefined
  const currentStartedAt = current ? time(current.started_at) : undefined
  const stuck = lastActivityAt !== undefined && now - lastActivityAt > threadProgressBounds.stuckSeconds * 1000
  return { steps, current, intent, doneCount, lastActivityAt, currentStartedAt, stuck }
}

/** "12 秒" / "3 分 4 秒" / "1 小時 2 分" in the reader's language. */
export function elapsedText(ms: number, w: Words) {
  const seconds = Math.max(0, Math.floor(ms / 1000))
  if (seconds < 60) return w.threadElapsedSeconds.replace("{s}", String(seconds))
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return w.threadElapsedMinutes.replace("{m}", String(minutes)).replace("{s}", String(seconds % 60))
  return w.threadElapsedHours.replace("{h}", String(Math.floor(minutes / 60))).replace("{m}", String(minutes % 60))
}
