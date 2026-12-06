import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, channelSegment, decodedChannelSegment } from "./client-identity.ts"
import type { TranscriptPage } from "@clawdline/contract"
import type { CloudEvent, CloudSchedules } from "./cloud-client-contract.ts"
import { imageAnswerBytes } from "./refusal-client.js"
import type {
  ImageAnswerBytes,
  MachineDescriptorRecord,
  MachinesForCapabilityResult,
  ReadRequestOptions,
  ReadWaitersGroup,
  ViewerEventsLog,
} from "./refusal-client.d.ts"
import {
  applyTranscriptDelta,
  livePinnedTranscript,
  pinnedRead,
  pinnedReadName,
  refused,
  type PinnedReadFlight,
  type TranscriptDeltaAnswer,
  type TranscriptPageSnapshot,
} from "./status-client-protocol.ts"

const GENERATION = /^[0-9a-f]{32}$/u
/** A cold list must yield promptly when the relay or direct carrier stops answering. */
export const PINNED_LIST_READ_TIMEOUT_MS = 10_000
/** A retained marker normally replays at once; silence must not block the direct-list fallback. */
export const STATUS_MARKER_RECOVERY_TIMEOUT_MS = 5_000

export interface SessionExecutionDestination {
  machineID: string
  sessionID: string
  executionGeneration: string
}

export interface StatusSnapshotEntry {
  identity: { machine: string; session: string }
  payload: Record<string, unknown>
  observedAt: number
  sequence: number
}

export interface StatusRecoveryEntry {
  generation: string
  promise: Promise<boolean>
  finish: (received: boolean) => void
}

export interface PinnedInfoFlight {
  generation: string
  promise: Promise<unknown>
}

export interface PinnedTranscriptFlight extends PinnedReadFlight {
  generation: string
  signal?: AbortSignal
  blockedBy?: PinnedTranscriptFlight | null
  settled: boolean
  promise: Promise<unknown> | null
}

export interface StatusReadsHost {
  ready?: boolean
  retired?: boolean
  readTimeoutMs: number
  subscriptionLimit: number
  viewerEvents?: ViewerEventsLog
  orchestratorSnapshots: Map<string, Record<string, unknown>>
  statusSnapshots: Map<string, StatusSnapshotEntry>
  statusRecoveries: Map<string, StatusRecoveryEntry>
  pinnedInfoFlights: Map<string, PinnedInfoFlight>
  pinnedTranscriptFlights: Map<string, PinnedTranscriptFlight>
  readWaiters?: Map<string, ReadWaitersGroup>
  socketSubscriptions: Map<string, number>
  pendingSubscriptions: Set<string>
  subscriptionHolds?: Map<string, number>
  openedDetails?: Set<string>
  sessionSnapshots: Map<string, Record<string, unknown>>
  classicSessionMachine: string | null
  classicSessionTarget: string | null
  classicSessionChannel: string | null
  classicSessionReads: Map<string, ReturnType<typeof setTimeout> | number>
  classicSessionAttempted: Map<string, string>
  classicSessionPass: string | null

  now: () => number
  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout> | number
  clearTimeout: (timer: ReturnType<typeof setTimeout> | number | null | undefined) => void
  events(listener: (event: CloudEvent) => void): () => void
  subscribe(channels: string[]): void
  unsubscribe(channels: string[]): void
  _releaseClassicRead(channel: string): void
  _recoverClassicSessionRows(): void
  machineDescriptor?(machine: string): MachineDescriptorRecord | null
  _trimSubscriptions(need: number, keep?: string[]): void
  _sendSubscriptionFrame(type: string, channels: string[]): void
  _read(
    value: unknown,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _machineRequest(
    machine: string,
    word: string,
    body: Record<string, unknown>,
    kind: "read" | "action",
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _machinesFor(type: string): MachinesForCapabilityResult
  _machineImplements(machine: string, type: string, options?: Record<string, unknown>): string
  _sessionIdentity(value: unknown): { machine: string; session: string }
  _abortedRead(): Error & { code: string }
  _cachedImage(key: string): ImageAnswerBytes | null
  _rememberImage(key: string, answer: ImageAnswerBytes): void
  _whenImageSlotFree<T>(fn: () => Promise<T>): Promise<T>
  _scheduleViewerEvents?(): void
}

function errorCodeOf(error: unknown): string {
  return error && typeof error === "object" && typeof (error as { code?: unknown }).code === "string"
    ? (error as { code: string }).code
    : ""
}

function recoverStatusChannel(
  host: StatusReadsHost,
  machineID: string,
  sessionID: string,
  channel: string,
  generationKey: string,
  timeoutMs: number,
  matches: () => boolean,
  reuseAnyPrevious: boolean,
): Promise<boolean> {
  if (matches()) return Promise.resolve(true)
  const previous = host.statusRecoveries.get(channel)
  if (previous && (reuseAnyPrevious || previous.generation === generationKey)) return previous.promise
  previous?.finish(false)
  let resolve!: (received: boolean) => void
  const promise = new Promise<boolean>((answer) => { resolve = answer })
  let done = false
  let timer: ReturnType<typeof setTimeout> | number | null = null
  let stop = () => {}
  const finish = (received: boolean) => {
    if (done) return
    done = true
    if (timer !== null) host.clearTimeout(timer)
    stop()
    host.unsubscribe([channel])
    if (host.statusRecoveries.get(channel)?.promise === promise) host.statusRecoveries.delete(channel)
    resolve(received)
  }
  // Installing the listener first prevents a fast cached realign from
  // passing between the subscribe frame and the wait.
  stop = host.events((event) => {
    if (event.type !== "session_status" || event.identity?.machine !== machineID ||
      event.identity?.session !== sessionID) return
    if (matches()) finish(true)
  })
  host.statusRecoveries.set(channel, { generation: generationKey, promise, finish })
  try {
    host._trimSubscriptions(1, [channel])
    if (host.socketSubscriptions.size >= host.subscriptionLimit) {
      finish(false)
    } else {
      host.pendingSubscriptions.add(channel)
      host._sendSubscriptionFrame("subscribe", [channel])
      host.socketSubscriptions.set(channel, host.now())
      timer = host.setTimeout(() => finish(false), timeoutMs)
    }
  } catch {
    finish(false)
  }
  return promise
}

export function disableClassicSessionView(host: StatusReadsHost): void {
  const channel = host.classicSessionChannel
  host.classicSessionChannel = null
  if (channel && host.subscriptionHolds) {
    const holds = (host.subscriptionHolds.get(channel) || 0) - 1
    if (holds > 0) host.subscriptionHolds.set(channel, holds)
    else host.subscriptionHolds.delete(channel)
    host._releaseClassicRead(channel)
  }
  for (const [readChannel, timer] of host.classicSessionReads) {
    host.clearTimeout(timer)
    host._releaseClassicRead(readChannel)
  }
  host.classicSessionReads.clear()
  host.classicSessionAttempted.clear()
  host.classicSessionPass = null
  host.classicSessionMachine = null
  host.classicSessionTarget = null
}

export function recoverClassicSessionRows(host: StatusReadsHost): void {
  const machine = host.classicSessionMachine
  if (!machine || !host.ready) return
  const marker = host.statusSnapshots.get(JSON.stringify([machine, SESSION_INVENTORY_ID]))?.payload as {
    complete?: unknown
    inventory?: { version?: unknown; sessions?: unknown }
    snapshot_generation?: unknown
  } | undefined
  const ids = typeof marker?.complete === "boolean" && marker?.inventory?.version === 1 &&
    Array.isArray(marker.inventory.sessions) ? marker.inventory.sessions as unknown[] : null
  if (!ids || ids.length > SESSION_INVENTORY_LIMIT ||
    typeof marker?.snapshot_generation !== "string" || !GENERATION.test(marker.snapshot_generation)) return
  if (host.classicSessionPass !== marker.snapshot_generation) {
    host.classicSessionAttempted.clear()
    host.classicSessionPass = marker.snapshot_generation
  }
  const selected = host.classicSessionTarget ? ids.filter((id) => id === host.classicSessionTarget) : ids
  const expected = new Set(selected)
  for (const [channel, timer] of host.classicSessionReads) {
    const id = decodedChannelSegment(channel.split("/")[2] ?? "")
    if (expected.has(id)) continue
    host.clearTimeout(timer)
    host.classicSessionReads.delete(channel)
    host._releaseClassicRead(channel)
  }
  const available = Math.max(0, 2 - host.classicSessionReads.size)
  let opened = 0
  for (const id of selected) {
    if (typeof id !== "string" || !id || id === SESSION_INVENTORY_ID) return
    const status = host.statusSnapshots.get(JSON.stringify([machine, id]))?.payload as {
      snapshot_generation?: unknown
      execution_generation?: unknown
    } | undefined
    if (!status || status.snapshot_generation !== marker.snapshot_generation ||
      typeof status.execution_generation !== "string" || !GENERATION.test(status.execution_generation)) continue
    const channel = "s/" + channelSegment(machine) + "/" + channelSegment(id)
    if (host.classicSessionTarget === id && host.subscriptionHolds && host.classicSessionChannel !== channel) {
      host.subscriptionHolds.set(channel, (host.subscriptionHolds.get(channel) || 0) + 1)
      host.classicSessionChannel = channel
      host.subscribe([channel])
    }
    const held = host.sessionSnapshots.get(machine + "\u0000" + id)
    if (held?.execution_generation === status.execution_generation) continue
    if (host.classicSessionReads.has(channel) ||
      host.classicSessionAttempted.get(channel) === status.execution_generation) continue
    if (opened >= available) break
    try {
      host.subscribe([channel])
      if (!host.socketSubscriptions.has(channel)) continue
      host.classicSessionAttempted.set(channel, status.execution_generation)
      const timer = host.setTimeout(() => {
        host.classicSessionReads.delete(channel)
        host._releaseClassicRead(channel)
        host._recoverClassicSessionRows()
      }, host.readTimeoutMs)
      host.classicSessionReads.set(channel, timer)
      opened += 1
    } catch {
      host.pendingSubscriptions.delete(channel)
      host.socketSubscriptions.delete(channel)
    }
  }
}

/** Ask the relay to replay one retained status row, never a rich s/ row. */
export function recoverStatusRow(
  host: StatusReadsHost,
  machineID: string,
  sessionID: string,
  snapshotGeneration: string,
): Promise<boolean> {
  if (!machineID || !sessionID || !GENERATION.test(snapshotGeneration) || !host.ready) {
    return Promise.resolve(false)
  }
  const key = JSON.stringify([machineID, sessionID])
  const channel = "ss/" + channelSegment(machineID) + "/" + channelSegment(sessionID)
  return recoverStatusChannel(
    host,
    machineID,
    sessionID,
    channel,
    snapshotGeneration,
    host.readTimeoutMs,
    () => host.statusSnapshots.get(key)?.payload?.snapshot_generation === snapshotGeneration,
    false,
  )
}

/** A cold browser may know a machine from orch/ before its default ss/ marker arrives. */
export function recoverStatusMarker(host: StatusReadsHost, machineID: string): Promise<boolean> {
  const sessionID = SESSION_INVENTORY_ID
  if (!machineID || !host.ready) return Promise.resolve(false)
  const key = JSON.stringify([machineID, sessionID])
  const channel = "ss/" + channelSegment(machineID) + "/" + sessionID
  return recoverStatusChannel(
    host,
    machineID,
    sessionID,
    channel,
    "marker",
    STATUS_MARKER_RECOVERY_TIMEOUT_MS,
    () => Boolean(host.statusSnapshots.get(key)?.payload?.inventory),
    true,
  )
}

/** The list gets only a pinned title; full detail stays on the opened Session. */
export function listPresentationsForMachine(
  host: StatusReadsHost,
  machineID: string,
  signal?: AbortSignal,
  options: { fresh?: boolean } = {},
): Promise<unknown> {
  if (!machineID || signal?.aborted) {
    return Promise.reject(refused("execution_target_required", "a machine is required"))
  }
  const request = crypto.randomUUID()
  return host._read(
    { machine: machineID, session: "__clawdline_machine__" },
    "sessions.list",
    { machine_id: machineID, request, ...(options.fresh ? { fresh: true } : {}) },
    "read:" + request,
    PINNED_LIST_READ_TIMEOUT_MS,
    { signal },
  )
}

/** Let each schedule machine answer independently of its slower peers. */
export function freshMachineSchedules(
  host: StatusReadsHost,
  machine: string,
  signal?: AbortSignal,
): Promise<CloudSchedules> {
  if (signal?.aborted) return Promise.reject(host._abortedRead())
  const found = host._machinesFor("schedules")
  if (found.pairable.some((row) => row.id === machine)) {
    return Promise.reject(refused("machine_pairing_required", "this browser is not paired with this machine"))
  }
  if (!found.rows.some((row) => row.id === machine)) {
    return Promise.reject(refused("cloud_read_unavailable", "this machine is not in the viewer's roster"))
  }
  if (!found.capable.some((row) => row.id === machine)) {
    if (host._machineImplements(machine, "schedules", { learned: false }) === "no") {
      return Promise.resolve({ schedules: [], at: Math.floor(host.now() / 1000) })
    }
  }
  return host._machineRequest(machine, "schedules", {}, "read", undefined, { signal }).then((answer) => {
    if (signal?.aborted) throw host._abortedRead()
    const body = answer && typeof answer === "object" ? answer as Record<string, unknown> : null
    const rows = Array.isArray(body?.schedules) ? body.schedules as Record<string, unknown>[] : []
    const at = typeof body?.at === "number" ? body.at : 0
    const previous = host.orchestratorSnapshots.get(machine) || {}
    const prevAt = typeof previous.at === "number" ? previous.at : 0
    host.orchestratorSnapshots.set(machine, Object.assign({}, previous, { schedules: rows, at: at || prevAt || 0 }))
    return {
      schedules: rows.map((row) => Object.assign({}, row, { machine })),
      at: at || Math.floor(host.now() / 1000),
    }
  }).catch((error) => {
    if (["unknown_command", "cloud_machine_unsupported"].includes(errorCodeOf(error))) {
      return { schedules: [], at: Math.floor(host.now() / 1000) }
    }
    throw error
  })
}

export function infoForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  parts: "full" | "summary",
  signal?: AbortSignal,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration)) {
    return Promise.reject(refused("execution_target_required", "an exact Session execution is required"))
  }
  const key = JSON.stringify([machineID, sessionID, parts])
  const previous = host.pinnedInfoFlights.get(key)
  if (previous?.generation === executionGeneration) return previous.promise
  const run = async () => {
    if (previous) await previous.promise.catch(() => undefined)
    if (signal?.aborted) throw refused("read_aborted", "the Session detail was closed")
    if (host.readWaiters?.has(machineID + "\u0000" + sessionID + "\u0000info." + parts)) {
      throw refused("cloud_read_busy", "an unpinned Session info read is already in flight")
    }
    return host._read(
      { machine: machineID, session: sessionID },
      "info",
      { parts, machine_id: machineID, expected_generation: executionGeneration },
      "info." + parts,
      undefined,
      { signal },
    )
  }
  const promise = run().finally(() => {
    if (host.pinnedInfoFlights.get(key)?.promise === promise) host.pinnedInfoFlights.delete(key)
  })
  host.pinnedInfoFlights.set(key, { generation: executionGeneration, promise })
  return promise
}

export function skillsForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  signal?: AbortSignal,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration) || signal?.aborted) {
    return Promise.reject(refused("execution_target_required", "an exact Session execution is required"))
  }
  return host._read(
    { machine: machineID, session: sessionID },
    "skills",
    { machine_id: machineID, expected_generation: executionGeneration },
    "skills",
    undefined,
    { signal },
  )
}

export function imageThumbnail(
  host: StatusReadsHost,
  identity: { machine: string; session: string },
  id: string,
): Promise<ImageAnswerBytes> {
  const key = identity.machine + "\u0000thumb\u0000" + id
  const cached = host._cachedImage(key)
  if (cached) return Promise.resolve(cached)
  return host._whenImageSlotFree(async () => {
    const filled = host._cachedImage(key)
    if (filled) return filled
    const body = await host._read(identity, "image", { id, size: "thumb" }, "image." + id + ".thumb")
    const answer = imageAnswerBytes(id, body)
    host._rememberImage(key, answer)
    return answer
  })
}

export function imageForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  id: string,
  signal?: AbortSignal,
  size?: string,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration) ||
    typeof id !== "string" || !id || signal?.aborted) {
    return Promise.reject(refused("execution_target_required", "an exact Session image is required"))
  }
  const thumb = size === "thumb" && host.machineDescriptor?.(machineID)?.machine?.image_thumbnails_v1 === true
  const fields: Record<string, unknown> = {
    id,
    machine_id: machineID,
    expected_generation: executionGeneration,
    ...(thumb ? { size: "thumb" } : {}),
  }
  return host._whenImageSlotFree(() => host._read(
    { machine: machineID, session: sessionID },
    "image",
    fields,
    pinnedReadName("image", fields)!,
    undefined,
    { signal },
  )).catch((error) => {
    try {
      host.viewerEvents?.record?.("cloud.image.failed", {
        machine: machineID,
        code: errorCodeOf(error) || "read_failed",
        size: thumb ? "thumb" : "full",
      })
      host._scheduleViewerEvents?.()
    } catch { /* diagnostics cannot change the image failure */ }
    throw error
  })
}

export function readForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  type: string,
  fields: Record<string, unknown> = {},
  signal?: AbortSignal,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration) || signal?.aborted ||
    typeof fields !== "object" || !fields || Array.isArray(fields)) {
    return Promise.reject(refused("execution_target_required", "an exact Session execution is required"))
  }
  const body = { ...fields, machine_id: machineID, expected_generation: executionGeneration }
  const answer = pinnedReadName(type, body)
  if (!pinnedRead(type, body) || !answer) {
    return Promise.reject(refused("read_only_channel", "the selected read is not supported on the pinned channel"))
  }
  return host._read({ machine: machineID, session: sessionID }, type, body, answer, undefined, { signal })
}

export function waitForPinnedTranscript(
  host: StatusReadsHost,
  promise: Promise<unknown>,
  signal?: AbortSignal,
): Promise<unknown> {
  if (!signal) return promise
  return new Promise((resolve, reject) => {
    const abort = () => {
      signal.removeEventListener("abort", abort)
      reject(host._abortedRead())
    }
    signal.addEventListener("abort", abort, { once: true })
    if (signal.aborted) abort()
    promise.then((page) => {
      signal.removeEventListener("abort", abort)
      resolve(page)
    }, (error) => {
      signal.removeEventListener("abort", abort)
      reject(error)
    })
  })
}

export async function readGenerationTranscript(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  signal?: AbortSignal,
  held?: TranscriptPage | TranscriptPageSnapshot | null,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (host.readWaiters?.has(machineID + "\u0000" + sessionID + "\u0000transcript")) {
    throw refused("cloud_read_busy", "an unpinned Session transcript read is already in flight")
  }
  const machine = host.machineDescriptor?.(machineID)?.machine
  const version = machine?.transcript_tools_v2 === true ? "tools-v2" : "tools-v1"
  const heldSnapshot = held as TranscriptPageSnapshot | null | undefined
  const known = heldSnapshot?.id === sessionID && typeof heldSnapshot.version === "string" && /^[0-9a-f]{64}$/u.test(heldSnapshot.version)
    ? heldSnapshot.version
    : ""
  const delta = version === "tools-v2" && !!known && machine?.transcript_delta_v1 === true
  const fullView = version + (typeof DecompressionStream === "function" ? "z" : "")
  const view = (delta ? "delta-v1" + (typeof DecompressionStream === "function" ? "z" : "") : fullView) +
    (known ? ":" + known : "")
  const fields = { limit: 200, priority: "foreground", machine_id: machineID, expected_generation: executionGeneration }
  if (machine?.transcript_tools_v1 !== true) {
    return host._read({ machine: machineID, session: sessionID }, "transcript", fields, "transcript", undefined, { signal })
  }
  try {
    const page = await host._read(
      { machine: machineID, session: sessionID },
      "transcript",
      { ...fields, view },
      "transcript.view." + view,
      undefined,
      { signal },
    ) as (TranscriptDeltaAnswer & { unchanged?: boolean; version?: string }) | null
    if (page?.unchanged === true) {
      if (!known || page.version !== known) throw refused("transcript_cursor_stale", "The held page no longer matches")
      return held
    }
    return page?.delta !== undefined || page?.baseVersion !== undefined
      ? applyTranscriptDelta(heldSnapshot, page, sessionID)
      : page
  } catch (error) {
    if (signal?.aborted) throw host._abortedRead()
    const code = errorCodeOf(error)
    if (delta && ["transcript_cursor_stale", "invalid_transcript_view", "bad_payload"].includes(code)) {
      return host._read(
        { machine: machineID, session: sessionID },
        "transcript",
        { ...fields, view: fullView },
        "transcript.view." + fullView,
        undefined,
        { signal },
      )
    }
    if (version === "tools-v2" && code === "invalid_transcript_view") {
      const fallback = "tools-v1" + (typeof DecompressionStream === "function" ? "z" : "")
      return host._read(
        { machine: machineID, session: sessionID },
        "transcript",
        { ...fields, view: fallback },
        "transcript.view." + fallback,
        undefined,
        { signal },
      )
    }
    if (!["malformed_read", "cloud_read_timeout"].includes(code)) throw error
    return host._read({ machine: machineID, session: sessionID }, "transcript", fields, "transcript", undefined, { signal })
  }
}

export function transcriptForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  signal?: AbortSignal,
  held?: TranscriptPage | TranscriptPageSnapshot | null,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration)) {
    return Promise.reject(refused("execution_target_required", "an exact Session execution is required"))
  }
  if (signal?.aborted) return Promise.reject(host._abortedRead())
  const key = JSON.stringify([machineID, sessionID])
  const previous = livePinnedTranscript(host.pinnedTranscriptFlights.get(key)) ?? null
  if (previous?.generation === executionGeneration && previous.promise) {
    if (previous.signal === signal) return previous.promise
    return waitForPinnedTranscript(host, previous.promise, signal).catch((error) => {
      if (previous.signal?.aborted && !signal?.aborted) {
        return transcriptForGeneration(host, destination, signal, held)
      }
      throw error
    })
  }
  const flight: PinnedTranscriptFlight = {
    generation: executionGeneration,
    signal,
    blockedBy: previous,
    settled: false,
    promise: null,
  }
  const run = async () => {
    while (flight.blockedBy && !signal?.aborted) {
      const blocker = flight.blockedBy
      await blocker.promise?.catch(() => undefined)
      flight.blockedBy = livePinnedTranscript(blocker.blockedBy) ?? null
    }
    if (signal?.aborted) throw host._abortedRead()
    return readGenerationTranscript(host, destination, signal, held)
  }
  flight.promise = waitForPinnedTranscript(host, run(), signal).finally(() => {
    flight.settled = true
    if (host.pinnedTranscriptFlights.get(key) !== flight) return
    const blockedBy = livePinnedTranscript(flight.blockedBy) ?? null
    if (blockedBy) host.pinnedTranscriptFlights.set(key, blockedBy)
    else host.pinnedTranscriptFlights.delete(key)
  })
  host.pinnedTranscriptFlights.set(key, flight)
  return flight.promise
}

/** Older pages keep their own read name, so they cannot settle the newest page's waiter. */
export function transcriptPageForGeneration(
  host: StatusReadsHost,
  destination: SessionExecutionDestination,
  before: number,
  signal?: AbortSignal,
  revision?: string,
): Promise<unknown> {
  const { machineID, sessionID, executionGeneration } = destination
  if (!machineID || !sessionID || !GENERATION.test(executionGeneration) ||
    !Number.isSafeInteger(before) || before < 1) {
    return Promise.reject(refused("execution_target_required", "an exact older Session page is required"))
  }
  if (signal?.aborted) return Promise.reject(refused("read_aborted", "the Session detail was closed"))
  const answer = "transcript.before." + before + (revision ? ".revision." + revision : "")
  const fields: Record<string, unknown> = {
    limit: 200,
    before,
    ...(revision ? { revision } : {}),
    priority: "foreground",
    machine_id: machineID,
    expected_generation: executionGeneration,
  }
  const machine = host.machineDescriptor?.(machineID)?.machine
  if (machine?.transcript_tools_v1 !== true) {
    return host._read({ machine: machineID, session: sessionID }, "transcript", fields, answer, undefined, { signal })
  }
  const version = machine?.transcript_tools_v2 === true ? "tools-v2" : "tools-v1"
  const view = version + (typeof DecompressionStream === "function" ? "z" : "")
  return host._read(
    { machine: machineID, session: sessionID },
    "transcript",
    { ...fields, view },
    answer + ".view." + view,
    undefined,
    { signal },
  ).catch((error) => {
    const code = errorCodeOf(error)
    if (version === "tools-v2" && code === "invalid_transcript_view") {
      const fallback = "tools-v1" + (typeof DecompressionStream === "function" ? "z" : "")
      return host._read(
        { machine: machineID, session: sessionID },
        "transcript",
        { ...fields, view: fallback },
        answer + ".view." + fallback,
        undefined,
        { signal },
      )
    }
    if (!["malformed_read", "cloud_read_timeout"].includes(code)) throw error
    return host._read({ machine: machineID, session: sessionID }, "transcript", fields, answer, undefined, { signal })
  })
}
