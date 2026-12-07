import { SESSION_INVENTORY_ID, channelSegment, decodedChannelSegment } from "./client-identity.ts"
import { bytesBase64, envelopeSigningBytes, importMasterSecret, openEnvelope, sealEnvelope, validateEnvelope, type CloudEnvelope } from "./crypto.ts"
import type { CarrierOffer, DirectTry } from "./direct-carrier.ts"
import {
  CARRIER_RECEIVE_BYTES,
  CARRIER_RECEIVE_ROWS,
  refused,
} from "./status-client-protocol.ts"
import type {
  EnvelopeProbe,
  MachineDescriptorRecord,
  MachinePairingRecord,
  PendingSequenceRegistration,
  PublishPendingContext,
  ReadRequestOptions,
  ReadWaiterEntry,
  ReadWaitersGroup,
  ViewerEventsLog,
} from "./refusal-client.d.ts"
import { classifyViewerError, viewerHealthBegin, viewerHealthFailed } from "./viewer-health-hook.ts"

const decoder = new TextDecoder()

/**
 * The read word a carrier offer is published and answered as.
 *
 * It is not one of the machine's routed words: the offer leaves as a signed `termi` request,
 * which the machine answers from its terminal lane rather than its read queue, and the only
 * reason it has a read word at all is that the answer is an ordinary read answer and the whole
 * waiter, timeout and settle machinery then works unchanged. `_machineImplements` is what
 * decides whether a machine has it, from the one flag its descriptor carries.
 */
export const CARRIER_WORD = "carrier-offer"
export const CARRIER_SESSION = "__clawdline_machine__"
/** A carrier either negotiates in a few seconds or is not available on this network. */
export const CARRIER_TIMEOUT_MS = 15_000

export interface CarrierCapabilityState {
  at?: unknown
  supported: boolean
}

export interface CarrierSequenceFloor {
  channel: number
  seq: number
}

export interface CarrierReadFlight {
  identity: { machine: string; session: string }
  type: string
  extra: Record<string, unknown> | undefined
  waiters: ReadWaitersGroup
}

export interface StatusClientCarrierHandle {
  channelGeneration: number
  open?: boolean
  readReady?: boolean
  canEnableSameNetwork?: boolean
  tryNow?(): Promise<DirectTry>
  sameNetworkEnabled?(): void
  ensure(): Promise<unknown>
  send(envelope: CloudEnvelope): void
  close(code: string): void
  failed(channelGeneration: number, code: string, detail?: Record<string, unknown>): void
  whenDown(listener: (code: string) => void): () => void
  whenReadInterrupted(listener: () => void): () => void
  [key: string]: unknown
}

export interface DirectCarrierProvider {
  for(machine: string): StatusClientCarrierHandle | null
  open?(machine: string): boolean
  transfer?(prior: unknown, machine: string): StatusClientCarrierHandle | null
}

export interface CarrierOfferAnswer {
  sdpSealed: string
  directReceipts: boolean
  directLocalNetwork: boolean | undefined
}

export interface CarrierHost {
  account: string | null
  deviceID: string | null
  devicePrivateKey?: CryptoKey | null
  ready?: boolean
  retired?: boolean
  allowWrites?: boolean
  closedFailure?: Error | null
  selectionTransportIdentity?: string
  carrierCredentialRenewed?: boolean
  readTimeoutMs: number
  viewerEvents?: ViewerEventsLog
  machineOffline?: Map<string, unknown>
  readWaiters: Map<string, ReadWaitersGroup>
  pendingBySequence: Map<number, PendingSequenceRegistration>
  subscriptionHolds?: Map<string, number>
  carrierCapabilities?: Map<string, CarrierCapabilityState>
  carrierSequences: Map<string, CarrierSequenceFloor>
  carrierRowSequences: Map<string, number>
  carrierReads: Map<string, CarrierReadFlight>
  carrierReceiveQueues?: Map<string, Promise<unknown>>
  carrierReceiveBytes?: number
  carrierReceiveRows?: number
  carrierPairingRefusals?: Set<string>
  directCarriers: DirectCarrierProvider | null
  carrierWatched: WeakMap<object, () => void>
  carrierMachines: Set<string>

  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout> | number
  nextSequence?: ((sender: string) => Promise<number>) | null
  subscribe(channels: string[]): void
  machineDescriptor(machine: string): MachineDescriptorRecord | null
  _carrierFor(machine: string): StatusClientCarrierHandle | null
  _carrierDown(machine: string, code: string): void
  _carrierReadInterrupted(machine: string): void
  _offlineRefusal(machine: string): Error | null
  _outboundMachinePairing(machine: string): Promise<MachinePairingRecord>
  _machinePairing(machine: string, probe?: EnvelopeProbe): Promise<MachinePairingRecord | null>
  _compareKeyID(envelope: CloudEnvelope, machine: string, keyID: string): void
  _sawAuthenticatedEnvelope(envelope: CloudEnvelope, channel: { kind: string }, machine: string): void
  _applySnapshot(
    channel: unknown,
    payload: Record<string, unknown> | null,
    envelope: CloudEnvelope,
    realign: boolean,
    receivedAt?: number,
    openingAt?: number,
  ): unknown
  _recordReceiveFailure(error: unknown, envelope: unknown, realign: boolean, probe?: EnvelopeProbe | Record<string, unknown>): void
  _send(frame: Record<string, unknown>): void
  _abortedRead(): Error & { code: string }
  _watchReadAbort(key: string, waiters: ReadWaitersGroup, waiter: ReadWaiterEntry): void
  _readTimedOut(key: string, waiters: ReadWaitersGroup, probe: boolean): void
  _subscriptionRoom(channel: string): Error | null
  _settleRead(key: string, body: unknown, error: unknown): unknown
  _read(
    value: unknown,
    type: string,
    extra: Record<string, unknown> | undefined,
    answer: string,
    timeoutMs?: number,
    readOptions?: ReadRequestOptions,
  ): Promise<unknown>
  _publishCommand(
    machine: string,
    type: string,
    body: Record<string, unknown>,
    envelopeClass: "ctl",
    pending?: PublishPendingContext,
  ): Promise<unknown>
  _relayAfterCarrier(key: string, cause: unknown, keepIfUnavailable?: boolean): void
}

/** Whether this machine's own descriptor says it opens carriers. */
export function carrierSupported(host: CarrierHost, machine: string): boolean {
  if (host.carrierCapabilities?.get(machine)?.supported === true) return true
  return host.machineDescriptor(machine)?.machine?.session_carrier_v1 === true
}

/**
 * What this page's carrier to that machine is doing, for the dot the machine's
 * row draws. It opens nothing and asks nothing: both facts are already here,
 * and `known` is false until this browser has read that machine's descriptor,
 * because "not supported" and "not read yet" are different sentences.
 */
export function carrierFacts(host: CarrierHost, machine: string): { known: boolean; supported: boolean; open: boolean } {
  const known = host.carrierCapabilities?.has(machine) === true || !!host.machineDescriptor(machine)
  return {
    known,
    supported: carrierSupported(host, machine),
    open: typeof host.directCarriers?.open === "function" && host.directCarriers.open(machine) === true,
  }
}

/** The carrier for this machine, or null when this page has none to offer. */
export function carrierFor(host: CarrierHost, machine: string): StatusClientCarrierHandle | null {
  if (!host.directCarriers || typeof machine !== "string" || !machine || host.carrierPairingRefusals?.has(machine)) {
    return null
  }
  let carrier: StatusClientCarrierHandle | null = null
  try { carrier = host.directCarriers.for(machine) } catch { return null }
  if (carrier && !host.carrierWatched.has(carrier)) {
    const stopDown = carrier.whenDown((code) => host._carrierDown(machine, code))
    const stopInterrupted = carrier.whenReadInterrupted(() => host._carrierReadInterrupted(machine))
    host.carrierWatched.set(carrier, () => { stopDown(); stopInterrupted() })
    host.carrierMachines.add(machine)
  }
  return carrier
}

/**
 * Publishes one `carrier_offer` and resolves with the machine's answer.
 *
 * The offer is a signed `termi` request because that lane is the machine's own, off its read
 * queue: gathering ICE candidates takes a round trip to a STUN server and a transcript waiting
 * in the read queue must not wait behind it. The answer is an ordinary read answer on the
 * machine reply channel, which this page already reads `sessions.list` from.
 */
export async function publishCarrierOffer(
  host: CarrierHost,
  machine: string,
  offer: CarrierOffer,
): Promise<CarrierOfferAnswer> {
  const body = {
    request: offer.request,
    connection: offer.connection,
    key_id: offer.keyID,
    key: bytesBase64(offer.key),
    sdp: offer.sdp,
  }
  const answer = await host._read(
    { machine, session: CARRIER_SESSION },
    CARRIER_WORD,
    body,
    "read:" + offer.request,
    CARRIER_TIMEOUT_MS,
    { probe: false },
  ) as Record<string, unknown> | null
  if (!answer || typeof answer !== "object" || typeof answer.sdp_sealed !== "string" ||
    !answer.sdp_sealed || answer.carrier !== offer.connection) {
    throw refused("carrier_bad_answer", "this machine's carrier answer is not usable")
  }
  return {
    sdpSealed: answer.sdp_sealed,
    directReceipts: answer.direct_receipts === true,
    directLocalNetwork: typeof answer.direct_local_network === "boolean" ? answer.direct_local_network : undefined,
  }
}

/** Seals and signs the `termi` offer. The frozen sealer validates only ctl/, so sign the renamed bytes. */
export async function sealAndPublishCarrierOffer(
  host: CarrierHost,
  machine: string,
  body: Record<string, unknown>,
  pending?: PublishPendingContext,
): Promise<CloudEnvelope> {
  if (!host.ready) throw host.closedFailure || refused("offline", "the Cloud connection is not ready")
  if (!host.devicePrivateKey || !host.deviceID) throw refused("missing_device_key", "the viewer key is unavailable")
  const offline = host._offlineRefusal(machine)
  if (offline) throw offline
  const pairing = await host._outboundMachinePairing(machine)
  if (!host.nextSequence) throw refused("cloud_read_unavailable", "no sequence generator is configured")
  const sequence = await host.nextSequence(host.deviceID)
  if (!Number.isSafeInteger(sequence) || sequence < 0) throw refused("bad_sequence", "invalid envelope sequence")
  const request = {
    v: 1,
    type: "terminal_request",
    request_id: body.request,
    connection: body.connection,
    operation: "carrier_offer",
    key_id: body.key_id,
    key: body.key,
    body: { sdp: body.sdp },
  }
  const master = typeof CryptoKey !== "undefined" && pairing.masterKey instanceof CryptoKey
    ? pairing.masterKey
    : await importMasterSecret(pairing.masterKey as Exclude<typeof pairing.masterKey, CryptoKey>)
  const envelope = await sealEnvelope({
    ch: "ctl/" + channelSegment(machine),
    seq: sequence,
    ts: Date.now(),
    class: "ctl",
    key_id: pairing.keyID,
    sender: host.deviceID,
  }, JSON.stringify(request), master, host.devicePrivateKey)
  envelope.ch = "termi/" + channelSegment(machine) + "/" + channelSegment(host.deviceID)
  envelope.sig = bytesBase64(await crypto.subtle.sign(
    { name: "Ed25519" },
    host.devicePrivateKey,
    envelopeSigningBytes(envelope),
  ))
  const ref = {
    sender: host.deviceID,
    seq: sequence,
    request: typeof body.request === "string" ? body.request : null,
  }
  if (pending?.waiters) {
    if (!pending.key || host.readWaiters.get(pending.key) !== pending.waiters) {
      throw refused("cloud_read_settled", "the carrier offer settled before it was sent")
    }
    pending.waiters.ref = ref
    pending.registered = { ref, machine, key: pending.key || null, ack: null }
    host.pendingBySequence.set(sequence, pending.registered)
  }
  try {
    host._send({ type: "publish", envelope })
  } catch (error) {
    host.pendingBySequence.delete(sequence)
    if (pending?.waiters) pending.waiters.ref = null
    throw host.closedFailure || error
  }
  return envelope
}

/**
 * One envelope the carrier delivered, admitted through a bounded wire-ordered queue.
 *
 * Everything the relay path checks is checked here — the ten envelope fields, the channel, the
 * machine's pairing and key id, its signature, the account content key — except the sequence,
 * which is the carrier's own.
 */
export function enqueueCarrierEnvelope(
  host: CarrierHost,
  machine: string,
  envelope: CloudEnvelope,
  channelGeneration = 0,
): Promise<void> {
  const receivedAt = performance.now()
  host.carrierReceiveQueues ??= new Map()
  host.carrierReceiveBytes ??= 0
  host.carrierReceiveRows ??= 0
  const bytes = JSON.stringify(envelope).length
  if (host.carrierReceiveRows >= CARRIER_RECEIVE_ROWS ||
    bytes > CARRIER_RECEIVE_BYTES - host.carrierReceiveBytes) {
    const error = refused("carrier_receive_full", "the viewer's authenticated receive queue is full")
    host._recordReceiveFailure(error, envelope, false, { stage: "receive_queue" })
    host._carrierFor(machine)?.failed(channelGeneration, "carrier_receive_full", { stage: "receive_queue", error })
    return Promise.resolve()
  }
  const key = JSON.stringify([machine, channelGeneration])
  const previous = host.carrierReceiveQueues.get(key) ?? Promise.resolve()
  host.carrierReceiveBytes += bytes
  host.carrierReceiveRows++
  // The ordered DataChannel is not an ordered WebCrypto completion queue. Keep
  // pairing lookup, authentication, replay admission and application in wire order.
  const next = previous.catch(() => {}).then(() => {
    if (!host.retired) return processCarrierEnvelope(host, machine, envelope, channelGeneration, receivedAt)
  }).finally(() => {
    host.carrierReceiveBytes = (host.carrierReceiveBytes ?? bytes) - bytes
    host.carrierReceiveRows = (host.carrierReceiveRows ?? 1) - 1
    if (host.carrierReceiveQueues?.get(key) === next) host.carrierReceiveQueues.delete(key)
  })
  host.carrierReceiveQueues.set(key, next)
  return next
}

async function processCarrierEnvelope(
  host: CarrierHost,
  machine: string,
  envelope: CloudEnvelope,
  channelGeneration: number,
  receivedAt: number,
): Promise<void> {
  const probe: EnvelopeProbe = {
    stage: "channel_parse",
    original: null,
    cause: null,
    senderKeyFound: null,
    senderKeySource: null,
    senderKeyLookupMs: null,
    routedMachine: machine,
    pairing: undefined,
    pairingSource: null,
    pairingLookupMs: null,
    pairingFoundBefore: null,
  }
  let row = false
  try {
    const channel = validateEnvelope(envelope)
    if (channel.kind !== "transcript" && channel.kind !== "session") {
      throw refused("bad_channel", "the carrier delivered a channel it may not carry")
    }
    row = channel.kind === "session"
    if (decodedChannelSegment(channel.machine) !== machine) {
      throw refused("bad_channel", "the carrier delivered a channel it may not carry")
    }
    // The machine's whole-list inventory stays on the relay.
    if (row && decodedChannelSegment(channel.session) === SESSION_INVENTORY_ID) {
      throw refused("bad_channel", "the carrier may not carry a machine's Session inventory")
    }
    probe.stage = "machine_pairing_lookup"
    const pairing = await host._machinePairing(machine, probe)
    if (!pairing) throw refused("machine_not_paired", "this browser is not paired with the carrier's machine")
    probe.stage = "pairing_key_id"
    host._compareKeyID(envelope, machine, pairing.keyID)
    if (pairing.keyID !== envelope.key_id || pairing.senderID !== envelope.sender) {
      throw refused("unknown_sender", "the carrier's machine does not match its pairing")
    }
    probe.stage = "signature_verify"
    const openingAt = performance.now()
    const clear = await openEnvelope(envelope, pairing.masterKey, pairing.senderKey, probe)
    probe.stage = "sequence"
    if (row) {
      const floor = host.carrierRowSequences.get(envelope.ch)
      if (floor !== undefined && envelope.seq <= floor) {
        throw refused("replay", "the carried row sequence did not advance")
      }
      host.carrierRowSequences.set(envelope.ch, envelope.seq)
    } else {
      const previous = host.carrierSequences.get(machine)
      if (previous !== undefined && (previous.channel > channelGeneration ||
        (previous.channel === channelGeneration && envelope.seq <= previous.seq))) {
        throw refused("replay", "the carrier sequence did not advance")
      }
      host.carrierSequences.set(machine, { channel: channelGeneration, seq: envelope.seq })
    }
    probe.stage = "payload"
    const payload = clear.length ? JSON.parse(decoder.decode(clear)) as Record<string, unknown> : null
    host.machineOffline?.delete(machine)
    host._sawAuthenticatedEnvelope(envelope, channel, machine)
    probe.stage = "apply"
    // `sequenceBySender` is not raised here: the relay will publish this envelope on its own road.
    host._applySnapshot(channel, payload, envelope, false, receivedAt, openingAt)
  } catch (error) {
    host._recordReceiveFailure(error, envelope, false, probe)
    const code = error && typeof error === "object" ? (error as { code?: unknown }).code : undefined
    viewerHealthFailed(
      "viewer_decrypt_apply",
      code === "replay" ? "replay_rejected" : probe.stage === "apply" ? "apply_failed" : "decrypt_failed",
      { class: "read" },
    )
    if (!row) {
      try {
        host._carrierFor(machine)?.failed(channelGeneration, "carrier_unusable",
          { stage: probe.stage, error, cause: probe.cause })
      } catch { /* a carrier this page no longer has is already gone */ }
    }
  }
}

/**
 * A read on the carrier: the copied reader's waiter, timeout and abort machinery, with no
 * subscription and the request written to the data channel.
 */
export function readOnCarrier(
  host: CarrierHost,
  identity: { machine: string; session: string },
  carrier: StatusClientCarrierHandle,
  type: string,
  extra: Record<string, unknown> | undefined,
  answer: string,
  timeoutMs?: number,
  readOptions?: ReadRequestOptions,
): Promise<unknown> {
  const key = identity.machine + "\u0000" + identity.session + "\u0000" + answer
  return new Promise((resolve, reject) => {
    const signal = readOptions && readOptions.signal
    if (signal && signal.aborted) { reject(host._abortedRead()); return }
    const waiter: ReadWaiterEntry = { resolve, reject, signal, aborted: null }
    const existing = host.readWaiters.get(key)
    if (existing) {
      existing.waiting.push(waiter)
      host._watchReadAbort(key, existing, waiter)
      return
    }
    const waiters: ReadWaitersGroup = {
      waiting: [waiter],
      timer: null,
      ref: null,
      machine: identity.machine,
      type,
      request: extra && typeof extra.request === "string" ? extra.request : null,
      action: false,
      channel: null,
      retireUncertain: !!(readOptions && readOptions.retireUncertain),
      observeBotRead: readOptions && readOptions.observeBotRead,
      health: viewerHealthBegin("viewer_request_issued", "read"),
    }
    host.readWaiters.set(key, waiters)
    host._watchReadAbort(key, waiters, waiter)
    if (host.readWaiters.get(key) !== waiters) return
    waiters.timer = host.setTimeout(() => {
      if (host.readWaiters.get(key) !== waiters) return
      waiters.timer = null
      host.carrierReads.delete(key)
      host._readTimedOut(key, waiters, !(readOptions && readOptions.probe === false))
    }, timeoutMs || host.readTimeoutMs)
    host.carrierReads.set(key, { identity, type, extra, waiters })
    Promise.resolve()
      .then(() => host._publishCommand(
        identity.machine,
        type,
        Object.assign({ session: identity.session }, extra),
        "ctl",
        { key, waiters, carrier },
      ))
      .catch((error) => {
        if (host.readWaiters.get(key) !== waiters) return
        host._relayAfterCarrier(key, error)
      })
  })
}

/** Asks a carrier read again on the relay, keeping the waiter the caller already holds. */
export function relayAfterCarrier(
  host: CarrierHost,
  key: string,
  cause: unknown,
  keepIfUnavailable = false,
): void {
  const flight = host.carrierReads.get(key)
  if (!flight) return
  const waiters = flight.waiters
  if (host.readWaiters.get(key) !== waiters) {
    host.carrierReads.delete(key)
    return
  }
  const settle = (error: unknown) => {
    if (host.readWaiters.get(key) === waiters) host._settleRead(key, null, error)
  }
  const channel = "t/" + channelSegment(flight.identity.machine) + "/" + channelSegment(flight.identity.session)
  let full: Error | null = null
  try {
    full = host._subscriptionRoom(channel)
    if (!full) {
      host.subscribe([channel])
      waiters.channel = channel
      host.subscriptionHolds?.set(channel, (host.subscriptionHolds.get(channel) || 0) + 1)
    }
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    if (!keepIfUnavailable) settle(cause || refused("malformed_read", message))
    return
  }
  if (full) {
    if (!keepIfUnavailable) settle(cause || full)
    return
  }
  host.carrierReads.delete(key)
  if (waiters.ref) {
    host.pendingBySequence?.delete(waiters.ref.seq)
    waiters.ref = null
  }
  const errorWord = keepIfUnavailable
    ? "network_unreachable"
    : cause ? classifyViewerError(cause, "read") : "carrier_closed"
  waiters.health?.mark("viewer_carrier_replace", "viewer_stage_failed", { error: errorWord, outcome: "error" })
  Promise.resolve()
    .then(() => host._publishCommand(
      flight.identity.machine,
      flight.type,
      Object.assign({ session: flight.identity.session }, flight.extra),
      "ctl",
      { key, waiters },
    ))
    .catch((error) => settle(error))
}

export function carrierReadInterrupted(host: CarrierHost, machine: string): void {
  if (!host.ready || host._offlineRefusal(machine)) return
  for (const [key, flight] of [...host.carrierReads]) {
    if (flight.identity.machine === machine) host._relayAfterCarrier(key, null, true)
  }
}

/** The carrier went: every read it was holding is asked again on the relay. */
export function carrierDown(host: CarrierHost, machine: string, code: string): void {
  if (code === "machine_pairing_required") {
    host.carrierPairingRefusals ??= new Set()
    host.carrierPairingRefusals.add(machine)
    host.viewerEvents?.record?.("cloud.carrier.fallback", { machine, code, stage: "carrier_refused" })
  }
  for (const [key, flight] of [...host.carrierReads]) {
    if (flight.identity.machine === machine) host._relayAfterCarrier(key, null)
  }
}

/** Transfer idle open carriers across a proven token-renewal successor client. */
export function transferCarriers(host: CarrierHost, prior: CarrierHost): void {
  if (!host.account || !host.deviceID ||
    host.selectionTransportIdentity !== prior.selectionTransportIdentity) return
  prior.carrierCredentialRenewed = true
  if (prior.carrierPairingRefusals?.size) {
    host.carrierPairingRefusals ??= new Set()
    for (const refusedMachine of prior.carrierPairingRefusals) host.carrierPairingRefusals.add(refusedMachine)
  }
  if (!host.directCarriers?.transfer) return
  const reading = new Set(Array.from(prior.carrierReads?.values() ?? [], (read) => read.identity.machine))
  for (const machine of prior.carrierMachines ?? []) {
    if (reading.has(machine) || prior.carrierPairingRefusals?.has(machine)) continue
    const previous = prior._carrierFor(machine)
    if (!previous?.open || prior.carrierReceiveQueues?.has(JSON.stringify([machine, previous.channelGeneration]))) {
      continue
    }
    const carrier = host.directCarriers.transfer(prior, machine)
    if (!carrier) continue
    prior.carrierWatched.get(carrier)?.()
    prior.carrierWatched.delete(carrier)
    prior.carrierMachines.delete(machine)
    host._carrierFor(machine)
    const floor = prior.carrierSequences.get(machine)
    if (floor) host.carrierSequences.set(machine, floor)
    const prefix = "s/" + channelSegment(machine) + "/"
    for (const [channel, seq] of prior.carrierRowSequences) {
      if (channel.startsWith(prefix)) host.carrierRowSequences.set(channel, seq)
    }
  }
}

export function closeCarriers(host: CarrierHost, code: string): void {
  host.carrierReads?.clear()
  for (const machine of [...host.carrierMachines]) {
    try {
      const carrier = host._carrierFor(machine)
      if (carrier) {
        host.carrierWatched.get(carrier)?.()
        host.carrierWatched.delete(carrier)
        carrier.close(code)
      }
    } catch { /* already gone */ }
  }
  host.carrierMachines.clear()
}
