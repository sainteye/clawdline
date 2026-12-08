// Same-origin console requests over the paired relay; each reader is scoped to one machine.
import type { CarriedWord, CarryTable } from "./carry.js"
import { coherentRelaySession } from "./relay-session-target.ts"
import { reportRelayReadFailure, tryRelayDiagnostic } from "./relay-read-diagnostics.ts"
import { projectedSessionRows, retainedSessionRows, type RelaySessionRows } from "./relay-session-rows.ts"
import { dispatchGetRead } from "./relay-read-dispatch.ts"
import type { SessionsSnapshot, TranscriptPage } from "@clawdline/contract"
import type { StreamHandle, StreamHandlers, StreamTransport } from "@clawdline/core"
import type { CloudWriteClient, WriteHost, WriteRoute } from "./relay-writer.js"
import type { MachineListPresentation, MachineSessionProjection, SessionDestination, SessionListPresentation } from "./all-machine-sessions.js"
import { authenticatedRefusalKey } from "./refusal-client.js"
import { enrichRelaySession } from "./relay-rich-session.ts"
import { SESSION_INVENTORY_ID } from "./client-identity.ts"
import type { CloudReadClient, CloudRow } from "./cloud-client-contract.ts"
import { TranscriptReadCache } from "./transcript-cache.ts"
import {
  AbandonedRead, FEATURE_WAIT_MS, HEADER_CODES, MACHINE_LACKS_WORD, NotConnected,
  QUESTION_RESTATE_MS, RECONNECT_WAIT_MS, ROW_RESTATE_MS, STATUS_MARKER_FRESH_S, UNANSWERED,
  abandonable, consoleRow, connectionState, descriptorObject, failureCode, isRelayAbort, json, keyOf,
  machineApp, machineWordPending, presentsEvery, readFailureRoute, relayRequestURL, waitForRelay,
  recordHeaderRead, transcriptPage, viewerEvents, statusEnvelope,
  type HeaderReadDiagnostic, type PresentationWant, type SeamRow,
} from "./relay-read-helpers.ts"

export type {
  CloudEvent, CloudIdentity, CloudReadClient, CloudRow, CloudSchedule, CloudSchedules,
  CloudSessions, CloudSnippet, CloudSnippets, CloudTask, CloudTasks,
} from "./cloud-client-contract.ts"
export {
  AbandonedRead, CLOUD_AGENT_LIMIT, CLOUD_SHELL_BYTES, CLOUD_TRANSCRIPT_LIMIT, FEATURE_WAIT_MS,
  PASS_SETTLE_MS, RECONNECT_WAIT_MS, REMEMBERED_COMMANDS_CUT, ROW_RESTATE_MS, TRANSCRIPT_EXPECT_MS,
  TRANSCRIPT_EXPECT_REREAD_MS, TRANSCRIPT_LINE_REREAD_MS, TRANSCRIPT_MAX_REUSE_MS, headerReadDiagnostics,
  machineApp, machineDescribed, machineWordPending, presentsEvery, squadEventConversations, statusActivity,
  type HeaderReadDiagnostic, type PresentationWant, type SeamRow,
} from "./relay-read-helpers.ts"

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
    tryRelayDiagnostic(this.client, "voice.recording.recovery", {
      machine: this.machine, stage: row.stage, code: row.code, bytes: row.bytes, complete: row.complete,
      ...(row.elapsedMs === undefined ? {} : { elapsed_ms: row.elapsedMs }),
    }, ["voice.recording.recovery", this.machine, row.stage, row.code].join("|"))
  }

  /** Report the Board's read failure using only routing metadata. */
  reportSessionListFailure(failure: { code: string; elapsedMs: number }): boolean {
    return tryRelayDiagnostic(this.client, "work.sessions.read_failed", {
      word: "sessions.snapshot", machine: this.machine, code: failure.code, elapsed_ms: Math.round(failure.elapsedMs),
      connection: connectionState(this.client),
    }, ["work.sessions.read_failed", this.machine, failure.code].join("|"))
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
      reportWriteFailure: (row) => tryRelayDiagnostic(this.client, "cloud.write.failed", {
        ...row, machine: this.machine, connection: connectionState(this.client),
      }, ["cloud.write.failed", row.word, row.stage, row.code].join("|")),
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
    if (input instanceof Request) {
      init = {
        ...init,
        method: init?.method ?? input.method,
        headers: init?.headers ?? input.headers,
        signal: init?.signal === undefined ? input.signal : init.signal,
        cache: init?.cache ?? input.cache,
        body: init?.body === undefined ? input.body : init.body,
      }
    }
    const method = (init?.method ?? "GET").toUpperCase()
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
      answer = this.fetchFailure(method, url.pathname, error, init?.signal)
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
      reconnecting: this.reconnecting.bind(this),
      note: this.note.bind(this),
      notCarried: this.notCarried.bind(this),
      connected: this.connected.bind(this),
      connectedFor: this.connectedFor.bind(this),
      machineImplements: this.machineImplements.bind(this),
      machineRead: this.machineRead.bind(this),
      sessionRead: this.sessionRead.bind(this),
      coherentSession: this.coherentSession.bind(this),
      initialSnapshot: this.initialSnapshot.bind(this),
      askRow: this.askRow.bind(this),
      transcript: this.transcript.bind(this),
      clearQuestionAsked: () => { this.questionAsked = null },
    }
  }

  private fetchFailure(method: string, path: string, error: unknown, signal?: AbortSignal | null): Response {
    if (isRelayAbort(error, signal)) {
      this.note(method, path, "unanswered", "cloud_read_abandoned", error instanceof AbandonedRead ? { word: error.word } : undefined)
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
    if (this.initialSnapshotFlight) return abandonable(this.initialSnapshotFlight, signal, "sessions.snapshot")
    this.initialSnapshotFlight = this.waitForInitialSnapshot(signal).then((snapshot) => {
      if (!signal.aborted) this.initialSnapshotDelivered = true
      return snapshot
    }).finally(() => {
      this.initialSnapshotFlight = null
    })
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
    const present = this.presentationsForPass.bind(this)
    const projected = await projectedSessionRows(this.machine, this.options, this.now, present, fresh)
    if (projected) return this.finalizeSnapshot(client, projected)
    const all = await client.sessions()
    this.sayDrift()
    const retained = await retainedSessionRows(client, all, this.machine, this.options, this.now, present)
    this.askForOpenedRow(client, retained.rows)
    return this.finalizeSnapshot(client, retained)
  }

  private finalizeSnapshot(client: CloudReadClient, reading: RelaySessionRows) {
    const { rows, whole, at } = reading
    const absence = this.absence(client)
    const sessions = rows.filter((row) => {
      const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
      const source = descriptorObject(row.source)
      // Only the projected pass can lag the newer marker held by this page.
      if (reading.kind === "projected" && absence.leftOut(id, source?.observed_at)) return false
      const closedAt = this.closedAt.get(id)
      if (closedAt === undefined) return true
      if (source?.freshness === "current" && typeof source.observed_at === "number" && source.observed_at > closedAt) {
        this.closedAt.delete(id)
        return true
      }
      absence.closed.push(id)
      return false
    }).map((row) => consoleRow(enrichRelaySession(client, row, this.machine, this.now(),
      this.options.fleetTarget?.(), () => this.machineImplements("sessions.row"), (target) => this.askForOpenedQuestion(target))))
    if (whole) {
      const present = new Set(rows.map((row) => typeof row.session === "string" ? row.session : row.id))
      for (const id of this.closedAt.keys()) if (!present.has(id)) this.closedAt.delete(id)
    }
    this.generation += 1
    const snapshot: SessionsSnapshot = {
      at, scan: { complete: whole, completed: { complete: whole, sequence: this.generation },
        emptyAuthoritative: whole, epoch: this.epoch, generation: this.generation, provenance: "cloud" },
      sessions, ...absence.claims(),
    }
    this.retryIncompleteList(whole)
    return { snapshot, settled: reading.kind === "retained" ? reading.settled : sessions.length > 0 || whole }
  }

  private retryIncompleteList(complete: boolean): void {
    if (complete) {
      if (this.listRetryTimer) clearTimeout(this.listRetryTimer)
      this.listRetryTimer = null
      this.listRetryMs = 5_000
    } else if (this.options.classicStatus && !this.listRetryTimer && this.streams.size) {
      // A missing marker emits no event. Give the open page a bounded retry.
      this.listRetryTimer = setTimeout(() => {
        this.listRetryTimer = null
        this.listRetryMs = Math.min(this.listRetryMs * 2, 60_000)
        for (const stream of this.streams) this.queueFrame(stream)
      }, this.listRetryMs)
    }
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
      if (signal?.aborted) throw new AbandonedRead(word)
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

  private coherentSession(session: string, signal?: AbortSignal | null, word = "transcript") {
    return coherentRelaySession({
      machine: this.machine, now: this.now, options: this.options,
      connected: () => this.connected(), current: () => this.client,
      disagrees: (condition, pass) => this.listDisagrees(session, condition, pass),
    }, session, signal, word)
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

  /** Refresh the list once per target, refusal and pass when its opened execution is contradicted. */
  private listDisagrees(session: string, condition: string, pass: unknown): void {
    const key = session + "\u0000" + condition + "\u0000" + String(pass ?? "")
    if (this.listDisagreement === key) return
    this.listDisagreement = key
    for (const stream of this.streams) this.queueFrame(stream)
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
    reportRelayReadFailure(this.client, this.machine, this.now, read, started, error, answer)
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
