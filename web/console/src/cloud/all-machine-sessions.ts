import type { AssistantSkill, Icon, SessionExecutionMode, SessionRow, TranscriptEntry } from "@clawdline/contract"
import type { ArtifactRef } from "../session/media/artifact-tile.js"

/**
 * The hosted fleet view consumes only the content-free session status projection.
 * The Cloud client adapter belongs to the projection feature. A missing adapter
 * is an unsupported source, never an empty account or a rich `s/` fallback.
 */
export interface SessionDestination {
  machineID: string
  sessionID: string
  executionGeneration: string
}

/** Select the pinned Cloud detail during render, before local selection effects run. */
export function sessionDetailID(localID: string | null, target: SessionDestination | null,
  readerMachine: string | null, rows: readonly SessionRow[]): string | null {
  if (!target) return localID
  if (readerMachine !== target.machineID) return null
  return rows.some((row) => row.id === target.sessionID &&
    row.execution_generation === target.executionGeneration) ? target.sessionID : null
}

export interface FleetMachine {
  id: string
  name: string
  platform: string
  freshness: "current" | "stale" | "unknown"
  /** The newest signed report this browser opened from it (`machineIdentityFacts`), or null. */
  seenAt?: number | null
  paired?: boolean
  /** Cloud account API for the owner's Linux machine wake controls. */
  instaBoxWakeOrigin?: string
}

export function fleetMachineOffline(freshness: FleetMachine["freshness"], reading?: MachineSessionProjection): boolean {
  return freshness === "stale" || reading?.kind === "unavailable" && reading.reason === "offline"
}

/** Metadata from a pinned, read_transcript-authorized list read. */
export interface SessionListPresentation {
  title: string
  botDispatch?: SessionRow["bot_dispatch"]
  /** Time of the authenticated machine list that supplied this status. */
  observedAt?: number
  assistant?: "claude" | "codex" | "antigravity" | "grok"
  cwd?: string
  /** The Project the machine would accept this Session into (`project_key`). */
  projectKey?: string
  icon?: Icon
  /** Display fields from the same per-machine batch read as the title. */
  status?: Partial<SessionRow>
}

export interface MachineListPresentation extends SessionListPresentation {
  destination: SessionDestination
  /** Current exact execution verified around the pinned list read. */
  projection?: ProjectedSession
}

/**
 * Every machine's Sessions as the voice copilot reads them on 所有機器: the
 * page's own presentations, each with its machine and the folder facts the
 * copilot groups a spoken report by. Without `cwd` and `project_key` every
 * Session fell into one unnamed Project (calls of 2026-11-14 01:04, `project: ""`).
 */
export function copilotFleetRows(presentations: Iterable<MachineListPresentation>,
  machineNames: ReadonlyMap<string, string>, readings: readonly MachineSessionProjection[]): { machine: string; machineName: string; row: Record<string, unknown> }[] {
  // Presentation titles can outlive an execution. Only a current projection
  // can admit that exact execution to a voice report or a voice tool.
  const current = new Set(readings.flatMap(reading => reading.kind === "ready"
    ? reading.rows.filter(row => row.freshness === "current").map(row => destinationKey(row.destination))
    : []))
  return [...presentations].filter(p => current.has(destinationKey(p.destination))).map((p) => ({
    machine: p.destination.machineID,
    machineName: machineNames.get(p.destination.machineID) ?? p.destination.machineID,
    row: {
      ...(p.status ?? {}), id: p.destination.sessionID, label: p.title,
      execution_generation: p.destination.executionGeneration,
      assistant: p.assistant ?? p.status?.assistant ?? "",
      ...(p.cwd ? { cwd: p.cwd } : {}), ...(p.projectKey ? { project_key: p.projectKey } : {}),
      ...(p.icon ? { icon: p.icon } : {}),
    },
  }))
}

/** Retain display facts only from the same execution's keyed list cache. */
export function mergeListPresentation(row: SessionListPresentation,
  previous?: SessionListPresentation): SessionListPresentation {
  return {
    title: row.title,
    botDispatch: row.botDispatch,
    assistant: row.assistant ?? previous?.assistant,
    icon: row.icon ?? previous?.icon, cwd: row.cwd ?? previous?.cwd,
    status: row.status ?? previous?.status,
    observedAt: row.status ? row.observedAt : previous?.observedAt,
  }
}

/** A status projection contains no name; never present its routing id as one. */
export function fleetRowTitle(row: ProjectedSession, presentation: SessionListPresentation | undefined,
  unavailableWord: string, confirmedTitle?: string): string {
  return row.machineScope ? "Clawdfather" : confirmedTitle ?? (presentation?.title || unavailableWord)
}

/**
 * The rows whose titles the fleet list still has a use for.
 *
 * A reading that went stale or unknown keeps its rows on screen, so it keeps
 * their titles too. Counting only `ready` readings dropped every title the
 * moment a phone came back from the background with five-minute-old status,
 * and the whole list read "Unknown" until the machine answered again.
 */
export function shownDestinationKeys(readings: readonly (MachineSessionProjection | undefined)[]): Set<string> {
  return new Set(readings.flatMap((reading) => reading?.rows?.map((row) => destinationKey(row.destination)) ?? []))
}

/** Keep a prior list reading for the same execution, unless fresh ss/ contradicts its state. */
/**
 * The key one machine's pinned list is re-read on.
 *
 * The pinned read is what carries titles, icons and work notes, and the fleet
 * list asks for it again whenever this changes. `presentationGeneration` is
 * the machine's display facts as one id; a machine that does not send it is
 * one whose `snapshotGeneration` still moves with every display change, so
 * that is the fallback, and the observation time is the fallback for a reading
 * with neither.
 */
export function presentationPass(reading: Extract<MachineSessionProjection, { kind: "ready" }>): string {
  return reading.presentationGeneration ?? reading.snapshotGeneration ?? String(reading.observedAt)
}

export function displayedPresentationStatus(row: ProjectedSession,
  presentation: SessionListPresentation | undefined): Partial<SessionRow> | undefined {
  const status = presentation?.status
  return row.freshness === "current" && status?.state &&
    (status.state !== row.state || status.provider_block !== row.providerBlock || status.execution_mode !== row.executionMode) &&
    (!Number.isFinite(presentation?.observedAt) || presentation!.observedAt! < row.observedAt) ? undefined : status
}

export interface ProjectedSession {
  destination: SessionDestination
  /**
   * There is no name here, and there never was.
   *
   * These rows come from the content-free `ss/` status projection, which
   * carries no content by design — a name is content. The field used to hold
   * the session id so the list always had *something* to draw, and what it
   * drew was `%12` where a person expected the Session they named. A name
   * arrives only with the pinned list read (`readMachinePresentations`), so
   * until it does the list waits for its authorized presentation read.
   */
  title?: undefined
  assistant?: "claude" | "codex" | "antigravity" | "grok"
  backend?: "tmux" | "iterm" | "ps" | "owned" | "claude_remote"
  executionMode?: SessionExecutionMode
  parentSessionID?: string
  machineScope?: boolean
  coordinatorBound?: boolean
  state: string
  freshness: "current" | "stale" | "unknown"
  needsAttention?: boolean
  providerBlock?: "model_capacity" | "sign_in_required"
  waitingForReply?: true
  observedAt: number
  lastMovementAt?: number
  completedUnconfirmed?: boolean
  snapshotGeneration?: string
  sourceProvenance?: string
  inventoryComplete?: boolean
  noProgressAfterMs?: number
  noMovement?: boolean
  closeBlocked?: boolean
  failedAgentCount?: number
  runningAgentCount?: number
  agentCountUnknown?: boolean
  /** How full the conversation's context window is, 0…100. */
  contextPercent?: number
  /** Shells and daemon callbacks the machine's complete row listed. */
  shellCount?: number
}

/** A signed fleet identity applies only to the opened execution on its reader machine. */
export function identifyOpenedFleetRow(rows: SessionRow[], target: SessionDestination | null,
  readerMachine: string | null, identity: Pick<ProjectedSession, "machineScope" | "coordinatorBound"> | null): SessionRow[] {
  if (!target || readerMachine !== target.machineID || identity?.machineScope !== true) return rows
  return rows.map((row) => row.id === target.sessionID && row.execution_generation === target.executionGeneration
    ? { ...row, machine_scope: true, coordinator_bound: identity.coordinatorBound === true } : row)
}

/** Show a confirmed title while the machine's presentation pass catches up. */
export function withConfirmedFleetTitle(rows: SessionRow[], target: SessionDestination | null,
  readerMachine: string | null, title: string | undefined): SessionRow[] {
  if (title === undefined || !target || readerMachine !== target.machineID) return rows
  return rows.map((row) => row.id === target.sessionID && row.execution_generation === target.executionGeneration
    ? { ...row, label: title } : row)
}

/**
 * Why a Session's conversation is not on screen, and the one press that
 * answers it. A reason with nothing a person can do about it carries no
 * action; a reason that has one must carry it, because the sentence alone
 * used to be the whole screen.
 */
export type FleetDetailProblem = { text: string; action?: { label: string; run: () => void } }

export type ProjectionProblem = "offline" | "stale" | "unknown" | "old_version" | "no_permission" | "unresponsive" | "event_gap" | "bad_projection"

export type MachineSessionProjection =
  /**
   * `presentationGeneration` is the machine's display facts as one id, and the
   * fleet list re-reads its pinned machine list when it changes. It used to key
   * that read on `snapshotGeneration`, which moved with every display change
   * because the machine drew a fresh pass id for each one; a machine that
   * states the pass id of a *set* keeps it still while a work line moves, so
   * the list needs this to know a title or work note may have changed. Absent
   * against a machine that does not send it, and the key falls back.
   */
  | { kind: "ready"; complete: boolean; observedAt: number; snapshotGeneration?: string; presentationGeneration?: string;
      rows: ProjectedSession[]; unknownTargets?: number }
  | { kind: "unavailable"; reason: ProjectionProblem; observedAt?: number; rows?: ProjectedSession[]; retryAt?: number;
      complete?: boolean; snapshotGeneration?: string; unknownTargets?: number
      /**
       * An `event_gap`'s rows that did arrive. They never decide which
       * Sessions are listed — the gap means that is not known — only what a
       * Session already on the list now says (`afterEventGap`).
       */
      latest?: ProjectedSession[] }

/** A selected status row for optional actions outside the original composer. */
export interface DetailActionContext {
  destination: SessionDestination
  machine: FleetMachine
  row: Extract<MachineSessionProjection, { kind: "ready" }>["rows"][number]
  projection: Extract<MachineSessionProjection, { kind: "ready" }>
  content: SessionContent | null
}

export type SessionContent =
  | { kind: "ready"; destination: SessionDestination; observedAt: number; info: { title?: string; assistant?: string; model?: string };
      entries: TranscriptEntry[];
      nextBefore?: number;
      signature?: string;
      question: { text?: string; fingerprint: string; options: { key: string; label: string }[]; observedAt: number } | null }
  | { kind: "unavailable"; reason: "no_permission" | "old_version" | "unknown" | "offline" | "stale" | "changed" | "unconfirmed";
      code?: string }

export type SessionOlderPage =
  | { kind: "ready"; destination: SessionDestination; before: number;
      entries: TranscriptEntry[]; nextBefore?: number; signature?: string; requestedRevision?: string }
  | Extract<SessionContent, { kind: "unavailable" }>

export interface SessionProjectionSource {
  /** Automatic close deadlines by terminal ID from this machine's signed task descriptor. */
  childCloseDeadlines?(machineID: string): ReadonlyMap<string, number | undefined>
  /** Apply a successful terminal close receipt to every list of this exact execution. */
  confirmedClosed?(destination: SessionDestination): void
  /** Must settle or reject; each machine is requested independently. */
  readMachine(machineID: string, signal: AbortSignal, fresh?: boolean): Promise<MachineSessionProjection>
  /** Request a fresh machine observation of the opened Session. Published status arrives through subscribe. */
  refreshSessionStatus?(destination: SessionDestination, signal: AbortSignal): Promise<void>
  /** One read_transcript-authorized display snapshot per machine; each row is joined by execution. */
  readMachinePresentations?(machineID: string, signal: AbortSignal): Promise<MachineListPresentation[] | null>
  /** Content is requested only after a person opens an exact destination. */
  readDetail(destination: SessionDestination, signal: AbortSignal): Promise<SessionContent>
  /** A person asks for one older page on the same opened, pinned detail. */
  readOlder?(destination: SessionDestination, before: number, signal: AbortSignal, revision?: string): Promise<SessionOlderPage>
  /** Recheck the signed rich row when an opened detail receives a new menu. */
  readQuestion?(destination: SessionDestination, signal: AbortSignal): Promise<Extract<SessionContent, { kind: "ready" }>["question"]>
  /** Read slash-menu metadata only for the open, exact execution. */
  readSkills?(destination: SessionDestination, signal: AbortSignal): Promise<AssistantSkill[]>
  /** Resolve a visible transcript artifact only for the opened execution. */
  readImage?(destination: SessionDestination, artifact: ArtifactRef, size?: "thumb" | "full"): Promise<{ url: string; release: () => void }>
  /** Release both the rich Session and transcript channels on detail exit. */
  closeDetail?(destination: SessionDestination): void
  /** An event gap invalidates that machine's current projection and detail cache. */
  subscribe(listener: (event: { machineID: string; kind: "changed" | "gap" | "detail_changed" | "access_changed"; sessionID?: string; closed?: SessionDestination }) => void): () => void
}

const DESTINATION = /^#machine=([^&]+)&session=([^&]+)&generation=([^&]+)$/

export function destinationKey(value: SessionDestination): string {
  return JSON.stringify([value.machineID, value.sessionID, value.executionGeneration])
}

export function destinationFragment(value: SessionDestination): string {
  return `#machine=${encodeURIComponent(value.machineID)}&session=${encodeURIComponent(value.sessionID)}&generation=${encodeURIComponent(value.executionGeneration)}`
}

/** Canonicalizing a Session must not consume its exact file-preview destination. */
export function destinationFragmentWithOutput(value: SessionDestination, hash: string): string {
  const current = destinationFromFragment(hash)
  const output = /&output=[0-9a-f]{64}$/.exec(hash)?.[0] ?? ""
  return destinationFragment(value) + (current && destinationKey(current) === destinationKey(value) ? output : "")
}

export function destinationFromFragment(hash: string): SessionDestination | null {
  // Output links retain the complete pinned Session address, plus one opaque file ID.
  hash = hash.replace(/&output=[0-9a-f]{64}$/, "")
  // Push URLs also contain #session first so the same notification still
  // opens in the local, single-machine console.
  const match = DESTINATION.exec(hash) || /^#session=([^&]+)&machine=([^&]+)&generation=([^&]+)$/.exec(hash)
  if (!match) return null
  try {
    const notification = hash.startsWith("#session=")
    const machineID = decodeURIComponent(match[notification ? 2 : 1])
    const sessionID = decodeURIComponent(match[notification ? 1 : 2])
    const executionGeneration = decodeURIComponent(match[3])
    if (!machineID || !sessionID || !/^[0-9a-f]{32}$/.test(executionGeneration)) return null
    return { machineID, sessionID, executionGeneration }
  } catch {
    return null
  }
}

/** Refuse malformed or cross-machine rows instead of silently routing them. */
export function checkedProjection(machineID: string, reply: MachineSessionProjection): MachineSessionProjection {
  if (reply.kind === "unavailable" && !reply.rows) return reply
  const rows = reply.rows
  if (!rows) return { kind: "unavailable", reason: "bad_projection" }
  if (reply.kind === "ready" && (typeof reply.complete !== "boolean" || !Number.isFinite(reply.observedAt)))
    return { kind: "unavailable", reason: "bad_projection" }
  if (reply.kind === "unavailable" && (!Number.isFinite(reply.observedAt) ||
    !["stale", "offline", "event_gap", "unknown", "unresponsive"].includes(reply.reason) ||
    rows.some((row) => row.freshness === "current")))
    return { kind: "unavailable", reason: "bad_projection" }
  if (rows.some((row) =>
    row.destination.machineID !== machineID || !row.destination.sessionID ||
    !/^[0-9a-f]{32}$/u.test(row.destination.executionGeneration) || !Number.isFinite(row.observedAt) ||
    !["current", "stale", "unknown"].includes(row.freshness)
  )) return { kind: "unavailable", reason: "bad_projection" }
  const keys = new Set(rows.map((row) => destinationKey(row.destination)))
  return keys.size === rows.length ? reply : { kind: "unavailable", reason: "bad_projection" }
}

/** No content request may start from an unknown, stale, or superseded source. */
export function destinationAvailable(destination: SessionDestination, projection: MachineSessionProjection | undefined): "ready" | "waiting" | "changed" | "stale" | "unknown" {
  if (!projection || projection.kind !== "ready") return "waiting"
  const row = projection.rows.find((item) => destinationKey(item.destination) === destinationKey(destination))
  return row ? row.freshness === "current" ? "ready" : row.freshness : projection.complete ? "changed" : "waiting"
}

/**
 * The same Session's current execution, when the one a person opened is gone.
 *
 * An assistant that restarts keeps its terminal id and gets a new generation
 * (`docs/cloud-wire.md`), so a pinned read that was fine a minute ago refuses.
 * Refusing the read is right; stranding the person on it is not. This names
 * the row that replaced it, so the console can re-pin to a generation the
 * machine itself published as current instead of showing a dead sentence.
 *
 * It is not a way around the pin: the answer is a complete three-part
 * destination from a fresh `ready` projection, and the caller reads it exactly
 * as it reads any other opened row. Ambiguity refuses — with no single current
 * row for that Session there is nothing to follow.
 */
export function supersedingDestination(destination: SessionDestination,
  projection: MachineSessionProjection | undefined): SessionDestination | null {
  if (!projection || projection.kind !== "ready") return null
  if (destinationAvailable(destination, projection) !== "changed") return null
  const rows = projection.rows.filter((row) =>
    row.destination.machineID === destination.machineID &&
    row.destination.sessionID === destination.sessionID &&
    row.freshness === "current")
  return rows.length === 1 ? rows[0].destination : null
}

/** One automatic recovery per user opening, shared by both detail readers. */
export class SessionExecutionRecovery {
  private attempted = false
  private opening = {}

  reset(): void { this.attempted = false; this.opening = {} }

  async recover(target: SessionDestination, read: () => Promise<MachineSessionProjection>,
    current: () => SessionDestination | null, adopt: (next: SessionDestination) => void): Promise<boolean> {
    if (this.attempted) return false
    this.attempted = true
    const opening = this.opening
    try {
      const projection = await read()
      const selected = current()
      if (opening !== this.opening || !selected || destinationKey(selected) !== destinationKey(target)) return false
      const next = supersedingDestination(target, projection) ??
        (destinationAvailable(target, projection) === "ready" ? target : null)
      if (!next) return false
      adopt(next)
      return true
    } catch { return false }
  }
}

export function afterEventGap(before: MachineSessionProjection | undefined, retryAt?: number,
  latest?: readonly ProjectedSession[]): MachineSessionProjection {
  // The previous set stays, because a gap cannot say which Sessions left. What
  // each of them says does: a row held from before the gap kept a Session that
  // had been answered and finished reading "waiting for you" until the next
  // whole pass, beside an open pane that showed it done.
  const newer = new Map((latest ?? []).map((row) => [destinationKey(row.destination), row]))
  return {
    kind: "unavailable", reason: "event_gap",
    ...(retryAt === undefined ? {} : { retryAt }),
    rows: before?.rows?.map((row) => {
      const fresh = newer.get(destinationKey(row.destination))
      return { ...(fresh && fresh.observedAt >= row.observedAt ? fresh : row), freshness: "stale" }
    }),
    observedAt: before?.observedAt,
    snapshotGeneration: before?.snapshotGeneration,
  }
}

/** A temporary status read failure cannot erase the last visible list or authorize its actions. */
export function settleProjection(machineID: string, before: MachineSessionProjection | undefined,
  incoming: MachineSessionProjection, unknownRetryMs?: number): MachineSessionProjection {
  const checkedReply = checkedProjection(machineID, incoming)
  // Store the deadline with this reading. Other machines can update the list
  // repeatedly without postponing its next attempt.
  const checked = checkedReply.kind === "unavailable" && checkedReply.reason === "unknown" &&
    !Number.isFinite(checkedReply.retryAt) && unknownRetryMs !== undefined
    ? { ...checkedReply, retryAt: Date.now() + unknownRetryMs } : checkedReply
  if (checked.kind !== "unavailable" || checked.rows ||
    !["event_gap", "unknown", "unresponsive", "stale", "offline"].includes(checked.reason)) return checked
  if (checked.reason === "event_gap") return afterEventGap(before, checked.retryAt, checked.latest)
  return before?.rows?.length ? {
    kind: "unavailable", reason: checked.reason,
    rows: before.rows.map((row) => ({ ...row, freshness: "stale" })),
    observedAt: before.observedAt, snapshotGeneration: before.snapshotGeneration,
    unknownTargets: before.unknownTargets, retryAt: checked.retryAt,
  } : checked
}

/** Schedule a status-only read when the earliest trusted status time expires. */
export function projectionRefreshAt(projection: MachineSessionProjection, freshnessMs: number,
  directRefreshMs = freshnessMs): number | null {
  if (projection.kind !== "ready") {
    return (projection.reason === "offline" || projection.reason === "event_gap" ||
      projection.reason === "unknown" || projection.reason === "stale") && Number.isFinite(projection.retryAt)
      ? projection.retryAt! : null
  }
  if (projection.snapshotGeneration?.startsWith("direct:")) return projection.observedAt + directRefreshMs + 1
  return Math.min(projection.observedAt, ...projection.rows.filter((row) => row.freshness === "current")
    .map((row) => row.observedAt)) + freshnessMs + 1
}

/** An older page can only extend the exact detail and cursor that requested it. */
export function prependOlderPage(current: SessionContent, page: SessionOlderPage):
  Extract<SessionContent, { kind: "ready" }> | null {
  if (current.kind !== "ready" || page.kind !== "ready" ||
    destinationKey(current.destination) !== destinationKey(page.destination) || current.nextBefore !== page.before ||
    ((current.signature?.startsWith("agy1:") || page.requestedRevision !== undefined) && current.signature !== page.requestedRevision) ||
    !Number.isSafeInteger(page.before) || page.before < 1 ||
    (page.nextBefore !== undefined && (!Number.isSafeInteger(page.nextBefore) || page.nextBefore < 1 || page.nextBefore >= page.before))) {
    return null
  }
  return { ...current, entries: [...page.entries, ...current.entries], nextBefore: page.nextBefore,
    ...(page.signature === undefined ? {} : { signature: page.signature }) }
}

export class SessionDetailCache {
  private readonly entries = new Map<string, Extract<SessionContent, { kind: "ready" }>>()

  get(destination: SessionDestination): Extract<SessionContent, { kind: "ready" }> | undefined {
    return this.entries.get(destinationKey(destination))
  }

  put(content: Extract<SessionContent, { kind: "ready" }>): boolean {
    if (content.entries.some((entry) => typeof entry.text !== "string") || !Number.isFinite(content.observedAt)) return false
    this.entries.set(destinationKey(content.destination), content)
    return true
  }

  invalidateMachine(machineID: string): void {
    for (const [key, value] of this.entries) if (value.destination.machineID === machineID) this.entries.delete(key)
  }
}
