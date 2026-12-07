// The console's writes, carried to a machine across the relay.
//
// The copied client checks the machine's advertised words before sending.
// Refusals preserve whether a write was never sent or its outcome is unknown.
import type { CarriedWord } from "./carry.js"
import { videoChunkAnswer } from "../legacy/js/net/video.js"
import { VIDEO_MAX_BYTES, VIDEO_CHUNK_BYTES } from "../pages/documents/document-links.ts"
import {
  cloudProjectID,
  type CloudFailureLike,
  type CloudIdentity,
  type CloudRow,
  type CloudWriteClient,
} from "./cloud-client-contract.ts"
import type { SeamRow } from "./relay-read-helpers.js"
import {
  CARRIED_READS,
  COMPUTER_INSTALL_REPLY_TIMEOUT_MS,
  HTTP_STATUS,
  outcomeOf,
  spellingOf,
  writeRoute,
  type ComputerRoute,
  type Spelling,
  type WriteRoute,
} from "./relay-write-routes.ts"
import { authenticatedRefusalKey } from "./refusal-client.js"
import { machineCommands } from "./machine-commands.ts"
import { isUnopenedRead, unopenedMachine } from "./unopened-read.ts"
import {
  COPILOT_PASSES_ON,
  bodyOf,
  declaredCommands,
  failure,
  headerOf,
  json,
  requireMachineRequest,
  requireRead,
  resolvePlace,
  type NonComputerWriteRoute,
  type SessionContentTarget,
  type WriteContext,
  type WriteHandler,
  type WriteHandlerTable,
} from "./relay-write-helpers.ts"
import { SESSION_WRITE_HANDLERS } from "./relay-write-session.ts"
import { MACHINE_WRITE_HANDLERS } from "./relay-write-machine.ts"
import { PROJECT_WRITE_HANDLERS } from "./relay-write-project.ts"
import { WORK_WRITE_HANDLERS } from "./relay-write-work.ts"

export type { CloudWriteClient, WriteRoute }
export { CARRIED_READS, cloudProjectID, outcomeOf, writeRoute }

const WRITE_HANDLERS: WriteHandlerTable<NonComputerWriteRoute["op"]> = {
  ...SESSION_WRITE_HANDLERS,
  ...MACHINE_WRITE_HANDLERS,
  ...PROJECT_WRITE_HANDLERS,
  ...WORK_WRITE_HANDLERS,
}

/** What the seam around this writer gives it. */
export interface WriteHost {
  readonly machine: string
  exactTarget?(): { machineID: string; sessionID: string; executionGeneration: string } | null
  admitExactTarget?(target: { machineID: string; sessionID: string; executionGeneration: string }): Promise<void>
  resolveSession?(machine: string, session: string): Promise<{ machineID: string; sessionID: string; executionGeneration: string } | null>
  /** The client, or a throw coded `offline` when the line is not up. */
  connected(): CloudWriteClient
  /**
   * For a carried read: the connected client, or the next one `keepConnected`
   * attaches within the reader's bound when the attached one says one is
   * coming. Null when none does; rejects as an abandoned read when `signal`
   * fires first, so the caller's own deadline still ends the wait.
   */
  connectedFor(signal: AbortSignal | null | undefined, word: string): Promise<CloudWriteClient | null>
  /** Wait for the full live descriptor when the saved 64-word prefix cannot decide a write. */
  settledWords?(word: string, machine: string, signal?: AbortSignal | null): Promise<void>
  /** Something was just done to this session: its transcript is about to change. */
  wrote(session: string, outcome: "done" | "unknown" | "refused"): void
  /** The machine's terminal backend confirmed that this session was closed. */
  closed(session: string, generation?: string): void
  note(row: Omit<SeamRow, "at">): void
  reportWriteFailure?(row: { word: string; code: string; layer: string; status: number; outcome: string | null;
    stage: string; ms: number; session: string | null }): void
}

export interface RelayWriterOptions {
  now?: () => number
  /** Makes the request id a waiting-card answer is sent under; `crypto.randomUUID` by default. */
  requestID?: () => string
}

export class RelayWriter {
  private readonly host: WriteHost
  private readonly now: () => number
  private readonly requestID: () => string
  private readonly contentPins = new WeakMap<AbortSignal, Map<string, Promise<SessionContentTarget>>>()
  /** The machine that gave this page's last voice copilot call pass (`copilotSession`). */
  private copilotMachine: string | null = null

  constructor(host: WriteHost, options: RelayWriterOptions = {}) {
    this.host = host
    this.now = options.now ?? (() => Date.now())
    this.requestID = options.requestID ?? (() => globalThis.crypto.randomUUID())
  }

  /** Answer one carried request. `route` is `writeRoute`'s parse of it. */
  async answer(route: WriteRoute, method: string, url: URL, init?: RequestInit): Promise<Response> {
    const started = this.now()
    const path = url.pathname
    const computer = route.op === "computer-read" || route.op === "computer-write"
    const spelling = computer ? "computer" : spellingOf(route)
    if (route.op === "uncarried") {
      return this.refuse(route, method, path, started, spelling, {
        code: "cloud_not_carried",
        message: `${route.word} has no Clawdline Cloud command: do it on the machine itself.`,
        status: 501,
        layer: "browser",
      })
    }
    let client: CloudWriteClient
    if (method === "GET" && CARRIED_READS.has(route.op) || route.op === "send" || route.op === "voice-preview") {
      // Reads, receipt-keyed sends and short voice previews wait out a renewal
      // of this page's own connection. Measured in a production browser: `GET
      // /v1/places` answered `offline` for minutes while the relay socket
      // renewed, with the machine online. An abandoned wait is thrown, not
      // refused: a fetch whose signal fired rejects.
      const next = await this.host.connectedFor(init?.signal, route.word)
      if (!next) {
        return this.refuse(route, method, path, started, spelling, {
          code: "cloud_reconnecting",
          message: "This page's own Cloud connection is renewing; the machine was not asked.",
          status: 503,
          layer: "browser",
          retryable: true,
        })
      }
      client = next
    } else {
      // Other writes are refused at once and never held for the next client.
      try {
        client = this.host.connected()
      } catch (error) {
        return this.refuse(route, method, path, started, spelling, error as CloudFailureLike)
      }
    }
    try {
      const body = await (computer ? this.carryComputer(client, route, url, init) : this.carry(client, route, url, init))
      const ms = this.now() - started
      if (route.op === "document") {
        this.host.note({ method, path, answer: "relay", word: route.word, ms })
        const document = body as { media_type: string; bytes: Uint8Array }
        return new Response(document.bytes as BodyInit, { status: 200, headers: { "content-type": document.media_type } })
      }
      if (route.op === "image" || route.op === "work-v2-image") {
        this.host.note({ method, path, answer: "relay", word: route.word, ms })
        const picture = body as { media_type: string; bytes: Uint8Array }
        return new Response(picture.bytes as BodyInit, { status: 200, headers: { "content-type": picture.media_type } })
      }
      // Showing a session on the machine changes nothing its transcript holds, so
      // it does not set every poll re-reading it (F12).
      const session = route.op === "focus" ? null : sessionOf(route)
      if (session) this.host.wrote(session, "done")
      this.host.note({ method, path, answer: "relay", word: route.word, ms })
      // A unify apply that stopped part-way crosses as its body beside a 500
      // (`cloudops.stoppedUnify`), so the copied client settles it rather than
      // filtering it to a code. It is the local route's answer again: a 500
      // whose body says what ran, what failed and the plan read again.
      if (route.op === "project-unify-apply" && isStoppedUnify(body)) return json(500, cleanAnswer(body))
      const response = json(200, cleanAnswer(body))
      if (computer || route.op === "api-performance" || route.op === "refusal-stats") response.headers.set("Cache-Control", "no-store")
      return response
    } catch (error) {
      return this.refuse(route, method, path, started, spelling, error as CloudFailureLike)
    }
  }

  /** Carry the persona to the Project's machine under the caller's request key. */
  private asPersona(
    client: CloudWriteClient,
    word: "start" | "resume",
    placeID: string,
    fields: Record<string, string>,
    persona: string,
    key: string,
  ): Promise<unknown> {
    const machineRequest = requireMachineRequest(client, word)
    const place = resolvePlace(client, placeID, word)
    const commands = declaredCommands(client, place.machine)
    if (commands && !commands.includes("personas")) {
      throw failure("cloud_machine_unsupported", "this machine cannot open a session as a persona", 501)
    }
    const body = { place: place.id, ...fields, persona }
    if (key && typeof client._machineRequestAs === "function") {
      return client._machineRequestAs(key, place.machine, word, body, "action")
    }
    return machineRequest(place.machine, word, body, "action")
  }

  private async carryComputer(client: CloudWriteClient, route: ComputerRoute, url: URL, init?: RequestInit): Promise<unknown> {
    const fields: Record<string, unknown> = {}
    for (const [key, value] of url.searchParams) {
      if (route.word !== "computer-audit" || key !== "limit" || key in fields || !/^\d+$/.test(value) || !Number.isSafeInteger(Number(value)) || Number(value) <= 0) {
        throw failure("invalid_query", "Only the computer audit accepts one positive page size.", 400)
      }
      fields.limit = Number(value)
    }
    if (route.op === "computer-write") {
      const timeout = route.word === "computer-setup-install-driver" ? COMPUTER_INSTALL_REPLY_TIMEOUT_MS : undefined
      return this.machineWorkV2(client, route.word, { item: await bodyOf(init, true) },
        headerOf(init, "idempotency-key"), this.host.machine, init?.signal ?? undefined, timeout)
    }
    const machineRequest = requireMachineRequest(client, route.word)
    return machineRequest(this.host.machine, route.word, fields, "read", undefined, { signal: init?.signal ?? undefined })
  }

  private writeContext(client: CloudWriteClient, url: URL, init?: RequestInit): WriteContext {
    return {
      machine: this.host.machine,
      client,
      url,
      init,
      exactTarget: () => this.host.exactTarget?.() ?? null,
      connectedFor: (signal, word) => this.host.connectedFor(signal, word),
      settledWords: async (word, machine, signal) => {
        if (signal === undefined) await this.host.settledWords?.(word, machine)
        else await this.host.settledWords?.(word, machine, signal)
      },
      closed: (session, generation) => this.host.closed(session, generation),
      requestID: () => this.requestID(),
      namedMachine: (u) => this.namedMachine(u),
      snippetIdentity: (u) => this.snippetIdentity(u),
      callMachine: (c) => this.callMachine(c),
      copilotSession: (c, req, word, body) => this.copilotSession(c, req, word, body),
      machineWorkV2: (c, word, body, req, machine, signal, timeout) => this.machineWorkV2(c, word, body, req, machine, signal, timeout),
      asPersona: (c, word, placeID, fields, persona, key) => this.asPersona(c, word, placeID, fields, persona, key),
      press: (c, id, key, expect, req, gen, typed) => this.press(c, id, key, expect, req, gen, typed),
      dictate: (c, audio, rate) => this.dictate(c, audio, rate),
      identity: (c, session) => this.identity(c, session),
      mutationTarget: (c, session, word, unopened, machine, pinned) => this.mutationTarget(c, session, word, unopened, machine, pinned),
      panelTarget: (session, signal) => this.panelTarget(session, signal),
      fleetTarget: (session) => this.fleetTarget(session),
      contentTarget: (session, signal, resolveUnopened, machine) => this.contentTarget(session, signal, resolveUnopened, machine),
      contentRead: (c, target, word, fields, signal) => this.contentRead(c, target, word, fields, signal),
      pinnedRead: (c, session, word, fields, signal) => this.pinnedRead(c, session, word, fields, signal),
      readScreen: (c, session, u, i) => this.readScreen(c, session, u, i),
      readVideo: (c, route, u, i) => this.readVideo(c, route, u, i),
      row: (c, session) => this.row(c, session),
    }
  }

  private carry(client: CloudWriteClient, route: NonComputerWriteRoute, url: URL, init?: RequestInit): Promise<unknown> {
    const handler = WRITE_HANDLERS[route.op] as WriteHandler<NonComputerWriteRoute["op"]>
    return handler(this.writeContext(client, url, init), route)
  }

  /**
   * The machine that holds this page's voice call: the one that gave its pass,
   * or, before a pass, the one that will be asked first (`copilotMachines`).
   * The call's settings, voice work, briefing, decisions and journal all go
   * there, so a call on the Mac never reads a Linux machine's mode.
   */
  private callMachine(client: CloudWriteClient): string {
    return this.copilotMachine ?? copilotMachines(client, this.host.machine)[0]!
  }

  /**
   * A call pass from a machine that can give one, as dictation asks only a
   * machine that transcribes (`_machinesFor("voice")`, status-client.js): a
   * current Mac first, then the reading machine, then each other current
   * machine that declares `copilot-session`. A machine without the word, or without an OpenAI key,
   * passes the call to the next; the first other refusal is the answer. The
   * machine that answers also prepares the call's briefing.
   */
  private async copilotSession(client: CloudWriteClient, request: string, word: "copilot-session" | "copilot-live" = "copilot-session", body: Record<string, unknown> = {}): Promise<unknown> {
    const machines = copilotMachines(client, this.host.machine)
    let refused: unknown = null
    for (const [index, machine] of machines.entries()) {
      try {
        const answer = await this.machineWorkV2(client, word, body, index === 0 ? request : this.requestID(), machine)
        this.copilotMachine = machine
        return answer && typeof answer === "object" ? {...answer,usage_machine:machine} : answer
      } catch (error) {
        const code = (error as CloudFailureLike)?.code
        if (!COPILOT_PASSES_ON.has(String(code))) throw error
        // A missing key says what to do (Settings); prefer it over "lacks the word".
        if (!refused || code === "copilot_key_missing") refused = error
      }
    }
    throw refused ?? failure("cloud_machine_unsupported", "No machine here offers the voice copilot.", 501)
  }

  private machineWorkV2(client: CloudWriteClient, word: CarriedWord, body: Record<string, unknown>, request: string, machine = this.host.machine, signal?: AbortSignal, timeout?: number): Promise<unknown> {
    if (request && typeof client._machineRequestAs === "function") {
      return client._machineRequestAs(request, machine, word, body, "action", timeout, signal && { signal })
    }
    if (typeof client._machineRequest !== "function") {
      return Promise.reject(failure("cloud_not_carried", word, 501))
    }
    return client._machineRequest(machine, word, body, "action", timeout, signal && { signal })
  }

  /**
   * A waiting card's press, answered by the machine rather than by the relay, and
   * only at the question it was chosen for (F1).
   *
   * The press names that question — `expect`, the fingerprint of the menu the
   * card drew (`session/fingerprint.ts`) — and the machine types nothing unless the
   * question on its screen still has it. So a press is sent only where that
   * check happens: to a machine that lists `answer` in its descriptor and has not
   * shown `cloud_status`, which is the Go daemon (`decodeAnswer` in
   * internal/app/cloudops/ops.go takes `expect`, and refuses an answer without
   * one). Everywhere else it is refused here, before anything is sealed:
   *
   * - no `expect` — a page that could not name the question;
   * - no descriptor yet — the machine's words are not known, and the copied
   *   `answer` would settle on the relay's `delivered`, which proves only
   *   that the envelope reached the machine's socket (F7);
   * - a machine that has shown `cloud_status` — the Swift app, whose `answer`
   *   checks its key set exactly, would refuse `expect`, and without it would
   *   press the digit at whatever question is up.
   *
   * The card's own key is the request when it sent one, so a press retried
   * after its answer was lost is the same request to the machine's receipt.
   *
   * `enter` answers no question: it submits a send the machine typed and held
   * Enter back on, and names those words (`typed`) instead of a question, which
   * the machine checks are still in the input line before it presses
   * (`app.SubmitTyped`). It goes only where that check happens, too.
   */
  private press(client: CloudWriteClient, identity: CloudIdentity, key: string, expect: string, request: string, generation: string, typed?: string): Promise<unknown> {
    const listed = declaredCommands(client, identity.machine)
    const checks = !client.macCapabilities?.has(identity.machine) && !!listed?.includes("answer") && typeof client._read === "function"
    const names = key === "enter" ? typed !== undefined && !expect : !!expect
    if (!names || !checks) {
      return Promise.reject(failure("menu_unverified", "this press cannot be checked against the machine's screen", 428))
    }
    if (!request.trim()) return Promise.reject(failure("idempotency_key_required", "This action needs an Idempotency-Key.", 400))
    const id = request
    const named = key === "enter" ? { typed } : { expect }
    return client._read!(identity, "answer", { request: id, execution_generation: generation, answer: key, ...named }, "action:" + id, undefined, { retireUncertain: true })
  }

  /** Dictation follows the machine that owns this Session when it can transcribe. */
  private async dictate(client: CloudWriteClient, audio: string, rate: number): Promise<unknown> {
    if (typeof client.voiceFor === "function") {
      return client.voiceFor(this.host.machine, audio, rate)
    }
    try {
      return await client.voice(audio, rate)
    } catch (error) {
      const code = (error as CloudFailureLike)?.code
      if (code !== "cloud_voice_host_ambiguous" || !client.setVoiceHost) throw error
      try {
        await client.setVoiceHost(this.host.machine)
      } catch {
        throw error
      }
      return client.voice(audio, rate)
    }
  }

  /**
   * The relay's name for a console row: its own identity when the client
   * holds one. A session this page holds no row for is refused rather than
   * addressed by the raw id (F5): a terminal id outlives the conversation in
   * it, and words for a row that has gone could land in whatever that
   * terminal holds now.
   */
  private async identity(client: CloudWriteClient, session: string): Promise<CloudIdentity> {
    const row = await this.row(client, session)
    if (!row) throw failure("session_unknown", "This page cannot verify that Session yet.", 409)
    this.requireFleetRow(row, session)
    const identity = row.identity
    if (identity && typeof identity.machine === "string" && typeof identity.session === "string") return identity
    return { machine: this.host.machine, session: typeof row.session === "string" ? row.session : session }
  }

  private async mutationTarget(client: CloudWriteClient, session: string, word: string, unopened = false,
    machine: string | null = null, pinned?: SessionContentTarget | null): Promise<{ identity: CloudIdentity; generation: string; client: CloudWriteClient }> {
    // The voice copilot acting on a Session other than the opened one
    // (`unopened-read.ts`): that Session's current execution, resolved and
    // admitted exactly as a newly started Session's is, never the opened one's.
    // The same applies to messages sent to a background Session while another
    // is open, e.g. when voice dictation finishes transcribing after switching away.
    const opened = this.host.exactTarget?.() ?? null
    const useUnopened = unopened || (opened !== null && opened.sessionID !== session && word === "send" && !!this.host.resolveSession)
    const exact = useUnopened ? await this.unopenedMutationTarget(session, machine ?? this.host.machine)
      : pinned === undefined ? this.fleetTarget(session) : pinned
    // The opened fleet detail is pinned to an exact execution. Its current
    // status projection is checked below. The legacy rich-row replay is a
    // separate stream and can temporarily omit that Session during recovery;
    // its absence is not evidence that the execution has gone away.
    let identity: CloudIdentity
    let generation: string
    if (exact) {
      if (!this.host.admitExactTarget) throw failure("execution_check_unavailable", "The selected Session cannot be checked now.", 503)
      if (word !== "archive-session") await this.host.admitExactTarget(exact)
      identity = { machine: exact.machineID, session: exact.sessionID }
      generation = exact.executionGeneration
    } else {
      // The classic list is a retained rich-row replay. A retry after an
      // execution changes must not reuse its old generation: ask the machine
      // directly before sending words, as opening its current row does.
      const fresh = word === "send" && client.listPresentationsForMachine
        ? await this.freshSendGeneration(client, session) : null
      const row = fresh ? null : await this.row(client, session)
      if (fresh) {
        identity = { machine: this.host.machine, session }
        generation = fresh
      } else if (word === "send" && client.listPresentationsForMachine) {
        throw failure("session_unknown", "The machine cannot verify this Session now.", 409)
      } else if (!row) {
        // A newly started Session can reach the verified status projection before
        // the rich-row replay. Recheck that exact execution before addressing it.
        const projected = await this.host.resolveSession?.(this.host.machine, session)
        if (!projected || !this.host.admitExactTarget) {
          throw failure("session_unknown", "This page cannot verify that Session yet.", 409)
        }
        await this.host.admitExactTarget(projected)
        identity = { machine: projected.machineID, session: projected.sessionID }
        generation = projected.executionGeneration
      } else {
        generation = String(row.execution_generation ?? "")
        identity = row.identity && typeof row.identity.machine === "string" && typeof row.identity.session === "string"
          ? row.identity : { machine: this.host.machine, session: typeof row.session === "string" ? row.session : session }
      }
      if (identity.machine !== this.host.machine || identity.session !== session || !/^[0-9a-f]{32}$/.test(generation)) {
        throw failure("execution_generation_required", "This session's current execution generation is unavailable.", 409)
      }
    }
    const current = await this.host.connectedFor(undefined, word)
    if (current) {
      // A renewal can replace the client while connectedFor waits. Its word
      // list arrives after the socket is ready, so wait on the new client.
      await this.host.settledWords?.(word, identity.machine)
      await this.host.settledWords?.("session-receipt", identity.machine)
    }
    const ready = await this.host.connectedFor(undefined, word)
    if (!ready || machineCommands(ready, identity.machine).incomplete) {
      throw Object.assign(failure("cloud_reconnecting", "The machine's complete command list has not arrived yet.", 503), {
        diagnosticStage: ready ? "command_list_incomplete" : "connection_unavailable",
      })
    }
    const commands = declaredCommands(ready, identity.machine)
    if (!commands?.includes(word) || !commands.includes("session-receipt") || typeof ready._read !== "function") {
      throw failure("cloud_machine_unsupported", "This machine cannot provide durable session receipts.", 501)
    }
    return { identity, generation, client: ready }
  }

  private async freshSendGeneration(client: CloudWriteClient, session: string): Promise<string | null> {
    let reply: unknown
    try {
      reply = await client.listPresentationsForMachine!(this.host.machine, new AbortController().signal, { fresh: true })
    } catch (error) {
      // A daemon from before `fresh` refuses the whole read as malformed. Its
      // plain list is still the machine's own answer, and its send admission
      // rechecks the generation, so a stale tick is refused there rather than
      // delivered. Measured on 2026-10-15: every single-machine send to such a
      // daemon stopped here while the same Session sent from All machines.
      if ((error as { code?: unknown } | null)?.code !== "malformed_read") {
        throw failure("execution_check_unavailable", "The machine's current Session list could not be read.", 503)
      }
      try {
        reply = await client.listPresentationsForMachine!(this.host.machine, new AbortController().signal)
      } catch {
        throw failure("execution_check_unavailable", "The machine's current Session list could not be read.", 503)
      }
    }
    const sessions = (reply as { sessions?: unknown } | null)?.sessions
    if (!Array.isArray(sessions)) {
      throw failure("execution_check_unavailable", "The machine's current Session list is invalid.", 503)
    }
    const matches = sessions.filter((item: unknown) => item && typeof item === "object" &&
      (item as { id?: unknown }).id === session)
    if (matches.length !== 1) return null
    const generation = (matches[0] as { execution_generation?: unknown }).execution_generation
    if (typeof generation !== "string" || !/^[0-9a-f]{32}$/.test(generation)) {
      throw failure("execution_generation_required", "The current Session execution generation is unavailable.", 409)
    }
    return generation
  }

  /** Detail reads can precede rich-row replay, but still need a verified execution. */
  private async panelTarget(session: string, signal?: AbortSignal | null): Promise<SessionContentTarget | null> {
    return this.fleetTarget(session) ?? (this.host.resolveSession ? this.contentTarget(session, signal, true) : null)
  }

  private async unopenedMutationTarget(session: string, machine = this.host.machine): Promise<{ machineID: string; sessionID: string; executionGeneration: string }> {
    // `machine` is the Session's own on a page showing every machine (`UNOPENED_MACHINE_HEADER`).
    const target = await this.host.resolveSession?.(machine, session)
    if (!target || target.machineID !== machine || target.sessionID !== session ||
      !/^[0-9a-f]{32}$/.test(target.executionGeneration)) {
      throw failure("execution_target_required", "This Session's current execution cannot be verified.", 409)
    }
    return target
  }

  private fleetTarget(session: string): { machineID: string; sessionID: string; executionGeneration: string } | null {
    const target = this.host.exactTarget?.() ?? null
    if (!target) return null
    if (target.machineID !== this.host.machine || target.sessionID !== session ||
      !/^[0-9a-f]{32}$/.test(target.executionGeneration)) {
      throw failure("execution_generation_changed", "The opened Session destination has changed.", 409)
    }
    return target
  }

  /** Published links name their own Session, independently of the open conversation.
   * Keep that execution for the transfer's entire signal lifetime: subsequent chunks
   * must fail on replacement instead of silently resolving another execution.
   * Weak keys release pins with their callers; retries use a new signal.
   */
  private async contentTarget(session: string, signal?: AbortSignal | null, resolveUnopened = false, machine = this.host.machine): Promise<SessionContentTarget | null> {
    if (signal?.aborted) throw failure("abandoned_read", "The content read was cancelled.", 499)
    const held = signal ? this.contentPins.get(signal)?.get(session) : null
    const opened = this.host.exactTarget?.()
    if (!opened && !held && !resolveUnopened) return null
    const resolve = async (): Promise<SessionContentTarget> => {
      const target = opened?.machineID === machine && opened.sessionID === session
        ? opened : await this.host.resolveSession?.(machine, session)
      if (!target || target.machineID !== machine || target.sessionID !== session ||
        !/^[0-9a-f]{32}$/.test(target.executionGeneration)) {
        throw failure("execution_generation_changed", "The linked Session execution cannot be verified.", 409)
      }
      return { ...target }
    }
    if (!signal) return resolve()
    let pins = this.contentPins.get(signal)
    if (!pins) { pins = new Map(); this.contentPins.set(signal, pins) }
    let pin = held ?? pins.get(session)
    if (!pin) { pin = resolve(); pins.set(session, pin) }
    const target = await pin
    if (signal.aborted) throw failure("abandoned_read", "The content read was cancelled.", 499)
    return target
  }

  private async readVideo(client: CloudWriteClient, route: Extract<WriteRoute, { op: "video" }>, url: URL, init?: RequestInit): Promise<unknown> {
    const read = requireRead(client, route.word)
    const allowed = ["machine", "offset", "revision"]
    if (allowed.some((key) => url.searchParams.getAll(key).length !== 1) ||
      Array.from(url.searchParams.keys()).some((key) => !allowed.includes(key)) ||
      url.searchParams.get("machine") !== this.host.machine) {
      throw failure("malformed_read", "The video read needs its exact machine, offset and revision.", 400)
    }
    const offsetRaw = url.searchParams.get("offset")!
    const offset = Number(offsetRaw)
    const revision = url.searchParams.get("revision")!
    if (!/^(0|[1-9][0-9]*)$/.test(offsetRaw) ||
      !Number.isSafeInteger(offset) || offset < 0 || offset >= VIDEO_MAX_BYTES || offset % VIDEO_CHUNK_BYTES !== 0 ||
      revision.length > 128 || (offset > 0 && !revision)) {
      throw failure("video_range_invalid", "The video chunk is outside the allowed range.", 400)
    }
    const fields = { request: this.requestID(), scope: route.scope, task: route.task, path: route.path, offset, revision }
    const target = await this.contentTarget(route.session, init?.signal)
    const answer = target
      ? await this.contentRead(client, target, "video", fields, init?.signal)
      : await read({ machine: this.host.machine, session: route.session }, "video", fields,
        "read:" + fields.request, undefined, { signal: init?.signal ?? undefined })
    try {
      videoChunkAnswer({
        machine: this.host.machine, session: route.session, scope: route.scope,
        ...(route.scope === "task" ? { task: route.task } : {}), path: route.path,
      }, offset, revision, answer)
    } catch {
      throw failure("video_answer_invalid", "The video chunk did not match the requested file.", 502)
    }
    return answer
  }

  private async readScreen(client: CloudWriteClient, session: string, url: URL, init?: RequestInit): Promise<unknown> {
    const suggestion = url.searchParams.get("suggestion")
    const unopened = isUnopenedRead(init)
    if (suggestion !== null && (unopened || !/^[a-f0-9]{64}$/.test(suggestion)))
      throw failure("malformed_read", "This suggestion read needs the exact turn ID.", 400)
    const fields = suggestion ? { suggestion } : {}
    const pinned = unopened ? null : this.fleetTarget(session)
    if (unopened || suggestion && !pinned) {
      const target = await this.contentTarget(session, init?.signal, true, unopenedMachine(init) ?? this.host.machine)
      if (!target) throw failure("execution_target_required", "This screen read needs an exact Session execution.", 409)
      return this.contentRead(client, target, "screen", fields, init?.signal)
    }
    if (pinned) return this.pinnedRead(client, session, "screen", fields, init?.signal)
    return client.screen(await this.identity(client, session))
  }

  private contentRead(client: CloudWriteClient, target: SessionContentTarget, word: string,
    fields: Record<string, unknown>, signal?: AbortSignal | null): Promise<unknown> {
    if (!client.readForGeneration) throw failure("cloud_not_carried", "Pinned Session content reading is unavailable.", 501)
    return client.readForGeneration(target, word, fields, signal ?? undefined)
  }

  private pinnedRead(client: CloudWriteClient, session: string, word: string,
    fields: Record<string, unknown>, signal?: AbortSignal | null): Promise<unknown> {
    const target = this.fleetTarget(session)
    if (!target || !client.readForGeneration) {
      throw failure("cloud_not_carried", "This machine cannot read the selected Session content.", 501)
    }
    return client.readForGeneration(target, word, fields, signal ?? undefined)
  }

  private requireFleetRow(row: CloudRow, session: string): void {
    const target = this.fleetTarget(session)
    if (target && row.execution_generation !== target.executionGeneration) {
      throw failure("execution_generation_changed", "The Session row belongs to another execution.", 409)
    }
  }

  /**
   * Which machine a snippet write changes, from the session the sheet was opened
   * on.
   *
   * Only the `machine` half is read on the other side (`_snippetRequest`), and
   * this seam already answers for one machine, so nothing here has to be
   * looked up in a session list — which also means a write does not wait on
   * one. The session travels anyway because it is what makes the identity
   * true: a snippet saved from this sheet is saved on the machine this session is
   * on, and an identity that named a machine and no session would be a
   * different claim.
   *
   * A write that names no session is refused rather than aimed at a guess.
   * Both halves of the sheet name one (`session/snippets-api.ts`), so this is
   * a caller that is not this sheet.
   */
  /**
   * The machine a schedule request names with `?machine=`, else this page's.
   *
   * A schedule lives on the machine that runs it, and the list shows every
   * machine's rows, so an action on a row names the row's machine. The name is
   * an authenticated channel's, never a descriptor's: the copied client refuses
   * one it has no route to (`_machineRequest`, `places`), and a machine this
   * browser is not paired with cannot be written to at all.
   */
  private namedMachine(url: URL): string {
    const named = url.searchParams.get("machine")
    return named ? named : this.host.machine
  }

  private snippetIdentity(url: URL): CloudIdentity {
    const session = url.searchParams.get("session")
    if (!session) throw failure("bad_request", "a snippet write names the session it was made from", 400)
    return { machine: this.host.machine, session }
  }

  private async row(client: CloudWriteClient, session: string): Promise<CloudRow | undefined> {
    const all = await client.sessions()
    return all.sessions.find((r) => r.machine === this.host.machine && ((r.session ?? r.id) === session || r.id === session))
  }

  private refuse(
    route: WriteRoute,
    method: string,
    path: string,
    started: number,
    spelling: Spelling,
    error: CloudFailureLike,
  ): Response {
    const code = typeof error?.code === "string" && /^[a-z][a-z0-9_]{0,63}$/.test(error.code) ? error.code : "cloud_failed"
    const message = typeof error?.message === "string" ? error.message : code
    const status =
      typeof error?.status === "number" && error.status >= 400 && error.status < 600 ? error.status : (HTTP_STATUS[code] ?? 502)
    const outcome = outcomeOf(error)
    const session = route.op === "focus" ? null : sessionOf(route)
    if (session) this.host.wrote(session, outcome === "not_done" ? "refused" : "unknown")
    const ref = refOf(error)
    const detailKey = authenticatedRefusalKey(error)
    this.host.note({
      method,
      path,
      answer: "refused",
      code,
      word: route.word,
      ms: this.now() - started,
      ...(ref ? { ref } : {}),
    })
    if (method !== "GET") this.host.reportWriteFailure?.({
      word: route.word, code,
      layer: typeof error?.layer === "string" ? error.layer : "browser",
      status, outcome: outcome ?? null,
      stage: typeof (error as CloudFailureLike & { diagnosticStage?: unknown })?.diagnosticStage === "string"
        ? String((error as CloudFailureLike & { diagnosticStage?: string }).diagnosticStage)
        : ref ? "published_or_answered" : "before_publish",
      ms: Math.max(0, this.now() - started), session,
    })
    const fields: Record<string, unknown> = {
      layer: typeof error?.layer === "string" ? error.layer : "browser",
      ...(ref ? { ref } : {}),
      retryable: error?.retryable === true,
      // What the page may say about the effect (`outcomeOf`): absent for the
      // machine's own route, whose code the page reads as it does locally.
      ...(outcome ? { outcome } : {}),
      word: route.word,
      ...(detailKey ? { detail_key: detailKey } : {}),
    }
    // The fields each reader acts on, where the machine sent them: a blocked
    // close's `reasons`, a closed terminal's `app`, a missing Whisper's `reason`.
    for (const key of ["reasons", "app", "reason", "lost", "codegraph_suffix"] as const) {
      const value = error?.[key] ?? error?.detail?.[key]
      if (value !== undefined) fields[key] = value
    }
    const body =
      spelling === "flat"
        ? { error: code, detail: message, route: path, ...fields }
        : spelling === "computer" ? { ok: false, code, error: message, ...fields } : { error: { code, message, ...fields } }
    const response = json(status, body)
    if (spelling === "computer" || route.op === "api-performance" || route.op === "refusal-stats") response.headers.set("Cache-Control", "no-store")
    return response
  }
}

/**
 * The machines to ask for a call pass, in order: every Mac before every other
 * machine, and among each, `reading` first, then every current machine that
 * declares `copilot-session`. Without a fleet view the reading machine alone
 * is asked.
 *
 * On 2026-11-13 a page reading a Linux machine started its calls there, and
 * the person asked for the Mac by default whenever there are several
 * machines: the copilot's voice and its key live on the Mac they use. A Mac
 * that refuses the pass still hands the call on to the next machine.
 */
export function copilotMachines(client: Pick<CloudWriteClient, "_machinesFor" | "machineDescriptor">, reading: string): string[] {
  const found = typeof client._machinesFor === "function" ? client._machinesFor("copilot-session") : null
  const out = [reading]
  for (const row of found?.capable ?? []) {
    if (!row?.id || out.includes(row.id)) continue
    if (row.freshness !== undefined && row.freshness !== "current") continue
    out.push(row.id)
  }
  const mac = (id: string) => ["darwin", "macos"].includes(String(client.machineDescriptor?.(id)?.machine?.platform ?? "").toLowerCase())
  return [...out.filter(mac), ...out.filter((id) => !mac(id))]
}

function sessionOf(route: WriteRoute): string | null {
  switch (route.op) {
    case "native-terminal-input":
    case "send":
    case "codegraph-guidance":
    case "answer":
    case "end":
    case "archive":
    case "focus":
    case "interrupt":
      return route.session
    case "uncarried":
      return route.session ?? null
    default:
      return null
  }
}

/** The envelope a failure was sent under, as `refText` spells it: `sender·seq`. */
function refOf(error: CloudFailureLike): string | null {
  const ref = error?.ref
  if (!ref || !Number.isSafeInteger(ref.seq)) return null
  const sender = String(ref.sender ?? "").replace(/^web_/, "").slice(0, 8)
  return (sender ? sender + "·" : "") + String(ref.seq)
}

/** A unify apply's answer that says it stopped part-way: the shape `applyUnify` reads as one. */
function isStoppedUnify(body: unknown): boolean {
  if (!body || typeof body !== "object" || Array.isArray(body)) return false
  const answer = body as Record<string, unknown>
  return answer.outcome === "stopped" && Array.isArray(answer.ran) && !!answer.plan && typeof answer.plan === "object"
}

/** A successful answer as the local route gives it: the client's own bookkeeping taken off. */
function cleanAnswer(body: unknown): unknown {
  if (!body || typeof body !== "object" || Array.isArray(body)) return body ?? { ok: true }
  const { optimisticIdentity: _identity, optimisticRequest: _request, ...rest } = body as Record<string, unknown>
  return rest
}
