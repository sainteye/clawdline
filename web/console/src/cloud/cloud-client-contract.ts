import type { SessionRow, TranscriptPage } from "@clawdline/contract"

/** One machine and one of its sessions, as the relay's channels name them. */
export interface CloudIdentity {
  machine: string
  session: string
}

/** A row as `CloudClient` holds it: the machine's own row, plus where it came from. */
export type CloudRow = Record<string, unknown> & {
  id?: string
  machine?: string
  session?: string
  identity?: CloudIdentity
  /** Native conversation binding, separate from the relay routing pair. */
  sessionBinding?: SessionRow["identity"]
}

/** `CloudClient.sessions()`'s answer (`_sessionResponse`). */
export interface CloudSessions {
  sessions: CloudRow[]
  at: number
  scan: {
    emptyAuthoritative?: boolean
    recovering?: string[]
    failures?: { machine: string; code: string }[]
  }
}

/** One task as the machine published it, plus the machine it came from. */
export type CloudTask = Record<string, unknown> & { machine?: string }

/** `CloudClient.tasks()`'s answer: every machine's rows, merged. */
export interface CloudTasks {
  tasks?: CloudTask[]
}

/** One schedule row as the machine's list answers it, plus the machine it came from. */
export type CloudSchedule = Record<string, unknown> & { machine?: string }

/** `CloudClient.schedules()`'s answer: every machine's rows, merged, plus unsettled machines. */
export interface CloudSchedules {
  schedules?: CloudSchedule[]
  at?: number
  unanswered?: { machine?: string; label?: string; error?: unknown }[]
  unconfirmed?: string[]
}

/** One snippet as the machine's list answers it, plus the machine it came from. */
export type CloudSnippet = Record<string, unknown> & { machine?: string }

/** `CloudClient.snippets()`'s answer for one machine: its rows, and when they were read. */
export interface CloudSnippets {
  snippets?: CloudSnippet[]
  at?: number
}

/** What `CloudClient.events()` hands a listener; only these fields are read. */
export interface CloudEvent {
  realign?: boolean
  type: string
  state?: string
  machine?: string
  identity?: Partial<CloudIdentity>
  error?: unknown
}

/** A typed failure as the copied Cloud modules raise it (`cloud-failure.js`). */
export interface CloudFailureLike {
  code?: unknown
  message?: unknown
  status?: unknown
  layer?: unknown
  ref?: { sender?: unknown; seq?: unknown; request?: unknown } | null
  retryable?: unknown
  detail?: Record<string, unknown>
  reasons?: unknown
  app?: unknown
  reason?: unknown
  lost?: unknown
  codegraph_suffix?: unknown
}

/** The machine's descriptor as `CloudClient.machineDescriptor` returns it. */
export interface RememberedDescriptor {
  machine?: { commands?: unknown; name?: unknown; platform?: unknown }
}

/**
 * The part of `CloudClient` that read seams depend on.
 * Writes are declared on `CloudWriteClient` below.
 */
export interface CloudReadClient {
  refreshSessionStatus?(machine: string, session: string, signal?: AbortSignal, options?: { fullReplyWindow?: boolean }): Promise<unknown>
  readonly account?: string | null
  readonly deviceID?: string | null
  sendDiagnostic?(machine: string, data: Record<string, unknown>): Promise<unknown>
  readonly ready?: boolean
  readonly allowWrites?: boolean
  lifecycle?(reason: string): boolean
  readonly sessionInventoryByMachine?: Map<string, unknown>
  readonly statusSnapshots?: ReadonlyMap<string, unknown>
  recoverStatusRow?(machineID: string, sessionID: string, snapshotGeneration: string): Promise<boolean>
  readonly orchestratorSnapshots?: Map<string, unknown>
  readonly orchestratorReceived?: ReadonlySet<string>
  readonly machineDescriptors?: Map<string, unknown>
  readonly machineLacks?: Map<string, unknown>
  readonly detailSnapshots?: ReadonlyMap<string, unknown>
  _sessionRowMark?(machine: string, session: string): number
  _applyAnsweredSessionRow?(machine: string, session: string, payload: unknown, mark: number): boolean
  events(listener: (event: CloudEvent) => void): () => void
  machines?(): Promise<{
    machines: { id: string; freshness: "current" | "stale" | "unknown" }[]
    syncing: boolean
    retryAfterMs: number
  }>
  sessions(): Promise<CloudSessions>
  tasks?(): Promise<CloudTasks>
  schedules?(options?: { fresh?: boolean; machine?: string; signal?: AbortSignal }): Promise<CloudSchedules>
  snippets?(identity?: CloudIdentity, options?: { fresh?: boolean }): Promise<CloudSnippets>
  transcript(identity: CloudIdentity, phases?: unknown, demand?: { foreground?: boolean; signal?: AbortSignal }): Promise<unknown>
  transcriptForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, signal?: AbortSignal, held?: TranscriptPage): Promise<unknown>
  transcriptPageForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, before: number, signal?: AbortSignal, revision?: string): Promise<unknown>
  readForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string },
    word: string, fields: Record<string, unknown>, signal?: AbortSignal): Promise<unknown>
  agent?(identity: CloudIdentity, agent: string, signal?: AbortSignal): Promise<unknown>
  shell?(identity: CloudIdentity, shell: string): Promise<unknown>
  _read?(identity: CloudIdentity, word: string, body: Record<string, unknown>, answer: string,
    timeoutMs?: number, readOptions?: { signal?: AbortSignal }): Promise<unknown>
  pushKey?(): Promise<unknown>
  _machineRequest?(machine: string, word: string, body: Record<string, unknown>, kind: "read" | "action", timeoutMs?: number, readOptions?: { signal?: AbortSignal }): Promise<unknown>
  _place?(value: unknown): { machine: string; id: string; path: string }
}

/**
 * The part of `CloudClient` that write and session-scoped read seams call.
 */
export interface CloudWriteClient extends CloudReadClient {
  readonly allowWrites?: boolean
  readonly macCapabilities?: Set<string>
  machineDescriptor?(machine: string): RememberedDescriptor | null
  listPresentationsForMachine?(machine: string, signal: AbortSignal, options?: { fresh?: boolean }): Promise<unknown>
  send(identity: CloudIdentity, text: string, images: string[]): Promise<unknown>
  answer(identity: CloudIdentity, answer: string): Promise<unknown>
  end(identity: CloudIdentity, acceptLoss: boolean, closeabilityVersion: string): Promise<unknown>
  focus(identity: CloudIdentity): Promise<unknown>
  places(machine: string): Promise<unknown>
  pastSessions(place: string, assistant: string, cursor?: string): Promise<unknown>
  startPlace(place: string, assistant: string, model: string): Promise<unknown>
  resumePlace(place: string, past: string, assistant: string, requestId?: string): Promise<unknown>
  voice(audio: string, rate: number): Promise<unknown>
  _machinesFor?(type: string): { capable: { id: string; freshness?: string }[] }
  voiceHost?(): Promise<{ machine: string }>
  voiceHostFor?(machine: string): Promise<{ machine: string }>
  voiceFor?(machine: string, audio: string, rate: number): Promise<unknown>
  info(identity: CloudIdentity): Promise<unknown>
  infoSummary(identity: CloudIdentity): Promise<unknown>
  infoForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, signal?: AbortSignal): Promise<unknown>
  infoSummaryForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, signal?: AbortSignal): Promise<unknown>
  skillsForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, signal?: AbortSignal): Promise<unknown>
  imageForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string }, id: string, signal?: AbortSignal, size?: "thumb"): Promise<unknown>
  readForGeneration?(destination: { machineID: string; sessionID: string; executionGeneration: string },
    word: string, fields: Record<string, unknown>, signal?: AbortSignal): Promise<unknown>
  skills?(identity: CloudIdentity): Promise<unknown>
  git(identity: CloudIdentity): Promise<unknown>
  screen(identity: CloudIdentity): Promise<unknown>
  setVoiceHost?(machine: string): Promise<unknown>
  pushSubscribe?(subscription: unknown): Promise<unknown>
  pushUnsubscribe?(id: string): Promise<unknown>
  pushTest?(session: string): Promise<unknown>
  createSchedule?(schedule: unknown): Promise<unknown>
  _scheduleBody?(schedule: unknown): { machine: string; schedule: Record<string, unknown> }
  _machineRequestAs?(
    request: string,
    machine: string,
    word: string,
    body: Record<string, unknown>,
    kind: "read" | "action",
    timeoutMs?: number,
    readOptions?: { signal?: AbortSignal },
  ): Promise<unknown>
  createSnippet?(snippet: unknown, identity: CloudIdentity): Promise<unknown>
  updateSnippet?(id: string, snippet: unknown, identity: CloudIdentity): Promise<unknown>
  deleteSnippet?(id: string, identity: CloudIdentity): Promise<unknown>
  orderSnippets?(scope: string, project: string, order: string[], identity: CloudIdentity): Promise<unknown>
  image?(identity: CloudIdentity, id: string, size?: "thumb"): Promise<{ id: string; media_type: string; bytes: Uint8Array }>
  _read?(
    identity: CloudIdentity,
    type: string,
    extra: Record<string, unknown>,
    answer: string,
    timeoutMs?: number,
    options?: { retireUncertain?: boolean; signal?: AbortSignal },
  ): Promise<unknown>
}

/**
 * Encodes a machine-local Project id into the account-safe `cloud.<base64url>`
 * spelling used across the Cloud console (`cloudPlaceID` in `cloud-client.js`).
 */
export function cloudProjectID(machine: string, project: string): string {
  const bytes = new TextEncoder().encode(JSON.stringify([machine, project]))
  let raw = ""
  for (const byte of bytes) raw += String.fromCharCode(byte)
  return "cloud." + btoa(raw).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")
}
