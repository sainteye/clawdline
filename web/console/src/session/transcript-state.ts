import type {
  SessionAgent,
  SessionRow,
  TranscriptActivity,
  TranscriptEntry,
  TranscriptFileChange,
  TranscriptPage,
  TranscriptPlanStep,
} from "@clawdline/contract"
import { joinTranscript } from "./history.ts"
import type { PendingSend } from "./pending.ts"

/** The mark an `AskUserQuestion` call's text starts with. */
export const ASK_MARK = "\u0001ask\u0001"

export interface Question {
  header: string
  text: string
  multi: boolean
  options: { label: string; note: string }[]
}

/** One entry as the wire has it, with its questions read once. */
export type Entry = TranscriptEntry & { ask?: Question[] | null }

export type Block =
  | { kind: "native"; rows: Entry[] }
  | { kind: "entry"; rows: Entry[] }
  | { kind: "run"; rows: Entry[]; live: boolean }
  | { kind: "explored"; rows: Entry[] }
  | { kind: "ask"; rows: Entry[] }

export interface EarlierPages {
  base: TranscriptPage
  // Newest older page first; rendering reverses this order.
  pages: TranscriptPage[]
}

export interface JumpState {
  shown: boolean
  fresh: boolean
}

export function toggleFoldExpanded(
  expanded: Record<string, boolean>,
  key: string,
  defaultOpen = false,
): Record<string, boolean> {
  const open = defaultOpen ? expanded[key] !== false : !!expanded[key]
  const next = { ...expanded }
  if (!defaultOpen && open) delete next[key]
  else next[key] = !open
  return next
}

export function mergeTranscriptEntries(data: TranscriptPage | null | undefined, earlier: EarlierPages | null): Entry[] {
  if (!data) return []
  if (!earlier) return data.entries.map((e) => ({ ...e }))
  const retained = [...earlier.pages].reverse().flatMap((page) => page.entries).concat(earlier.base.entries)
  return joinTranscript(retained, data.entries).map((e) => ({ ...e }))
}

export function appendEarlierPage(
  earlier: EarlierPages | null,
  base: TranscriptPage,
  page: TranscriptPage,
): EarlierPages {
  return {
    base: earlier?.base ?? base,
    pages: [...(earlier?.pages ?? []), page],
  }
}

export function applyRefreshedEarlierPages(
  earlier: EarlierPages | null,
  fresh: ReadonlyMap<number, TranscriptPage>,
): EarlierPages | null {
  if (!earlier) return earlier
  return {
    base: fresh.get(earlier.base.readBefore ?? 0) ?? earlier.base,
    pages: earlier.pages.map((page) => fresh.get(page.readBefore ?? 0) ?? page),
  }
}

export function computeTranscriptFollow(input: {
  cards: readonly Pick<PendingSend, "state" | "sentAt">[]
  protocolOwned: boolean
  previousNativeSendAt: number
  now: number
  followWindowMs: number
}): { nextNativeSendAt: number; newestSendAt: number; following: boolean } {
  const cardSendAt = input.cards.reduce((at, card) => (card.state !== "failed" && card.sentAt > at ? card.sentAt : at), 0)
  const nextNativeSendAt = input.protocolOwned ? Math.max(input.previousNativeSendAt, cardSendAt) : input.previousNativeSendAt
  const newestSendAt = Math.max(cardSendAt, nextNativeSendAt)
  const following =
    input.cards.some((card) => card.state !== "failed") ||
    (nextNativeSendAt > 0 && input.now - nextNativeSendAt < input.followWindowMs)
  return { nextNativeSendAt, newestSendAt, following }
}

export function transcriptWaitingSince(input: {
  failingSince: number | null
  pending: boolean
  hasData: boolean
  initialReadAt: number
}): number | null {
  if (input.failingSince === null) return input.pending ? input.initialReadAt : null
  return input.hasData ? input.failingSince : Math.min(input.initialReadAt, input.failingSince)
}

export function transcriptRowMovedKey(input: {
  agentId?: string
  agentRow?: Pick<SessionAgent, "at" | "state">
  agentTimed: boolean
  session?: Pick<SessionRow, "activity" | "state"> | null
}): string {
  if (input.agentId) {
    return input.agentRow && input.agentTimed ? `${input.agentRow.at}:${input.agentRow.state}` : ""
  }
  return `${input.session?.activity?.at ?? ""}:${input.session?.activity?.reply_at ?? ""}:${input.session?.state ?? ""}`
}

export function transcriptDrawnSignature(input: {
  data: Pick<TranscriptPage, "signature"> | null | undefined
  cards: readonly Pick<PendingSend, "token" | "state">[]
  working: boolean
}): string | null | undefined {
  if (!input.data) return undefined
  if (!input.data.signature) return null
  const pendingSignature = input.cards.map((card) => card.token + ":" + card.state).join(",")
  return input.data.signature + "|" + pendingSignature + (input.working ? "|working" : "")
}

export function settleJumpState(was: JumpState, next: JumpState): JumpState {
  return was.shown === next.shown && was.fresh === next.fresh ? was : next
}

export function transcriptScrollDestination(input: {
  newestFirst: boolean
  scrollHeight: number
  clientHeight: number
  scrollTop: number
}): { end: number; preJumpTop: number | null } {
  const end = input.newestFirst ? 0 : input.scrollHeight - input.clientHeight
  const preJumpTop =
    Math.abs(end - input.scrollTop) > input.clientHeight * 1.5
      ? input.newestFirst
        ? end + input.clientHeight
        : end - input.clientHeight
      : null
  return { end, preJumpTop }
}

export function nativeRunLength(entries: readonly TranscriptEntry[], at: number): number {
  const first = entries[at]
  const source = first.activity?.agentID || ""
  const reads = (e: TranscriptEntry) => e.tool === "read" || e.tool === "search"
  if (!first.activity || (!source && !reads(first))) return 1
  let end = at + 1
  while (end < entries.length) {
    const entry = entries[end]
    if (entry.role !== "tool" || !entry.activity || (entry.activity.agentID || "") !== source || (!source && !reads(entry))) break
    end++
  }
  return end - at
}

/** `worthDrawing`: prose always, a named call always, other tool output only with a letter or digit in it. */
export function worthDrawing(e: Entry): boolean {
  if (e.role !== "tool") return true
  if (e.tool) return true
  const text = String(e.text ?? "").trim()
  return text.length > 0 && /[\p{L}\p{N}]/u.test(text)
}

export function fileChangesOf(e: Entry): TranscriptFileChange[] | null {
  if (!e || e.role !== "tool" || !Array.isArray(e.fileChanges)) return null
  const changes = e.fileChanges.filter((c) => c && typeof c.path === "string" && c.path.length > 0)
  return changes.length ? changes : null
}

const PLAN_STATUSES: Record<string, true> = { pending: true, inProgress: true, completed: true }

export function planOf(e: Entry): TranscriptPlanStep[] | null {
  if (!e || e.role !== "tool" || !Array.isArray(e.plan)) return null
  const steps = e.plan.filter(
    (s) => s && typeof s.step === "string" && s.step.length > 0 && Object.prototype.hasOwnProperty.call(PLAN_STATUSES, s.status),
  )
  return steps.length ? steps : null
}

export function activityOf(e: Entry): TranscriptActivity | null {
  if (!e || e.role !== "tool" || !e.activity || typeof e.activity !== "object") return null
  const kind = e.activity.kind
  if (kind !== "called" && kind !== "explored") return null
  if (kind === "explored" && !Array.isArray(e.activity.actions)) return null
  return e.activity
}

export function firstLine(text: string): string {
  const line = String(text ?? "").split("\n")[0].replace(/\s+/g, " ").trim()
  return line || "…"
}

/** `foldedRunDescription`: the provider once, shell commands counted, other names as they are. The original's English. */
export function foldedRunDescription(names: string[]): string {
  const unique = (values: string[]) => values.filter((v, i) => values.indexOf(v) === i)
  let providers: string[] = []
  let shellCount = 0
  let others: string[] = []
  for (const name of names) {
    const match = /^mcp__(.+?)__/.exec(name)
    if (match) providers.push(match[1])
    else if (name === "Bash") shellCount += 1
    else others.push(name)
  }
  const parts: string[] = []
  providers = unique(providers)
  others = unique(others)
  if (providers.length) parts.push("Called " + providers.join(" · "))
  if (shellCount) parts.push("ran " + shellCount + " shell command" + (shellCount === 1 ? "" : "s"))
  if (others.length) parts.push(others.join(" · "))
  return parts.join(", ")
}

/**
 * `foldKey`: FNV-1a over name and text — and a patch's or an activity's
 * payload — so an opened run stays open across redraws.
 */
export function foldKey(run: Entry[]): string {
  let hash = 0x811c9dc5
  for (const e of run) {
    let text = (e.tool || "") + "\u0001" + (e.text || "")
    if (Array.isArray(e.fileChanges)) text += "\u0001" + JSON.stringify(e.fileChanges)
    if (e.detail) text += "\u0001" + e.detail.reference
    if (e.activity && typeof e.activity === "object") text += "\u0001" + JSON.stringify(e.activity)
    for (let i = 0; i < text.length; i++) hash = Math.imul(hash ^ text.charCodeAt(i), 0x01000193)
  }
  return (hash >>> 0).toString(36)
}

/** `askOf`: the questions in a marked call, `[]` when the mark does not parse, null otherwise. */
export function askOf(e: Entry): Question[] | null {
  if (!e || e.role !== "tool" || !e.tool) return null
  if (e.ask === undefined) e.ask = parseAsk(e.text)
  return e.ask
}

export function parseAsk(text: string): Question[] | null {
  const s = String(text ?? "")
  if (s.slice(0, ASK_MARK.length) !== ASK_MARK) return null
  let rows: unknown = null
  try {
    rows = JSON.parse(s.slice(ASK_MARK.length))
  } catch {
    rows = null
  }
  if (!Array.isArray(rows) || !rows.length) return []
  return rows.map((raw) => {
    const row = (raw || {}) as Record<string, unknown>
    const list = Array.isArray(row.o) ? row.o : []
    const options = []
    for (const item of list) {
      const o = (item || {}) as Record<string, unknown>
      if (typeof o.l !== "string" || !o.l) continue
      options.push({ label: o.l, note: typeof o.d === "string" ? o.d : "" })
    }
    return {
      header: typeof row.h === "string" ? row.h : "",
      text: typeof row.q === "string" ? row.q : "",
      multi: row.m === true,
      options,
    }
  })
}

/**
 * One message, one question, one structured card, or one whole run of tool
 * calls per block; the last run is live while the session works.
 */
export function blocksOf(entries: Entry[], working: boolean, assistant?: string): Block[] {
  const blocks: Block[] = []
  let liveAt = -1
  let i = 0
  const plainTool = (e: Entry) =>
    e.role === "tool" && !askOf(e) && !fileChangesOf(e) && !planOf(e) && !activityOf(e)
  while (i < entries.length) {
    if (entries[i].role !== "tool") {
      blocks.push({ kind: "entry", rows: [entries[i]] })
      i += 1
      continue
    }
    if ((assistant === "antigravity" || assistant === "grok") && activityOf(entries[i])) {
      const length = nativeRunLength(entries, i)
      blocks.push({ kind: "native", rows: entries.slice(i, i + length) })
      i += length
      continue
    }
    // Adjacent Explored items read as one compact run.
    if (activityOf(entries[i])?.kind === "explored") {
      const rows: Entry[] = []
      while (i < entries.length && entries[i].role === "tool" && activityOf(entries[i])?.kind === "explored") {
        rows.push(entries[i++])
      }
      blocks.push({ kind: "explored", rows })
      continue
    }
    // A patch, a plan or a called tool is output worth reading, not machinery.
    if (fileChangesOf(entries[i]) || planOf(entries[i]) || activityOf(entries[i])) {
      blocks.push({ kind: "entry", rows: [entries[i++]] })
      continue
    }
    // A question breaks the run around it: it is addressed to the reader.
    if (askOf(entries[i])) {
      blocks.push({ kind: "ask", rows: [entries[i++]] })
      continue
    }
    const rows: Entry[] = []
    while (i < entries.length && plainTool(entries[i])) rows.push(entries[i++])
    liveAt = blocks.length
    blocks.push({ kind: "run", rows, live: false })
  }
  const last = blocks[blocks.length - 1]
  if (last && last.kind === "run" && liveAt === blocks.length - 1 && working) last.live = true
  return blocks
}
