import { SESSION_INVENTORY_ID, channelSegment, decodedChannelSegment } from "./client-identity.ts"
import { bytesBase64, openEnvelope, validateEnvelope, type CloudEnvelope } from "./crypto.ts"
import type { CarrierOffer, DirectTry } from "./direct-carrier.ts"
import {
  CARRIER_RECEIVE_BYTES,
  CARRIER_RECEIVE_ROWS,
  refused,
} from "./status-client-protocol.ts"
import type { CatalogCloudClient, PublishPendingContext, ReadRequestOptions, ReadWaitersGroup } from "./refusal-client.d.ts"
import { classifyViewerError, viewerHealthFailed } from "./viewer-health-hook.ts"

import {
  envelopeProbe, holdChannel, holdReadSubscription, joinWireRead, publishWireRead, requireEnvelopePairing,
  prepareStatusCommand, sealRenamedCommand, sendWirePublish, type WireCommandHost, type WireReadHost, type WireReceiveHost,
} from "./cloud-wire-shared.ts"

const decoder = new TextDecoder()

// The offer leaves on termi/, but its answer uses the ordinary machine reply channel.
export const CARRIER_WORD = "carrier-offer"
export const CARRIER_SESSION = "__clawdline_machine__"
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
  clearPairingRefusal?(): void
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

type CarrierClient = Pick<CatalogCloudClient, "account" | "selectionTransportIdentity" | "subscriptionHolds" |
  "subscribe" | "machineDescriptor" | "_applySnapshot" | "_subscriptionRoom" | "_read" | "_publishCommand"> &
  Partial<Pick<CatalogCloudClient, "retired" | "allowWrites" | "viewerEvents">>

export interface CarrierHost extends WireReadHost, WireCommandHost, WireReceiveHost, CarrierClient {
  carrierCredentialRenewed?: boolean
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

  _carrierFor(machine: string): StatusClientCarrierHandle | null
  _carrierDown(machine: string, code: string): void
  _relayAfterCarrier(key: string, cause: unknown, keepIfUnavailable?: boolean): void
}

export function carrierSupported(host: CarrierHost, machine: string): boolean {
  if (host.carrierCapabilities?.get(machine)?.supported === true) return true
  return host.machineDescriptor(machine)?.machine?.session_carrier_v1 === true
}

// Report a carrier and advertised support without opening a connection.
export function carrierFacts(host: CarrierHost, machine: string): { known: boolean; supported: boolean; open: boolean } {
  const known = host.carrierCapabilities?.has(machine) === true || !!host.machineDescriptor(machine)
  return {
    known,
    supported: carrierSupported(host, machine),
    open: typeof host.directCarriers?.open === "function" && host.directCarriers.open(machine) === true,
  }
}

export function carrierFor(host: CarrierHost, machine: string): StatusClientCarrierHandle | null {
  if (!host.directCarriers || typeof machine !== "string" || !machine || host.carrierPairingRefusals?.has(machine)) {
    return null
  }
  let carrier: StatusClientCarrierHandle | null = null
  try { carrier = host.directCarriers.for(machine) } catch { return null }
  if (carrier && !host.carrierWatched.has(carrier)) {
    const stopDown = carrier.whenDown((code) => host._carrierDown(machine, code))
    const stopInterrupted = carrier.whenReadInterrupted(() => carrierReadInterrupted(host, machine))
    host.carrierWatched.set(carrier, () => { stopDown(); stopInterrupted() })
    host.carrierMachines.add(machine)
  }
  return carrier
}

// ICE gathering runs on the terminal lane so it cannot stall the read queue.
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
  const { sequence, pairing, deviceID, devicePrivateKey } = await prepareStatusCommand(host, machine, refused, () => {
    const offline = host._offlineRefusal(machine)
    if (offline) throw offline
  })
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
  const envelope = await sealRenamedCommand({
    seq: sequence, class: "ctl", key_id: pairing.keyID, sender: deviceID,
  }, machine, "termi/" + channelSegment(machine) + "/" + channelSegment(deviceID),
  request, pairing.masterKey, devicePrivateKey)
  return sendWirePublish(host, {
    envelope, machine, request: body.request, pending: pending?.waiters ? pending : undefined,
    refuse: refused, settledMessage: "the carrier offer settled before it was sent",
  })
}

// Authenticate in wire order under the carrier receive budget and its independent replay floor.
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
  const probe = envelopeProbe("channel_parse", machine)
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
    const pairing = await requireEnvelopePairing(host, envelope, machine, probe, refused,
      "this browser is not paired with the carrier's machine", "the carrier's machine does not match its pairing")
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

// A carrier read uses the shared waiter without opening a relay subscription.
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
  return joinWireRead(host, {
    key, identity, type, extra, timeoutMs, options: readOptions,
    onTimeout: () => { host.carrierReads.delete(key) },
    start(waiters) {
      host.carrierReads.set(key, { identity, type, extra, waiters })
      void Promise.resolve().then(() => publishWireRead(host, identity, type, extra, { key, waiters, carrier })).catch((error) => {
        if (host.readWaiters.get(key) === waiters) host._relayAfterCarrier(key, error)
      })
    },
  })
}

/** Asks a carrier read again on the relay, keeping the waiter the caller already holds. */
export function relayAfterCarrier(host: CarrierHost, key: string, cause: unknown, keepIfUnavailable = false): void {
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
  let full: Error | null
  try {
    full = holdReadSubscription(host, flight.identity, waiters, (channel) => holdChannel(host.subscriptionHolds, channel))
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
  const { identity, type, extra } = flight
  void Promise.resolve().then(() => publishWireRead(host, identity, type, extra, { key, waiters })).catch(settle)
}

export function carrierReadInterrupted(host: CarrierHost, machine: string): void {
  if (host.ready && !host._offlineRefusal(machine)) retryCarrierReads(host, machine, true)
}

/** The carrier went: every read it was holding is asked again on the relay. */
export function carrierDown(host: CarrierHost, machine: string, code: string): void {
  if (code === "machine_pairing_required") {
    host.carrierPairingRefusals ??= new Set()
    host.carrierPairingRefusals.add(machine)
    host.viewerEvents?.record?.("cloud.carrier.fallback", { machine, code, stage: "carrier_refused" })
  }
  retryCarrierReads(host, machine)
}

function retryCarrierReads(host: CarrierHost, machine: string, keepIfUnavailable?: true): void {
  for (const [key, flight] of [...host.carrierReads]) {
    if (flight.identity.machine === machine) host._relayAfterCarrier(key, null, keepIfUnavailable)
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
