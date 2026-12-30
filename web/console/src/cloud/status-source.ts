import { SESSION_INVENTORY_ID, SESSION_INVENTORY_LIMIT, channelSegment } from "./client-identity.ts"
import type { AssistantSkill, Icon, SessionRow, TranscriptEntry } from "@clawdline/contract"
import { ProjectAssistantShapeValues } from "../../../contract/src/generated.ts"
import type { ArtifactRef } from "../session/media/artifact-tile.js"
import { menuFingerprint } from "../session/fingerprint.ts"
import { parseExecutionMode } from "../session/execution-mode-parse.ts"
import type { MachineSessionProjection, SessionContent, SessionDestination, MachineListPresentation, SessionOlderPage,
  SessionProjectionSource } from "./all-machine-sessions.js"
import { destinationAvailable, destinationKey } from "./all-machine-sessions.ts"
import { descriptorChildCloseDeadlines, descriptorParents, record, STATUS_FRESH_MS, statusGapTarget, statusInventoryIDs, statusPassTransition, statusProjection, statusAssistants, statusBackends, statusStates } from "./status-projection.ts"
import { errorCodeOf, refused, SESSION_GENERATION } from "./status-client-protocol.ts"
import type { CloudWriteClient } from "./cloud-client-contract.ts"
import type { CloudClientHandle } from "./copied.js"

import { wireEnum, wireText } from "./cloud-wire-shared.ts"

function listDestination(machineID: string, row: Record<string, unknown> | null): SessionDestination | null {
  const generation = row?.execution_generation
  if (typeof row?.id !== "string" || typeof generation !== "string" || !SESSION_GENERATION.test(generation) ||
      typeof row.title !== "string" || !row.title.trim()) return null
  return { machineID, sessionID: row.id, executionGeneration: generation }
}

function listIcon(value: unknown): Icon | undefined {
  const icon = record(value)
  if (typeof icon?.accent !== "string" || !Array.isArray(icon.cells) ||
    !icon.cells.every((line: unknown) => Array.isArray(line) &&
      line.every((cell: unknown) => cell === null || typeof cell === "string"))) return undefined
  return { accent: icon.accent, cells: icon.cells, svg: typeof icon.svg === "string" ? icon.svg : undefined }
}

function listBotDispatch(value: unknown): SessionRow["bot_dispatch"] {
  const dispatch = record(value)
  if (!dispatch) return undefined
  const { name, task_title } = dispatch
  const appearance = record(dispatch.appearance)
  const dispatcher = record(dispatch.dispatcher)
  const project = record(dispatch.project)
  const shape = ProjectAssistantShapeValues.find((value) => value === appearance?.shape)
  return {
    name: typeof name === "string" ? name : undefined,
    ...(typeof task_title === "string" && { task_title }),
    ...(typeof dispatcher?.machine_id === "string" && dispatcher.machine_id &&
      typeof dispatcher.bot_id === "string" && dispatcher.bot_id && {
      dispatcher: { machine_id: dispatcher.machine_id, bot_id: dispatcher.bot_id },
    }),
    ...(typeof project?.key === "string" && project.key && typeof project.name === "string" && project.name && {
      project: { key: project.key, name: project.name, icon: listIcon(project.icon) },
    }),
    ...(shape && typeof appearance?.color === "string" && {
      appearance: { shape, color: appearance.color },
    }),
  }
}

type StatusClient = CloudClientHandle & Pick<CloudWriteClient,
  "infoForGeneration" | "listPresentationsForMachine" | "refreshSessionStatus" |
  "transcriptPageForGeneration" | "skillsForGeneration" | "imageForGeneration"> & {
  /** A recent Relay machine_offline ACK, cleared by a live machine envelope. */
  machineOffline?: ReadonlyMap<string, { until: number }>
  now?(): number
  readContentCapabilities?: ReadonlyMap<string, unknown>
  detailSnapshots?: ReadonlyMap<string, unknown>
  openDetail?(destination: SessionDestination): void
  closeDetail?(destination: SessionDestination): void
  subscribe?(channels: string[]): unknown
  unsubscribe?(channels: string[]): void
  recoverStatusRow?(machineID: string, sessionID: string, snapshotGeneration: string): Promise<boolean>
  recoverStatusMarker?(machineID: string): Promise<boolean>
  readTimeoutMs?: number
  cancelStatusRecoveries?(): void
  viewerEvents?: { record?(event: string, data: Record<string, unknown>, key?: string): unknown }
  // The daemon compares the execution generation before releasing content.
  transcriptForGeneration?(destination: SessionDestination, signal: AbortSignal): Promise<unknown>
}

async function readPinnedDetailPair(
  client: Pick<StatusClient, "infoForGeneration" | "transcriptForGeneration">,
  destination: SessionDestination,
  signal: AbortSignal,
  onTiming: (part: "info" | "transcript", ms: number) => void,
): Promise<{ infoReply: Record<string, unknown> | null; reply: Record<string, unknown> | null }> {
  const linked = new AbortController()
  const abortLinked = () => linked.abort()
  if (signal.aborted) linked.abort()
  else signal.addEventListener("abort", abortLinked, { once: true })
  const started = Date.now()
  const infoPromise = Promise.resolve()
    .then(() => client.infoForGeneration!(destination, linked.signal))
    .then((value) => { onTiming("info", Date.now() - started); return record(value) })
    .catch((error) => { linked.abort(); throw error })
  const transcriptPromise = Promise.resolve()
    .then(() => client.transcriptForGeneration!(destination, linked.signal))
    .then((value) => { onTiming("transcript", Date.now() - started); return record(value) })
    .catch((error) => { linked.abort(); throw error })
  try {
    const [infoReply, reply] = await Promise.all([infoPromise, transcriptPromise])
    return { infoReply, reply }
  } finally {
    signal.removeEventListener("abort", abortLinked)
  }
}

function reportListFailure(client: StatusClient, machineID: string, reason: string,
  code: string, ms: number, failures: number): void {
  try {
    client.viewerEvents?.record?.("cloud.status_list.failed", { machine: machineID, reason, code, ms,
      failures, support: pinnedReadSupport(client, machineID) },
    ["cloud.status_list.failed", machineID, code].join("|"))
  } catch { /* diagnostics cannot fail a Session read */ }
}

// Report one content-free gap record per machine and snapshot pass.
function reportGap(client: StatusClient, machineID: string, projection: MachineSessionProjection): void {
  if (projection.kind !== "unavailable" || projection.reason !== "event_gap") return
  try {
    const missing = statusGapTarget(client, machineID)
    const now = client.now?.() ?? Date.now()
    client.viewerEvents?.record?.("cloud.status_list.gap", { machine: machineID,
      missing: missing?.sessionID ?? null, transition: statusPassTransition(client, machineID),
      latest: projection.latest?.length ?? 0,
      marker_age_s: Number.isFinite(projection.observedAt) ? Math.round((now - projection.observedAt!) / 1000) : null },
    ["cloud.status_list.gap", machineID, missing?.snapshotGeneration ?? ""].join("|"))
  } catch { /* diagnostics cannot fail a Session read */ }
}

function channels(destination: SessionDestination): string[] {
  const suffix = channelSegment(destination.machineID) + "/" + channelSegment(destination.sessionID)
  return ["s/" + suffix, "t/" + suffix]
}

type UnavailableContent = Extract<SessionContent, { kind: "unavailable" }>
type Question = Extract<SessionContent, { kind: "ready" }>["question"]

function transcriptPage(reply: unknown, sessionID: string, before?: number):
  { entries: TranscriptEntry[]; nextBefore?: number; signature?: string } | null {
  const page = record(reply)
  if (!page || !Array.isArray(page.entries) ||
    (page.id !== undefined && page.id !== sessionID) ||
    (page.nextBefore !== undefined && (!Number.isSafeInteger(page.nextBefore) || Number(page.nextBefore) < 1 ||
      (before !== undefined && Number(page.nextBefore) >= before)))) return null
  const entries = page.entries.map((entry: unknown) => record(entry))
  if (entries.some((entry) => !entry || typeof entry.role !== "string" || typeof entry.text !== "string")) return null
  // Keep structured transcript entries and their wire timestamps.
  return { entries: entries as unknown as TranscriptEntry[],
    ...(typeof page.signature === "string" ? { signature: page.signature } : {}),
    nextBefore: page.nextBefore === undefined ? undefined : Number(page.nextBefore) }
}

// Only a fresh authenticated capability can prove a machine is too old for pinned reads.
type PinnedReadSupport = "yes" | "no" | "unconfirmed"

/** Retry a missing retained status row after a refused or timed-out recovery. */
export const STATUS_GAP_RETRY_MS = 5_000
/** Missing inventory markers need a bounded replay, then a slower retry than a row gap. */
export const STATUS_MARKER_RETRY_MS = 60_000

type RetainedRecovery = { promise: Promise<boolean>; retryAt: number }

async function recoverRetained(
  attempts: Map<string, RetainedRecovery>, key: string, retryMs: number,
  now: () => number, ask: () => Promise<boolean>,
): Promise<number> {
  let attempt = attempts.get(key)
  if (!attempt || attempt.retryAt <= now()) {
    attempt = { promise: ask().catch(() => false), retryAt: Number.POSITIVE_INFINITY }
    attempts.set(key, attempt)
  }
  if (await attempt.promise) {
    if (attempts.get(key) === attempt) attempts.delete(key)
  } else if (attempt.retryAt === Number.POSITIVE_INFINITY) attempt.retryAt = now() + retryMs
  return attempts.get(key)?.retryAt ?? now() + retryMs
}

type DirectList = { projection: Extract<MachineSessionProjection, { kind: "ready" }>; reply: Record<string, unknown> }

/** A pinned machine reply is a complete, authenticated fallback while ss/ replays a missing row. */
function directList(client: StatusClient, machineID: string, reply: unknown, nowMs: number, inventoryIDs: readonly string[] | null,
  held: MachineSessionProjection): DirectList | null {
  const body = record(reply)
  if (!body || (body.complete !== true && body.complete !== false) || !Number.isFinite(body.at) ||
    Math.abs(nowMs - Number(body.at) * 1000) > STATUS_FRESH_MS ||
    !Array.isArray(body.sessions) || body.sessions.length > SESSION_INVENTORY_LIMIT) return null
  const sessions: { row: Record<string, unknown>; destination: SessionDestination; status: Record<string, unknown> }[] = []
  for (const value of body.sessions) {
    const row = record(value)
    const destination = listDestination(machineID, row)
    const status = record(row?.status)
    if (!row || !destination?.sessionID || !status || !wireEnum(String(status.state), statusStates)) return null
    sessions.push({ row, destination, status })
  }
  const ids = sessions.map(({ destination }) => destination.sessionID)
  if (new Set(ids).size !== ids.length) return null
  const taskParents = descriptorParents(client, machineID, ids, nowMs)
  const byConversation = new Map<string, string | null>()
  for (const { destination, status } of sessions) {
    const conversation = status.sessionId
    if (typeof conversation !== "string" || !conversation) continue
    byConversation.set(conversation, byConversation.has(conversation) ? null : destination.sessionID)
  }
  // An incomplete scan proves absence only if its IDs match the signed inventory.
  const complete = body.complete === true || !!inventoryIDs && ids.length === inventoryIDs.length &&
    ids.every((id) => inventoryIDs.includes(id))
  const snapshotGeneration = "direct:" + nowMs
  // An older list can recover omitted coordinator flags only from the same signed execution.
  const known = new Map((held.rows ?? (held.kind === "unavailable" ? held.latest : undefined) ?? []).map((row) =>
    [row.destination.sessionID + "\u0000" + row.destination.executionGeneration, row]))
  return { reply: body, projection: { kind: "ready", complete, observedAt: nowMs,
    snapshotGeneration,
    rows: sessions.map(({ row, destination, status }) => {
      const ownerConversation = record(status.epic_parent)?.owner_session_id
      const listedParent = typeof status.parent_session_id === "string" && ids.includes(status.parent_session_id) &&
        status.parent_session_id !== destination.sessionID ? status.parent_session_id : null
      const parentSessionID = listedParent ?? taskParents.get(destination.sessionID) ??
        (typeof ownerConversation === "string" ? byConversation.get(ownerConversation) : null)
      const before = known.get(destination.sessionID + "\u0000" + destination.executionGeneration)
      const menu = record(status.menu)
      const options = menu?.options
      const replyProven = status.state === "waiting" && Array.isArray(options) && options.length > 0 &&
        (status.screen_reading === "read" && !menu?.source ||
          status.screen_reading === "unavailable" && menu?.source === "transcript")
      return { destination, state: String(status.state),
      assistant: wireEnum(row.assistant, statusAssistants) ?? before?.assistant,
      backend: wireEnum(row.backend, statusBackends) ?? before?.backend,
      executionMode: parseExecutionMode(status.execution_mode) ?? before?.executionMode,
      parentSessionID: parentSessionID && parentSessionID !== destination.sessionID ? parentSessionID : before?.parentSessionID,
      machineScope: status.machine_scope === true || before?.machineScope === true,
      coordinatorBound: status.coordinator_bound === true || before?.coordinatorBound === true,
      needsAttention: status.work_person_needed === true ||
        typeof status.attention_count === "number" && status.attention_count > 0,
      providerBlock: status.provider_block === "model_capacity" || status.provider_block === "sign_in_required" ? status.provider_block : undefined,
      waitingForReply: replyProven ? true as const : undefined,
      freshness: "current" as const, observedAt: nowMs, snapshotGeneration }
    }) } }
}

function pinnedReadSupport(client: StatusClient, machineID: string, nowMs = Date.now()): PinnedReadSupport {
  const capability = record(client.readContentCapabilities?.get(machineID))
  if (!capability || !Number.isFinite(capability.at) ||
    Math.abs(nowMs - Number(capability.at) * 1000) > STATUS_FRESH_MS) return "unconfirmed"
  return capability.supported === true ? "yes" : "no"
}

function supportsPinnedRead(client: StatusClient, machineID: string, nowMs = Date.now()): boolean {
  return pinnedReadSupport(client, machineID, nowMs) !== "no"
}

function retainedStatus(reading: MachineSessionProjection, reason: "offline" | "stale", retryAt?: number): MachineSessionProjection {
  return { kind: "unavailable", reason, observedAt: reading.observedAt,
    rows: reading.rows?.map((row) => ({ ...row, freshness: "stale" })),
    complete: reading.complete,
    snapshotGeneration: reading.snapshotGeneration, unknownTargets: reading.unknownTargets, retryAt }
}

/** Rich rows are visible only after an exact s/ subscription and must name the same execution. */
export function pinnedQuestion(client: Pick<StatusClient, "detailSnapshots">, destination: SessionDestination,
  nowMs = Date.now()): Question {
  const row = record(client.detailSnapshots?.get(destination.machineID + "\u0000" + destination.sessionID))
  const identity = record(row?.identity)
  const source = record(row?.source)
  const menu = record(row?.menu)
  if (!row || !identity || identity.machine !== destination.machineID || identity.session !== destination.sessionID ||
    row.machine !== destination.machineID || row.session !== destination.sessionID ||
    row.execution_generation !== destination.executionGeneration || source?.freshness !== "current" ||
    !Number.isFinite(source.observed_at) || Math.abs(nowMs - Number(source.observed_at) * 1000) > STATUS_FRESH_MS ||
    !menu || !Array.isArray(menu.options) || menu.options.length === 0 ||
    (menu.question !== undefined && typeof menu.question !== "string") ||
    (menu.steps !== undefined && (!Array.isArray(menu.steps) || menu.steps.some((step: unknown) => {
      const part = record(step)
      return !part || typeof part.done !== "boolean" || typeof part.label !== "string"
    })))) return null
  const options = menu.options.map((option: unknown) => record(option))
  if (options.some((option: Record<string, unknown> | null) => !option || !Number.isSafeInteger(option.n) ||
    Number(option.n) < 1 || Number(option.n) > 9 || typeof option.label !== "string" ||
    typeof option.can !== "boolean")) return null
  const answerable = options.filter((option: Record<string, unknown> | null) => option!.can === true)
  if (!answerable.length || new Set(options.map((option: Record<string, unknown> | null) => option!.n)).size !== options.length) return null
  return { text: typeof menu.question === "string" ? menu.question : undefined,
    fingerprint: menuFingerprint(menu as never),
    options: answerable.map((option: Record<string, unknown> | null) => ({ key: String(option!.n), label: String(option!.label) })),
    observedAt: Number(source.observed_at) * 1000 }
}

/** Reads current client per call so token renewal does not strand the fleet page. */
/**
 * `clientChanged` is told each time `current()` starts answering a different
 * client. A token renewal builds a whole new client and puts it there
 * (`cloud-boot.js`), and a subscription left listening to the one it replaced
 * hears nothing again: a Session that a schedule opened on the machine, with
 * no press on this page to read it, stayed off the list until a reload.
 */
export function statusSource(current: () => StatusClient | null,
  clientChanged?: (listener: () => void) => () => void): SessionProjectionSource {
  let attemptedClient: StatusClient | null = null
  const gapAttempts = new Map<string, { generation: string;
    sessions: Map<string, RetainedRecovery> }>()
  const markerAttempts = new Map<string, RetainedRecovery>()
  const opened = new Map<string, StatusClient>()
  const directLists = new Map<string, { client: StatusClient; until: number; value: DirectList | null; failures: number;
    promise?: Promise<DirectList | null> }>()
  const imageSignals = new Map<string, AbortController>()
  const visibleArtifacts = new Map<string, Set<string>>()
  // The console.closed_session_receipts bound applies to presentation-only fences.
  const closedReceipts = new Map<string, { destination: SessionDestination; pass?: string }>()
  const closureListeners = new Set<Parameters<SessionProjectionSource["subscribe"]>[0]>()
  const receiptLimit = 512
  const withoutClosed = (machineID: string, projection: MachineSessionProjection): MachineSessionProjection => {
    const signed = statusProjection(current(), machineID)
    for (const [key, receipt] of closedReceipts) {
      if (receipt.destination.machineID !== machineID) continue
      // Only a newer signed pass can clear a receipt after the closed execution disappears.
      if (signed.kind === "ready" && signed.snapshotGeneration !== receipt.pass &&
        !signed.rows.some(row => row.destination.sessionID === receipt.destination.sessionID) &&
        !projection.rows?.some(row => destinationKey(row.destination) === key)) closedReceipts.delete(key)
    }
    if (!projection.rows) return projection
    const rows = projection.rows.filter(row => !closedReceipts.has(destinationKey(row.destination)))
    // A signed replacement supersedes a direct row for the closed execution.
    if (signed.kind === "ready") for (const { destination } of closedReceipts.values()) {
      if (destination.machineID !== machineID) continue
      const replacement = signed.rows.find(row => row.destination.sessionID === destination.sessionID &&
        row.destination.executionGeneration !== destination.executionGeneration && row.freshness === "current")
      if (replacement && !rows.some(row => destinationKey(row.destination) === destinationKey(replacement.destination)))
        rows.push(replacement)
    }
    return { ...projection, rows }
  }
  const readRawMachine = async (machineID: string, signal: AbortSignal, fresh = false): Promise<MachineSessionProjection> => {
    const client = current()
    if (!client || client.ready === false) return { kind: "unavailable", reason: "unknown" }
    if (client !== attemptedClient) {
      attemptedClient = client
      gapAttempts.clear()
      markerAttempts.clear()
      directLists.clear()
    }
    const offline = client.machineOffline?.get(machineID)
    if (!fresh && offline && Number.isFinite(offline.until)) {
      const now = client.now?.() ?? Date.now()
      if (now < offline.until) return retainedStatus(statusProjection(client, machineID), "offline", offline.until + 1)
      const expired = statusProjection(client, machineID)
      return expired.kind === "unavailable" && (expired.reason === "stale" || expired.reason === "old_version") ? expired
        : { kind: "unavailable", reason: "unknown", observedAt: expired.observedAt }
    }
    let projection = statusProjection(client, machineID)
    // Skip recovery for stale machines unless the caller requests a fresh read.
    const roster = await client.machines().catch(() => null)
    if (signal.aborted) return projection
    if (!fresh && roster?.machines.find((entry) => entry.id === machineID)?.freshness === "stale")
      return retainedStatus(projection, "stale")
    const cachedDirect = directLists.get(machineID)
    if (!fresh && cachedDirect?.value && cachedDirect.client === client &&
      cachedDirect.until > (client.now?.() ?? Date.now()) &&
      cachedDirect.value.projection.observedAt > (projection.observedAt ?? 0) &&
      roster?.machines.some((machine) => machine.id === machineID && machine.freshness === "current"))
      return cachedDirect.value.projection
    // Allow a bounded list probe while the capability advertisement is still unknown.
    if ((fresh || projection.kind === "unavailable" &&
      (projection.reason === "unknown" || projection.reason === "event_gap" || projection.reason === "stale")) &&
      client.listPresentationsForMachine && pinnedReadSupport(client, machineID) !== "no" && !signal.aborted) {
      const now = client.now?.() ?? Date.now()
      let cached = directLists.get(machineID)
      if (fresh || !cached || cached.client !== client || cached.until <= now) {
        const started = now
        const reason = projection.kind === "unavailable" ? projection.reason : "stale"
        const failures = cached?.client === client ? cached.failures : 0
        const promise = client.listPresentationsForMachine(machineID, fresh ? signal : new AbortController().signal)
          .then((reply) => {
            const value = directList(client, machineID, reply, client.now?.() ?? Date.now(),
              statusInventoryIDs(client, machineID, client.now?.() ?? Date.now()), statusProjection(client, machineID))
            if (!value) reportListFailure(client, machineID, reason, "invalid_reply",
              (client.now?.() ?? Date.now()) - started, failures + 1)
            return value
          }, (error: unknown) => {
            const code = (error as { code?: unknown })?.code
            reportListFailure(client, machineID, reason, typeof code === "string" ? code : "untyped",
              (client.now?.() ?? Date.now()) - started, failures + 1)
            return null
          })
        cached = { client, until: now + STATUS_GAP_RETRY_MS, value: null,
          failures, promise }
        directLists.set(machineID, cached)
        void promise.then((value) => { if (directLists.get(machineID) === cached) {
          cached!.value = value
          cached!.promise = undefined
          // Back off repeated missing or invalid replies.
          cached!.failures = value ? 0 : Math.min(5, cached!.failures + 1)
          if (!value) cached!.until = (client.now?.() ?? Date.now()) +
            Math.min(STATUS_MARKER_RETRY_MS, STATUS_GAP_RETRY_MS * 2 ** (cached!.failures - 1))
        } })
      }
      const direct = cached.promise ? await cached.promise : cached.value
      if (direct && !signal.aborted && current() === client) {
        const answer = await client.machines()
        if (answer.machines.some((machine) => machine.id === machineID && machine.freshness === "current"))
          return direct.projection
      }
      if (fresh) return { kind: "unavailable", reason: "unknown" }
      projection = statusProjection(client, machineID)
      if (projection.kind === "unavailable" && projection.reason === "stale")
        projection = { ...projection, retryAt: cached.until }
    }
    if (projection.kind === "unavailable" && projection.reason === "unknown" &&
      !client.statusSnapshots?.has(JSON.stringify([machineID, SESSION_INVENTORY_ID])) &&
      client.recoverStatusMarker && !signal.aborted) {
      const retryAt = await recoverRetained(markerAttempts, machineID, STATUS_MARKER_RETRY_MS,
        () => client.now?.() ?? Date.now(), () => client.recoverStatusMarker!(machineID))
      projection = statusProjection(client, machineID)
      if (projection.kind === "unavailable" && projection.reason === "unknown") {
        return { ...projection, retryAt: Math.min(retryAt, directLists.get(machineID)?.until ?? Infinity) }
      }
    }
    if (projection.kind === "unavailable" && projection.reason === "event_gap" &&
      !statusPassTransition(client, machineID) && client.recoverStatusRow) {
      const missing = statusGapTarget(client, machineID)
      if (missing && !signal.aborted) {
        let attempts = gapAttempts.get(machineID)
        if (!attempts || attempts.generation !== missing.snapshotGeneration) {
          attempts = { generation: missing.snapshotGeneration, sessions: new Map() }
          gapAttempts.set(machineID, attempts)
        }
        // A retained marker can arrive before its rows. Let replay settle before reporting a gap.
        const retryAt = await recoverRetained(attempts.sessions, missing.sessionID, STATUS_GAP_RETRY_MS,
          () => client.now?.() ?? Date.now(),
          () => client.recoverStatusRow!(machineID, missing.sessionID, missing.snapshotGeneration))
        projection = statusProjection(client, machineID)
        if (projection.kind === "unavailable" && projection.reason === "event_gap") {
          reportGap(client, machineID, projection)
          return { ...projection, retryAt }
        }
      }
    }
    if (projection.kind !== "ready" || signal.aborted) {
      if (projection.kind === "unavailable" && projection.reason === "unknown" && !projection.retryAt) {
        const until = directLists.get(machineID)?.until
        if (until) return { ...projection, retryAt: until }
      }
      reportGap(client, machineID, projection)
      return projection
    }
    const answer = await client.machines()
    const machine = answer.machines.find((entry) => entry.id === machineID)
    if (!machine || machine.freshness === "unknown") return { kind: "unavailable", reason: "unknown" }
    if (machine.freshness !== "current") return retainedStatus(projection, "stale")
    return projection
  }
  const readMachine = async (machineID: string, signal: AbortSignal, fresh = false): Promise<MachineSessionProjection> =>
    withoutClosed(machineID, await readRawMachine(machineID, signal, fresh))
  const detailUnavailable = async (destination: SessionDestination, signal: AbortSignal): Promise<UnavailableContent | null> => {
    const reading = await readMachine(destination.machineID, signal)
    const reason = reading.kind === "unavailable"
      ? detailProblem(reading.reason) : destinationAvailable(destination, reading)
    return reason === "ready" ? null : { kind: "unavailable", reason: reason === "waiting" ? "unknown" : reason }
  }
  const stillOpen = (key: string, client: StatusClient, signal: AbortSignal) =>
    !signal.aborted && opened.get(key) === client

  const readHeldContent = async (
    client: StatusClient, destination: SessionDestination, signal: AbortSignal,
    read: () => Promise<unknown>,
  ) => {
    const stillReady = async () => {
      const projection = await readMachine(destination.machineID, signal)
      return projection.kind === "ready" && destinationAvailable(destination, projection) === "ready"
    }
    if (!await stillReady()) throw refused("execution_generation_changed", "Session execution changed")
    const reply = record(await read())
    const ready = await stillReady()
    if (!stillOpen(destinationKey(destination), client, signal) || !ready ||
        !supportsPinnedRead(client, destination.machineID)) {
      throw refused("execution_generation_changed", "Session execution changed")
    }
    return reply
  }

  return {
    childCloseDeadlines: machineID => descriptorChildCloseDeadlines(current(), machineID),
    confirmedClosed(destination) {
      const key = destinationKey(destination)
      const pass = statusProjection(current(), destination.machineID).snapshotGeneration
      closedReceipts.delete(key)
      closedReceipts.set(key, { destination, pass })
      while (closedReceipts.size > receiptLimit) closedReceipts.delete(closedReceipts.keys().next().value!)
      directLists.delete(destination.machineID)
      for (const listener of closureListeners)
        listener({ machineID: destination.machineID, sessionID: destination.sessionID, kind: "changed", closed: destination })
    },
    readMachine,
    async refreshSessionStatus(destination, signal): Promise<void> {
      const client = current()
      if (!client?.refreshSessionStatus || signal.aborted) return
      await client.refreshSessionStatus(destination.machineID, destination.sessionID, signal)
    },
    async readMachinePresentations(machineID, signal): Promise<MachineListPresentation[] | null> {
      const client = current()
      if (!client?.listPresentationsForMachine || pinnedReadSupport(client, machineID) === "no" || signal.aborted) return null
      const before = await readMachine(machineID, signal)
      if (before.kind !== "ready") return null
      try {
        const direct = before.snapshotGeneration?.startsWith("direct:") ? directLists.get(machineID) : null
        const held = direct?.client === client ? direct.value : null
        // Reuse direct presentation data only within the shorter status retry window.
        const heldAt = Number(held?.projection.snapshotGeneration?.slice("direct:".length))
        const reply = held && held.projection.snapshotGeneration === before.snapshotGeneration &&
          Number.isFinite(heldAt) && (client.now?.() ?? Date.now()) - heldAt < STATUS_GAP_RETRY_MS
          ? held.reply : record(await client.listPresentationsForMachine(machineID, signal))
        const after = await readMachine(machineID, signal)
        if (signal.aborted || current() !== client || after.kind !== "ready" ||
          pinnedReadSupport(client, machineID) === "no" || !Array.isArray(reply?.sessions)) return null
        const listObservedAt = Number(reply.at) * 1000
        const trustworthyListTime = Number.isFinite(listObservedAt) &&
          Math.abs((client.now?.() ?? Date.now()) - listObservedAt) <= STATUS_FRESH_MS
        const currentRows = new Map(after.rows.map((row) => [destinationKey(row.destination), row]))
        const visible = new Set(before.rows.map((row) => destinationKey(row.destination)))
        const result: MachineListPresentation[] = []
        for (const raw of reply.sessions) {
          const session = record(raw)
          const destination = listDestination(machineID, session)
          if (!session || !destination) continue
          const key = destinationKey(destination)
          if (!visible.has(key) || !currentRows.has(key)) continue
          const status = record(session.status)
          const state = status?.state
          result.push({ destination, projection: currentRows.get(key), title: (session.title as string).trim(),
            botDispatch: listBotDispatch(session.bot_dispatch),
            observedAt: trustworthyListTime ? listObservedAt : undefined,
            assistant: wireEnum(session.assistant, statusAssistants),
            cwd: wireText(session.cwd),
            projectKey: wireText(session.project_key),
            status: status && typeof status.work_state === "string" &&
              typeof state === "string" && wireEnum(state, statusStates)
              ? status as Partial<SessionRow> : undefined,
            icon: listIcon(session.icon) })
        }
        return result
      } catch { return null }
    },
    async readImage(destination, artifact, size): Promise<{ url: string; release: () => void }> {
      const key = destinationKey(destination)
      const client = current()
      const controller = imageSignals.get(key)
      if (!client || !controller || !stillOpen(key, client, controller.signal) ||
        !client.imageForGeneration || !visibleArtifacts.get(key)?.has(artifact.id) ||
        !supportsPinnedRead(client, destination.machineID)) {
        throw refused("execution_generation_changed", "Session image is unavailable")
      }
      const reply = await readHeldContent(client, destination, controller.signal, () =>
        client.imageForGeneration!(destination, artifact.id, controller.signal, size === "thumb" ? "thumb" : undefined))
      if (!reply || reply.id !== artifact.id || (reply.media_type !== "image/png" && reply.media_type !== "image/jpeg") ||
        !Number.isSafeInteger(reply.byte_count) || Number(reply.byte_count) < 1 || typeof reply.data !== "string") {
        throw refused("malformed_reply", "Invalid image answer")
      }
      const raw = atob(reply.data)
      if (raw.length !== reply.byte_count) throw refused("malformed_reply", "Invalid image bytes")
      const bytes = Uint8Array.from(raw, (byte) => byte.charCodeAt(0))
      const url = URL.createObjectURL(new Blob([bytes], { type: reply.media_type }))
      return { url, release: () => URL.revokeObjectURL(url) }
    },
    async readSkills(destination, signal): Promise<AssistantSkill[]> {
      const client = current()
      if (!client || opened.get(destinationKey(destination)) !== client || !client.skillsForGeneration || signal.aborted ||
        !supportsPinnedRead(client, destination.machineID)) throw refused("old_version", "Session skills are unavailable")
      const reply = await readHeldContent(client, destination, signal, () => client.skillsForGeneration!(destination, signal))
      if (!Array.isArray(reply?.skills) || reply.skills.some((item: unknown) => {
        const skill = record(item)
        return !skill || typeof skill.name !== "string" || typeof skill.description !== "string" || typeof skill.source !== "string"
      })) throw refused("malformed_reply", "Invalid Session skills")
      return reply.skills as AssistantSkill[]
    },
    async readQuestion(destination, signal) {
      const client = current()
      if (!client || signal.aborted) return null
      const reading = await readMachine(destination.machineID, signal)
      if (reading.kind !== "ready" || destinationAvailable(destination, reading) !== "ready" || signal.aborted) return null
      return pinnedQuestion(client, destination)
    },
    subscribe(listener) {
      closureListeners.add(listener)
      let client: StatusClient | null = null
      let stop: (() => void) | undefined
      const transitions = new Map<string, ReturnType<typeof setTimeout>>()
      const clearTransition = (machineID: string) => {
        const timer = transitions.get(machineID)
        if (timer) clearTimeout(timer)
        transitions.delete(machineID)
      }
      const detach = () => {
        stop?.()
        stop = undefined
        for (const machineID of transitions.keys()) clearTransition(machineID)
        client?.cancelStatusRecoveries?.()
      }
      const attach = (): boolean => {
        const next = current()
        if (next === client) return false
        detach()
        client = next
        stop = next?.events((event) => {
          if ((event.type === "machine_reachability" || event.type === "orchestrator") &&
            typeof event.machine === "string") {
            listener({ machineID: event.machine, kind: event.type === "orchestrator" ? "access_changed" : "changed" })
            return
          }
          if (event.type === "sessions" && event.identity?.machine && event.identity?.session &&
            event.identity.session !== SESSION_INVENTORY_ID) {
            listener({ machineID: event.identity.machine, sessionID: event.identity.session, kind: "detail_changed" })
            return
          }
          if (event.type !== "session_status" || !event.identity?.machine) return
          const machineID = event.identity.machine
          const projection = statusProjection(next, machineID)
          if (projection.kind === "unavailable" && projection.reason === "event_gap" &&
            statusPassTransition(next, machineID)) {
            if (!transitions.has(machineID)) transitions.set(machineID, setTimeout(() => {
              transitions.delete(machineID)
              listener({ machineID, kind: "gap" })
            }, next?.readTimeoutMs ?? STATUS_FRESH_MS))
            return
          }
          clearTransition(machineID)
          listener({ machineID, sessionID: event.identity.session === SESSION_INVENTORY_ID
            ? undefined : event.identity.session,
          kind: projection.kind === "unavailable" && projection.reason === "event_gap" ? "gap" : "changed" })
        })
        return true
      }
      attach()
      const unwatch = clientChanged?.(() => {
        if (!attach() || !client?.statusSnapshots) return
        // Recheck machines whose realignment arrived during handoff.
        const machines = new Set<string>()
        for (const key of client.statusSnapshots.keys()) {
          try {
            const [machineID] = JSON.parse(key) as unknown[]
            if (typeof machineID === "string" && machineID) machines.add(machineID)
          } catch { /* a key this page did not write names no machine */ }
        }
        for (const machineID of machines) listener({ machineID, kind: "changed" })
      })
      return () => { closureListeners.delete(listener); unwatch?.(); detach() }
    },
    async readDetail(destination, signal): Promise<SessionContent> {
      const client = current()
      if (!client || client.ready === false) return { kind: "unavailable", reason: "unknown" }
      const initial = await detailUnavailable(destination, signal)
      if (initial) return initial
      // A fresh ss/ row alone does not authorize an r/ content read.
      const support = pinnedReadSupport(client, destination.machineID)
      if (support === "no") return { kind: "unavailable", reason: "old_version" }
      if (!client.infoForGeneration || !client.transcriptForGeneration || !client.subscribe || !client.unsubscribe ||
        !client.openDetail || !client.closeDetail) {
        return { kind: "unavailable", reason: "old_version" }
      }
      const pinned = channels(destination)
      const key = destinationKey(destination)
      const firstOpen = opened.get(key) !== client
      const started = Date.now()
      let infoMs: number | null = null
      let transcriptMs: number | null = null
      let outcome = "unknown"
      // Retain the exact s/ lease so cached replay cannot trigger a resubscribe loop.
      if (firstOpen) {
        client.openDetail(destination)
        client.subscribe(pinned)
        opened.set(key, client)
        imageSignals.get(key)?.abort()
        imageSignals.set(key, new AbortController())
        visibleArtifacts.delete(key)
      }
      try {
        if (signal.aborted) return { kind: "unavailable", reason: "unknown" }
        const { infoReply, reply } = await readPinnedDetailPair(client, destination, signal, (part, ms) => {
          if (part === "info") infoMs = ms
          else transcriptMs = ms
        })
        if (!infoReply || signal.aborted) return { kind: "unavailable", reason: "unknown" }
        const afterRead = await detailUnavailable(destination, signal)
        if (afterRead) return afterRead
        const page = transcriptPage(reply, destination.sessionID)
        if (!page) return { kind: "unavailable", reason: "unknown" }
        visibleArtifacts.set(key, new Set(page.entries.flatMap((entry) => entry.artifacts?.map((artifact) => artifact.id) ?? [])))
        const session = record(record(infoReply.info)?.session)
        outcome = "ready"
        return { kind: "ready", destination, observedAt: Date.now(),
          info: { title: wireText(session?.title),
            assistant: wireText(session?.assistant),
            model: wireText(session?.model) },
          ...page,
          question: pinnedQuestion(client, destination) }
      } catch (error) {
        const code = (error as { code?: unknown } | null)?.code
        outcome = typeof code === "string" ? code : "failed"
        return { kind: "unavailable", reason: contentFailure(error), code: outcome }
      } finally {
        // Only the first detail read records content-free timings.
        if (firstOpen) {
          try { client.viewerEvents?.record?.("cloud.detail.first_read", {
            machine: destination.machineID, session: destination.sessionID,
            outcome: signal.aborted ? "aborted" : outcome,
            total_ms: Date.now() - started, info_ms: infoMs, transcript_ms: transcriptMs,
          }, "cloud.detail.first_read|" + destination.machineID + "|" + destination.sessionID) } catch { /* diagnostics cannot fail a read */ }
        }
      }
    },
    async readOlder(destination, before, signal, revision): Promise<SessionOlderPage> {
      const client = current()
      if (!client || opened.get(destinationKey(destination)) !== client || signal.aborted ||
        !Number.isSafeInteger(before) || before < 1) return { kind: "unavailable", reason: "unknown" }
      const availability = await detailUnavailable(destination, signal)
      if (availability) return availability
      const support = pinnedReadSupport(client, destination.machineID)
      if (support === "no" || !client.transcriptPageForGeneration) {
        return { kind: "unavailable", reason: "old_version" }
      }
      try {
        const reply = await client.transcriptPageForGeneration(destination, before, signal, revision)
        if (!stillOpen(destinationKey(destination), client, signal)) {
          return { kind: "unavailable", reason: "unknown" }
        }
        const still = await detailUnavailable(destination, signal)
        if (still) return still
        if (!supportsPinnedRead(client, destination.machineID)) return { kind: "unavailable", reason: "old_version" }
        const page = transcriptPage(reply, destination.sessionID, before)
        if (page) for (const entry of page.entries) for (const artifact of entry.artifacts ?? []) {
          visibleArtifacts.get(destinationKey(destination))?.add(artifact.id)
        }
        return page ? { kind: "ready", destination, before, ...page,
          ...(revision ? { requestedRevision: revision } : {}) } : { kind: "unavailable", reason: "unknown" }
      } catch (error) {
        return { kind: "unavailable", reason: olderFailure(error),
          ...(errorCodeOf(error) === "transcript_cursor_stale" ? { code: "transcript_cursor_stale" } : {}) }
      }
    },
    closeDetail(destination) {
      const key = destinationKey(destination)
      const client = opened.get(key) || current()
      opened.delete(key)
      imageSignals.get(key)?.abort()
      imageSignals.delete(key)
      visibleArtifacts.delete(key)
      client?.closeDetail?.(destination)
      client?.unsubscribe?.(channels(destination))
    },
  }
}

function contentFailure(error: unknown): Extract<SessionContent, { kind: "unavailable" }>["reason"] {
  const code = errorCodeOf(error)
  return code === "machine_offline" ? "offline"
    : code === "execution_generation_changed" ? "changed"
    : code === "read_transcript_required" || code === "forbidden" || code === "cloud_read_needs_send_prompt" ? "no_permission"
    : code === "old_version" || code === "bad_request" ? "old_version" : "unknown"
}

function olderFailure(error: unknown): Extract<SessionContent, { kind: "unavailable" }>["reason"] {
  const code = errorCodeOf(error)
  return code === "malformed_read" || code === "unsupported" || code === "unsupported_read"
    ? "old_version" : contentFailure(error)
}

function detailProblem(reason: Extract<MachineSessionProjection, { kind: "unavailable" }>["reason"]): Extract<SessionContent, { kind: "unavailable" }>["reason"] {
  return reason === "offline" || reason === "stale" || reason === "old_version" || reason === "no_permission"
    ? reason : "unknown"
}
