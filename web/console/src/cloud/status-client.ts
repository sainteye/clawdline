// This subclass accepts the new content-free ss/ channel without changing the
// copied Cloud client or weakening its validation for any existing channel.
import { CatalogCloudClient } from "./refusal-client.js"
import type {
  MachineDescriptorRecord,
  MachinesForCapabilityResult,
  PublishPendingContext,
  ReadRequestOptions,
  ViewerEventsLog,
  VoiceHostSelection,
} from "./refusal-client.d.ts"
import { refreshSessionStatus } from "./session-row-read.js"
import { SESSION_INVENTORY_ID, channelSegment, decodedChannelSegment } from "./client-identity.ts"
import type { CloudEnvelope } from "./crypto.ts"
import { statusInventoryIDs } from "./status-projection.ts"
import {
  BOT_BASE_PENDING_WORDS,
  BOT_COMPRESSED_READ_WORDS,
  botFastReadCapability,
  botFastReadLackKey,
  botFastReadLacked,
} from "./project-assistants-view-policy.ts"
import type { CloudClientHandle, CloudMachine } from "./copied.ts"
import type { CloudEvent, CloudSchedules } from "./cloud-client-contract.ts"
import type { TranscriptPage } from "@clawdline/contract"
import type { CarrierOffer, DirectTry } from "./direct-carrier.ts"
import {
  CARRIER_RECEIVE_BYTES,
  CARRIER_RECEIVE_ROWS,
  COMPRESSED_READ_WORDS,
  READ_COMPRESSION_SUFFIX,
  applyTranscriptDelta,
  errorCodeOf,
  isBotDirectRead,
  pinnedRead,
  pinnedReadName,
  pinnedReplyKey,
  pinnedReplyMatches,
  refused,
  statusChannel,
  type TranscriptPageSnapshot,
} from "./status-client-protocol.ts"
import {
  publishPinnedReadCommand,
  receiveStatusEnvelope,
  type PinnedReadProof,
} from "./status-client-envelopes.ts"
import {
  CARRIER_WORD,
  carrierDown,
  carrierFacts,
  carrierFor,
  carrierReadInterrupted,
  carrierSupported,
  closeCarriers,
  enqueueCarrierEnvelope,
  publishCarrierOffer,
  readOnCarrier,
  relayAfterCarrier,
  sealAndPublishCarrierOffer,
  transferCarriers,
  type CarrierCapabilityState,
  type CarrierOfferAnswer,
  type CarrierReadFlight,
  type CarrierSequenceFloor,
  type DirectCarrierProvider,
  type StatusClientCarrierHandle,
} from "./status-client-carrier.ts"
import {
  PINNED_LIST_READ_TIMEOUT_MS,
  disableClassicSessionView,
  freshMachineSchedules,
  imageForGeneration,
  imageThumbnail,
  infoForGeneration,
  listPresentationsForMachine,
  readForGeneration,
  recoverClassicSessionRows,
  recoverStatusMarker,
  recoverStatusRow,
  skillsForGeneration,
  transcriptForGeneration,
  transcriptPageForGeneration,
  type PinnedInfoFlight,
  type PinnedTranscriptFlight,
  type SessionExecutionDestination,
  type StatusRecoveryEntry,
  type StatusSnapshotEntry,
} from "./status-client-reads.ts"

export {
  CARRIER_RECEIVE_BYTES,
  CARRIER_RECEIVE_ROWS,
  applyTranscriptDelta,
  pinnedReplyMatches,
  statusChannel,
}
export type { StatusClientCarrierHandle }

export interface StatusCloudClientOptions {
  relayURL?: string
  deviceToken?: string
  resumeFrom?: StatusCloudClient | {
    voiceUnavailable?: Set<string>
  } | null
  [key: string]: unknown
}

export type StatusClientViewerEvents = ViewerEventsLog

interface ReadContentCapabilityState {
  at?: unknown
  supported: boolean
}

const GENERATION = /^[0-9a-f]{32}$/u
/** Whisper may load a model before it can answer the first recording. */
const VOICE_TIMEOUT_MS = 6 * 60 * 1000

/**
 * Yields a real macrotask after foreground read delivery settles so callers
 * chained through wrapper promises (e.g. transcriptForGeneration) receive
 * their rows before optional WebRTC carrier setup begins.
 */
function scheduleCarrierWarm(fn: () => void): void {
  if (typeof MessageChannel === "function") {
    const channel = new MessageChannel()
    channel.port1.onmessage = () => {
      channel.port1.close()
      channel.port2.close()
      fn()
    }
    channel.port2.postMessage(null)
    return
  }
  setTimeout(fn, 1)
}

export class StatusCloudClient extends CatalogCloudClient implements CloudClientHandle {
  statusSnapshots: Map<string, StatusSnapshotEntry>
  statusSequences: Map<string, number>
  statusRecoveries: Map<string, StatusRecoveryEntry>
  readContentCapabilities: Map<string, ReadContentCapabilityState>
  openedDetails: Set<string>
  detailSnapshots: Map<string, Record<string, unknown>>
  pinnedInfoFlights: Map<string, PinnedInfoFlight>
  pinnedTranscriptFlights: Map<string, PinnedTranscriptFlight>
  pinnedReadProofs: Map<string, PinnedReadProof>
  carrierCapabilities: Map<string, CarrierCapabilityState>
  carrierSequences: Map<string, CarrierSequenceFloor>
  carrierRowSequences: Map<string, number>
  carrierReads: Map<string, CarrierReadFlight>
  declare carrierReceiveQueues?: Map<string, Promise<unknown>>
  declare carrierReceiveBytes?: number
  declare carrierReceiveRows?: number
  declare carrierPairingRefusals?: Set<string>
  declare carrierCredentialRenewed?: boolean
  directCarriers: DirectCarrierProvider | null
  carrierWatched: WeakMap<object, () => void>
  carrierMachines: Set<string>
  classicSessionMachine: string | null
  classicSessionTarget: string | null
  classicSessionChannel: string | null
  classicSessionReads: Map<string, ReturnType<typeof setTimeout> | number>
  classicSessionAttempted: Map<string, string>
  classicSessionPass: string | null
  voiceUnavailable: Set<string>

  constructor(options?: StatusCloudClientOptions) {
    super(options)
    // Retained rows from a previous connection may say "current" after that
    // connection has gone away. Wait for a fresh complete pass on this socket.
    this.statusSnapshots = new Map()
    this.statusSequences = new Map()
    this.statusRecoveries = new Map()
    this.readContentCapabilities = new Map()
    this.openedDetails = new Set()
    this.detailSnapshots = new Map()
    this.pinnedInfoFlights = new Map()
    this.pinnedTranscriptFlights = new Map()
    this.pinnedReadProofs = new Map()
    this.carrierCapabilities = new Map()
    this.carrierSequences = new Map()
    this.carrierRowSequences = new Map()
    this.carrierReads = new Map()
    this.directCarriers = null
    this.carrierWatched = new WeakMap()
    this.carrierMachines = new Set()
    this.classicSessionMachine = null
    this.classicSessionTarget = null
    this.classicSessionChannel = null
    this.classicSessionReads = new Map()
    this.classicSessionAttempted = new Map()
    this.classicSessionPass = null
    const priorUnavailable = options?.resumeFrom?.voiceUnavailable
    this.voiceUnavailable = priorUnavailable instanceof Set ? new Set(priorUnavailable) : new Set()
  }

  // The archived client chooses the voice host. Record that choice when the
  // receiving machine says Whisper is missing, so a phone-only failure leaves
  // evidence on the paired Mac without retaining audio or recognized words.
  override async voice(audio: unknown, rate: number): Promise<unknown> {
    const host = this._voiceHost()
    try {
      return await super.voice(audio, rate)
    } catch (error) {
      this._recordMissingWhisper(error, host)
      throw error
    }
  }

  /**
   * Dictates on this Session's machine when it is current and can transcribe,
   * even over a saved host; otherwise on the saved host or the fleet fallback
   * (`_sessionVoiceHost`). A machine that answers `no_whisper` is skipped and
   * the same recording is tried on the next eligible host.
   */
  async voiceFor(machine: string, audio: unknown, rate: number): Promise<unknown> {
    let missing: unknown = null
    for (;;) {
      const host = this._sessionVoiceHost(machine)
      if (!host.machine) throw missing || host.error
      try {
        return await this._machineRequest(host.machine, "voice", { audio, rate }, "action", VOICE_TIMEOUT_MS)
      } catch (error) {
        this._recordMissingWhisper(error, host)
        if (errorCodeOf(error) !== "no_whisper") throw error
        if (!(this.voiceUnavailable instanceof Set)) this.voiceUnavailable = new Set()
        this.voiceUnavailable.add(host.machine)
        missing = error
      }
    }
  }

  _recordMissingWhisper(error: unknown, host: VoiceHostSelection): void {
    if (errorCodeOf(error) !== "no_whisper" || !host.machine) return
    try {
      const err = error as { detail?: { reason?: unknown }; reason?: unknown }
      const reason = err.detail?.reason || err.reason || null
      this.viewerEvents.record("cloud.voice.whisper_missing", {
        target_machine: host.machine,
        chosen: host.chosen,
        candidates: host.candidates,
        reason,
        web_build: this.webBuild || null,
      }, ["cloud.voice.whisper_missing", host.machine, reason].join("|"))
      this._scheduleViewerEvents()
    } catch { /* diagnostics cannot change the voice result */ }
  }

  // Use the live authenticated orch/ snapshot for capability checks so command
  // words past the archived client's 64-word display cache remain visible.
  override machineDescriptor(machine: string): MachineDescriptorRecord | null {
    const remembered = super.machineDescriptor(machine)
    const live = this.orchestratorSnapshots?.get(machine)
    if (!live?.machine || typeof live.machine !== "object" || Array.isArray(live.machine)) return remembered
    return { ...remembered, machine: { ...(live.machine as Record<string, unknown>) } }
  }

  override _rememberDescriptor(machine: string, payload: Record<string, unknown>): void {
    super._rememberDescriptor(machine, payload)
    const liveMachine = payload?.machine && typeof payload.machine === "object"
      ? payload.machine as { commands?: unknown }
      : null
    const commands = liveMachine?.commands
    const row = this.machineDescriptors?.get(machine)
    if (!row || !Array.isArray(commands) || commands.length > 512 ||
      !commands.every((word): word is string => typeof word === "string" && word.length > 0 && word.length <= 64)) {
      return
    }
    row.machine = { ...row.machine, commands: commands.slice() }
    this._persistMachineDescriptors()
  }

  override _loadMachineDescriptors(): Map<string, MachineDescriptorRecord> {
    const remembered = super._loadMachineDescriptors()
    try {
      const key = this._descriptorStorageKey()
      const parsed = JSON.parse(this.descriptorStorage?.getItem(key) || "null") as {
        v?: number
        machines?: Array<{ id?: string; machine?: { commands?: unknown } }>
      } | null
      if (parsed?.v !== 1 || !Array.isArray(parsed.machines)) return remembered
      for (const row of parsed.machines.slice(-16)) {
        const commands = row?.machine?.commands
        const known = typeof row?.id === "string" ? remembered.get(row.id) : undefined
        if (known?.machine && Array.isArray(commands) && commands.length <= 512 &&
          commands.every((word): word is string => typeof word === "string" && word.length > 0 && word.length <= 64)) {
          known.machine.commands = commands.slice()
        }
      }
    } catch { /* optional display cache */ }
    return remembered
  }

  override _viewerEventTarget(remember: boolean): unknown {
    try {
      return super._viewerEventTarget(remember)
    } catch (error) {
      if (errorCodeOf(error) !== "cloud_machine_ambiguous") throw error
      const candidates = this._viewerEventCandidates()
      const chosen = candidates.find((candidate) => this._evidentMac(candidate.machine))
        ?? candidates.find((candidate) => candidate.machine === this.classicSessionMachine)
        ?? candidates[0]
      if (!chosen) throw error
      if (remember) this.viewerEvents.rememberTarget?.(chosen)
      return chosen
    }
  }

  // A status list must not cause the old, content-bearing sessions.snapshot
  // recovery. The ss/ inventory and row recovery is owned by its publisher.
  override _recoverSessions(): void {}

  /** Feed the original one-machine Session page from exact, authorized s/ rows. */
  enableClassicSessionView(machineID: string, sessionID: string | null = null): void {
    if (this.classicSessionMachine === machineID && this.classicSessionTarget === sessionID) return
    this.disableClassicSessionView()
    this.classicSessionMachine = machineID
    this.classicSessionTarget = sessionID
    this._recoverClassicSessionRows()
  }

  disableClassicSessionView(): void {
    disableClassicSessionView(this)
  }

  _releaseClassicRead(channel: string): void {
    if (this.openedDetails?.has(channel) || this.subscriptionHolds?.has(channel)) return
    this.unsubscribe([channel])
  }

  _recoverClassicSessionRows(): void {
    recoverClassicSessionRows(this)
  }

  /** The copied ACK handler knows ctl/; a pinned r/ ACK has the same request receipt semantics. */
  override _relayAnswered(frame: Record<string, unknown>, refusal: unknown): void {
    const seq = frame?.seq
    const pending = typeof seq === "number" && Number.isSafeInteger(seq) ? this.pendingBySequence?.get(seq) : null
    const machine = pending?.machine
    const readChannel = machine && "r/" + channelSegment(machine)
    const isPinnedRead = !!machine && frame?.ch === readChannel
    if (isPinnedRead) {
      const proof = pending?.key && this.pinnedReadProofs?.get(pending.key)
      if (!proof || proof.seq !== seq || proof.machineID !== machine) return
    }
    const isCarrierOffer = !!machine && !!this.deviceID &&
      frame?.ch === "termi/" + channelSegment(machine) + "/" + channelSegment(this.deviceID)
    const ctlMachine = typeof frame?.ch === "string" ? /^ctl\/([^/]+)$/u.exec(frame.ch) : null
    const target = machine || (ctlMachine ? decodedChannelSegment(ctlMachine[1]!) : null)
    const before = target ? this.machineOffline?.get(target) : null
    super._relayAnswered(
      (isPinnedRead || isCarrierOffer) && machine
        ? { ...frame, ch: "ctl/" + channelSegment(machine) }
        : frame,
      refusal,
    )
    if (target && (frame?.status === "machine_offline" || frame?.status === "delivered") &&
      this.machineOffline?.get(target) !== before) {
      this._emit({ type: "machine_reachability", machine: target })
    }
  }

  // ----- The direct carrier (delegated to status-client-carrier.ts) -----

  useDirectCarriers(provider: unknown): void {
    const candidate = provider as Partial<DirectCarrierProvider> | null | undefined
    this.directCarriers = candidate && typeof candidate.for === "function" ? candidate as DirectCarrierProvider : null
  }

  carrierSupported(machine: string): boolean {
    return carrierSupported(this, machine)
  }

  carrierFacts(machine: string): { known: boolean; supported: boolean; open: boolean } {
    return carrierFacts(this, machine)
  }

  async tryDirect(machine: string): Promise<DirectTry> {
    const carrier = this._carrierFor(machine)
    if (!carrier || typeof carrier.tryNow !== "function") return { kind: "unsupported" }
    return carrier.tryNow()
  }

  sameNetworkAvailable(machine: string): boolean {
    const descriptor = this.machineDescriptor(machine)?.machine
    return this.allowWrites === true && descriptor?.commands?.includes("direct-local-network-enable") === true &&
      descriptor.operation_allowed === true && this._carrierFor(machine)?.canEnableSameNetwork === true
  }

  async enableSameNetwork(machine: string): Promise<void> {
    const result = await this._machineRequestAs(
      crypto.randomUUID(),
      machine,
      "direct-local-network-enable",
      {},
      "action",
    ) as { direct_local_network?: unknown } | null
    if (result?.direct_local_network !== true) throw refused("bad_response", "The machine did not confirm the setting.")
    this._carrierFor(machine)?.sameNetworkEnabled?.()
  }

  _carrierFor(machine: string): StatusClientCarrierHandle | null {
    return carrierFor(this, machine)
  }

  publishCarrierOffer(machine: string, offer: CarrierOffer): Promise<CarrierOfferAnswer> {
    return publishCarrierOffer(this, machine, offer)
  }

  _publishCarrierOffer(machine: string, body: Record<string, unknown>, pending?: PublishPendingContext): Promise<CloudEnvelope> {
    return sealAndPublishCarrierOffer(this, machine, body, pending)
  }

  receiveCarrierEnvelope(machine: string, envelope: CloudEnvelope, channelGeneration = 0): Promise<void> {
    return enqueueCarrierEnvelope(this, machine, envelope, channelGeneration)
  }

  _readOnCarrier(
    identity: { machine: string; session: string },
    carrier: StatusClientCarrierHandle,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown> {
    return readOnCarrier(this, identity, carrier, type, extra, answer, timeoutMs, readOptions)
  }

  _relayAfterCarrier(key: string, cause: unknown, keepIfUnavailable = false): void {
    relayAfterCarrier(this, key, cause, keepIfUnavailable)
  }

  _carrierReadInterrupted(machine: string): void {
    carrierReadInterrupted(this, machine)
  }

  _carrierDown(machine: string, code: string): void {
    carrierDown(this, machine, code)
  }

  override _machineImplements(machine: string, type: string, options?: Record<string, unknown>): string {
    if (type === CARRIER_WORD) return this.carrierSupported(machine) ? "yes" : "no"
    const live = this.orchestratorSnapshots?.get(machine)?.machine as { commands?: unknown } | undefined
    const remembered = this.machineDescriptors?.get(machine)?.machine?.commands
    const lacks = this.machineLacks?.get(machine)
    if (BOT_BASE_PENDING_WORDS.has(type) && !Array.isArray(live?.commands) && !lacks?.has(type)) return "unknown"
    if ((!live || typeof live !== "object" || Array.isArray(live)) &&
      Array.isArray(remembered) && remembered.length === 64 && !remembered.includes(type) &&
      !lacks?.has(type)) return "unknown"
    return super._machineImplements(machine, type, options)
  }

  /** Restore local capability without waiting for a relay publication or sending a request. */
  async restoreMachinePairing(machine: string): Promise<void> {
    if (typeof machine !== "string" || !machine) return
    if (!this.machinePairings.has(machine)) {
      this.pairingAbsent.delete(machine)
      this.pairingIncomplete.delete(machine)
    }
    try {
      await this._machinePairing(machine)
    } catch (error) {
      const held = this.machinePairings.get(machine)
      const masterExtractable = held?.masterKey && typeof held.masterKey === "object" && "extractable" in held.masterKey
        ? held.masterKey.extractable
        : undefined
      if (held && (held.machineID !== machine || !held.senderID || !held.keyID ||
        masterExtractable !== false || held.senderKey?.extractable !== false)) {
        this.machinePairings.delete(machine)
        this.pairingSeen.delete(machine)
        this.pairingLookups.delete(machine)
      }
      throw error
    }
  }

  override _knownMachines(): string[] {
    return [...new Set([...super._knownMachines(), ...this.machinePairings.keys(), ...this.pairingLookups.keys()])].sort()
  }

  /** Retry backoff expiring permits another request; only live evidence restores presence. */
  override _machineRows(): CloudMachine[] {
    return super._machineRows().map((row) => {
      const inventory = statusInventoryIDs(this, row.id)
      return Object.freeze({
        ...row,
        sessions: inventory?.length,
        ...(this.machineOffline?.has(row.id) ? { freshness: "stale" as const, autoSelectable: false } : {}),
      })
    })
  }

  override _machinesFor(type: string): MachinesForCapabilityResult {
    let found = super._machinesFor(type)
    if (type !== "voice") return found
    if (!found.capable.length && found.evidentMac) {
      const possible = found.unconfirmed.filter((row) => this._evidentMac(row.id))
      if (possible.length) {
        found = {
          ...found,
          capable: possible,
          unconfirmed: found.unconfirmed.filter((row) => !possible.includes(row)),
        }
      }
    }
    if (this.voiceUnavailable instanceof Set && this.voiceUnavailable.size) {
      found = { ...found, capable: found.capable.filter((row) => !this.voiceUnavailable.has(row.id)) }
    }
    return { ...found, capable: found.capable.filter((row) => row.freshness === "current") }
  }

  /** A saved choice wins; otherwise one current Mac is the fleet fallback. */
  override _voiceHost(): VoiceHostSelection {
    const choice = this._voiceHostChoice()
    const found = this._machinesFor("voice")
    if (found.capable.some((row) => row.id === choice)) return super._voiceHost()
    const macs = found.capable.filter((row) => row.freshness === "current" &&
      ["darwin", "macos"].includes(String(this.machineDescriptor(row.id)?.machine?.platform || "").toLowerCase()))
    if (macs.length === 1) {
      return {
        machine: macs[0]!.id,
        chosen: false,
        candidates: Object.freeze(found.capable.map((row) => row.id)),
        error: null,
      }
    }
    return super._voiceHost()
  }

  _sessionVoiceHost(machine: string): VoiceHostSelection {
    const found = this._machinesFor("voice")
    const current = found.capable.find((row) => row.id === machine && row.freshness === "current")
    if (current) {
      return {
        machine: current.id,
        chosen: false,
        candidates: Object.freeze(found.capable.map((row) => row.id)),
        error: null,
      }
    }
    return this._voiceHost()
  }

  voiceHostFor(machine: string): Promise<{ machine: string; chosen: boolean; candidates: readonly string[] }> {
    try {
      const host = this._sessionVoiceHost(machine)
      if (!host.machine) throw host.error
      return Promise.resolve({ machine: host.machine, chosen: host.chosen, candidates: host.candidates })
    } catch (error) {
      return Promise.reject(error)
    }
  }

  _botDirectReadEnabled(machine: string, type: string, body?: Record<string, unknown> | null): boolean {
    return isBotDirectRead(type, body) &&
      !botFastReadLacked(this.machineLacks?.get(machine), "bot-direct-reads-v1", type) &&
      botFastReadCapability("bot_direct_reads_v1", type, this.machineDescriptor?.(machine)?.machine)
  }

  /** Only explicitly capable peers and bounded decoders negotiate a new representation. */
  override _read(
    value: unknown,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown> {
    let identity: { machine: string; session: string }
    try { identity = this._sessionIdentity(value) } catch (error) { return Promise.reject(error) }
    const botCompressed = BOT_COMPRESSED_READ_WORDS.has(type)
    const lack = botCompressed ? botFastReadLackKey("bot-read-compression-v1", type) : "read-compression-v1"
    if (typeof DecompressionStream !== "function" || typeof answer !== "string" ||
      (!COMPRESSED_READ_WORDS.has(type) && !botCompressed) || extra?.accept_encoding !== undefined ||
      (botCompressed
        ? botFastReadLacked(this.machineLacks?.get(identity.machine), "bot-read-compression-v1", type)
        : this.machineLacks?.get(identity.machine)?.has(lack) === true) ||
      !(botCompressed
        ? botFastReadCapability("bot_read_compression_v1", type, this.machineDescriptor?.(identity.machine)?.machine)
        : this.machineDescriptor?.(identity.machine)?.machine?.read_compression_v1 === true)) {
      return this._readRepresentation(value, type, extra, answer, timeoutMs, readOptions)
    }
    return this._readRepresentation(
      value,
      type,
      { ...extra, accept_encoding: "gzip-v1" },
      answer + READ_COMPRESSION_SUFFIX,
      timeoutMs,
      readOptions,
    ).catch((error) => {
      if (readOptions?.signal?.aborted ||
        !["malformed_read", "unknown_command", "read_compression_unavailable", "read_payload_corrupt", "read_encoding_unsupported"]
          .includes(errorCodeOf(error))) {
        throw error
      }
      this.machineLacks ??= new Map()
      const lacks = this.machineLacks.get(identity.machine) ?? new Set<string>()
      lacks.add(lack)
      this.machineLacks.set(identity.machine, lacks)
      return this._readRepresentation(value, type, extra, answer, timeoutMs, readOptions)
    })
  }

  /** The copied reader's local write flag predates the read-only r/ channel. */
  _readRepresentation(
    value: unknown,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown> {
    const target = value && typeof value === "object" ? value as { machine?: unknown; session?: unknown } : null
    if (target?.session === "__clawdline_machine__" && typeof target.machine === "string" && target.machine &&
      (extra?.machine_id === undefined || extra.machine_id === target.machine) &&
      this._botDirectReadEnabled(target.machine, type, extra)) {
      const machine = target.machine
      const directExtra = extra?.machine_id === machine ? extra : { ...extra, machine_id: machine }
      return this._readPinned(
        value as { machine: string; session: string },
        type,
        directExtra,
        answer,
        timeoutMs,
        readOptions,
        true,
      ).catch((error) => {
        if (readOptions?.signal?.aborted ||
          !["read_transcript_required", "read_only_channel", "malformed_read", "unknown_command"]
            .includes(errorCodeOf(error))) {
          throw error
        }
        this.machineLacks ??= new Map()
        const lacks = this.machineLacks.get(machine) ?? new Set<string>()
        lacks.add(botFastReadLackKey("bot-direct-reads-v1", type))
        this.machineLacks.set(machine, lacks)
        return super._read(value, type, extra, answer, timeoutMs, readOptions)
      })
    }
    if (!pinnedRead(type, extra)) return super._read(value, type, extra, answer, timeoutMs, readOptions)
    return this._readPinned(
      value as { machine: string; session: string },
      type,
      extra!,
      answer,
      timeoutMs,
      readOptions,
      false,
    )
  }

  _readPinned(
    value: { machine: string; session: string },
    type: string,
    extra: Record<string, unknown>,
    answer: string,
    timeoutMs: number | undefined,
    readOptions: ReadRequestOptions | undefined,
    botDirect: boolean,
  ): Promise<unknown> {
    const machineList = (type === "sessions.list" || botDirect) && value.session === "__clawdline_machine__"
    const generation = typeof extra.expected_generation === "string" ? extra.expected_generation : null
    if ((!machineList && (!generation || !GENERATION.test(generation))) ||
      (machineList && extra.expected_generation !== undefined) ||
      typeof extra.machine_id !== "string" || !extra.machine_id ||
      answer !== pinnedReadName(type, extra)) {
      return Promise.reject(refused("execution_target_required", "an exact Session execution is required"))
    }
    const machineID = extra.machine_id
    if (type === "info" && extra.parts === "summary" &&
      this.machineDescriptor?.(machineID)?.machine?.info_summary_v1 !== true) {
      return Promise.reject(refused("cloud_machine_unsupported", "This machine does not support pinned Session summaries yet."))
    }
    const key = pinnedReplyKey(machineID, value.session, answer)
    if (this.readWaiters.has(key)) {
      return Promise.reject(refused("cloud_read_busy", "another read owns this Session reply channel"))
    }
    const proof: PinnedReadProof = {
      machineID,
      sessionID: value.session,
      generation: machineList ? null : generation,
      read: answer,
      seq: null,
      waiters: null,
    }
    this.pinnedReadProofs.set(key, proof)
    const previous = this.allowWrites
    this.allowWrites = true
    try {
      const carrier = this._carrierFor(machineID)
      const direct = carrier?.open &&
        (carrier.readReady || !this.ready || this._offlineRefusal(machineID)) ? carrier : null
      const promise = direct
        ? this._readOnCarrier({ machine: machineID, session: value.session },
          direct, type, extra, answer, timeoutMs, readOptions)
        : super._read(value, type, extra, answer, timeoutMs, readOptions)
      if (carrier && !carrier.open) {
        // Only a successful read warms the optional path, and only in a fresh
        // macrotask after chained foreground awaits (such as transcriptForGeneration)
        // have delivered their rows.
        void promise.then(() => {
          scheduleCarrierWarm(() => { void carrier.ensure().catch(() => {}) })
        }, () => {})
      }
      proof.waiters = this.readWaiters.get(key) || null
      if (!proof.waiters) this.pinnedReadProofs.delete(key)
      return promise
    } catch (error) {
      if (this.pinnedReadProofs.get(key) === proof) this.pinnedReadProofs.delete(key)
      throw error
    } finally {
      this.allowWrites = previous
    }
  }

  /** Only pinned content reads may leave on the read_transcript-authorized r/ channel. */
  override async _publishCommand(
    machine: string,
    type: string,
    body: Record<string, unknown>,
    envelopeClass: "ctl",
    pending?: PublishPendingContext,
  ): Promise<unknown> {
    if (type === CARRIER_WORD) return this._publishCarrierOffer(machine, body, pending)
    const expectedGen = typeof body?.expected_generation === "string" ? body.expected_generation : null
    if (type === "peer-inbox" && (!expectedGen || !GENERATION.test(expectedGen))) {
      throw refused("execution_target_required", "an exact Session execution is required")
    }
    const botDirect = body?.session === "__clawdline_machine__" && body?.machine_id === machine &&
      body?.expected_generation === undefined && this._botDirectReadEnabled(machine, type, body)
    if (!pinnedRead(type, body) && !botDirect) return super._publishCommand(machine, type, body, envelopeClass, pending)
    return publishPinnedReadCommand(this, machine, type, body, envelopeClass, botDirect, pending)
  }

  override _applySnapshot(
    channel: { kind?: string; machine?: string; session?: string } | null | undefined,
    payload: Record<string, unknown> | null,
    envelope: CloudEnvelope,
    realign: boolean,
    receivedAt?: number,
    openingAt?: number,
  ): unknown {
    if (channel?.kind === "transcript" && typeof payload?.read === "string" &&
      typeof channel.machine === "string" && typeof channel.session === "string") {
      const machine = decodedChannelSegment(channel.machine)
      const session = decodedChannelSegment(channel.session)
      const key = pinnedReplyKey(machine, session, payload.read)
      const proof = this.pinnedReadProofs?.get(key)
      if (proof) {
        if (realign) return
        if (proof.waiters !== this.readWaiters.get(key) ||
          proof.seq === null ||
          !pinnedReplyMatches(payload, { ...proof, seq: proof.seq })) {
          return
        }
      } else if (this.readWaiters?.get(key)?.type === "peer-inbox") {
        this._settleRead(key, null, refused("read_reply_mismatch", "the peer inbox reply has no pinned request"))
        return
      }
    }
    return super._applySnapshot(channel, payload, envelope, realign, receivedAt, openingAt)
  }

  override _settleRead(key: string, body: unknown, error: unknown): unknown {
    const waiters = this.readWaiters.get(key)
    if (waiters && !waiters.action && errorCodeOf(error) === "cloud_read_timeout") {
      this._emit({ type: "error", machine: waiters.machine, error: this._withRef(error, waiters.ref) })
    }
    this.pinnedReadProofs?.delete(key)
    this.carrierReads?.delete(key)
    return super._settleRead(key, body, error)
  }

  override _continueFrom(prior: StatusCloudClient): void {
    super._continueFrom(prior)
    transferCarriers(this, prior)
  }

  /** Close channels with unfinished reads or without proven continuity. */
  override retire(): void {
    const reason = this.continuityUnproven
      ? "carrier_page_resumed"
      : this.carrierCredentialRenewed ? "carrier_credentials_renewed" : "carrier_client_retired"
    this._closeCarriers(reason)
    return super.retire()
  }

  /** The cloud connection was stopped on purpose: no read is waiting for the short path. */
  override stop(): void {
    this._closeCarriers("carrier_client_stopped")
    return super.stop()
  }

  _closeCarriers(code: string): void {
    closeCarriers(this, code)
  }

  openDetail(destination: { machineID: string; sessionID: string }): void {
    const channel = "s/" + channelSegment(destination.machineID) + "/" + channelSegment(destination.sessionID)
    if (!this.openedDetails.has(channel) && this.subscriptionHolds) {
      this.subscriptionHolds.set(channel, (this.subscriptionHolds.get(channel) || 0) + 1)
    }
    this.openedDetails.add(channel)
    this.detailSnapshots.delete(destination.machineID + "\u0000" + destination.sessionID)
  }

  closeDetail(destination: { machineID: string; sessionID: string }): void {
    const channel = "s/" + channelSegment(destination.machineID) + "/" + channelSegment(destination.sessionID)
    if (this.openedDetails.delete(channel) && this.subscriptionHolds) {
      const holds = (this.subscriptionHolds.get(channel) || 0) - 1
      if (holds > 0) this.subscriptionHolds.set(channel, holds)
      else this.subscriptionHolds.delete(channel)
    }
    this.detailSnapshots.delete(destination.machineID + "\u0000" + destination.sessionID)
  }

  override _emit(event: CloudEvent & Record<string, unknown>): unknown {
    if (event?.type === "connection" && event.state === "live") this._recoverClassicSessionRows()
    if (event?.type === "session_status" && event.identity?.machine === this.classicSessionMachine &&
      event.identity.session === SESSION_INVENTORY_ID) this._recoverClassicSessionRows()
    if (event?.type === "sessions" && event.identity?.machine === this.classicSessionMachine &&
      event.identity.session) {
      const channel = "s/" + channelSegment(event.identity.machine) + "/" + channelSegment(event.identity.session)
      const timer = this.classicSessionReads.get(channel)
      if (timer !== undefined) {
        this.clearTimeout(timer)
        this.classicSessionReads.delete(channel)
        this._releaseClassicRead(channel)
        this._recoverClassicSessionRows()
      }
    }
    if (event?.type === "orchestrator" && !event.statusOnly && typeof event.machine === "string" && event.machine) {
      const payload = event.data as { at?: unknown; machine?: { read_content_v1?: unknown; session_carrier_v1?: unknown } } | undefined
      this.readContentCapabilities?.set(event.machine, {
        at: payload?.at,
        supported: payload?.machine?.read_content_v1 === true,
      })
      this.carrierCapabilities?.set(event.machine, {
        at: payload?.at,
        supported: payload?.machine?.session_carrier_v1 === true,
      })
    }
    if (event?.type === "sessions" && event.identity?.machine && event.identity?.session) {
      const channel = "s/" + channelSegment(event.identity.machine) + "/" + channelSegment(event.identity.session)
      if (this.openedDetails?.has(channel)) {
        const key = event.identity.machine + "\u0000" + event.identity.session
        const row = this.sessionSnapshots.get(key)
        if (row) this.detailSnapshots.set(key, row)
        else this.detailSnapshots.delete(key)
      }
    }
    return super._emit(event)
  }

  override async _receiveEnvelope(envelope: CloudEnvelope, realign: boolean): Promise<unknown> {
    if (typeof envelope?.ch !== "string" || !envelope.ch.startsWith("ss/")) {
      return super._receiveEnvelope(envelope, realign)
    }
    return receiveStatusEnvelope(this, envelope, realign)
  }

  /** Explicitly release opened detail channels, including on a tab switch. */
  unsubscribe(channels: string[]): void {
    if (!Array.isArray(channels) || !channels.length) return
    const drop = channels.filter((channel) => this.socketSubscriptions.has(channel) || this.pendingSubscriptions.has(channel))
    for (const channel of drop) {
      this.pendingSubscriptions.delete(channel)
      this.socketSubscriptions.delete(channel)
      this.resubscribes.delete(channel)
    }
    if (this.ready && drop.length) this._sendSubscriptionFrame("unsubscribe", drop)
  }

  // ----- Status recovery & generation-pinned reads (delegated to status-client-reads.ts) -----

  recoverStatusRow(machineID: string, sessionID: string, snapshotGeneration: string): Promise<boolean> {
    return recoverStatusRow(this, machineID, sessionID, snapshotGeneration)
  }

  recoverStatusMarker(machineID: string): Promise<boolean> {
    return recoverStatusMarker(this, machineID)
  }

  override _subscriptionRefused(code: string): unknown {
    const channels = this.subscriptionFrames[0]?.channels ?? []
    const result = super._subscriptionRefused(code)
    for (const channel of channels) this.statusRecoveries?.get(channel)?.finish(false)
    return result
  }

  cancelStatusRecoveries(): void {
    for (const recovery of [...this.statusRecoveries.values()]) recovery.finish(false)
  }

  listPresentationsForMachine(machineID: string, signal?: AbortSignal, options: { fresh?: boolean } = {}): Promise<unknown> {
    return listPresentationsForMachine(this, machineID, signal, options)
  }

  refreshSessionStatus(
    machineID: string,
    sessionID: string,
    signal?: AbortSignal,
    { fullReplyWindow = false }: { fullReplyWindow?: boolean } = {},
  ): Promise<unknown> {
    return refreshSessionStatus(this, machineID, sessionID, signal, fullReplyWindow ? undefined : PINNED_LIST_READ_TIMEOUT_MS)
  }

  override schedules(options?: { fresh?: boolean; machine?: string; signal?: AbortSignal; [key: string]: unknown }): Promise<CloudSchedules> {
    if (!options?.fresh || !options.machine) return super.schedules(options)
    if (this.retired) return this._viaSuccessor((next) => next.schedules(options))
    return freshMachineSchedules(this, options.machine, options.signal)
  }

  infoForGeneration(destination: SessionExecutionDestination, signal?: AbortSignal): Promise<unknown> {
    return this._infoForGeneration(destination, "full", signal)
  }

  infoSummaryForGeneration(destination: SessionExecutionDestination, signal?: AbortSignal): Promise<unknown> {
    return this._infoForGeneration(destination, "summary", signal)
  }

  _infoForGeneration(destination: SessionExecutionDestination, parts: "full" | "summary", signal?: AbortSignal): Promise<unknown> {
    return infoForGeneration(this, destination, parts, signal)
  }

  skillsForGeneration(destination: SessionExecutionDestination, signal?: AbortSignal): Promise<unknown> {
    return skillsForGeneration(this, destination, signal)
  }

  override image(value: unknown, id: string, size?: string): Promise<unknown> {
    const identity = this._sessionIdentity(value)
    if (size !== "thumb" || this.machineDescriptor?.(identity.machine)?.machine?.image_thumbnails_v1 !== true) {
      return super.image(value, id)
    }
    return imageThumbnail(this, identity, id)
  }

  imageForGeneration(destination: SessionExecutionDestination, id: string, signal?: AbortSignal, size?: string): Promise<unknown> {
    return imageForGeneration(this, destination, id, signal, size)
  }

  readForGeneration(
    destination: SessionExecutionDestination,
    type: string,
    fields: Record<string, unknown> = {},
    signal?: AbortSignal,
  ): Promise<unknown> {
    return readForGeneration(this, destination, type, fields, signal)
  }

  transcriptForGeneration(
    destination: SessionExecutionDestination,
    signal?: AbortSignal,
    held?: TranscriptPage | TranscriptPageSnapshot | null,
  ): Promise<unknown> {
    return transcriptForGeneration(this, destination, signal, held)
  }

  transcriptPageForGeneration(
    destination: SessionExecutionDestination,
    before: number,
    signal?: AbortSignal,
    revision?: string,
  ): Promise<unknown> {
    return transcriptPageForGeneration(this, destination, before, signal, revision)
  }
}
