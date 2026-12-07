// Same-origin console requests over the paired relay; each reader is scoped to one machine.
import type { CarriedWord, CarryTable } from "./carry.js"
import { resolveProjectedExecutionMode } from "../session/execution-mode-parse.ts"
import { dispatchGetRead } from "./relay-read-dispatch.ts"
import type { SessionRow, SessionsSnapshot, TaskList, TaskRow, TranscriptPage } from "@clawdline/contract"
import type { StreamHandle, StreamHandlers, StreamTransport } from "@clawdline/core"
import type { CloudWriteClient, WriteHost, WriteRoute } from "./relay-writer.js"
import type { MachineListPresentation, MachineSessionProjection, SessionDestination, SessionListPresentation } from "./all-machine-sessions.js"
import { authenticatedRefusalKey } from "./refusal-client.js"
import { squadEventIDValid } from "../session/skill-event-bounds.ts"
import { withPromptSuggestion } from "./prompt-suggestions.ts"
import { SESSION_INVENTORY_ID, channelSegment } from "./client-identity.ts"
import type {
  CloudEvent,
  CloudIdentity,
  CloudReadClient,
  CloudRow,
  CloudSchedule,
  CloudSchedules,
  CloudSessions,
  CloudSnippet,
  CloudSnippets,
  CloudTask,
  CloudTasks,
} from "./cloud-client-contract.js"
import { TranscriptReadCache } from "./transcript-cache.ts"
import {
  AbandonedRead,
  CLOUD_AGENT_LIMIT,
  CLOUD_SHELL_BYTES,
  CLOUD_TRANSCRIPT_LIMIT,
  FEATURE_WAIT_MS,
  FRESHNESS_ONLY,
  HEADER_CODES,
  MACHINE_LACKS_WORD,
  NotConnected,
  PASS_SETTLE_MS,
  QUESTION_RESTATE_MS,
  RECONNECT_WAIT_MS,
  REMEMBERED_COMMANDS_CUT,
  RICH_MENU_FRESH_MS,
  ROW_RESTATE_MS,
  STATUS_MARKER_FRESH_S,
  TRANSCRIPT_EXPECT_MS,
  TRANSCRIPT_EXPECT_REREAD_MS,
  TRANSCRIPT_LINE_REREAD_MS,
  TRANSCRIPT_MAX_REUSE_MS,
  UNANSWERED,
  abandonable,
  consoleRow,
  connectionState,
  descriptorObject,
  failureCode,
  headerReadDiagnostics,
  inventoryRowKeys,
  json,
  keyOf,
  machineApp,
  machineDescribed,
  machineWordPending,
  presentsEvery,
  readFailureRoute,
  relayRequestURL,
  waitForRelay,
  recordHeaderRead,
  squadEventConversations,
  statusActivity,
  transcriptPage,
  type HeaderReadDiagnostic,
  type PresentationWant,
  type SeamRow,
  viewerEvents,
  sameExecution,
  statusEnvelope,
} from "./relay-read-helpers.ts"

export type {
  CloudEvent,
  CloudIdentity,
  CloudReadClient,
  CloudRow,
  CloudSchedule,
  CloudSchedules,
  CloudSessions,
  CloudSnippet,
  CloudSnippets,
  CloudTask,
  CloudTasks,
  HeaderReadDiagnostic,
  PresentationWant,
  SeamRow,
}
export {
  AbandonedRead,
  CLOUD_AGENT_LIMIT,
  CLOUD_SHELL_BYTES,
  CLOUD_TRANSCRIPT_LIMIT,
  FEATURE_WAIT_MS,
  PASS_SETTLE_MS,
  RECONNECT_WAIT_MS,
  REMEMBERED_COMMANDS_CUT,
  ROW_RESTATE_MS,
  TRANSCRIPT_EXPECT_MS,
  TRANSCRIPT_EXPECT_REREAD_MS,
  TRANSCRIPT_LINE_REREAD_MS,
  TRANSCRIPT_MAX_REUSE_MS,
  headerReadDiagnostics,
  machineApp,
  machineDescribed,
  machineWordPending,
  presentsEvery,
  squadEventConversations,
  statusActivity,
}

export interface RelayReaderOptions {
  onExecutionChanged?: (machineID: string, sessionID: string) => void
  now?: () => number
  /** The interface's words for `GET /v1/strings`; the build's static catalog. */
  strings?: () => Promise<Record<string, string>>
  /** Called with a row each time something is answered, for the diagnostics log. */
  onAnswer?: (row: SeamRow) => void
  /** Vocabulary and refusal text for this build, supplied by CloudGate. */
  carry?: CarryTable
  /** `RECONNECT_WAIT_MS`, for a test. */
  reconnectWaitMs?: number
  /** `FEATURE_WAIT_MS`, for a test. */
  featureWaitMs?: number
  /** Hosted ss/ compatibility clock; no rich s/ snapshot is read when supplied. */
  statusList?: () => { at: number; complete: boolean }
  /** The original one-machine page reads exact rich rows named by ss/. */
  classicStatus?: boolean
  /** The fleet detail currently admitted for this reader; absent in single-machine mode. */
  fleetTarget?: () => SessionDestination | null
  /** Display facts from the already authorized per-machine list read. */
  fleetPresentation?: (target: SessionDestination) => SessionListPresentation | null
  /** A newer, authenticated fleet batch keeps an older ss/ replay from shrinking the list. */
  fleetPresentations?: (machineID: string) => MachineListPresentation[]
  /** The same bounded, pinned machine list used by the fleet when rich rows are missing. */
  listPresentations?: (machineID: string, expectedCount: number | null,
    expected?: readonly PresentationWant[] | null) => Promise<MachineListPresentation[] | null>
  /** The fleet's verified per-machine Session set; the classic list reads this first. */
  machineProjection?: (machineID: string, fresh?: boolean) => Promise<MachineSessionProjection>
  /** Share a successful terminal close with the fleet list of the same execution. */
  onClosed?: (destination: SessionDestination) => void
  /** Resolve an exact execution through the verified status source if ss/ replay is missing. */
  resolveSession?: (machineID: string, sessionID: string) => Promise<SessionDestination | null>
  /** Recheck one visible fleet mutation against the latest ss/ pass. */
  admitFleetMutation?: (target: SessionDestination) => Promise<void>
}

/** The writer `carryWrites` hands in: `RelayWriter`, typed by what this file calls. */
export interface WriteSeam {
  route(method: string, path: string): WriteRoute | null
  answer(route: WriteRoute, method: string, url: URL, init?: RequestInit): Promise<Response>
}

interface OpenStream {
  handlers: StreamHandlers
  off: (() => void) | null
  queued: boolean
}

export class RelayReader {
  private client: CloudReadClient | null = null
  private readonly now: () => number
  /** Identifies this page's sequence of snapshots, as a daemon's epoch identifies its process. */
  private readonly epoch: number
  private generation = 0
  private readonly streams = new Set<OpenStream>()
  /** The last disagreement `listDisagrees` read the list again for. */
  private listDisagreement = ""
  /** The first fleet read waits for the inventory receipt before it paints. */
  private initialSnapshotDelivered = false
  private initialSnapshotFlight: Promise<SessionsSnapshot> | null = null
  private readonly transcripts: TranscriptReadCache
  /** Successful terminal closes waiting for a newer terminal enumeration. */
  private readonly closedAt = new Map<string, number>()
  private readonly rows: SeamRow[] = []
  private readonly options: RelayReaderOptions
  private writer: WriteSeam | null = null
  /** Machine reads waiting for a connected client (`connectedFor`). */
  private readonly awaitingClient = new Set<() => void>()
  /** Descriptor waits that must follow a replacement Cloud client. */
  private readonly awaitingWords = new Set<() => void>()
  /** Whether this page has already said what it and the machine disagree about (`drift`). */
  private saidDrift = false
  /** The opened destination this reader last asked the machine to restate, and when. */
  private rowAsked: { key: string; at: number } | null = null
  /** The opened waiting Session whose question was last asked for (`withOpenedMenu`). */
  private questionAsked: { key: string; at: number } | null = null
  private presentationRead: { pass: string; until: number; promise: Promise<MachineListPresentation[] | null> } | null = null
  private listRetryTimer: ReturnType<typeof setTimeout> | null = null
  private listRetryMs = 5_000
  /** The one machine this reads. */
  readonly machine: string

  constructor(machine: string, options: RelayReaderOptions = {}) {
    this.machine = machine
    this.options = options
    this.now = options.now ?? (() => Date.now())
    this.epoch = this.now()
    this.transcripts = new TranscriptReadCache(this.now)
  }

  /** The paired device's current write capability, for disabling controls. */
  mayWrite(): boolean {
    return this.client?.allowWrites === true
  }

  /** What was asked of this seam, newest last, at most 400 rows. */
  get log(): readonly SeamRow[] {
    return this.rows
  }

  /** Renewals replace the attached client and wake its readers and streams. */
  attach(client: CloudReadClient): void {
    this.client = client
    this.presentationRead = null
    for (const wake of [...this.awaitingWords]) wake()
    for (const stream of this.streams) {
      this.bind(stream)
      if (client.ready !== false) stream.handlers.onOpen?.()
      this.queueFrame(stream)
    }
    if (client.ready !== false) for (const wake of [...this.awaitingClient]) wake()
  }

  /** A deliberate phone-side sample, confirmed by the selected machine's receipt. */
  async recordSendDiagnostic(code: string): Promise<void> {
    const client = this.client
    if (!client?.sendDiagnostic) throw Object.assign(new Error("Diagnostic delivery is unavailable"), { code: "cloud_not_carried" })
    await client.sendDiagnostic(this.machine, {
      code,
      connection: client.ready === false ? "not_ready" : "ready",
      online: typeof navigator === "undefined" ? null : navigator.onLine,
      visible: typeof document === "undefined" ? null : document.visibilityState,
    })
  }

  /** Deliver typed voice-stage metadata through the existing paired viewer log. */
  reportVoiceDiagnostic(row: { stage: string; code: string; bytes: number; complete: boolean; elapsedMs?: number }): void {
    try {
      const log = viewerEvents(this.client)
      log?.record?.("voice.recording.recovery", {
        machine: this.machine, stage: row.stage, code: row.code, bytes: row.bytes, complete: row.complete,
        ...(row.elapsedMs === undefined ? {} : { elapsed_ms: row.elapsedMs }),
      }, ["voice.recording.recovery", this.machine, row.stage, row.code].join("|"))
    } catch { /* recording recovery cannot depend on diagnostics */ }
  }

  /** Report the Board's read failure using only routing metadata. */
  reportSessionListFailure(failure: { code: string; elapsedMs: number }): boolean {
    try {
      const log = viewerEvents(this.client)
      if (typeof log?.record !== "function") return false
      log.record("work.sessions.read_failed", {
        word: "sessions.snapshot", machine: this.machine, code: failure.code, elapsed_ms: Math.round(failure.elapsedMs),
        connection: connectionState(this.client),
      }, ["work.sessions.read_failed", this.machine, failure.code].join("|"))
      return true
    } catch { return false }
  }

  get writeHost(): WriteHost {
    return {
      machine: this.machine,
      exactTarget: this.options.fleetTarget,
      admitExactTarget: this.options.admitFleetMutation,
      resolveSession: this.options.resolveSession,
      connected: () => this.connected() as CloudWriteClient,
      connectedFor: async (signal, word) => {
        const client = await this.connectedFor(signal)
        if (!client && signal?.aborted) throw new AbandonedRead(word)
        return client as CloudWriteClient | null
      },
      settledWords: (word, machine, signal) => this.settledWords(word, signal, machine),
      wrote: this.wrote.bind(this),
      closed: this.closed.bind(this),
      note: (row) => this.note(row.method, row.path, row.answer, row.code, row),
      reportWriteFailure: (row) => {
        try {
          const log = viewerEvents(this.client)
          log?.record?.("cloud.write.failed", { ...row, machine: this.machine,
            connection: connectionState(this.client) },
          ["cloud.write.failed", row.word, row.stage, row.code].join("|"))
        } catch { /* diagnostics cannot fail the person's action */ }
      },
    }
  }

  /** Carry the console's writes through `writer` (`RelayWriter`); without one, every write is refused by name. */
  carryWrites(writer: WriteSeam): void {
    this.writer = writer
  }

  /** A write invalidates the transcript; pending output keeps it fresh until it changes. */
  wrote(session: string, outcome: "done" | "unknown" | "refused"): void {
    this.transcripts.wrote(session, outcome)
  }

  /** A terminal close hides the row until newer terminal evidence or a complete inventory supersedes it. */
  closed(session: string, generation?: string): void {
    this.closedAt.set(session, Math.floor(this.now() / 1000))
    if (generation) this.options.onClosed?.({ machineID: this.machine, sessionID: session, executionGeneration: generation })
    for (const stream of this.streams) this.queueFrame(stream)
  }

  /** Compare this bundle with the connected machine's descriptor; null means the vocabulary is unknown. */
  drift(): { notCarried: string[]; notOnThisMachine: string[] } | null {
    const carried = this.options.carry?.carried
    if (!carried) return null
    const client = this.client as { machineDescriptor?: (machine: string) => { machine?: { commands?: unknown } } | null } | null
    const commands = client?.machineDescriptor?.(this.machine)?.machine?.commands
    if (!Array.isArray(commands)) return null
    const listed = new Set(commands.filter((word): word is string => typeof word === "string"))
    return {
      notCarried: [...listed].filter((word) => !carried.includes(word)).sort(),
      notOnThisMachine: carried.filter((word) => !listed.has(word)).sort(),
    }
  }

  private sayDrift(): void {
    if (this.saidDrift) return
    const found = this.drift()
    if (!found) return
    this.saidDrift = true
    if (!found.notCarried.length && !found.notOnThisMachine.length) return
    this.note("GET", "/v1/sessions", "local", "cloud_vocabulary_drift", {
      word: [...found.notCarried, ...found.notOnThisMachine.map((w) => "-" + w)].join(" "),
    })
  }

  /** The line went away (`reconnecting`, a terminal refusal). */
  lost(): void {
    for (const stream of this.streams) stream.handlers.onError?.(new Error("the relay connection is down"))
  }

  /** Preserve caller cancellation and report failed reads to the paired machine. */
  readonly fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const started = this.now()
    const method = (init?.method ?? (typeof input === "object" && "method" in input ? input.method : "GET")).toUpperCase()
    const url = relayRequestURL(input)
    const read = method === "GET" ? readFailureRoute(url) : null
    let cause: unknown
    let answer: Response | null = null
    try {
      const write = this.writer?.route(method, url.pathname) ?? null
      answer = write ? await this.writer!.answer(write, method, url, init) : method === "GET"
        ? await dispatchGetRead(this.readDispatchContext(), url, method, url.pathname, init)
        : this.refuse(method, url.pathname, 501, "cloud_not_carried", this.notCarried(method, url.pathname))
      return answer
    } catch (error) {
      cause = error
      answer = this.fetchFailure(method, url.pathname, error)
      return answer
    } finally {
      if (read && (!answer || answer.status >= 400)) this.reportReadFailure(read, started, cause, answer)
    }
  }

  private readDispatchContext() {
    return {
      machine: this.machine,
      now: this.now,
      currentClient: () => this.client,
      classicStatus: this.options.classicStatus === true,
      fleetTarget: () => this.options.fleetTarget?.() ?? null,
      resolveSession: this.options.resolveSession?.bind(this.options),
      strings: this.options.strings?.bind(this.options),
      only: this.only.bind(this),
      window: this.window.bind(this),
      refuse: this.refuse.bind(this),
      note: this.note.bind(this),
      notCarried: this.notCarried.bind(this),
      connected: this.connected.bind(this),
      connectedFor: this.connectedFor.bind(this),
      machineImplements: this.machineImplements.bind(this),
      machineRead: this.machineRead.bind(this),
      sessionRead: this.sessionRead.bind(this),
      coherentSession: this.coherentSession.bind(this),
      scheduleList: this.scheduleList.bind(this),
      initialSnapshot: this.initialSnapshot.bind(this),
      askRow: this.askRow.bind(this),
      transcript: this.transcript.bind(this),
      clearQuestionAsked: () => { this.questionAsked = null },
    }
  }

  private fetchFailure(method: string, path: string, error: unknown): Response {
    if (error instanceof AbandonedRead) {
      this.note(method, path, "unanswered", error.code, { word: error.word })
      throw error
    }
    const failure = error as { code?: unknown; status?: unknown; message?: unknown }
    const code = typeof failure?.code === "string" ? failure.code : "cloud_failed"
    const message = typeof failure?.message === "string" ? failure.message : String(error)
    if (UNANSWERED.has(code) || error instanceof NotConnected) {
      this.note(method, path, "unanswered", code)
      throw new TypeError(`${code}: ${message}`)
    }
    const status = typeof failure?.status === "number" && failure.status >= 400 && failure.status < 600 ? failure.status : 502
    const version = MACHINE_LACKS_WORD.has(code) && this.client ? machineApp(this.client, this.machine).version : undefined
    return this.refuse(method, path, status, code, message, authenticatedRefusalKey(error), version)
  }

  private async scheduleList(method: string, path: string, url: URL, signal?: AbortSignal): Promise<Response> {
    // Each schedule retains its owning machine so its controls target that machine.
    const query = this.only(url, path, "machine")
    // Wait for the renewing viewer connection so its state does not appear as fleet-wide offline.
    const client = await this.connectedFor(signal)
    if (signal?.aborted) throw new AbandonedRead("schedules")
    if (!client) {
      return this.reconnecting(method, path)
    }
    if (typeof client.schedules !== "function") {
      return this.refuse(method, path, 501, "cloud_not_carried",
        "This console cannot read this machine's schedules.")
    }
    const options = { fresh: true, ...(query.machine ? { machine: query.machine } : {}), ...(signal ? { signal } : {}) }
    const answer = await abandonable(client.schedules(options), signal, "schedules")
    // A partial fan-out preserves which machines could not be read and their typed codes.
    const unanswered = [
      ...(answer.unanswered ?? []).flatMap((row) => typeof row?.machine === "string" && row.machine
        ? [{ machine: row.machine, label: row.label ?? row.machine, code: failureCode(row.error) }]
        : []),
      ...(answer.unconfirmed ?? []).map((machine) => ({ machine, label: machine, code: "cloud_read_unavailable" })),
    ]
    const schedules = (answer.schedules ?? []).filter((row) => typeof row?.machine === "string" && row.machine &&
      (!query.machine || row.machine === query.machine))
    // Typed against the table, as `transcript` below is: dropping it
    // from `CARRIED` is a compile error here rather than a silent
    // disagreement.
    return this.relayAnswer(method, path, "schedules", { schedules, at: answer.at || Math.floor(this.now() / 1000), unanswered })
  }

  /** The stream `FleetStore` follows: a `sessions` frame whenever this machine's rows change. */
  stream(): StreamTransport {
    return {
      open: (_url: string, handlers: StreamHandlers): StreamHandle => {
        const stream: OpenStream = { handlers, off: null, queued: false }
        this.streams.add(stream)
        this.bind(stream)
        if (this.client && this.client.ready !== false) handlers.onOpen?.()
        return {
          close: () => {
            stream.off?.()
            stream.off = null
            this.streams.delete(stream)
          },
        }
      },
    }
  }

  /** A complete inventory is the authority for an empty Session list. */
  async snapshot(): Promise<SessionsSnapshot> {
    return (await this.snapshotReading()).snapshot
  }

  /** Wait for the initial inventory before painting retained rows one at a time. */
  private async initialSnapshot(signal?: AbortSignal | null, initial = false): Promise<SessionsSnapshot> {
    if (this.initialSnapshotDelivered) {
      if (this.options.statusList) return this.snapshot()
      // Remounting the list is another view of the same relay reading. Only a
      // person's refresh asks the machine again, unless the held pass is
      // incomplete and a restatement could recover missing rows.
      if (initial) {
        const held = await this.snapshot()
        if (held.scan.complete) return held
      }
      // A person's refresh is a new question about the machine, not a read of
      // the relay's retained rows. Those rows may omit a quiet Session after
      // relay eviction. The connection's recovery asks once; ask again here.
      const previousGeneration = this.statusSnapshotGeneration()
      const response = await this.machineRead(signal, "GET", "/v1/sessions", "sessions.snapshot", {})
      const stated = await response.json().catch(() => null) as
        { sessions?: unknown; complete?: unknown; snapshot_generation?: unknown } | null
      if (this.options.classicStatus && signal && stated?.complete === true &&
        Array.isArray(stated.sessions) && stated.sessions.every((id) => typeof id === "string")) {
        // An unchanged pass can satisfy a named refresh; an unnamed refresh must observe a newer pass.
        const confirmed = typeof stated.snapshot_generation === "string" && /^[0-9a-f]{32}$/u.test(stated.snapshot_generation)
          ? { pass: stated.snapshot_generation } : { after: previousGeneration }
        return this.waitForStatedSessions(new Set(stated.sessions as string[]), signal, confirmed)
      }
      return this.snapshot()
    }
    if (!signal) return this.snapshot()
    if (!this.initialSnapshotFlight) {
      this.initialSnapshotFlight = this.waitForInitialSnapshot(signal).finally(() => {
        this.initialSnapshotDelivered = true
        this.initialSnapshotFlight = null
      })
    }
    return this.initialSnapshotFlight
  }

  private statusSnapshotGeneration(): string | null {
    const marker = statusEnvelope(this.client, this.machine, SESSION_INVENTORY_ID)
    return typeof marker?.payload?.snapshot_generation === "string" ? marker.payload.snapshot_generation : null
  }

  /** The refresh reply can arrive before its signed Session rows. */
  private waitForStatedSessions(ids: Set<string>, signal: AbortSignal,
    confirmed: { pass: string } | { after: string | null }): Promise<SessionsSnapshot> {
    return this.waitForSnapshot(signal, ({ snapshot }) => snapshot.scan.complete &&
      ("pass" in confirmed ? this.statusSnapshotGeneration() === confirmed.pass
        : confirmed.after === null || this.statusSnapshotGeneration() !== confirmed.after) &&
      snapshot.sessions.length === ids.size && snapshot.sessions.every((row) => ids.has(row.id)), true)
  }

  private waitForInitialSnapshot(signal: AbortSignal): Promise<SessionsSnapshot> {
    return signal.aborted ? this.snapshot() : this.waitForSnapshot(signal, (reading) => reading.settled)
  }

  private waitForSnapshot(signal: AbortSignal,
    accept: (reading: { settled: boolean; snapshot: SessionsSnapshot }) => boolean, fresh = false): Promise<SessionsSnapshot> {
    return new Promise((resolve, reject) => {
      let latest: SessionsSnapshot | undefined
      let checking = false
      let again = false
      let finished = false
      const clean = () => {
        signal.removeEventListener("abort", aborted)
        stream.close()
        finished = true
      }
      const finish = (snapshot: SessionsSnapshot) => {
        if (finished) return
        clean()
        resolve(snapshot)
      }
      const fail = (error: unknown) => {
        if (finished) return
        clean()
        reject(error)
      }
      const check = async () => {
        if (finished) return
        if (checking) { again = true; return }
        checking = true
        try {
          do {
            again = false
            const reading = await this.snapshotReading(fresh)
            latest = reading.snapshot
            if (accept(reading)) { finish(latest); return }
          } while (again && !finished)
        } catch (error) { fail(error) }
        finally { checking = false }
      }
      const aborted = () => {
        if (!fresh && latest) finish(latest)
        else void this.snapshot().then(finish, fail)
      }
      signal.addEventListener("abort", aborted, { once: true })
      const stream = this.stream().open("/v1/events", {
        onFrame: (event) => { if (event === "sessions" || event === "message") void check() },
      })
      void check()
    })
  }

  private presentationsForPass(pass: string, expectedCount: number | null,
    expected: readonly PresentationWant[] | null = null): Promise<MachineListPresentation[] | null> {
    const now = this.now()
    const held = this.presentationRead
    if (held?.pass === pass && held.until > now) return held.promise
    const promise = Promise.resolve().then(() => this.options.listPresentations?.(this.machine, expectedCount, expected) ?? null)
      .catch(() => null)
    const reading = { pass, until: now + 60_000, promise }
    this.presentationRead = reading
    void promise.then((rows) => {
      // A count alone cannot prove coverage when a closed row replaced a missing title.
      if (this.presentationRead === reading && (!rows || expectedCount === null || rows.length < expectedCount ||
        !presentsEvery(rows, expected)))
        reading.until = this.now() + 5_000
    })
    return promise
  }

  private async projectedReading(client: CloudReadClient, fresh = false): Promise<{ snapshot: SessionsSnapshot; settled: boolean } | null> {
    if (!this.options.classicStatus || !this.options.machineProjection) return null
    let projection: MachineSessionProjection
    try { projection = await this.options.machineProjection(this.machine, fresh) } catch { return null }
    if (projection.kind !== "ready" && !projection.rows?.length) return null
    const projectedRows = projection.rows ?? []
    const pass = String(projection.snapshotGeneration ?? "") + ":" +
      String(projection.kind === "ready" ? projection.presentationGeneration ?? "" : "")
    const presentations = projectedRows.length && this.options.listPresentations
      ? await this.presentationsForPass(pass, projectedRows.length,
        projectedRows.map((row) => ({ sessionID: row.destination.sessionID, executionGeneration: row.destination.executionGeneration })))
      : null
    const byExecution = new Map((presentations ?? []).map((row) =>
      [this.machine + "\u0000" + row.destination.sessionID + "\u0000" + row.destination.executionGeneration, row]))
    const missingTitles = projectedRows.some((row) => !byExecution.has(this.machine + "\u0000" +
      row.destination.sessionID + "\u0000" + row.destination.executionGeneration))
    const machineRows: CloudRow[] = projectedRows.map((row) => {
      const presentation = byExecution.get(this.machine + "\u0000" + row.destination.sessionID + "\u0000" +
        row.destination.executionGeneration)
      const status = presentation?.status?.state === row.state ? presentation.status : undefined
      const { identity: _displayIdentity, ...displayStatus } = status ?? {}
      return { ...displayStatus, sessionBinding: presentation?.status?.identity,
        id: row.destination.sessionID, session: row.destination.sessionID,
        // Keep the conversation ID across activity changes within the same execution.
        ...(presentation?.status?.sessionId ? { sessionId: presentation.status.sessionId } : {}),
        machine: this.machine, identity: { machine: this.machine, session: row.destination.sessionID }, execution_generation: row.destination.executionGeneration,
        running_agent_count: row.runningAgentCount, agent_count_unknown: row.agentCountUnknown,
        context_percent: row.contextPercent ?? displayStatus.context_percent,
        parent_session_id: row.parentSessionID,
        machine_scope: row.machineScope === true, coordinator_bound: row.coordinatorBound === true,
        label: presentation?.title ?? row.destination.sessionID, cwd: presentation?.cwd, project_key: presentation?.projectKey,
        bot_dispatch: presentation?.botDispatch,
        icon: presentation?.icon, assistant: row.assistant ?? presentation?.assistant, backend: row.backend ?? (presentation?.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined), execution_mode: row.executionMode ?? displayStatus.execution_mode, state: row.state,
        source: { freshness: row.freshness === "current" ? "current" : "unverified",
          observed_at: row.observedAt / 1000 } }
    })
    const whole = projection.kind === "ready" && projection.complete && !missingTitles
    const absence = this.absence(client)
    const sessions = machineRows.filter((row) => {
      const id = String(row.session ?? row.id ?? "")
      const source = row.source as { freshness: string; observed_at: number }
      // The held fleet pass can be up to `STATUS_FRESH_MS` older than the
      // marker this page holds, and a Session closed since is still in it.
      if (absence.leftOut(id, source.observed_at)) return false
      const closedAt = this.closedAt.get(id)
      if (closedAt === undefined) return true
      if (source.freshness === "current" && source.observed_at > closedAt) {
        this.closedAt.delete(id)
        return true
      }
      absence.closed.push(id)
      return false
    }).map((row) => consoleRow(this.withOpenedMenu(client, this.withProviderWork(client, row))))
    if (whole) {
      const present = new Set(machineRows.map((row) => String(row.session ?? row.id ?? "")))
      for (const id of this.closedAt.keys()) if (!present.has(id)) this.closedAt.delete(id)
    }
    this.generation += 1
    const snapshot: SessionsSnapshot = {
      at: Math.floor((projection.observedAt ?? this.now()) / 1000),
      scan: { complete: whole, completed: { complete: whole, sequence: this.generation },
        emptyAuthoritative: whole, epoch: this.epoch, generation: this.generation, provenance: "cloud" },
      sessions,
      ...absence.claims(),
    }
    if (whole) {
      if (this.listRetryTimer) clearTimeout(this.listRetryTimer)
      this.listRetryTimer = null
      this.listRetryMs = 5_000
    } else if (!this.listRetryTimer && this.streams.size) {
      this.listRetryTimer = setTimeout(() => {
        this.listRetryTimer = null
        this.listRetryMs = Math.min(this.listRetryMs * 2, 60_000)
        for (const stream of this.streams) this.queueFrame(stream)
      }, this.listRetryMs)
    }
    return { snapshot, settled: sessions.length > 0 || whole }
  }

  /** Fresh complete inventory and confirmed closes are the two authorities for removing held rows. */
  private absence(client: CloudReadClient): {
    leftOut(id: string, observedAt: unknown): boolean
    closed: string[]
    claims(): { inventory?: { at: number; sessions: string[] }; closed?: string[] }
  } {
    const marker = statusEnvelope(client, this.machine, SESSION_INVENTORY_ID)
    const meta = marker?.payload
    const ids = meta?.inventory?.sessions
    const at = Number(meta?.at)
    const inventory = meta?.complete === true && meta.inventory?.version === 1 && Array.isArray(ids) &&
      ids.every((id) => typeof id === "string" && !!id) && Number.isFinite(at) &&
      Math.abs(this.now() / 1000 - at) <= STATUS_MARKER_FRESH_S
      ? { at, sessions: ids as string[] } : undefined
    const closed: string[] = []
    return {
      closed,
      leftOut: (id, observedAt) => !!inventory && !inventory.sessions.includes(id) &&
        !(typeof observedAt === "number" && observedAt > inventory.at),
      claims: () => ({ ...(inventory ? { inventory } : {}), ...(closed.length ? { closed } : {}) }),
    }
  }

  private async snapshotReading(fresh = false): Promise<{ snapshot: SessionsSnapshot; settled: boolean }> {
    if (this.options.statusList) {
      const status = this.options.statusList()
      this.generation += 1
      return {
        snapshot: {
          at: Math.floor(status.at / 1000),
          scan: {
            complete: status.complete,
            completed: { complete: status.complete, sequence: this.generation },
            emptyAuthoritative: false,
            epoch: this.epoch,
            generation: this.generation,
            provenance: "cloud",
          },
          sessions: [],
        },
        settled: true,
      }
    }
    const client = this.connected()
    const projected = await this.projectedReading(client, fresh)
    if (projected) return projected
    const all = await client.sessions()
    this.sayDrift()
    const recovering = (all.scan.recovering ?? []).includes(this.machine)
    const failed = (all.scan.failures ?? []).some((f) => f.machine === this.machine)
    const statusMarker = statusEnvelope(client, this.machine, SESSION_INVENTORY_ID)
    const statusIDs = statusMarker?.payload?.complete === true && statusMarker.payload.inventory?.version === 1 &&
      Array.isArray(statusMarker.payload.inventory.sessions)
      ? statusMarker.payload.inventory.sessions.filter((id): id is string => typeof id === "string" && !!id) : null
    const inventory = client.sessionInventoryByMachine?.get(this.machine)
    const inventoryKeys = inventoryRowKeys(inventory)
    let expected: Set<string> | null = this.options.classicStatus
      ? statusIDs === null ? null : new Set(statusIDs.map((id) => this.machine + "\u0000" + id))
      : inventoryKeys ? new Set(inventoryKeys) : null
    const hasInventory = this.options.classicStatus ? expected !== null : inventory !== undefined
    let newerFleetRows = false
    const newerFleetExecutions = new Map<string, string>()
    if (this.options.classicStatus && expected && typeof statusMarker?.payload?.at === "number" &&
      Number.isFinite(statusMarker.payload.at)) {
      const markerAt = Number(statusMarker!.payload!.at) * 1000
      for (const row of this.options.fleetPresentations?.(this.machine) ?? []) {
        const projection = row.projection
        if (projection?.freshness !== "current" || projection.observedAt <= markerAt ||
          projection.destination.machineID !== this.machine ||
          projection.destination.sessionID !== row.destination.sessionID ||
          projection.destination.executionGeneration !== row.destination.executionGeneration) continue
        const key = this.machine + "\u0000" + row.destination.sessionID
        newerFleetExecutions.set(row.destination.sessionID, row.destination.executionGeneration)
        if (!expected.has(key)) {
          expected.add(key)
          newerFleetRows = true
        }
      }
    }
    const machineRows = all.sessions.filter((row) => {
      if (row.machine !== this.machine) return false
      if (!this.options.classicStatus) return true
      const id = typeof row.session === "string" ? row.session : row.id
      if (typeof id !== "string" || !expected?.has(this.machine + "\u0000" + id)) return false
      const status = statusEnvelope(client, this.machine, id)
      return typeof status?.payload?.execution_generation === "string" &&
        row.execution_generation === status.payload.execution_generation
    })
    for (let index = machineRows.length - 1; index >= 0; index--) {
      const row = machineRows[index]
      const id = typeof row.session === "string" ? row.session : row.id
      const newer = typeof id === "string" ? newerFleetExecutions.get(id) : undefined
      if (newer && row.execution_generation !== newer) {
        machineRows.splice(index, 1)
        newerFleetRows = true
      }
    }
    let recoveredFromList = false
    if (this.options.classicStatus && this.options.listPresentations &&
      (!expected || machineRows.length < expected.size)) {
      const pass = String(statusMarker?.payload?.snapshot_generation ?? "") + ":" +
        String((statusMarker?.payload as { presentation_generation?: unknown } | undefined)?.presentation_generation ?? "")
      const presentations = await this.presentationsForPass(pass, expected?.size ?? null,
        expected ? [...expected].map((key) => ({ sessionID: key.slice(this.machine.length + 1) })) : null)
      if (!expected && presentations?.length) {
        expected = new Set(presentations.map((row) => this.machine + "\u0000" + row.destination.sessionID))
      }
      recoveredFromList = !!presentations?.length
      const held = new Set(machineRows.map((row) => this.machine + "\u0000" + (row.session ?? row.id)))
      for (const presentation of presentations ?? []) {
        const target = presentation.destination
        const key = this.machine + "\u0000" + target.sessionID
        if (target.machineID !== this.machine || !expected?.has(key) || held.has(key)) continue
        const status = statusEnvelope(client, this.machine, target.sessionID)
        const data = status?.payload
        const signedRow = data?.machine_id === this.machine && data.session_id === target.sessionID &&
          data.execution_generation === target.executionGeneration &&
          data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
          ["current", "unverified", "missing"].includes(String(data.source?.freshness))
        const pinnedRow = presentation.projection?.freshness === "current" &&
          presentation.projection.destination.machineID === this.machine &&
          presentation.projection.destination.sessionID === target.sessionID &&
          presentation.projection.destination.executionGeneration === target.executionGeneration &&
          presentation.projection.state === presentation.status?.state &&
          (presentation.projection.snapshotGeneration?.startsWith("direct:") &&
            (typeof statusMarker?.payload?.at !== "number" ||
              presentation.projection.observedAt >= statusMarker.payload.at * 1000) ||
            presentation.projection.snapshotGeneration === statusMarker?.payload?.snapshot_generation)
        if (hasInventory && !signedRow && !pinnedRow) continue
        const { identity: _displayIdentity, ...displayStatus } = presentation.status ?? {}
        machineRows.push({ ...displayStatus, sessionBinding: presentation.status?.identity, id: target.sessionID, session: target.sessionID,
          machine: this.machine, identity: { machine: this.machine, session: target.sessionID }, execution_generation: target.executionGeneration, label: presentation.title,
          parent_session_id: signedRow && typeof data?.parent_session_id === "string"
            ? data.parent_session_id : presentation.projection?.parentSessionID,
          cwd: presentation.cwd, project_key: presentation.projectKey, icon: presentation.icon, bot_dispatch: presentation.botDispatch,
          assistant: signedRow ? data?.assistant ?? presentation.assistant : presentation.projection?.assistant ?? presentation.assistant,
          backend: (signedRow ? data?.backend : presentation.projection?.backend) ??
            (presentation.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined),
          state: signedRow ? data?.state : presentation.status?.state ?? "unknown", execution_mode: resolveProjectedExecutionMode(signedRow, data?.execution_mode, presentation.projection?.executionMode, displayStatus.execution_mode),
          ...(signedRow ? statusActivity(data) : {}),
          source: signedRow ? data?.source : { freshness: presentation.projection?.freshness === "current" ? "current" : "unverified",
            observed_at: (presentation.projection?.observedAt ?? this.now()) / 1000 } })
        held.add(key)
      }
    }
    const target = this.options.classicStatus ? this.options.fleetTarget?.() : null
    if (target?.machineID === this.machine && expected?.has(this.machine + "\u0000" + target.sessionID) &&
      !machineRows.some((row) => (row.session ?? row.id) === target.sessionID &&
        row.execution_generation === target.executionGeneration)) {
      const presentation = this.options.fleetPresentation?.(target)
      const status = statusEnvelope(client, this.machine, target.sessionID)
      const data = status?.payload
      if (presentation?.title && data?.machine_id === this.machine && data.session_id === target.sessionID &&
        data.execution_generation === target.executionGeneration &&
        data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
        data.source?.freshness === "current") {
        // The fleet has already paid for an authorized display read and a
        // signed ss/ pass. The old Session pane still needs a row to open its
        // transcript; a missing rich s/ replay must not hide that answer.
        const { identity: _displayIdentity, ...displayStatus } = presentation.status ?? {}
        machineRows.push({ ...displayStatus, sessionBinding: presentation.status?.identity, id: target.sessionID, session: target.sessionID,
          machine: this.machine, identity: { machine: this.machine, session: target.sessionID }, execution_generation: target.executionGeneration,
          parent_session_id: typeof data.parent_session_id === "string" ? data.parent_session_id : undefined,
          label: presentation.title, cwd: presentation.cwd, project_key: presentation.projectKey, icon: presentation.icon, bot_dispatch: presentation.botDispatch,
          assistant: data.assistant ?? presentation.assistant, backend: data.backend ??
            (presentation.status?.identity === "protocol" && (presentation.assistant === "antigravity" || presentation.assistant === "grok") ? "owned" : undefined), execution_mode: data.execution_mode ?? displayStatus.execution_mode, state: data.state, source: data.source,
          ...statusActivity(data) })
      }
    }
    this.askForOpenedRow(client, machineRows)
    // The marker can arrive before another retained channel. Its id set is the
    // receipt: a marker alone is not yet the whole list it describes.
    const heldKeys = new Set(machineRows.map((row) => {
      const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
      return this.machine + "\u0000" + id
    }))
    const hasEveryRow = expected === null ? !this.options.classicStatus : [...expected].every((key) => heldKeys.has(key))
    const whole = hasInventory && hasEveryRow && !newerFleetRows && !recovering && !failed
    const absence = this.absence(client)
    const sessions = machineRows.filter((row) => {
      const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
      const closedAt = this.closedAt.get(id)
      if (closedAt === undefined) return true
      const source = row.source && typeof row.source === "object" && !Array.isArray(row.source)
        ? row.source as { freshness?: unknown; observed_at?: unknown }
        : null
      // Only the terminal source may reverse the earlier terminal answer. A
      // carried/unverified row is display history, never existence evidence.
      if (source?.freshness === "current" && typeof source.observed_at === "number" && source.observed_at > closedAt) {
        this.closedAt.delete(id)
        return true
      }
      absence.closed.push(id)
      return false
    }).map((row) => consoleRow(this.withOpenedMenu(client, this.withProviderWork(client, row))))
    if (whole) {
      const present = new Set(machineRows.map((row) => typeof row.session === "string" ? row.session : row.id))
      for (const id of this.closedAt.keys()) {
        if (!present.has(id)) this.closedAt.delete(id)
      }
    }
    this.generation += 1
    const snapshot: SessionsSnapshot = {
      at: all.at || Math.floor(this.now() / 1000),
      scan: {
        complete: whole,
        completed: { complete: whole, sequence: this.generation },
        emptyAuthoritative: whole,
        epoch: this.epoch,
        generation: this.generation,
        provenance: "cloud",
      },
      sessions,
      ...absence.claims(),
    }
    // The original page can show verified rich rows as they arrive. The ss/
    // marker remains the deletion barrier; a gap never claims an empty list.
    const settled = whole || failed || (this.options.classicStatus === true &&
      (hasInventory || recoveredFromList) && machineRows.length > 0)
    if (whole) {
      if (this.listRetryTimer) clearTimeout(this.listRetryTimer)
      this.listRetryTimer = null
      this.listRetryMs = 5_000
    } else if (this.options.classicStatus && !this.listRetryTimer && this.streams.size) {
      // A missing ss/ marker emits no event. Retry the still-open page with
      // backoff so a failed carrier does not leave it waiting forever.
      this.listRetryTimer = setTimeout(() => {
        this.listRetryTimer = null
        this.listRetryMs = Math.min(this.listRetryMs * 2, 60_000)
        for (const stream of this.streams) this.queueFrame(stream)
      }, this.listRetryMs)
    }
    return { snapshot, settled }
  }

  /** Share in-flight transcript reads and reuse pages until activity, writes or age invalidate them. */
  async transcript(session: string, fresh = false, signal?: AbortSignal | null): Promise<{ page: TranscriptPage; reused: boolean }> {
    const started = Date.now()
    if (signal?.aborted) throw new AbandonedRead("transcript")
    const client = this.connected()
    const all = await abandonable(client.sessions(), signal, "transcript")
    if (signal?.aborted) throw new AbandonedRead("transcript")
    const sessionsMs = Date.now() - started
    const row = all.sessions.find((r) => r.machine === this.machine && (r.session ?? r.id) === session)
    const rowKey = row ? keyOf(row) : ""
    const line = row && typeof row.line === "string" ? row.line : ""
    return this.transcripts.read({
      session,
      rowKey,
      line,
      fresh,
      signal,
      fetch: (held, fetchSignal) => this.readTranscript(client, session, held, fetchSignal, started, sessionsMs),
    })
  }

  private async readTranscript(client: CloudReadClient, session: string, held: TranscriptPage | null,
    signal: AbortSignal, started: number, sessionsMs: number): Promise<TranscriptPage> {
    let wordsMs: number | null = null
    let pinMs: number | null = null
    let wireMs: number | null = null
    let outcome = "unknown"
    const report = () => {
      if (held) return
      try {
        const log = viewerEvents(client)
        log?.record?.("cloud.transcript.first_read", {
          machine: this.machine, session, outcome, total_ms: Date.now() - started,
          sessions_ms: sessionsMs, words_ms: wordsMs, pin_ms: pinMs, wire_ms: wireMs,
        }, "cloud.transcript.first_read|" + this.machine + "|" + session)
      } catch { /* diagnostics cannot fail a read */ }
    }
    const read = async () => {
      // A pinned read can use its named machine before the complete descriptor arrives.
      const wordsStarted = Date.now()
      if (!this.options.classicStatus) await this.settledWords("transcript", signal)
      wordsMs = Date.now() - wordsStarted
      if (signal.aborted) throw new AbandonedRead("transcript")
      let body: unknown
      if (this.options.classicStatus) {
        if (!client.transcriptForGeneration) {
          throw Object.assign(new Error("Pinned Session reading is unavailable"), { code: "cloud_not_carried" })
        }
        const pinStarted = Date.now()
        const target = await this.coherentSession(session, signal)
        pinMs = Date.now() - pinStarted
        if (signal.aborted) throw new AbandonedRead("transcript")
        const wireStarted = Date.now()
        body = await client.transcriptForGeneration(target, signal, held ?? undefined)
        wireMs = Date.now() - wireStarted
      } else {
        const wireStarted = Date.now()
        body = await client.transcript({ machine: this.machine, session }, undefined, { foreground: true, signal })
        wireMs = Date.now() - wireStarted
      }
      return transcriptPage(body, session)
    }
    try {
      const page = await abandonable(read(), signal, "transcript")
      outcome = "ready"
      return page
    } catch (error) {
      outcome = failureCode(error)
      throw error
    } finally {
      report()
    }
  }

  private async machineRead(
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    body: Record<string, unknown>,
    machine: string = this.machine,
  ): Promise<Response> {
    const operation = word === "work.v2.session-todos" ? "todos" : word === "work.v2.human-interventions" ? "attention" : null
    const started = this.now()
    const mark = (stage: HeaderReadDiagnostic["stage"], code = "none") => {
      if (!operation) return
      const ms = Math.max(0, this.now() - started)
      recordHeaderRead({ at: this.now(), operation, stage, code: HEADER_CODES.has(code) || code === "none" ? code : "other",
        elapsed: ms < 1000 ? "<1s" : ms < 5000 ? "1-5s" : ms < 15000 ? "5-15s" : ">15s" })
    }
    const client = await this.connectedFor(signal)
    if (!client) {
      mark(signal?.aborted ? "caller_canceled" : "connection_unavailable", signal?.aborted ? "cloud_read_abandoned" : "cloud_reconnecting")
      if (signal?.aborted) throw new NotConnected()
      // The viewer is reconnecting; the target machine has not been asked.
      return this.reconnecting(method, path)
    }
    if (typeof client._machineRequest !== "function") {
      mark("read_failed", "cloud_not_carried")
      // A copied client older than the generic. Named rather than thrown:
      // this is the page refusing itself, and it says which word it is about.
      return this.missingRead(method, path, word)
    }
    // Cancellation applies both before and after descriptor negotiation.
    const check = () => {
      if (!signal?.aborted) return
      mark("caller_canceled", "cloud_read_abandoned")
      throw new AbandonedRead(word)
    }
    check()
    await this.settledWords(word, signal, machine)
    check()
    try {
      const asked = word === "sessions.row" && typeof body.row === "string" && client.refreshSessionStatus
        ? client.refreshSessionStatus(machine, body.row, signal ?? undefined, { fullReplyWindow: true })
        : client._machineRequest(machine, word, body, "read", undefined, signal ? { signal } : undefined)
      // This proves the browser invoked its Cloud client, not that the
      // relay or machine accepted the request.
      mark("ask_started")
      const answer = await abandonable(asked, signal, word)
      mark("answer_observed")
      if (word === "personas" || word === "places") {
        try {
          const log = viewerEvents(client)
          const personas = (answer as { personas?: unknown } | null)?.personas
          log?.record?.(word === "personas" ? "cloud.personas.read" : "cloud.places.read", { machine,
            count: word === "personas" ? (Array.isArray(personas) ? personas.length : null) : undefined,
            ms: Math.max(0, Math.round(this.now() - started)) })
        } catch { /* diagnostics cannot fail the catalog read */ }
      }
      return this.relayAnswer(method, path, word, answer)
    } catch (error) {
      if (error instanceof AbandonedRead || signal?.aborted) mark("caller_canceled", "cloud_read_abandoned")
      else mark("read_failed", failureCode(error))
      throw error
    }
  }

  private async sessionRead(
    signal: AbortSignal | null | undefined,
    method: string,
    path: string,
    word: CarriedWord,
    ask: (client: CloudReadClient) => Promise<unknown> | undefined,
  ): Promise<Response> {
    const pending = ask(this.connected())
    if (!pending) {
      return this.missingRead(method, path, word)
    }
    return this.relayAnswer(method, path, word, await abandonable(pending, signal, word))
  }

  /** The copied client fixes the window; refusing a different one avoids answering the wrong question. */
  private window(path: string, field: string, asked: string | undefined, fixed: number): void {
    if (asked === undefined || Number(asked) === fixed) return
    throw Object.assign(new Error(`${path}?${field}=${asked} is not carried over Clawdline Cloud: it reads ${fixed}.`), {
      code: "cloud_not_carried", status: 501,
    })
  }

  /** Refuse filters the wire cannot carry rather than returning a wider result. */
  private only(url: URL, path: string, ...carried: string[]): Record<string, string | undefined> {
    const out: Record<string, string | undefined> = {}
    for (const [key, value] of url.searchParams) {
      if (!carried.includes(key)) {
        throw Object.assign(new Error(`${path}?${key}= is not carried over Clawdline Cloud: read it on the machine.`), {
          code: "cloud_not_carried", status: 501,
        })
      }
      out[key] = value
    }
    return out
  }

  /** Follow a renewing connection only while it signals a replacement is coming. */
  private async connectedFor(signal: AbortSignal | null | undefined): Promise<CloudReadClient | null> {
    const current = this.client
    if (current && current.ready !== false) return current
    let coming = false
    try {
      coming = current?.lifecycle?.("demand") ?? false
    } catch {
      coming = false
    }
    if (coming !== true) return null
    const bound = this.options.reconnectWaitMs ?? RECONNECT_WAIT_MS
    await waitForRelay(bound, signal, (done) => {
      this.awaitingClient.add(done)
      return () => { this.awaitingClient.delete(done) }
    })
    const next = this.client
    return next && next.ready !== false && !signal?.aborted ? next : null
  }

  private connected(): CloudReadClient {
    if (!this.client || this.client.ready === false) throw new NotConnected()
    return this.client
  }

  /** When a row precedes its marker, wait for that marker and recheck the execution. */
  private async coherentSession(session: string, signal?: AbortSignal | null, word = "transcript"): Promise<{ machineID: string; sessionID: string; executionGeneration: string }> {
    try {
      return this.pinnedSession(session)
    } catch (error) {
      const condition = (error as { condition?: unknown })?.condition
      // An authorized display may back a pinned read unless a held status row contradicts its execution.
      if (["no_marker", "no_row", "marker_stale", "row_stale", "observed_stale"].includes(String(condition))) {
        const target = this.options.fleetTarget?.()
        const displayed = target?.machineID === this.machine && target.sessionID === session
          ? this.options.fleetPresentation?.(target) : null
        const status = statusEnvelope(this.client, this.machine, session)
        const known = status?.payload?.execution_generation
        if (displayed && (!known || known === target!.executionGeneration) && !signal?.aborted) return target!
      }
      // The marker names a missing retained row, so recover that row before resolving an execution.
      if (condition === "no_row") {
        if (await this.askForStatusRow(session, signal)) return this.pinnedSession(session)
      }
      if (condition !== "pass_mismatch") return this.resolveCoherentSession(session, signal, error)
    }
    const client = this.connected()
    await waitForRelay(PASS_SETTLE_MS, signal, (done) => client.events((event) => {
      if (event.type === "session_status" && event.identity?.machine === this.machine &&
        event.identity?.session === SESSION_INVENTORY_ID) done()
    }) ?? (() => {}))
    if (signal?.aborted) throw new AbandonedRead(word)
    try { return this.pinnedSession(session) }
    catch (error) { return this.resolveCoherentSession(session, signal, error) }
  }

  private async resolveCoherentSession(session: string, signal: AbortSignal | null | undefined, error: unknown): Promise<SessionDestination> {
    const resolved = await this.options.resolveSession?.(this.machine, session)
    const intended = this.options.fleetTarget?.()
    if (resolved && !signal?.aborted && (!intended || sameExecution(intended, resolved))) return resolved
    throw error
  }

  /** An incomplete descriptor may catch up before a read. Only a live descriptor can refuse it. */
  private async settledWords(word: string, signal?: AbortSignal | null, machine: string = this.machine): Promise<void> {
    if (!this.client || signal?.aborted || !machineWordPending(this.client, machine, word)) return
    const bound = this.options.featureWaitMs ?? FEATURE_WAIT_MS
    await waitForRelay(bound, signal, (done) => {
      let off: (() => void) | null = null
      let listening: CloudReadClient | null = null
      const check = () => {
        const current = this.client
        if (!current || !machineWordPending(current, machine, word)) { done(); return }
        if (current === listening) return
        off?.()
        listening = current
        off = current.events((event) => {
          if (event.type === "orchestrator" && event.machine === machine) check()
        }) ?? null
      }
      this.awaitingWords.add(check)
      check()
      return () => { off?.(); this.awaitingWords.delete(check) }
    })
  }

  /** Recover the row under the pass named by the retained marker. */
  private async askForStatusRow(session: string, signal?: AbortSignal | null): Promise<boolean> {
    if (signal?.aborted) return false
    const client = this.connected()
    if (typeof client.recoverStatusRow !== "function") return false
    const marker = statusEnvelope(client, this.machine, SESSION_INVENTORY_ID)
    const pass = marker?.payload?.snapshot_generation
    if (typeof pass !== "string" || !/^[0-9a-f]{32}$/u.test(pass)) return false
    return await client.recoverStatusRow(this.machine, session, pass).catch(() => false)
  }

  private pinnedSession(session: string): { machineID: string; sessionID: string; executionGeneration: string } {
    const held = this.connected()
    const marker = statusEnvelope(held, this.machine, SESSION_INVENTORY_ID)
    const row = statusEnvelope(held, this.machine, session)
    const meta = marker?.payload
    const data = row?.payload
    const now = this.now() / 1000
    const fresh = (value: unknown) => typeof value === "number" && Math.abs(now - value) <= 300
    // The first condition that fails names the refusal, so a page's report can
    // say which one it was (`reportReadFailure`). The refusal is unchanged.
    const condition = !marker ? "no_marker"
      : meta?.complete !== true || !Array.isArray(meta.inventory?.sessions) ? "marker_incomplete"
      : !meta.inventory.sessions.includes(session) ? "not_listed"
      : !data ? "no_row"
      : data.snapshot_generation !== meta.snapshot_generation ? "pass_mismatch"
      : typeof data.execution_generation !== "string" || !/^[0-9a-f]{32}$/u.test(data.execution_generation) ? "no_execution"
      : data.source?.freshness !== "current" ? "not_current"
      : !fresh(meta.at) ? "marker_stale"
      : !fresh(data.projected_at) ? "row_stale"
      : !fresh(data.source?.observed_at) ? "observed_stale"
      : null
    if (condition === "not_listed") this.listDisagrees(session, condition, meta?.snapshot_generation)
    if (condition !== null || !data) throw Object.assign(new Error("The Session execution is no longer current"), {
      code: "execution_generation_changed", status: 409, condition: condition ?? "no_row",
    })
    const target = { machineID: this.machine, sessionID: session, executionGeneration: data.execution_generation as string }
    const intended = this.options.fleetTarget?.()
    if (intended && !sameExecution(intended, target)) {
      this.listDisagrees(session, "target_changed", meta?.snapshot_generation)
      throw Object.assign(new Error("The opened Session execution has changed"), {
        code: "execution_generation_changed", status: 409, condition: "target_changed",
      })
    }
    return target
  }

  /** Refresh the list once per target, refusal and pass when its opened execution is contradicted. */
  private listDisagrees(session: string, condition: string, pass: unknown): void {
    const key = session + "\u0000" + condition + "\u0000" + String(pass ?? "")
    if (this.listDisagreement === key) return
    this.listDisagreement = key
    for (const stream of this.streams) this.queueFrame(stream)
  }

  /** Reuse the exact signed status already held by both list reconstruction paths. */
  private withProviderCount(client: CloudReadClient, row: CloudRow): CloudRow {
    const id = typeof row.session === "string" ? row.session : row.id
    const data = statusEnvelope(client, this.machine, id)?.payload
    const marker = statusEnvelope(client, this.machine, SESSION_INVENTORY_ID)?.payload
    const source = data?.source
    if (!data || data.machine_id !== this.machine || data.session_id !== id ||
      !row.execution_generation || data.execution_generation !== row.execution_generation ||
      marker?.complete !== true || data.snapshot_generation !== marker.snapshot_generation ||
      source?.freshness !== "current" || !Number.isFinite(source.observed_at) ||
      Math.abs(this.now() - Number(source.observed_at) * 1000) > RICH_MENU_FRESH_MS ||
      !Number.isFinite(marker.at) || Math.abs(this.now() - Number(marker.at) * 1000) > RICH_MENU_FRESH_MS) return row
    return { ...row,
      running_agent_count: Number.isSafeInteger(data.running_agent_count) && Number(data.running_agent_count) >= 0
        ? Number(data.running_agent_count) : undefined,
      agent_count_unknown: data.agent_count_unknown === true }
  }

  private heldRichSession(client: CloudReadClient, row: CloudRow, id: string) {
    const target = this.options.fleetTarget?.()
    const opened = target?.machineID === this.machine && target.sessionID === id &&
      target.executionGeneration === row.execution_generation ? target : null
    const key = this.machine + "\u0000" + id
    const rich = ((opened ? client.detailSnapshots?.get(key) : undefined) ?? client.sessionSnapshots?.get(key)) as
      | { machine?: unknown; session?: unknown; execution_generation?: unknown; state?: unknown;
        agents?: unknown; agents_reading?: { state?: unknown }; source?: { freshness?: unknown; observed_at?: unknown };
        menu?: { options?: unknown }; screen_reading?: unknown; activity?: { at?: unknown } } | undefined
    const observedAt = Number(rich?.source?.observed_at) * 1000
    const current = rich && rich.machine === this.machine && rich.session === id &&
      rich.execution_generation === row.execution_generation && rich.source?.freshness === "current" &&
      Number.isFinite(observedAt) && Math.abs(this.now() - observedAt) <= RICH_MENU_FRESH_MS ? rich : undefined
    return { opened, rich, observedAt, current }
  }

  /** Provider work comes from the exact current rich row, including complete zero and unknown. */
  private withProviderWork(client: CloudReadClient, row: CloudRow): CloudRow {
    row = withPromptSuggestion(client, row, this.machine, this.options.fleetTarget?.(), this.now(), RICH_MENU_FRESH_MS)
    row = this.withProviderCount(client, row)
    if (row.assistant !== "claude" && row.assistant !== "codex") return row
    const id = typeof row.session === "string" ? row.session : row.id
    const source = row.source as { freshness?: unknown } | undefined
    if (typeof id !== "string" || !id || typeof row.execution_generation !== "string" ||
      source?.freshness !== "current") return row
    const { opened, current } = this.heldRichSession(client, row, id)
    if (!current || !["complete", "unknown"].includes(String(current.agents_reading?.state))) {
      // A waiting row already requests its missing question below. Share that
      // request and its throttle rather than issue a second read for work.
      if (opened && row.state !== "waiting" && this.machineImplements("sessions.row")) this.askForOpenedQuestion(opened)
      return row
    }
    return { ...row, agents: Array.isArray(current.agents) ? current.agents : [], agents_reading: current.agents_reading }
  }

  /** A content-free status row can display its menu only with matching current rich data. */
  private withOpenedMenu(client: CloudReadClient, row: CloudRow): CloudRow {
    const id = typeof row.session === "string" ? row.session : row.id
    if (typeof id !== "string" || !id || row.state !== "waiting" ||
      typeof row.execution_generation !== "string") return row
    // Every waiting row can reuse its held question. Restatement and diagnostics
    // require an opened destination because only that execution can receive its detail row.
    const { opened, rich, observedAt, current } = this.heldRichSession(client, row, id)
    if (!current || current.state !== "waiting" ||
      this.movedSince(client, id, row.execution_generation, current.activity?.at) ||
      !Array.isArray(current.menu?.options) || !current.menu.options.length) {
      if (!opened) return row
      if (this.askForOpenedQuestion(opened)) this.reportMissingQuestion(client, opened, rich, observedAt)
      // Asked for and on its way: the card says so rather than that the
      // machine could not read a question it has not been asked to send yet.
      return { ...row, menu_arriving: true }
    }
    return { ...row, menu: current.menu, ...(typeof current.screen_reading === "string" ? { screen_reading: current.screen_reading } : {}) }
  }

  /** Activity after the rich row may mean the displayed question has already changed. */
  private movedSince(client: CloudReadClient, id: string, execution: unknown, richAt: unknown): boolean {
    const status = statusEnvelope(client, this.machine, id)
    const moved = Number(status?.payload?.last_movement_at)
    const read = Number(richAt)
    return status?.payload?.execution_generation === execution &&
      Number.isFinite(moved) && Number.isFinite(read) && moved > read
  }

  /** Whether this page's machine, or `machine`, lists `word` among the reads it answers. */
  private machineImplements(word: string, machine: string = this.machine, client: CloudReadClient | null = this.client): boolean {
    return (client as { _machineImplements?(machine: string, word: string): string } | null)
      ?._machineImplements?.(machine, word) === "yes"
  }

  private askForOpenedQuestion(target: SessionDestination): boolean {
    const key = target.sessionID + "\u0000" + target.executionGeneration
    const now = this.now()
    if (this.questionAsked?.key === key && now - this.questionAsked.at < QUESTION_RESTATE_MS) return false
    this.questionAsked = { key, at: now }
    // `.initial` is stated at once rather than at the machine's next pass, once
    // per viewer per pass (publish.go SnapshotFrom); a machine that does not
    // list the word is asked the plain way.
    // `sessions.row` states just this row, now (publish.go StateRow); the
    // whole restatement is for a machine from before that word.
    const ask = this.machineImplements("sessions.row")
      ? this.askRow(null, "GET", "/v1/sessions", target.sessionID)
      : this.machineRead(null, "GET", "/v1/sessions",
        this.machineImplements("sessions.snapshot.initial") ? "sessions.snapshot.initial" : "sessions.snapshot", {})
    void ask.catch(() => undefined)
    return true
  }

  /** Apply a returned rich row only to the connection that requested it. */
  private async askRow(signal: AbortSignal | null | undefined, method: string, path: string,
    session: string, machine = this.machine): Promise<Response> {
    if (!this.machineImplements("sessions.row", machine)) {
      return await this.machineRead(signal, method, path, "sessions.snapshot", {}, machine)
    }
    const client = this.client
    const mark = client?._sessionRowMark?.(machine, session) ?? 0
    const res = await this.machineRead(signal, method, path, "sessions.row", { row: session }, machine)
    // The mark belongs to the client it was read from; a page that connected
    // or reconnected while the ask was out leaves the row to its channel.
    if (!res.ok || !client || this.client !== client || typeof client._applyAnsweredSessionRow !== "function") return res
    try {
      const answer = await res.clone().json() as { row?: unknown } | null
      if (answer && typeof answer === "object" && answer.row !== undefined) {
        client._applyAnsweredSessionRow(machine, session, answer.row, mark)
      }
    } catch { /* an answer without a readable row leaves the row to its channel */ }
    return res
  }

  /** Report channel state, execution and counts without sending question content. */
  private reportMissingQuestion(client: CloudReadClient, target: SessionDestination,
    rich: { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown };
      source?: { freshness?: unknown } } | undefined, observedAt: number): void {
    try {
      const log = viewerEvents(client)
      if (typeof log?.record !== "function") return
      const inner = client as unknown as { openedDetails?: Set<string>; socketSubscriptions?: Map<string, unknown>;
        subscriptionHolds?: Map<string, unknown>; sessionSnapshots?: Map<string, unknown>; carrierMachines?: Set<string> }
      const channel = "s/" + channelSegment(this.machine) + "/" + channelSegment(target.sessionID)
      const held = inner.sessionSnapshots?.get(this.machine + "\u0000" + target.sessionID) as
        | { execution_generation?: unknown; state?: unknown; menu?: { options?: unknown } } | undefined
      log.record("cloud.opened_question.missing", {
        machine: this.machine, session: target.sessionID,
        opened: inner.openedDetails ? inner.openedDetails.has(channel) : null,
        subscribed: inner.socketSubscriptions ? inner.socketSubscriptions.has(channel) : null,
        held: inner.subscriptionHolds ? inner.subscriptionHolds.has(channel) : null,
        carrier: inner.carrierMachines ? inner.carrierMachines.has(this.machine) : null,
        rich: !!rich,
        rich_same_execution: rich ? rich.execution_generation === target.executionGeneration : null,
        rich_state: rich && typeof rich.state === "string" ? rich.state : null,
        rich_freshness: rich && typeof rich.source?.freshness === "string" ? rich.source.freshness : null,
        rich_age_s: rich && Number.isFinite(observedAt) ? Math.round((this.now() - observedAt) / 1000) : null,
        rich_options: rich ? Array.isArray(rich.menu?.options) ? rich.menu.options.length : 0 : null,
        snapshot: !!held,
        snapshot_same_execution: held ? held.execution_generation === target.executionGeneration : null,
        snapshot_state: held && typeof held.state === "string" ? held.state : null,
        snapshot_options: held ? Array.isArray(held.menu?.options) ? held.menu.options.length : 0 : null,
      }, "cloud.opened_question.missing|" + target.sessionID + "|" + target.executionGeneration)
    } catch { /* diagnostics cannot fail a Session read */ }
  }

  /** Restate the opened row only when its signed status still confirms the exact execution. */
  private askForOpenedRow(client: CloudReadClient, rows: readonly CloudRow[]): void {
    const target = this.options.fleetTarget?.()
    if (!this.options.classicStatus || !target || target.machineID !== this.machine) return
    const held = rows.some((row) => {
      const id = typeof row.session === "string" ? row.session : row.id
      return id === target.sessionID && row.execution_generation === target.executionGeneration
    })
    if (held) {
      this.rowAsked = null
      return
    }
    const status = statusEnvelope(client, this.machine, target.sessionID)
    if (status?.payload?.execution_generation !== target.executionGeneration) return
    const key = target.sessionID + "\u0000" + target.executionGeneration
    const now = this.now()
    if (this.rowAsked?.key === key && now - this.rowAsked.at < ROW_RESTATE_MS) return
    this.rowAsked = { key, at: now }
    void this.machineRead(null, "GET", "/v1/sessions", "sessions.snapshot", {}).catch(() => undefined)
  }

  private bind(stream: OpenStream): void {
    stream.off?.()
    stream.off = this.client
      ? this.client.events((event) => {
          if (event.type === "connection") {
            if (event.state === "live") stream.handlers.onOpen?.()
            else if (event.state === "offline") stream.handlers.onError?.(new Error("the relay connection dropped"))
            return
          }
          const machine = event.type === "orchestrator" ? event.machine : event.identity?.machine
          if (((event.type === "session_status" || event.type === "sessions") ||
            event.type === "orchestrator") && machine === this.machine) {
            this.queueFrame(stream)
          }
        })
      : null
  }

  private queueFrame(stream: OpenStream): void {
    if (stream.queued) return
    stream.queued = true
    setTimeout(() => {
      stream.queued = false
      if (!this.streams.has(stream)) return
      this.snapshot().then(
        (snapshot) => stream.handlers.onFrame("sessions", JSON.stringify(snapshot)),
        () => {
          /* not connected: the connection event says so */
        },
      )
    }, 0)
  }

  private notCarried(method: string, path: string): string {
    return (
      this.options.carry?.detail(method, path) ??
      `${method} ${path} is not carried over Clawdline Cloud: do it on the machine itself.`
    )
  }

  private relayAnswer(method: string, path: string, word: CarriedWord, answer: unknown): Response {
    this.note(method, path, "relay", undefined, { word })
    return json(200, answer)
  }

  private missingRead(method: string, path: string, word: CarriedWord): Response {
    return this.refuse(method, path, 501, "cloud_not_carried", `This console cannot ask this machine for ${word}.`)
  }

  private reconnecting(method: string, path: string): Response {
    return this.refuse(method, path, 503, "cloud_reconnecting",
      "This page's Cloud connection is renewing or reconnecting; the machine was not asked.")
  }

  private refuse(method: string, path: string, status: number, code: string, detail: string, detailKey: string | null = null, version?: string): Response {
    this.note(method, path, "refused", code)
    return json(status, { error: code, detail, route: path, ...(detailKey ? { detail_key: detailKey } : {}), ...(version ? { version } : {}) })
  }

  /** Publish where a read failed using codes, ages and the Session ID. */
  private reportReadFailure(read: { word: string; session: string | null; machine?: string }, started: number, error: unknown, answer: Response | null): void {
    if ((error as { code?: unknown } | null)?.code === "execution_generation_changed" && read.session) {
      this.options.onExecutionChanged?.(read.machine ?? this.machine, read.session)
    }
    try {
      const log = viewerEvents(this.client)
      if (typeof log?.record !== "function") return
      const failure = (error ?? null) as { code?: unknown; layer?: unknown; status?: unknown; condition?: unknown;
        ref?: { seq?: unknown } | null; name?: unknown } | null
      if (error instanceof AbandonedRead || failure?.code === "cloud_read_abandoned" || failure?.name === "AbortError") return
      const code = typeof failure?.code === "string" ? failure.code : error instanceof NotConnected ? "offline"
        : answer ? "http_" + answer.status : "cloud_failed"
      const layer = typeof failure?.layer === "string" ? failure.layer : null
      const sent = Number.isSafeInteger(failure?.ref?.seq)
      const stage = code === "cloud_read_timeout" ? "timeout"
        : !sent ? "viewer_refused"
        : layer === "relay" ? "relay_refused"
        : "answered"
      const client = this.client
      const marker = statusEnvelope(client, this.machine, SESSION_INVENTORY_ID)
      const row = read.session ? statusEnvelope(client, this.machine, read.session) : undefined
      const nowS = this.now() / 1000
      const age = (at: unknown) => typeof at === "number" && Number.isFinite(at) ? Math.round(nowS - at) : null
      const offline = (client as { machineOffline?: ReadonlyMap<string, { until?: unknown }> } | null)?.machineOffline?.get(this.machine)
      const data: Record<string, unknown> = {
        word: read.word, stage, code,
        cond: typeof failure?.condition === "string" ? failure.condition : null,
        status: answer?.status ?? (typeof failure?.status === "number" ? failure.status : null),
        layer, ms: Math.max(0, Math.round(this.now() - started)),
        connection: connectionState(client),
        marker_age_s: age(marker?.payload?.at), row_age_s: age(row?.payload?.projected_at),
        offline_hold_ms: offline && typeof offline.until === "number" ? Math.max(0, Math.round(offline.until - this.now())) : null,
        machine: read.machine ?? this.machine, session: read.session,
      }
      log.record("cloud.read.failed", data, ["cloud.read.failed", read.word, stage, code].join("|"))
    } catch {
      // A recorder cannot fail the read it is recording.
    }
  }

  private note(method: string, path: string, answer: SeamRow["answer"], code?: string, extra?: Partial<SeamRow>): void {
    const row: SeamRow = {
      at: this.now(),
      method,
      path,
      answer,
      ...(code ? { code } : {}),
      ...(extra?.word ? { word: extra.word } : {}),
      ...(typeof extra?.ms === "number" ? { ms: extra.ms } : {}),
      ...(extra?.ref ? { ref: extra.ref } : {}),
    }
    this.rows.push(row)
    if (this.rows.length > 400) this.rows.shift()
    this.options.onAnswer?.(row)
  }
}
