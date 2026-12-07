import type { SessionRow, TaskList, TaskRow, TranscriptPage } from "@clawdline/contract"
import type { SessionDestination } from "./all-machine-sessions.js"
import type { CloudReadClient, CloudRow, CloudTasks } from "./cloud-client-contract.js"
import { MAX_SQUAD_EVENT_CONVERSATIONS, squadEventIDValid } from "../session/skill-event-bounds.ts"

interface RetainedStatus {
  at?: unknown
  complete?: unknown
  inventory?: { version?: unknown; sessions?: unknown }
  snapshot_generation?: unknown
  presentation_generation?: unknown
  execution_generation?: unknown
  projected_at?: unknown
  machine_id?: unknown
  session_id?: unknown
  assistant?: unknown
  backend?: unknown
  execution_mode?: unknown
  state?: unknown
  parent_session_id?: unknown
  last_movement_at?: unknown
  last_reply_at?: unknown
  running_agent_count?: unknown
  agent_count_unknown?: unknown
  source?: { freshness?: unknown; observed_at?: unknown }
}

export function statusEnvelope(client: CloudReadClient | null, machine: string, session: unknown) {
  return client?.statusSnapshots?.get(JSON.stringify([machine, session])) as { payload?: RetainedStatus } | undefined
}

export function sameExecution(a: SessionDestination, b: SessionDestination): boolean {
  return a.machineID === b.machineID && a.sessionID === b.sessionID && a.executionGeneration === b.executionGeneration
}

export function viewerEvents(client: CloudReadClient | null) {
  return (client as { viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown } } | null)?.viewerEvents
}

export function connectionState(client: CloudReadClient | null): "none" | "not_ready" | "ready" {
  return !client ? "none" : client.ready === false ? "not_ready" : "ready"
}

export const TRANSCRIPT_LINE_REREAD_MS = 15_000
export const MACHINE_LACKS_WORD: ReadonlySet<string> = new Set(["unknown_command", "cloud_feature_unavailable", "cloud_machine_unsupported"])
export const FEATURE_WAIT_MS = 5_000
export const REMEMBERED_COMMANDS_CUT = 64
export const CLOUD_AGENT_LIMIT = 200
export const CLOUD_TRANSCRIPT_LIMIT = 200
export const CLOUD_SHELL_BYTES = 64 * 1024
export const TRANSCRIPT_MAX_REUSE_MS = 30_000
export const PASS_SETTLE_MS = 2_000
export const ROW_RESTATE_MS = 5_000
export const RICH_MENU_FRESH_MS = 300_000
export const STATUS_MARKER_FRESH_S = 300
export const QUESTION_RESTATE_MS = 6_000
export const TRANSCRIPT_EXPECT_MS = 45_000
export const TRANSCRIPT_EXPECT_REREAD_MS = 4_000
export const RECONNECT_WAIT_MS = 10_000

export const UNANSWERED = new Set([
  "offline",
  "socket_error",
  "cloud_starting",
  "cloud_reconnecting",
  "cloud_read_timeout",
  "cloud_read_settled",
])

export const FRESHNESS_ONLY: readonly (readonly string[])[] = [
  ["line"],
  ["source", "observed_at"],
  ["closeability", "observed_at"],
  ["closeability", "session_generation"],
  ["closeability", "source", "observed_at"],
]

export interface SeamRow {
  at: number
  method: string
  path: string
  answer: "relay" | "cache" | "local" | "refused" | "unanswered"
  code?: string
  word?: string
  ms?: number
  ref?: string
}

export interface HeaderReadDiagnostic {
  at: number
  operation: "todos" | "attention"
  stage: "connection_unavailable" | "ask_started" | "answer_observed" | "caller_canceled" | "read_failed"
  code: string
  elapsed: "<1s" | "1-5s" | "5-15s" | ">15s"
}

const HEADER_DIAGNOSTIC_KEY = "clawdline.header-read-diagnostics.v1"
const HEADER_DIAGNOSTIC_LIMIT = 24
const HEADER_DIAGNOSTIC_AGE_MS = 60 * 60 * 1000
export const HEADER_CODES = new Set([
  "cloud_reconnecting", "cloud_not_carried", "cloud_read_abandoned", "offline",
  "cloud_failed", "cloud_read_unavailable", "cloud_read_timeout", "cloud_read_settled",
  "socket_error", "cloud_starting",
])

export function squadEventConversations(values: readonly string[], limit = MAX_SQUAD_EVENT_CONVERSATIONS): string[] | null {
  const out: string[] = []
  for (const value of values) {
    for (const id of value.split(",")) {
      if (!squadEventIDValid(id)) return null
      if (out.includes(id)) continue
      out.push(id)
      if (out.length > limit) return null
    }
  }
  return out
}

export function machineApp(client: CloudReadClient, machine: string): { version?: string; api_level?: number } {
  const snapshot = client.orchestratorSnapshots?.get?.(machine)
  const app = typeof snapshot === "object" && snapshot !== null ? (snapshot as { app?: unknown }).app : undefined
  if (typeof app !== "object" || app === null) return {}
  const { version, api_level } = app as { version?: unknown; api_level?: unknown }
  return {
    ...(typeof version === "string" && version ? { version: version.slice(0, 64) } : {}),
    ...(typeof api_level === "number" && Number.isInteger(api_level) && api_level >= 0 ? { api_level } : {}),
  }
}

export function machineDescribed(client: CloudReadClient, machine: string): boolean {
  const received = client.orchestratorReceived
  return !(received instanceof Set) || received.has(machine)
}

export function descriptorObject(value: unknown): Record<string, unknown> | null {
  return typeof value === "object" && value !== null && !Array.isArray(value) ? value as Record<string, unknown> : null
}

export function machineWordPending(client: CloudReadClient, machine: string, word: string): boolean {
  if (!machine || !word) return false
  const snapshot = descriptorObject(client.orchestratorSnapshots?.get?.(machine))
  if (snapshot && descriptorObject(snapshot.machine)) return false
  const lacks = client.machineLacks?.get?.(machine) as { has?(word: string): unknown } | undefined
  if (typeof lacks?.has === "function" && lacks.has(word)) return false
  const remembered = descriptorObject(descriptorObject(client.machineDescriptors?.get?.(machine))?.machine)
  const commands = remembered?.commands
  if (!Array.isArray(commands) || commands.includes(word)) return false
  return commands.length === REMEMBERED_COMMANDS_CUT
}

export function headerReadDiagnostics(now = Date.now()): HeaderReadDiagnostic[] {
  try {
    const raw = JSON.parse(sessionStorage.getItem(HEADER_DIAGNOSTIC_KEY) || "[]") as unknown
    if (!Array.isArray(raw)) return []
    return raw.filter((row): row is HeaderReadDiagnostic => {
      if (!row || typeof row !== "object") return false
      const r = row as Record<string, unknown>
      return Number.isFinite(r.at) && typeof r.at === "number" && r.at <= now && r.at > now - HEADER_DIAGNOSTIC_AGE_MS
        && (r.operation === "todos" || r.operation === "attention")
        && ["connection_unavailable", "ask_started", "answer_observed", "caller_canceled", "read_failed"].includes(String(r.stage))
        && typeof r.code === "string" && (r.code === "none" || r.code === "other" || HEADER_CODES.has(r.code))
        && ["<1s", "1-5s", "5-15s", ">15s"].includes(String(r.elapsed))
    }).slice(-HEADER_DIAGNOSTIC_LIMIT).map((r) => ({ at: r.at, operation: r.operation, stage: r.stage, code: r.code, elapsed: r.elapsed }))
  } catch { return [] }
}

export function recordHeaderRead(row: HeaderReadDiagnostic): void {
  try { sessionStorage.setItem(HEADER_DIAGNOSTIC_KEY, JSON.stringify([...headerReadDiagnostics(row.at), row].slice(-HEADER_DIAGNOSTIC_LIMIT))) }
  catch { /* storage can be disabled without changing a read */ }
}

export function inventoryRowKeys(value: unknown): ReadonlySet<string> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null
  const ids = (value as { ids?: unknown }).ids
  if (ids instanceof Set && [...ids].every((id) => typeof id === "string")) return ids as Set<string>
  if (Array.isArray(ids) && ids.every((id) => typeof id === "string")) return new Set(ids)
  return null
}

export class AbandonedRead extends Error {
  readonly code = "cloud_read_abandoned"
  readonly word: string
  constructor(word: string) {
    super(`cloud_read_abandoned: this page stopped waiting for the machine's ${word} answer`)
    this.name = "AbortError"
    this.word = word
  }
}

export function abandonable<T>(asked: Promise<T>, signal: AbortSignal | null | undefined, word: string,
  onAbort?: () => void): Promise<T> {
  if (!signal) return asked
  if (signal.aborted) {
    onAbort?.()
    asked.catch(() => {})
    return Promise.reject(new AbandonedRead(word))
  }
  return new Promise<T>((resolve, reject) => {
    const aborted = () => {
      onAbort?.()
      asked.catch(() => {})
      reject(new AbandonedRead(word))
    }
    signal.addEventListener("abort", aborted, { once: true })
    asked.then(
      (value) => { signal.removeEventListener("abort", aborted); resolve(value) },
      (error: unknown) => { signal.removeEventListener("abort", aborted); reject(error) },
    )
  })
}

export class NotConnected extends Error {
  readonly code = "offline"
  constructor() {
    super("the relay connection is not up")
  }
}

function sessionResource(path: string, resource: "agents" | "shells"): [string, string] | null {
  const parts = path.split("/")
  if (parts.length !== 6 || parts[1] !== "v1" || parts[2] !== "sessions" || parts[4] !== resource) return null
  try {
    const session = decodeURIComponent(parts[3])
    const id = decodeURIComponent(parts[5])
    return session && id ? [session, id] : null
  } catch { return null }
}

export function sessionShell(path: string): { session: string; shell: string } | null {
  const match = sessionResource(path, "shells")
  return match && { session: match[0], shell: match[1] }
}

export function sessionAgent(path: string): { session: string; agent: string } | null {
  const match = sessionResource(path, "agents")
  return match && { session: match[0], agent: match[1] }
}

export function relayRequestURL(input: RequestInfo | URL, origin = "http://relay.invalid/"): URL {
  return new URL(typeof input === "string" ? input : input instanceof URL ? input.href : input.url, origin)
}

export function readFailureWord(input: RequestInfo | URL, init?: RequestInit): { word: string; session: string | null; machine?: string } | null {
  try {
    const method = (init?.method ?? (typeof input === "object" && "method" in input ? input.method : "GET")).toUpperCase()
    return method === "GET" ? readFailureRoute(relayRequestURL(input)) : null
  } catch { return null }
}

export function readFailureRoute(url: URL): ReturnType<typeof readFailureWord> {
  const path = url.pathname
  if (path === "/v1/transcript") return { word: url.searchParams.has("before") ? "transcript_page" : "transcript",
    session: url.searchParams.get("session") }
  const reading = ROUTE_DIAGNOSTICS.get(path)
  if (reading) return { word: reading, session: null, ...(reading === "session_list" ? {} : { machine: url.searchParams.get("machine") || undefined }) }
  const todos = workV2SessionTodosTerminal(path)
  if (todos) return { word: "session_todos", session: todos }
  const info = /^\/v1\/sessions\/([^/]+)\/info$/u.exec(path)
  if (info) {
    try { return { word: "info", session: decodeURIComponent(info[1]) } }
    catch { return null }
  }
  return null
}

const ROUTE_DIAGNOSTICS = new Map([
  ["/v1/sessions", "session_list"], ["/v1/orchestrator/schedules", "schedules"], ["/v1/personas", "personas"],
])

/** Bound a subscription by the caller and release it even if admission finishes synchronously. */
export function waitForRelay(ms: number, signal: AbortSignal | null | undefined,
  subscribe: (finish: () => void) => (() => void)): Promise<void> {
  return new Promise((resolve) => {
    let finished = false
    let unsubscribe: (() => void) | undefined
    const finish = () => {
      if (finished) return
      finished = true
      clearTimeout(timer)
      signal?.removeEventListener("abort", finish)
      unsubscribe?.()
      resolve()
    }
    const timer = setTimeout(finish, ms)
    signal?.addEventListener("abort", finish)
    unsubscribe = subscribe(finish)
    if (finished) unsubscribe()
  })
}

export function failureCode(error: unknown): string {
  const code = error && typeof error === "object" ? (error as { code?: unknown }).code : undefined
  return typeof code === "string" && code ? code : "unanswered"
}

function singlePathParam(path: string, prefix: string, suffix = ""): string {
  path = path.slice(path.indexOf("/"))
  if (!path.startsWith(prefix) || !path.endsWith(suffix)) return ""
  const value = path.slice(prefix.length, path.length - suffix.length)
  if (value.includes("/")) return ""
  try { return decodeURIComponent(value) } catch { return "" }
}

export function scheduleDetailID(path: string): string {
  return singlePathParam(path, "/v1/orchestrator/schedules/")
}

export function worktreeLifecycleProject(path: string): string {
  return projectUnifyRoute(path, "worktrees")
}

function projectResource(path: string, resource: string): [project: string, suffix: string | undefined] | null {
  const [, version, group, rawProject, name, suffix, ...rest] = path.split("/")
  if (version !== "v1" || group !== "projects" || name !== resource || rest.length) return null
  try {
    const project = decodeURIComponent(rawProject)
    return project ? [project, suffix] : null
  } catch { return null }
}

export function projectFileRoute(path: string): { project: string; file?: string } | null {
  const match = projectResource(path, "files")
  if (!match) return null
  const [project, suffix] = match
  if (suffix === undefined) return { project }
  try {
    const file = decodeURIComponent(suffix)
    return /^[0-9a-f]{32}$/.test(file) ? { project, file } : null
  } catch { return null }
}

export function projectUnifyRoute(path: string, suffix = "unify"): string {
  return singlePathParam(path, "/v1/projects/", "/" + suffix)
}

export function projectOpsRoute(path: string): { project: string; entry: string } | null {
  const match = projectResource(path, "ops")
  if (!match) return null
  const [project, suffix] = match
  if (suffix === undefined) return { project, entry: "" }
  try {
    const entry = decodeURIComponent(suffix)
    return entry ? { project, entry } : null
  } catch { return null }
}

export function projectTreeRoute(path: string): { project: string; file: boolean } | null {
  const match = projectResource(path, "tree")
  if (!match) return null
  const [project, suffix] = match
  return suffix === undefined || suffix === "file" ? { project, file: suffix === "file" } : null
}

export function workV2SessionTodosTerminal(path: string): string {
  return singlePathParam(path, "/v1/work/v2/session-todos/")
}

export function workV2HumanInterventionConversation(path: string): string {
  const conversation = singlePathParam(path, "/v1/work/v2/human-interventions/")
  return /^conversation:[0-9a-f-]{36}$/.test(conversation) ? conversation : ""
}

export function workV2ItemID(path: string): string {
  return singlePathParam(path, "/v1/work/v2/items/")
}

export function workV2ItemActionID(path: string, action: string): string {
  return singlePathParam(path, "/v1/work/v2/items/", "/" + action)
}

export { json } from "./relay-response.ts"

export function consoleRow(row: CloudRow): SessionRow {
  const { optimisticIdentity: _optimistic, ...rest } = row as CloudRow & { optimisticIdentity?: unknown }
  return { ...rest, id: typeof row.id === "string" && row.id ? row.id : String(row.session ?? "") } as unknown as SessionRow
}

export function taskList(answer: CloudTasks, machine: string, at: number): TaskList {
  const rows = (answer.tasks ?? []).filter((row) => row.machine === machine)
  const finished = rows.filter((row) => typeof row.finishedAt === "number" && row.finishedAt > 0).length
  return {
    at,
    page: { cursor: 0, fields: "cloud", limit: 0, finished, unfinished: rows.length - finished },
    store: "unknown",
    source: { observed_at: at, provenance: "relay", freshness: "stale" },
    tasks: rows as unknown as TaskRow[],
  }
}

export interface PresentationWant { sessionID: string; executionGeneration?: string }

export function presentsEvery(rows: readonly { destination: SessionDestination }[],
  expected: readonly PresentationWant[] | null | undefined): boolean {
  if (!expected) return true
  return expected.every((want) => rows.some((row) => row.destination.sessionID === want.sessionID &&
    (want.executionGeneration === undefined || row.destination.executionGeneration === want.executionGeneration)))
}

export function transcriptPage(body: unknown, session: string): TranscriptPage {
  if (!body || typeof body !== "object" || Array.isArray(body)) {
    throw Object.assign(new Error("the machine's transcript answer is not an object"), { code: "bad_payload" })
  }
  const { optimisticIdentity: _identity, nextAfter: _after, ...page } = body as Record<string, unknown>
  if (page.id !== undefined && page.id !== session) {
    throw Object.assign(new Error("the transcript answer names another Session"), { code: "bad_payload" })
  }
  return {
    ...page,
    id: typeof page.id === "string" && page.id ? page.id : session,
    entries: Array.isArray(page.entries) ? page.entries : [],
    signature: typeof page.signature === "string" ? page.signature : "",
    evidence: typeof page.evidence === "string" ? page.evidence : "transcript",
  } as TranscriptPage
}

export function historyCursor(value: string | null | undefined): number {
  if (!value || !/^[1-9][0-9]*$/.test(value)) return 0
  const cursor = Number(value)
  return Number.isSafeInteger(cursor) ? cursor : 0
}

export function statusActivity(data: { last_movement_at?: unknown; last_reply_at?: unknown } | undefined): { activity?: { known: true; at: number; reply_at?: number } } {
  const at = Number(data?.last_movement_at)
  if (!Number.isSafeInteger(at) || at <= 0) return {}
  const reply = Number(data?.last_reply_at)
  return { activity: { known: true, at, ...(Number.isSafeInteger(reply) && reply > 0 ? { reply_at: reply } : {}) } }
}

export function keyOf(row: CloudRow): string {
  const copy = structuredClone(row) as Record<string, unknown>
  for (const path of FRESHNESS_ONLY) remove(copy, path)
  return JSON.stringify(copy)
}

function remove(object: Record<string, unknown>, path: readonly string[]): void {
  if (path.length === 1) {
    delete object[path[0]]
    return
  }
  const child = object[path[0]]
  if (child && typeof child === "object" && !Array.isArray(child)) remove(child as Record<string, unknown>, path.slice(1))
}
