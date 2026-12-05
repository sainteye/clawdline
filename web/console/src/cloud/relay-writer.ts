// The console's writes, carried to a machine across the relay.
//
// The copied client checks the machine's advertised words before sending.
// Refusals preserve whether a write was never sent or its outcome is unknown.
import type { CarriedWord } from "./carry.js"
import { videoChunkAnswer } from "../legacy/js/net/video.js"
import { VIDEO_MAX_BYTES, VIDEO_CHUNK_BYTES } from "../legacy/js/net/document-links.js"
import { CARRIED, usageOverviewQuery } from "./carry.ts"
import {
  cloudProjectID,
  type CloudFailureLike,
  type CloudIdentity,
  type CloudReadClient,
  type CloudRow,
  type CloudWriteClient,
  type RememberedDescriptor,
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
import { isVoiceCall } from "./voice-call.ts"
import { machineHistoryCloudFields } from "./refusal-stats-query.ts"

export type { CloudWriteClient, WriteRoute }
export { CARRIED_READS, cloudProjectID, outcomeOf, writeRoute }

// One admitted request may wait behind one turn, and each turn may try two
// 30-second CLIs. Ten seconds leaves the relay enough room to deliver either
// the draft or its typed refusal after that worst-case 120-second path.
const INTENT_TIMEOUT_MS = 130_000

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

type SessionContentTarget = { machineID: string; sessionID: string; executionGeneration: string }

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
    if (typeof client._place !== "function" || typeof client._machineRequest !== "function") {
      throw failure("cloud_not_carried", word, 501)
    }
    const place = client._place(placeID)
    const commands = declaredCommands(client, place.machine)
    if (commands && !commands.includes("personas")) {
      throw failure("cloud_machine_unsupported", "this machine cannot open a session as a persona", 501)
    }
    const body = { place: place.id, ...fields, persona }
    if (key && typeof client._machineRequestAs === "function") {
      return client._machineRequestAs(key, place.machine, word, body, "action")
    }
    return client._machineRequest(place.machine, word, body, "action")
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
    if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
    return client._machineRequest(this.host.machine, route.word, fields, "read", undefined, { signal: init?.signal ?? undefined })
  }

  private async carry(client: CloudWriteClient, route: Exclude<WriteRoute, ComputerRoute>, url: URL, init?: RequestInit): Promise<unknown> {
    switch (route.op) {
      case "native-terminal-screen": {
        if (this.fleetTarget(route.session)) return this.pinnedRead(client, route.session, route.word, {}, init?.signal)
        const target = await this.contentTarget(route.session, init?.signal, true)
        if (!target) throw failure("execution_target_required", "The terminal needs an exact Session execution.", 409)
        return this.contentRead(client, target, route.word, {}, init?.signal)
      }
      case "native-terminal-input": {
        const body = await bodyOf(init)
        const request = headerOf(init,"idempotency-key")
        if (!request.trim()) throw failure("idempotency_key_required", "This action needs an Idempotency-Key.", 400)
        const {identity,generation,client:current} = await this.mutationTarget(client,route.session,route.word)
        if (typeof current._read !== "function") throw failure("cloud_not_carried",route.word,501)
        return current._read(identity,route.word,{request,execution_generation:generation,expect:body.expect,
          ...(typeof body.key === "string" && body.key ? {key:body.key} : {text:body.text})},"action:"+request)
      }
      case "send": {
        const body = await bodyOf(init)
        const text = typeof body.text === "string" ? body.text : ""
        const images = Array.isArray(body.images) ? body.images.filter((x): x is string => typeof x === "string") : []
        const { identity, generation, client: current } = await this.mutationTarget(client, route.session, route.word, isUnopenedRead(init), unopenedMachine(init))
        // F2: use the card's current request, so an unanswered attempt keeps
        // its receipt. A confirmed terminal failure may use a new request
        // after the person checks for a turn and accepts duplicate risk.
        // The copied `send` mints a new id per call, so the same read it makes
        // is made here with the card's.
        const request = headerOf(init, "idempotency-key")
        if (!request.trim()) throw failure("idempotency_key_required", "This action needs an Idempotency-Key.", 400)
        return current._read!(identity, "send", { request, execution_generation: generation, text, images, ...(declaredCommands(current,identity.machine)?.includes("codegraph-guidance") && typeof body.conversation==="string"?{conversation:body.conversation}:{}) }, "action:" + request)
      }
      case "answer": {
        const body = await bodyOf(init)
        const expect = typeof body.expect === "string" ? body.expect : ""
        const typed = typeof body.typed === "string" ? body.typed : undefined
        const { identity, generation, client: current } = await this.mutationTarget(client, route.session, route.word, isUnopenedRead(init), unopenedMachine(init))
        return this.press(current, identity, String(body.key ?? ""), expect, headerOf(init, "idempotency-key"), generation, typed)
      }
      case "end": {
        const unopened = isUnopenedRead(init)
        // Closing the detail can change the selected destination in the same press.
        const pinned = unopened ? undefined : this.fleetTarget(route.session)
        const body = await bodyOf(init)
        const { identity, generation, client: current } = await this.mutationTarget(client, route.session, route.word, unopened, unopenedMachine(init), pinned)
        let version = typeof body.expected_closeability_version === "string" ? body.expected_closeability_version : ""
        if (!version) {
          const row = await this.row(current, route.session)
          const closeability = row?.closeability as { version?: unknown } | undefined
          if (typeof closeability?.version === "string") version = closeability.version
        }
        const request = headerOf(init, "idempotency-key")
        if (!request.trim()) throw failure("idempotency_key_required", "This action needs an Idempotency-Key.", 400)
        const answer = await current._read!(identity, "end", {
          request, execution_generation: generation, accept_loss: body.force === true, expected_closeability_version: version,
        }, "action:" + request)
        this.host.closed(route.session, generation)
        return answer
      }
      case "archive": {
        // The close's own decision key is the command's request, as `end`
        // carries it, so a retried envelope is answered with the first answer
        // and closes nothing twice. The route refuses an archive without one,
        // and so does this seam, before anything is sealed.
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("bad_request", `${route.word} needs an Idempotency-Key`, 400)
        if (typeof client._read !== "function") throw failure("cloud_not_carried", route.word, 501)
        const body = await bodyOf(init)
        const { identity, generation, client: current } = await this.mutationTarget(client, route.session, route.word)
        const row = await this.row(current, route.session)
        const closeability = row?.closeability as { version?: unknown } | undefined
        const version = typeof body.expected_closeability_version === "string" && body.expected_closeability_version
          ? body.expected_closeability_version : typeof closeability?.version === "string" ? closeability.version : ""
        const answer = await current._read!(identity, route.word, {
          request, execution_generation: generation, force: body.force === true, expected_closeability_version: version,
        }, "action:" + request)
        this.host.closed(route.session, generation)
        return answer
      }
      case "focus":
        if (this.host.exactTarget?.()) {
          const { identity, generation, client: current } = await this.mutationTarget(client, route.session, route.word)
          const request = headerOf(init, "idempotency-key") || this.requestID()
          return current._read!(identity, "focus", {
            request, execution_generation: generation,
          }, "action:" + request)
        }
        return client.focus(await this.identity(client, route.session))
      case "smart-title":
      case "interrupt": {
        const request = headerOf(init, "idempotency-key")
        if (!request) {
          throw failure("bad_request", `${route.word} needs an Idempotency-Key`, 400)
        }
        if (typeof client._read !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        const named = route.op === "smart-title" && isUnopenedRead(init)
        const expected = named ? (await bodyOf(init)).execution_generation : undefined
        if (expected !== undefined && (typeof expected !== "string" || !/^[0-9a-f]{32}$/.test(expected))) {
          throw failure("bad_request", "The named Session execution generation is invalid.", 400)
        }
        const target = route.op === "interrupt" || named || this.host.exactTarget?.()
          ? await this.mutationTarget(client, route.session, route.word, named, named ? unopenedMachine(init) : null) : null
        if (expected !== undefined && expected !== target?.generation) {
          throw failure("execution_generation_changed", "The named Session has a different execution from the one selected.", 409)
        }
        return (target?.client ?? client)._read!(
          target?.identity ?? await this.identity(client, route.session),
          route.word,
          { request, ...(target ? { execution_generation: target.generation } : {}) },
          "action:" + request,
        )
      }
      case "codegraph-guidance": {
        const body=await bodyOf(init)
        const request=headerOf(init,"idempotency-key")
        if(!request)throw failure("idempotency_key_required","This action needs an Idempotency-Key.",400)
        const target=await this.mutationTarget(client,route.session,route.word)
        return target.client._read!(target.identity,route.word,{...body,request,execution_generation:target.generation},"action:"+request)
      }
      case "title": {
        const body = await bodyOf(init)
        if (typeof body?.title !== "string" || Object.keys(body).length !== 1) {
          throw failure("bad_request", "A title write needs one title string.", 400)
        }
        if (typeof client._read !== "function") throw failure("cloud_not_carried", route.word, 501)
        const request = headerOf(init, "idempotency-key") || this.requestID()
        const target = this.host.exactTarget?.()
          ? await this.mutationTarget(client, route.session, route.word) : null
        return (target?.client ?? client)._read!(
          target?.identity ?? await this.identity(client, route.session), route.word,
          { request, text: body.title, ...(target ? { execution_generation: target.generation } : {}) },
          "action:" + request,
        )
      }
      case "session-receipt": {
        const action = url.searchParams.get("action") ?? ""
        const generation = url.searchParams.get("execution_generation") ?? ""
        if (!new Set(["send", "answer", "key", "interrupt", "end", "archive-session", "native-terminal-input"]).has(action) || !/^[0-9a-f]{32}$/.test(generation)) {
          throw failure("bad_request", "A receipt lookup needs its action and execution generation.", 400)
        }
        await this.host.settledWords?.("session-receipt", this.host.machine)
        const current = await this.host.connectedFor(init?.signal, route.word)
        if (!current || machineCommands(current, this.host.machine).incomplete) {
          throw failure("cloud_reconnecting", "The machine's complete command list has not arrived yet.", 503)
        }
        if (!machineCommands(current, this.host.machine).commands?.includes("session-receipt") || typeof current._read !== "function") {
          throw failure("cloud_machine_unsupported", "This machine cannot look up session receipts.", 501)
        }
        const query = this.requestID()
        return current._read({ machine: this.host.machine, session: route.session }, "session-receipt",
          { request: query, target_request: route.request, execution_generation: generation, action }, "read:" + query)
      }
      case "info": {
        // The two halves are two reads on the wire, answered on two channels
        // (`info.full`, `info.summary`), because a full answer settled by a
        // summary would be held as complete while missing what the summary
        // leaves out (`cloudops` `info`). Preserve the requested representation
        // even when the verified status arrives before its rich Session row.
        const exact = await this.panelTarget(route.session, init?.signal)
        if (url.searchParams.get("parts") === "remote-permission") {
          const fields = { parts: "remote-permission" }
          if (exact) return this.contentRead(client, exact, "info", fields, init?.signal)
          if (!client._read) throw failure("cloud_not_carried", "Pinned Session info is unavailable.", 501)
          return client._read(await this.identity(client, route.session), "info", fields, "info.remote-permission",
            undefined, { signal: init?.signal ?? undefined })
        }
        if (exact) {
          const read = url.searchParams.get("parts") === "summary" ? client.infoSummaryForGeneration : client.infoForGeneration
          if (!read) throw failure("cloud_not_carried", "Pinned Session info is unavailable.", 501)
          return read.call(client, exact, init?.signal ?? undefined)
        }
        const identity = await this.identity(client, route.session)
        return url.searchParams.get("parts") === "summary" ? client.infoSummary(identity) : client.info(identity)
      }
      case "skills": {
        const exact = await this.panelTarget(route.session, init?.signal)
        if (exact) {
          if (!client.skillsForGeneration) throw failure("cloud_not_carried", "Pinned Session skills are unavailable.", 501)
          return client.skillsForGeneration(exact, init?.signal ?? undefined)
        }
        if (!client.skills) throw failure("cloud_not_carried", "This Cloud client cannot read Session skills.", 501)
        return client.skills(await this.identity(client, route.session))
      }
      case "outputs":
      case "output-file": {
        const fields: Record<string, unknown> = route.op === "outputs" ? {} : {
          id: route.id, request: this.requestID(), offset: url.searchParams.get("offset") ?? "",
          revision: url.searchParams.get("revision") ?? "", size: url.searchParams.get("size") ?? "",
        }
        if (route.op === "output-file" && (!/^(0|[1-9][0-9]*)$/.test(String(fields.offset)) || !["", "thumb"].includes(String(fields.size))))
          throw failure("malformed_read", "An output read needs an exact offset and size.", 400)
        if (this.fleetTarget(route.session)) return this.pinnedRead(client, route.session, route.word, fields, init?.signal)
        const target = await this.contentTarget(route.session, init?.signal, true)
        if (!target) throw failure("execution_target_required", "An output read needs an exact Session execution.", 409)
        return this.contentRead(client, target, route.word, fields, init?.signal)
      }
      case "git": {
        const target = await this.panelTarget(route.session, init?.signal)
        if (target) return this.contentRead(client, target, "git", {}, init?.signal)
        // A read, so nothing is marked written and `sessionOf` leaves it out:
        // asking what a repository has changed changes nothing. The machine's own
        // refusal crosses as its code — `not_a_repo` is the one the panel
        // branches on — because `git-bridge.ts` reads the code and not the
        // sentence (`session/GitPanel.tsx`).
        return client.git(await this.identity(client, route.session))
      }
      case "screen":
        return this.readScreen(client, route.session, url, init)
      case "git-diff": {
        const path = url.searchParams.get("path") ?? ""
        if (!path || typeof client._read !== "function") {
          throw failure("malformed_read", "a Git diff is read with its changed path", 400)
        }
        const request = this.requestID()
        const target = await this.panelTarget(route.session, init?.signal)
        if (target) return this.contentRead(client, target, "git-diff", { request, path }, init?.signal)
        return client._read(
          await this.identity(client, route.session),
          "git-diff",
          { request, path },
          "read:" + request,
        )
      }
      case "places":
        // `?machine=` is the schedule form's: a schedule is made on the
        // machine chosen in its 「機器」 field, and the Projects offered are
        // that machine's (docs/schedules.md). Every other reader asks this
        // page's machine, as before.
        return client.places(this.namedMachine(url))
      case "past":
        return client.pastSessions(route.place, route.assistant, url.searchParams.get("cursor") || undefined)
      case "start":
        if (route.place === "@machine") {
          if (route.model || route.persona || typeof client._machineRequest !== "function") {
            throw failure("cloud_not_carried", "machine Session start", 501)
          }
          const request = headerOf(init, "idempotency-key")
          const body = { place: "@machine", assistant: route.assistant, model: "" }
          if (request && typeof client._machineRequestAs === "function") {
            return client._machineRequestAs(request, this.host.machine, "start", body, "action")
          }
          return client._machineRequest(this.host.machine, "start", body, "action")
        }
        if (route.persona) {
          return this.asPersona(client, "start", route.place, {
            assistant: route.assistant, model: route.model,
          }, route.persona, headerOf(init, "idempotency-key"))
        }
        return client.startPlace(route.place, route.assistant, route.model)
      case "resume": {
        // The sheet mints one key per press; carried as the command's request
        // id, a retry of that press is the same request (`resumePlace`).
        const key = headerOf(init, "idempotency-key")
        if (route.persona) {
          return this.asPersona(client, "resume", route.place, {
            past: route.past, assistant: route.assistant,
          }, route.persona, key)
        }
        return client.resumePlace(route.place, route.past, route.assistant, key || undefined)
      }
      case "voice-preview": {
        const body = await bodyOf(init)
        const host = client.voiceHostFor ? await client.voiceHostFor(this.host.machine) : await client.voiceHost?.()
        const target = host?.machine ?? this.host.machine
        const signal = init?.signal
        if (machineCommands(client, target).incomplete) {
          await this.host.settledWords?.(route.word, target, signal)
          const current = await this.host.connectedFor(signal, route.word)
          if (!current || machineCommands(current, target).incomplete) {
            throw failure("cloud_reconnecting", "Waiting for the voice host's command list.", 503)
          }
          client = current
        }
        signal?.throwIfAborted()
        const commands = declaredCommands(client, target)
        if (commands && !commands.includes(route.word)) throw failure("cloud_not_carried", route.word, 501)
        return this.machineWorkV2(client, route.word, { audio: body.audio, rate: body.rate },
          headerOf(init, "idempotency-key"), target, signal ?? undefined)
      }
      case "voice": {
        const body = await bodyOf(init)
        return this.dictate(client, String(body.audio ?? ""), Number(body.rate))
      }
      case "voice-source": {
        if (typeof client.voiceHost !== "function") {
          throw failure("cloud_not_carried", "voice source", 501)
        }
        const host = typeof client.voiceHostFor === "function"
          ? await client.voiceHostFor(this.host.machine)
          : await client.voiceHost()
        const descriptor = client.machineDescriptor?.(host.machine)?.machine
        return {
          machine: host.machine,
          name: typeof descriptor?.name === "string" ? descriptor.name : "",
          platform: typeof descriptor?.platform === "string" ? descriptor.platform : "",
        }
      }
      case "intents": {
        const body = await bodyOf(init)
        if (typeof client.voiceHost !== "function" || typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "intents", 501)
        }
        const host = typeof client.voiceHostFor === "function"
          ? await client.voiceHostFor(this.host.machine)
          : await client.voiceHost()
        const answer = await client._machineRequest(host.machine, "intents", { text: String(body.text ?? "") }, "action", INTENT_TIMEOUT_MS)
        if (!answer || typeof answer !== "object") return answer
        const draft = (answer as { draft?: unknown }).draft
        if (!draft || typeof draft !== "object") return answer
        const place = (draft as { place_id?: unknown }).place_id
        if (typeof place !== "string" || !place) return answer
        return { ...answer, draft: { ...draft, place_id: cloudProjectID(host.machine, place) } }
      }
      case "image": {
        const session = url.searchParams.get("session") ?? ""
        const exact = this.fleetTarget(session)
        if (exact) {
          if (!client.imageForGeneration) throw failure("cloud_not_carried", "Pinned Session images are unavailable.", 501)
          const answer = await client.imageForGeneration(exact, route.artifact, init?.signal ?? undefined,
            url.searchParams.get("size") === "thumb" ? "thumb" : undefined) as
            { id?: unknown; media_type?: unknown; byte_count?: unknown; data?: unknown } | null
          if (answer?.id !== route.artifact || typeof answer.media_type !== "string" ||
            typeof answer.data !== "string" || !Number.isSafeInteger(answer.byte_count) ||
            !["image/png", "image/jpeg"].includes(answer.media_type)) {
            throw failure("malformed_reply", "The Session image reply was malformed.", 502)
          }
          const bytes = Uint8Array.from(atob(answer.data), (character) => character.charCodeAt(0))
          if (bytes.length !== answer.byte_count) throw failure("malformed_reply", "The Session image bytes were incomplete.", 502)
          return { media_type: answer.media_type, bytes }
        }
        if (!session || typeof client.image !== "function") {
          throw failure("malformed_read", "a picture is read with the session it belongs to", 400)
        }
        return client.image(await this.identity(client, session), route.artifact,
          url.searchParams.get("size") === "thumb" ? "thumb" : undefined)
      }
      case "video": {
        if (typeof client._read !== "function") throw failure("cloud_not_carried", route.word, 501)
        const allowed = ["machine", "offset", "revision"]
        if (allowed.some((key) => url.searchParams.getAll(key).length !== 1) ||
            Array.from(url.searchParams.keys()).some((key) => !allowed.includes(key)) ||
            url.searchParams.get("machine") !== this.host.machine) {
          throw failure("malformed_read", "The video read needs its exact machine, offset and revision.", 400)
        }
        const offset = Number(url.searchParams.get("offset"))
        const revision = url.searchParams.get("revision")!
        if (!/^(0|[1-9][0-9]*)$/.test(url.searchParams.get("offset")!) ||
            !Number.isSafeInteger(offset) || offset < 0 || offset >= VIDEO_MAX_BYTES || offset % VIDEO_CHUNK_BYTES !== 0 ||
            revision.length > 128 || (offset > 0 && !revision)) {
          throw failure("video_range_invalid", "The video chunk is outside the allowed range.", 400)
        }
        const fields = { request: this.requestID(), scope: route.scope, task: route.task, path: route.path, offset, revision }
        const target = await this.contentTarget(route.session, init?.signal)
        const answer = target
          ? await this.contentRead(client, target, "video", fields, init?.signal)
          : await client._read!({ machine: this.host.machine, session: route.session }, "video", fields,
              "read:" + fields.request, undefined, { signal: init?.signal ?? undefined })
        try { videoChunkAnswer({ machine: this.host.machine, session: route.session, scope: route.scope,
          ...(route.scope === "task" ? { task: route.task } : {}), path: route.path }, offset, revision, answer) }
        catch { throw failure("video_answer_invalid", "The video chunk did not match the requested file.", 502) }
        return answer
      }
      case "documents":
      case "document": {
        const named = url.searchParams.getAll("machine")
        if (named.length !== 1 || named[0] !== this.host.machine || Array.from(url.searchParams.keys()).some((key) => key !== "machine")) {
          throw failure("document_machine_mismatch", "The document link does not name this machine.", 400)
        }
        if (route.op === "documents") {
          const target = await this.contentTarget(route.session, init?.signal)
          if (target) return this.contentRead(client, target, "documents", {}, init?.signal)
          // The listing keeps its legacy `documents` answer name on the
          // Session channel; it has no request-id answer on the machine one.
          if (typeof client._read !== "function") throw failure("cloud_not_carried", route.word, 501)
          return client._read({ machine: this.host.machine, session: route.session }, "documents", {}, "documents")
        }
        // The machine answers `document` on the named Session's reply channel.
        // A machine-scoped waiter would listen on __clawdline_machine__ and time out.
        if (typeof client._read !== "function") throw failure("cloud_not_carried", route.word, 501)
        const request = this.requestID()
        const fields = { request, scope: route.scope, task: route.task, path: route.path }
        const target = await this.contentTarget(route.session, init?.signal)
        const answer = await (target
          ? this.contentRead(client, target, "document", fields, init?.signal)
          : client._read({ machine: this.host.machine, session: route.session }, "document",
            fields, "read:" + request)) as { media_type?: unknown; byte_count?: unknown; data?: unknown }
        if ((answer.media_type !== "text/markdown; charset=utf-8" && answer.media_type !== "text/plain; charset=utf-8" && answer.media_type !== "text/html; charset=utf-8") ||
          typeof answer.data !== "string" || !Number.isSafeInteger(answer.byte_count) || Number(answer.byte_count) < 0) {
          throw failure("malformed_answer", "The document answer is invalid.", 502)
        }
        let bytes: Uint8Array
        try { bytes = Uint8Array.from(atob(answer.data), (c) => c.charCodeAt(0)) }
        catch { throw failure("malformed_answer", "The document bytes are invalid.", 502) }
        if (bytes.length !== answer.byte_count) throw failure("malformed_answer", "The document byte count does not match.", 502)
        return { media_type: answer.media_type, bytes }
      }
      case "usage": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        // The local route reads no query, and neither does the word: a field
        // added here would be dropped on the machine and answered as if it
        // had not been asked, so it is refused by its own name instead.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
        }
        return client._machineRequest(this.host.machine, route.word, { id: route.id }, "read")
      }
      case "chrome-tab-status":
      case "chrome-setup": {
        const fields: Record<string, unknown> = {}
        const allowed = route.op === "chrome-tab-status" ? "conversation" : "browser_mode"
        for (const [key, value] of url.searchParams) {
          if (key !== allowed || key in fields || !value) throw failure("invalid_query", "Name one Session or Chrome profile for this reading.", 400)
          fields[key] = value
        }
        if (allowed === "browser_mode" && fields.browser_mode !== undefined && fields.browser_mode !== "isolated" && fields.browser_mode !== "user_chrome") throw failure("invalid_query", "Choose isolated or user_chrome for setup.", 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, fields, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "chrome-tab-activity": {
        const conversation = url.searchParams.get("conversation") ?? ""
        for (const [key] of url.searchParams) if (key !== "conversation") throw failure("invalid_query", "Recent actions take one conversation.", 400)
        if (!conversation) throw failure("invalid_query", "Name the Session's conversation.", 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, { conversation }, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "chrome-tab-screenshot": {
        const fields: Record<string, unknown> = {}
        for (const [key, value] of url.searchParams) {
          if (key in fields || (key !== "tab" && key !== "quality" && key !== "browser_mode")) throw failure("invalid_query", "A tab picture takes one tab and one quality.", 400)
          fields[key] = value
        }
        if (typeof fields.tab !== "string" || !/^\d{1,10}$/.test(fields.tab)) throw failure("invalid_query", "Name the tab to look at.", 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, fields, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "chrome-settings": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, {}, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "chrome-audit": {
        // The word always names a page size; the Session, the site and the
        // first second are each optional, and an empty one is left out.
        const fields: Record<string, unknown> = { limit: 200 }
        const seen = new Set<string>()
        for (const [key, value] of url.searchParams) {
          if (seen.has(key) || !["conversation", "site", "since", "limit"].includes(key)) {
            throw failure("invalid_query", "The browser audit takes a Session, a site, a time and a page size.", 400)
          }
          seen.add(key)
          if (key === "limit" || key === "since") {
            if (!/^\d{1,12}$/.test(value)) throw failure("invalid_query", `${key} is a whole number.`, 400)
            fields[key] = Number(value)
          } else if (value !== "") {
            fields[key] = value
          }
        }
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, fields, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "doctor":
      case "provider-quotas":
      case "provider-quotas-refresh":
      case "capacity":
      case "default-models":
      case "voice-settings":
      case "copilot-settings":
      case "notification-rules":
      case "work-gate-settings":
      case "integration-settings":
      case "issue-tracker-read":
      case "workflow-settings":
      case "notification-settings":
      case "machine-read":
      case "update":
      case "update-fresh": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        // The route reads no query and neither does the word: a field added
        // here would be dropped on the machine, so it is refused by name.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
        }
        // The call reads the settings of the machine that holds it, not the page's.
        const target = route.op === "copilot-settings" && isVoiceCall(init) ? this.callMachine(client) : this.host.machine
        return client._machineRequest(target, route.word, {}, "read")
      }
      case "restorable": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
        }
        return client._machineRequest(this.host.machine, route.word, {}, "read")
      }
      case "archived": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
        }
        return client._machineRequest(this.host.machine, route.word, {}, "read")
      }
      case "forget-archived": {
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("bad_request", `${route.word} needs an Idempotency-Key`, 400)
        if (typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        const sent = await bodyOf(init)
        return client._machineRequestAs(request, this.host.machine, route.word,
          { conversation: sent.conversation }, "action")
      }
      case "restore-archived": {
        // One resume per conversation, as `restore` below: the press's key is
        // the command's request.
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("bad_request", `${route.word} needs an Idempotency-Key`, 400)
        if (typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        const sent = await bodyOf(init)
        const conversations = Array.isArray(sent.conversations) ? sent.conversations : []
        return client._machineRequestAs(request, this.host.machine, route.word, { conversations }, "action")
      }
      case "restore": {
        // A restore is one resume per conversation, so the sheet's one key per
        // press is the command's request, as `resume` carries it: a retried
        // envelope is answered with the first answer and opens nothing twice.
        // The route refuses a press without one, and so does this seam,
        // before anything is sealed.
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("bad_request", `${route.word} needs an Idempotency-Key`, 400)
        if (typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        const sent = await bodyOf(init)
        // A dismissal that names no list dismisses every row on offer; an
        // empty list names none. The word keeps that difference by leaving
        // `conversations` out rather than sending it empty.
        const body: Record<string, unknown> = {}
        if (Array.isArray(sent.conversations)) body.conversations = sent.conversations
        return client._machineRequestAs(request, this.host.machine, route.word, body, "action")
      }
      case "usage-compare": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        // `since` is the route's one query field and the word's one field;
        // anything else would be dropped on the machine, so it is refused by
        // its own name here. The machine checks since's spelling.
        const body: { since?: string } = {}
        for (const [key, value] of url.searchParams) {
          if (key !== "since" || "since" in body) {
            throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
          }
          body.since = value
        }
        return client._machineRequest(this.host.machine, route.word, body, "read")
      }
      case "api-performance":
      case "refusal-stats": {
        const parsed = machineHistoryCloudFields(route.op, url.searchParams)
        if ("error" in parsed) throw failure("invalid_query", parsed.error, 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, parsed.fields, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "usage-overview": {
        const body = usageOverviewQuery(url.searchParams)
        if (!body) throw failure("invalid_query", "Usage overview accepts days=7 or days=28 and one project.", 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, body, "read", undefined, { signal: init?.signal ?? undefined })
      }
      case "usage-work-samples": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        // `since` and `until` are the route's two query fields and the
        // word's two fields; anything else, or either twice, is refused by
        // its own name here. The machine checks their spelling.
        const body: { since?: string; until?: string } = {}
        for (const [key, value] of url.searchParams) {
          if ((key !== "since" && key !== "until") || key in body) {
            throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: read it on the machine.`, 501)
          }
          body[key] = value
        }
        return client._machineRequest(this.host.machine, route.word, body, "read")
      }
      case "work-v2-image": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", route.word, 501)
        }
        // A card asks for the downscaled copy (`?size=thumb`) and only the
        // full-size viewer asks for the original. Over Cloud every answer
        // shares one reply channel on the machine, and a Board of full PNGs
        // filled it: the size is carried so the machine sends the small one.
        // The word's body is a fixed key set, so any other field, or a size
        // this wire has no name for, is refused by its own name rather than
        // dropped — dropped, the machine would answer the full picture to a
        // page that asked for a thumbnail (`relay-reader.ts` `only`).
        const body: { id: string; size?: "thumb" } = { id: route.artifact }
        for (const [key, value] of url.searchParams) {
          if (key !== "size" || value !== "thumb") {
            throw failure("cloud_not_carried", `${url.pathname}?${key}=${key === "size" ? value : ""} is not carried over Clawdline Cloud: read it on the machine.`, 501)
          }
          body.size = "thumb"
        }
        const answer = await client._machineRequest(this.host.machine, route.word, body, "read") as {
          media_type?: unknown; data?: unknown
        }
        if (typeof answer.media_type !== "string" || typeof answer.data !== "string") {
          throw failure("malformed_answer", "the reference image answer had no bytes", 502)
        }
        const raw = atob(answer.data)
        return { media_type: answer.media_type, bytes: Uint8Array.from(raw, (c) => c.charCodeAt(0)) }
      }
      case "push-subscribe": {
        // The browser's own subscription object, whole. `push/api.ts` posts
        // exactly what `PushSubscription.toJSON()` gave it — its endpoint and
        // its keys — and anything reshaped here would be a chance to get a
        // credential wrong on the way past.
        const subscription = await bodyOf(init)
        if (typeof client.pushSubscribe !== "function") {
          throw failure("cloud_not_carried", "push-subscribe", 501)
        }
        return client.pushSubscribe(subscription)
      }
      case "push-unsubscribe": {
        const body = await bodyOf(init)
        if (typeof client.pushUnsubscribe !== "function") {
          throw failure("cloud_not_carried", "push-unsubscribe", 501)
        }
        return client.pushUnsubscribe(String(body.id ?? ""))
      }
      case "push-test": {
        // The session the notification should tap back to, when the page has
        // one open. Nothing to tap back to is an empty target, not a missing
        // one: the machine's word carries the key either way.
        const body = await bodyOf(init)
        if (typeof client.pushTest !== "function") {
          throw failure("cloud_not_carried", "push-test", 501)
        }
        return client.pushTest(typeof body.session_id === "string" ? body.session_id : "")
      }
      case "schedule-create": {
        // The form's own body, whole: `input/schedule.js` gives both
        // transports the flat request the local route reads (`at`, `days`,
        // `place_id`, …) and the machine is what turns it into a stored record.
        // The copied client reads `place_id` out of it to find which machine the
        // Project is on, so nothing may be reshaped on the way past.
        const schedule = await bodyOf(init)
        if (typeof client.createSchedule !== "function") {
          throw failure("cloud_not_carried", "schedule-create", 501)
        }
        return client.createSchedule(schedule)
      }
      case "schedule-update": {
        const schedule = await bodyOf(init)
        if (typeof client._scheduleBody !== "function" || typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "schedule-update", 501)
        }
        // The row's machine, which the list named (`?machine=`); this page's
        // own machine when nothing was named, as before.
        const machine = this.namedMachine(url)
        const routed = client._scheduleBody(schedule)
        // A save stays a save. Moving a schedule to another machine is not a
        // save with another machine's Project in it — that would be one
        // machine storing a Project it does not have — but three writes the
        // page makes in order: disable here, create there, delete here
        // (`cloud/schedule-move.ts`). So a save naming another machine's
        // Project is still refused.
        if (routed.machine !== machine) {
          throw failure("cloud_schedule_machine_mismatch", "a schedule cannot be moved to a Project on another machine", 409)
        }
        return client._machineRequest(machine, "schedule-update",
          { id: route.schedule, schedule: routed.schedule }, "action")
      }
      case "schedule-delete": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "schedule-delete", 501)
        }
        return client._machineRequest(this.namedMachine(url), "schedule-delete", { id: route.schedule }, "action")
      }
      case "schedule-run": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "schedule-run", 501)
        }
        const body = await bodyOf(init)
        const request = body.force === true ? { id: route.schedule, force: true } : { id: route.schedule }
        return client._machineRequest(this.namedMachine(url), "schedule-run", request, "action")
      }
      case "snippet-create": {
        // The sheet's own body, whole: `view/snippets-data.js`'s
        // `snippetCreateBody` gives both transports the same flat request the
        // local route reads (`title`, `body`, `scope`, `project`), and the machine
        // is what decides whether it is a snippet and where it lands.
        const snippet = await bodyOf(init)
        if (url.searchParams.has("machine")) {
          if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", "snippet-create", 501)
          return client._machineRequest(this.namedMachine(url), "snippet-create", { snippet }, "action")
        }
        if (typeof client.createSnippet !== "function") {
          throw failure("cloud_not_carried", "snippet-create", 501)
        }
        return client.createSnippet(snippet, this.snippetIdentity(url))
      }
      case "snippet-update": {
        const snippet = await bodyOf(init)
        if (url.searchParams.has("machine")) {
          if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", "snippet-update", 501)
          return client._machineRequest(this.namedMachine(url), "snippet-update", { id: route.snippet, snippet }, "action")
        }
        if (typeof client.updateSnippet !== "function") {
          throw failure("cloud_not_carried", "snippet-update", 501)
        }
        return client.updateSnippet(route.snippet, snippet, this.snippetIdentity(url))
      }
      case "snippet-delete": {
        if (url.searchParams.has("machine")) {
          if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", "snippet-delete", 501)
          return client._machineRequest(this.namedMachine(url), "snippet-delete", { id: route.snippet }, "action")
        }
        if (typeof client.deleteSnippet !== "function") {
          throw failure("cloud_not_carried", "snippet-delete", 501)
        }
        return client.deleteSnippet(route.snippet, this.snippetIdentity(url))
      }
      case "snippet-order": {
        // Taken apart here and put together again by the copied client, which
        // is the producer for this word: it spells the sub-document
        // `ordering`, and the local route reads the same three fields under no
        // name at all. Neither spelling is derived from the other, so the one
        // that crosses the relay is the one the machine's word carries.
        const body = await bodyOf(init)
        if (typeof client.orderSnippets !== "function") {
          throw failure("cloud_not_carried", "snippet-order", 501)
        }
        const order = Array.isArray(body.order) ? body.order.filter((id): id is string => typeof id === "string") : []
        return client.orderSnippets(
          typeof body.scope === "string" ? body.scope : "",
          typeof body.project === "string" ? body.project : "",
          order,
          this.snippetIdentity(url),
        )
      }
      case "worktree-refresh": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "project-worktree-lifecycle-refresh", 501)
        }
        return client._machineRequest(
          this.host.machine,
          "project-worktree-lifecycle-refresh",
          { project: route.project },
          "action",
        )
      }
      case "worktree-remove": {
        if (typeof client._machineRequest !== "function") {
          throw failure("cloud_not_carried", "project-worktree-remove", 501)
        }
        return client._machineRequest(this.host.machine, "project-worktree-remove",
          { project: route.project, worktree: route.worktree }, "action")
      }
      case "default-models-update":
      case "copilot-settings-update":
      case "voice-settings-update": {
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: change it on the machine.`, 501)
        }
        // The call's own speed or answer-length change is saved where the call is.
        const target = route.op === "copilot-settings-update" && isVoiceCall(init) ? this.callMachine(client) : this.host.machine
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, headerOf(init, "idempotency-key"), target)
      }
      case "notification-rules-update": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "voice-live-transcription": {
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        return this.machineWorkV2(client, route.word, {}, headerOf(init, "idempotency-key"))
      }
      case "copilot-session":
      case "copilot-briefing": {
        // A machine command with no body: the call start's client secret, or
        // the briefing the machine prepares from its own Sessions.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        if (route.op === "copilot-briefing") {
          // The briefing is prepared by the machine that opened the call.
          return this.machineWorkV2(client, route.word, {}, headerOf(init, "idempotency-key"), this.callMachine(client))
        }
        return this.copilotSession(client, headerOf(init, "idempotency-key"))
      }
      case "copilot-live": {
        // A GPT-Live call start: the browser's offer and the live model's
        // instructions, posted to OpenAI by a machine with a key.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        const sent = await bodyOf(init)
        return this.copilotSession(client, headerOf(init, "idempotency-key"), "copilot-live", { live: { sdp: String(sent.sdp ?? ""), instructions: String(sent.instructions ?? ""), ...(typeof sent.call === "string" ? {call:sent.call} : {}) } })
      }
      case "copilot-decide": {
        // The person's transcribed sentence, judged by the machine that gave
        // the call its pass against that machine's own Sessions.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        const sent = await bodyOf(init)
        const sessions = Array.isArray(sent.sessions) ? sent.sessions : []
        return this.machineWorkV2(client, route.word, { decision: { said: String(sent.said ?? ""), ...(sessions.length ? { sessions } : {}) } }, headerOf(init, "idempotency-key"), this.callMachine(client))
      }
      case "copilot-question": {
        if (url.search) throw failure("invalid_query", "Question analysis has no query parameters.", 400)
        const sent = await bodyOf(init)
        const question = Object.fromEntries(['session','conversation','question','replies','context','language'].filter(key => Object.hasOwn(sent,key)).map(key => [key,sent[key]]))
        if (typeof sent.allow_source_fallback === 'boolean') question.allow_source_fallback = sent.allow_source_fallback
        return this.machineWorkV2(client, route.word, { question }, headerOf(init,"idempotency-key"), unopenedMachine(init) ?? this.host.machine)
      }
      case "copilot-recap": {
        // A Session's spoken recap is written by the machine that holds the
        // Session: its record and Board steps are there, not on the call's.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        const sent = await bodyOf(init)
        const recap = {
          session: String(sent.session ?? ""),
          ...(typeof sent.conversation === "string" && sent.conversation ? { conversation: sent.conversation } : {}),
          ...(sent.fork === true ? { fork: true } : {}),
          ...(typeof sent.language === "string" && sent.language ? { language: sent.language } : {}),
        }
        return this.machineWorkV2(client, route.word, { recap }, headerOf(init, "idempotency-key"), unopenedMachine(init) ?? this.host.machine)
      }
      case "copilot-work": {
        if (url.search) throw failure("invalid_query", "Voice work has no query parameters.", 400)
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.callMachine(client), route.word, {}, "read", undefined, {signal:init?.signal ?? undefined})
      }
      case "copilot-work-update": {
        if (url.search) throw failure("invalid_query", "Voice work has no query parameters.", 400)
        return this.machineWorkV2(client, route.word, {work:await bodyOf(init)}, headerOf(init,"idempotency-key"), this.callMachine(client))
      }
      case "copilot-journal": {
        // A call's lines for the journal of the machine that gave it its pass.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        }
        const sent = await bodyOf(init)
        return this.machineWorkV2(client, route.word, { journal: { call: String(sent.call ?? ""), entries: Array.isArray(sent.entries) ? sent.entries : [] } }, headerOf(init, "idempotency-key"), unopenedMachine(init) ?? this.callMachine(client))
      }
      case "update-apply": {
        // The press installs the newest release of the machine's channel and
        // nothing else crosses: a version or `force` is the machine's own CLI.
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: update on the machine.`, 501)
        }
        const sent = await bodyOf(init)
        if (Object.keys(sent).length > 0) {
          throw failure("cloud_not_carried", "Choosing a release is not carried over Clawdline Cloud: run clawdline update on the machine.", 501)
        }
        return this.machineWorkV2(client, route.word, {}, headerOf(init, "idempotency-key"))
      }
      case "chrome-tab-input":
      case "chrome-tab-control":
      case "chrome-tab-mute":
      case "chrome-tab-open":
      case "chrome-remind":
    case "chrome-stop": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        return this.machineWorkV2(client, route.word, await bodyOf(init), headerOf(init, "idempotency-key"))
      }
      case "chrome-settings-update": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: change it on the machine.`, 501)
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "chrome-prepare": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        if (Object.keys(await bodyOf(init)).length > 0) throw failure("cloud_not_carried", "Extension preparation does not accept a folder or other options over Clawdline Cloud.", 501)
        return this.machineWorkV2(client, route.word, {}, headerOf(init, "idempotency-key"))
      }
      case "chrome-launch": {
        // A machine command with no body: start Clawdline's own Chromium.
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        return this.machineWorkV2(client, route.word, {}, headerOf(init, "idempotency-key"))
      }
      case "work-gate-settings-update":
      case "integration-settings-update":
      case "workflow-settings-update": {
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: change it on the machine.`, 501)
        }
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "issue-tracker-write": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        const fields = route.word === "jira-connect" ? { connection: await bodyOf(init) } : {}
        return this.machineWorkV2(client, route.word, fields, headerOf(init, "idempotency-key"))
      }
      case "issue-sync-retry": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        return this.machineWorkV2(client, route.word, { id: route.id }, headerOf(init, "idempotency-key"))
      }
      case "notification-settings-update": {
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: change it on the machine.`, 501)
        }
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "tool-library-write":
      case "squad-write": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "This operation needs an Idempotency-Key.", 400)
        return this.machineWorkV2(client, route.word, { changes: await bodyOf(init) }, request)
      }
      case "squad-package": {
        for (const [key] of url.searchParams) throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud.`, 501)
        const body = await bodyOf(init)
        const wrapped = { package: body }
        if (route.word === "squad.packages.adopt") {
          const request = headerOf(init, "idempotency-key")
          if (!request) throw failure("idempotency_key_required", "Package adoption needs an Idempotency-Key.", 400)
          return this.machineWorkV2(client, route.word, wrapped, request)
        }
        if (route.word === "squad.packages.export" && Array.isArray(body.private_scopes) && body.private_scopes.length > 0) {
          if (body.confirm_private !== true) throw failure("private_confirmation_required", "Private export needs explicit confirmation.", 400)
          const request = headerOf(init, "idempotency-key")
          if (!request) throw failure("idempotency_key_required", "Private export needs an Idempotency-Key.", 400)
          return this.machineWorkV2(client, "squad.packages.export.private", wrapped, request)
        }
        if (typeof client._machineRequest !== "function") throw failure("cloud_not_carried", route.word, 501)
        return client._machineRequest(this.host.machine, route.word, wrapped, "read")
      }
      case "board-command": {
        for (const [key] of url.searchParams) {
          throw failure("cloud_not_carried", `${url.pathname}?${key}= is not carried over Clawdline Cloud: change it on the machine.`, 501)
        }
        const command = await bodyOf(init)
        const request = typeof command.requestId === "string" ? command.requestId : ""
        if (!request) throw failure("bad_request", "a Board command needs a requestId", 400)
        return this.machineWorkV2(client, route.word, { command }, request)
      }
      case "project-hide": {
        if (typeof client._place !== "function") throw failure("cloud_not_carried", route.word, 501)
        const body = await bodyOf(init)
        const id = typeof body.place === "string" ? body.place : ""
        if (!id) throw failure("bad_request", "a Project must be selected", 400)
        const place = client._place(id)
        if (!Array.isArray(body.paths) || body.paths.length !== 1 || body.paths[0] !== place.path) {
          throw failure("bad_request", "the Project path changed", 400)
        }
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Removing a Project needs an Idempotency-Key.", 400)
        return this.machineWorkV2(client, route.word, { path: place.path }, request, place.machine)
      }
      case "project-folder-create": {
        for (const [key] of url.searchParams) if (key !== "machine") throw failure("bad_request", "Only machine is accepted.", 400)
        const body = await bodyOf(init)
        if (Object.keys(body).some(key => key !== "parent" && key !== "name") ||
            typeof body.parent !== "string" || !body.parent || typeof body.name !== "string" || !body.name) {
          throw failure("bad_request", "Supply the parent directory and one folder name.", 400)
        }
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Creating a folder needs an Idempotency-Key.", 400)
        return this.machineWorkV2(client, route.word, { parent: body.parent, name: body.name }, request, url.searchParams.get("machine") || this.host.machine)
      }
      case "project-add": {
        for (const [key] of url.searchParams) if (key !== "machine") throw failure("bad_request", "Only machine is accepted.", 400)
        const body = await bodyOf(init)
        if (!Array.isArray(body.paths) || body.paths.length !== 1 || typeof body.paths[0] !== "string" || !body.paths[0]) {
          throw failure("bad_request", "Choose one absolute directory on the selected machine.", 400)
        }
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Adding a Project needs an Idempotency-Key.", 400)
        return this.machineWorkV2(client, route.word, { path: body.paths[0] }, request, url.searchParams.get("machine") || this.host.machine)
      }
      case "project-memory-write": {
        if (typeof client._place !== "function" || typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        if ([...url.searchParams].length) throw failure("bad_request", "Project memory changes take no query fields.", 400)
        const place = client._place(route.project)
        if (place.machine !== this.host.machine) throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Changing Project memory needs an Idempotency-Key.", 400)
        const item = await bodyOf(init)
        if (route.word === "project-memory-restore" && Object.keys(item).length) throw failure("bad_request", "Restore takes no fields.", 400)
        return client._machineRequestAs(request, place.machine, route.word,
          { project: place.id, entry: route.entry, ...(route.word === "project-memory-review" ? { item } : {}) }, "action")
      }
      case "project-file-save": {
        if (typeof client._place !== "function" || typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        if ([...url.searchParams].length) throw failure("cloud_not_carried", "Project file saves take no query fields.", 501)
        const place = client._place(route.project)
        if (place.machine !== this.host.machine) throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Saving a Project file needs an Idempotency-Key.", 400)
        return client._machineRequestAs(request, place.machine, route.word,
          { project: place.id, file: route.file, item: await bodyOf(init) }, "action")
      }
      case "project-ops-write": {
        if (typeof client._place !== "function" || typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        if ([...url.searchParams].length) throw failure("cloud_not_carried", "Ops writes take no query fields.", 501)
        const place = client._place(route.project)
        if (place.machine !== this.host.machine) throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "An Ops change needs an Idempotency-Key.", 400)
        const fields: Record<string, unknown> =
          route.word === "project-ops-create" ? { project: place.id, item: await bodyOf(init) }
          : route.word === "project-ops-update" ? { project: place.id, id: route.id, item: await bodyOf(init) }
          : route.word === "project-ops-delete" ? { project: place.id, id: route.id }
          : { project: place.id, entry: route.id, item: await bodyOf(init) }
        return client._machineRequestAs(request, place.machine, route.word, fields, "action")
      }
      case "project-codegraph-build": {
        if(client.allowWrites!==true)throw failure("send_disabled","Building an index needs send access to this machine.",403)
        if ([...url.searchParams].length || Object.keys(await bodyOf(init)).length) throw failure("bad_request","An index build accepts only an empty JSON object.",400)
        if (typeof client._place!=="function" || typeof client._machineRequestAs!=="function") throw failure("cloud_not_carried",route.word,501)
        const place=client._place(route.project)
        if (place.machine!==this.host.machine) throw failure("cloud_project_machine_mismatch","This Project belongs to another machine.",409)
        const request=headerOf(init,"idempotency-key")
        if (!request) throw failure("idempotency_key_required","An index build needs an Idempotency-Key.",400)
        return client._machineRequestAs(request,place.machine,route.word,{project:place.id},"action")
      }
      case "session-codegraph-build": {
        if(client.allowWrites!==true)throw failure("send_disabled","Building an index needs send access to this machine.",403)
        if ([...url.searchParams].length || Object.keys(await bodyOf(init)).length) throw failure("bad_request","An index build accepts only an empty JSON object.",400)
        const request=headerOf(init,"idempotency-key")
        if (!request) throw failure("idempotency_key_required","An index build needs an Idempotency-Key.",400)
        const {identity,generation,client:current}=await this.mutationTarget(client,route.session,route.word)
        return current._read!(identity,route.word,{request,execution_generation:generation},"action:"+request)
      }
      case "project-antigravity-consent-change":
      case "project-unify-apply": {
        if (typeof client._place !== "function" || typeof client._machineRequestAs !== "function") throw failure("cloud_not_carried", route.word, 501)
        if ([...url.searchParams].length) throw failure("cloud_not_carried", "Project settings changes take no query fields.", 501)
        const place = client._place(route.project)
        if (place.machine !== this.host.machine) throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
        const request = headerOf(init, "idempotency-key")
        if (!request) throw failure("idempotency_key_required", "Changing Project settings needs an Idempotency-Key.", 400)
        return client._machineRequestAs(request, place.machine, route.word, { project: place.id, item: await bodyOf(init) }, "action")
      }
      case "project-mirror-apply":
        return this.machineWorkV2(client, route.word, { item: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      case "project-mirror-detach":
        return this.machineWorkV2(client, route.word, { repo: url.searchParams.get("repo") ?? "" }, headerOf(init, "idempotency-key"))
      case "work-v2-create": {
        const item = await bodyOf(init)
        if (typeof client._place !== "function") {
          throw failure("cloud_not_carried", "the Cloud client cannot resolve this Project", 501)
        }
        const place = client._place(item.project_id)
        const target = url.searchParams.get("machine") || this.host.machine
        if (place.machine !== target) {
          throw failure("cloud_project_machine_mismatch", "this Project belongs to another machine", 409)
        }
        return this.machineWorkV2(client, route.word, { item: { ...item, project_id: place.id } }, headerOf(init, "idempotency-key"), target)
      }
      case "work-decision-answer": {
        const body = await bodyOf(init)
        if (Object.keys(body).length !== 1 || typeof body.answer !== "string" ||
            !body.answer.trim() || body.answer.length > 4096) {
          throw failure("invalid_command", "A decision answer is required.", 400)
        }
        return this.machineWorkV2(client, route.word, { id: route.id, answer: body.answer }, headerOf(init, "idempotency-key"), url.searchParams.get("machine") || undefined)
      }
      case "work-decision-dismiss": {
        const body = await bodyOf(init)
        if (Object.keys(body).length !== 0) throw failure("invalid_command", "A dismissal carries no answer.", 400)
        return this.machineWorkV2(client, route.word, { id: route.id }, headerOf(init, "idempotency-key"), url.searchParams.get("machine") || undefined)
      }
      case "work-v2-edit":
      case "work-v2-item-action": {
        return this.machineWorkV2(client, route.word, { id: route.id, item: await bodyOf(init) }, headerOf(init, "idempotency-key"), url.searchParams.get("machine") || undefined)
      }
      case "work-v2-image-delete": {
        return this.machineWorkV2(client, route.word, { id: route.id, image: route.image, item: await bodyOf(init) }, headerOf(init, "idempotency-key"), url.searchParams.get("machine") || undefined)
      }
      case "work-v2-proposal-resolve": {
        return this.machineWorkV2(client, route.word, { id: route.id, decision: route.decision, item: await bodyOf(init) }, headerOf(init, "idempotency-key"), url.searchParams.get("machine") || undefined)
      }
      case "work-v2-todo-create": {
        return this.machineWorkV2(client, route.word, { terminal: route.terminal, item: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "work-v2-todo-image-create": {
        return this.machineWorkV2(client, route.word, { terminal: route.terminal, id: route.id, item: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "work-v2-todo-action": {
        return this.machineWorkV2(client, route.word, { terminal: route.terminal, id: route.id, action: route.action, item: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "work-v2-human-intervention-action": {
        return this.machineWorkV2(client, route.word, { terminal: route.terminal, id: route.id, action: route.action, item: await bodyOf(init) }, headerOf(init, "idempotency-key"))
      }
      case "uncarried":
        throw failure("cloud_not_carried", route.word, 501)
    }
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

/** The words the machine's descriptor lists, or null when it lists none. */
/** Refusals that hand a call pass request on to the next machine (`copilotSession`). */
const COPILOT_PASSES_ON: ReadonlySet<string> = new Set(["copilot_key_missing", "unknown_command", "cloud_feature_unavailable", "cloud_machine_unsupported", "offline"])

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

function declaredCommands(client: CloudWriteClient, machine: string): string[] | null {
  return machineCommands(client, machine).commands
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

async function bodyOf(init?: RequestInit, objectOnly = false): Promise<Record<string, unknown>> {
  const raw = init?.body
  if (raw == null) return {}
  const text = typeof raw === "string" ? raw : await new Response(raw).text()
  if (!text) return {}
  try {
    const parsed = JSON.parse(text) as unknown
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed as Record<string, unknown>
  } catch {
    throw failure("bad_request", "that body is not JSON", 400)
  }
  if (objectOnly) throw failure("bad_request", "This request needs a JSON object.", 400)
  return {}
}

function headerOf(init: RequestInit | undefined, name: string): string {
  const headers = init?.headers
  if (!headers) return ""
  if (headers instanceof Headers) return headers.get(name) ?? ""
  if (Array.isArray(headers)) return headers.find(([k]) => k.toLowerCase() === name)?.[1] ?? ""
  for (const [k, v] of Object.entries(headers)) if (k.toLowerCase() === name) return String(v)
  return ""
}

function failure(code: string, message: string, status: number): Error & { code: string; status: number; layer: string } {
  return Object.assign(new Error(message), { code, status, layer: "browser" })
}

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } })
}
