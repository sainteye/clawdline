import { decodedChannelSegment } from "./client-identity.ts"
import { validateEnvelope, type CloudEnvelope } from "./crypto.ts"
import { BOT_DIRECT_READ_WORDS } from "./project-assistants-view-policy.ts"

export const SESSION_GENERATION = /^[0-9a-f]{32}$/u
const STATUS = /^ss\/([^/]+)\/([^/]+)$/u

// Total encoded envelopes held before authentication, across this viewer's machines.
// Byte and row budgets are registered as console.carrier_receive_*.
export const CARRIER_RECEIVE_BYTES = 33554432
export const CARRIER_RECEIVE_ROWS = 32

export const COMPRESSED_READ_WORDS = new Set([
  "work.v2.cards", "work.v2.items", "work.v2.item", "work.v2.search", "work.v2.proposals",
  "work.v2.session-todos", "work.v2.human-interventions", "personas", "projects", "project-folders",
  "schedules", "snippets", "provider-quotas", "capacity", "skills", "info", "sessions.list",
])

export const READ_COMPRESSION_SUFFIX = ".encoding.gzip-v1"

export interface TranscriptEntryRow {
  role: string
  text: string
  [key: string]: unknown
}

export interface TranscriptPageSnapshot {
  id: string
  version: string
  signature: string
  evidence: "transcript" | "structured" | string
  entries: TranscriptEntryRow[]
  [key: string]: unknown
}

export interface TranscriptDeltaChange {
  start: number
  deleteCount: number
  entries: TranscriptEntryRow[]
}

export interface TranscriptDeltaAnswer {
  baseVersion?: string
  entryCount?: number
  delta?: TranscriptDeltaChange[]
  page?: TranscriptPageSnapshot
}

export interface PinnedReplyExpected {
  read: string
  machineID: string
  sessionID: string
  generation: string | null
  seq: number
}

export interface PinnedReplyPayload {
  read?: unknown
  machine_id?: unknown
  session_id?: unknown
  expected_generation?: unknown
  seq?: unknown
}

export interface StatusChannelTarget {
  machine: string
  session: string
}

export interface PinnedReadFlight {
  settled?: boolean
  signal?: AbortSignal | null
  blockedBy?: PinnedReadFlight | null
}

export function refused(code: string, message: string): Error & { code: string } {
  return Object.assign(new Error(message), { code })
}

export function errorCodeOf(error: unknown): string {
  return error && typeof error === "object" && typeof (error as { code?: unknown }).code === "string"
    ? (error as { code: string }).code
    : ""
}

export function pinnedRead(type: string, body?: Record<string, unknown> | null): boolean {
  const parts = body?.parts
  const hasPinnedType =
    (type === "sessions.list" && typeof body?.request === "string") ||
    (type === "info" && typeof parts === "string" && ["full", "summary", "remote-permission"].includes(parts)) ||
    [
      "session-codegraph", "native-terminal-screen", "transcript", "skills", "image",
      "git", "git-diff", "outputs", "output-file", "screen", "agent", "shell",
      "documents", "document", "video", "peer-inbox",
    ].includes(type)
  return hasPinnedType && (body?.expected_generation !== undefined || type === "sessions.list")
}

export function pinnedReplyKey(machine: string, session: string, read: string): string {
  return machine + "\u0000" + session + "\u0000" + read
}

export function livePinnedTranscript<T extends PinnedReadFlight>(flight: T | null | undefined): T | null | undefined {
  let current = flight
  while (current && (current.settled || current.signal?.aborted)) {
    current = current.blockedBy as T | null | undefined
  }
  return current
}

export function isBotDirectRead(type: string, body?: Record<string, unknown> | null): boolean {
  return BOT_DIRECT_READ_WORDS.has(type) && typeof body?.request === "string" && body.request.length > 0
}

export function basePinnedReadName(type: string, body?: Record<string, unknown> | null): string | null {
  if ((type === "sessions.list" || isBotDirectRead(type, body)) && typeof body?.request === "string" && body.request) {
    return "read:" + body.request
  }
  if (type === "info" && typeof body?.parts === "string" && ["full", "summary", "remote-permission"].includes(body.parts)) {
    return "info." + body.parts
  }
  if (type === "skills") return "skills"
  if (
    type === "session-codegraph" || type === "native-terminal-screen" || type === "git" ||
    type === "screen" || type === "documents" || type === "outputs"
  ) {
    return type
  }
  if (
    (type === "output-file" || type === "git-diff" || type === "document" || type === "video" || type === "peer-inbox") &&
    typeof body?.request === "string" && body.request
  ) {
    return "read:" + body.request
  }
  if (type === "agent" && typeof body?.agent === "string" && body.agent) {
    if (body.before === undefined) return "agent:" + body.agent
    return typeof body.before === "number" && Number.isSafeInteger(body.before) && body.before > 0
      ? "agent:" + body.agent + ".before." + body.before
      : null
  }
  if (type === "shell" && typeof body?.shell === "string" && body.shell) return "shell:" + body.shell
  if (type === "image" && typeof body?.id === "string" && body.id) {
    return "image." + body.id + (body.size === "thumb" ? ".thumb" : "")
  }
  if (type === "transcript") {
    const view = typeof body?.view === "string" && body.view ? ".view." + body.view : ""
    if (body?.before === undefined) return "transcript" + view
    const rev = typeof body.revision === "string" && body.revision ? ".revision." + body.revision : ""
    return typeof body.before === "number" && Number.isSafeInteger(body.before) && body.before > 0
      ? "transcript.before." + body.before + rev + view
      : null
  }
  return null
}

// A machine-level list has no execution; every other pinned read needs the exact generation.
export function pinnedGeneration(
  type: string, session: string, value: unknown, botDirect: boolean, allowBoundList = false,
): string | null | undefined {
  if ((type === "sessions.list" || botDirect) && session === "__clawdline_machine__") {
    if (value === undefined) return null
    if (!allowBoundList) return undefined
  }
  return typeof value === "string" && SESSION_GENERATION.test(value) ? value : undefined
}

export function pinnedReadName(type: string, body?: Record<string, unknown> | null): string | null {
  const name = basePinnedReadName(type, body)
  return name && body?.accept_encoding === "gzip-v1" ? name + READ_COMPRESSION_SUFFIX : name
}

/** Apply one authenticated update to its exact held page before publishing any rows. */
export function applyTranscriptDelta(
  held: TranscriptPageSnapshot | null | undefined,
  answer: TranscriptDeltaAnswer | null | undefined,
  session: string,
): TranscriptPageSnapshot {
  const changes = answer?.delta
  const page = answer?.page
  const stale = () => refused("transcript_cursor_stale", "The transcript update does not match its held page")
  if (
    !held || !Array.isArray(held.entries) || held.id !== session || answer?.baseVersion !== held.version ||
    !page || page.id !== session || !/^[0-9a-f]{64}$/u.test(page.version) ||
    typeof page.signature !== "string" || !["transcript", "structured"].includes(page.evidence) ||
    !Array.isArray(page.entries) || page.entries.length !== 0 || !Array.isArray(changes) ||
    typeof answer.entryCount !== "number" || !Number.isSafeInteger(answer.entryCount) || answer.entryCount < 0
  ) {
    throw stale()
  }
  const entries: TranscriptEntryRow[] = []
  let cursor = 0
  for (const change of changes) {
    if (
      !change || !Number.isSafeInteger(change.start) || change.start < cursor || change.start > held.entries.length ||
      !Number.isSafeInteger(change.deleteCount) || change.deleteCount < 0 || change.deleteCount > held.entries.length - change.start ||
      !Array.isArray(change.entries) || change.entries.some((row) => !row || typeof row.role !== "string" || typeof row.text !== "string") ||
      entries.length + change.start - cursor + change.entries.length > answer.entryCount
    ) {
      throw stale()
    }
    entries.push(...held.entries.slice(cursor, change.start), ...change.entries)
    cursor = change.start + change.deleteCount
  }
  if (entries.length + held.entries.length - cursor !== answer.entryCount) throw stale()
  entries.push(...held.entries.slice(cursor))
  return { ...page, entries }
}

/** A retained or delayed t/ row must name the exact request before it can settle a pinned read. */
export function pinnedReplyMatches(
  payload: PinnedReplyPayload | null | undefined,
  expected: PinnedReplyExpected,
): boolean {
  return !!payload && typeof payload === "object" && !Array.isArray(payload) &&
    payload.read === expected.read && payload.machine_id === expected.machineID &&
    payload.session_id === expected.sessionID &&
    (expected.generation === null
      ? payload.expected_generation === undefined
      : payload.expected_generation === expected.generation) &&
    typeof payload.seq === "number" && Number.isSafeInteger(payload.seq) && payload.seq === expected.seq
}

/** Validate every envelope field with the frozen validator, then verify the original signed ss/ bytes. */
export function statusChannel(envelope: Partial<CloudEnvelope> | null | undefined): StatusChannelTarget | null {
  const match = typeof envelope?.ch === "string" ? STATUS.exec(envelope.ch) : null
  if (!match) return null
  validateEnvelope({ ...envelope, ch: `s/${match[1]}/${match[2]}` })
  return { machine: decodedChannelSegment(match[1]!), session: decodedChannelSegment(match[2]!) }
}
