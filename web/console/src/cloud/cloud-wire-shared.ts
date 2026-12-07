import { channelSegment } from "./client-identity.ts"
import {
  bytesBase64, envelopeSigningBytes, importMasterSecret, sealEnvelope,
  type CloudEnvelope, type SealEnvelopeFields,
} from "./crypto.ts"
import type {
  CatalogCloudClient, EnvelopeProbe, MachinePairingRecord, PendingSequenceRegistration, PublishPendingContext,
  ReadRequestOptions, ReadWaiterEntry, ReadWaitersGroup,
} from "./refusal-client.d.ts"
import { viewerHealthBegin } from "./viewer-health-hook.ts"
import { imageAnswerBytes } from "./cloud-client-shared.ts"

export function viewerSessionChannel(prefix: "s" | "ss" | "t", machine: string, session: string): string {
  return prefix + "/" + channelSegment(machine) + "/" + channelSegment(session)
}

export function holdChannel(holds: Map<string, number> | undefined, channel: string): void {
  holds?.set(channel, (holds.get(channel) || 0) + 1)
}

export function dropChannel(holds: Map<string, number>, channel: string): void {
  const remainder = (holds.get(channel) || 0) - 1
  if (remainder > 0) holds.set(channel, remainder)
  else holds.delete(channel)
}

type WireImageHost = Pick<CatalogCloudClient, "_cachedImage" | "_rememberImage" | "_whenImageSlotFree">

export function readCachedImage(host: WireImageHost, key: string, id: string, fetch: () => Promise<unknown>) {
  const cached = host._cachedImage(key)
  if (cached) return Promise.resolve(cached)
  return host._whenImageSlotFree(async () => {
    // A read with the same key may have filled the cache while this one queued.
    const filled = host._cachedImage(key)
    if (filled) return filled
    const answer = imageAnswerBytes(id, await fetch())
    host._rememberImage(key, answer)
    return answer
  })
}

export type WireReadHost = Pick<CatalogCloudClient,
  "readTimeoutMs" | "readWaiters" | "setTimeout" | "_abortedRead" | "_watchReadAbort" | "_readTimedOut" | "_settleRead">

interface WireRead {
  key: string
  identity: { machine: string; session: string }
  type: string
  extra?: Record<string, unknown>
  timeoutMs?: number
  options?: ReadRequestOptions
  action?: boolean
  beforeStart?(): Error | null
  onTimeout?(): void
  start(group: WireReadGroup): void
}

export type WireReadGroup = ReadWaitersGroup & { rekeyRetry?: () => Promise<unknown> | undefined }

export function publishWireRead(
  host: Pick<CatalogCloudClient, "_publishCommand">, identity: WireRead["identity"],
  type: string, extra: Record<string, unknown> | undefined, pending: PublishPendingContext,
): Promise<unknown> {
  return host._publishCommand(identity.machine, type, Object.assign({ session: identity.session }, extra), "ctl", pending)
}

// Relay and carrier reads own the same waiter table. A late abort or timer must
// never touch a different request that reused the reply key.
export function joinWireRead(host: WireReadHost, read: WireRead): Promise<unknown> {
  const { key, identity, type, extra, options } = read
  return new Promise((resolve, reject) => {
    const signal = options?.signal
    if (signal?.aborted) { reject(host._abortedRead()); return }
    const waiter: ReadWaiterEntry = { resolve, reject, signal, aborted: null }
    const current = host.readWaiters.get(key)
    if (current) {
      current.waiting.push(waiter)
      host._watchReadAbort(key, current, waiter)
      return
    }
    const refusal = read.beforeStart?.()
    if (refusal) { reject(refusal); return }
    const group: WireReadGroup = {
      waiting: [waiter], timer: null, ref: null, machine: identity.machine, type,
      request: typeof extra?.request === "string" ? extra.request : null,
      action: read.action ?? false, channel: null,
      retireUncertain: !!options?.retireUncertain,
      observeBotRead: options?.observeBotRead,
      health: viewerHealthBegin("viewer_request_issued", "read"),
    }
    host.readWaiters.set(key, group)
    host._watchReadAbort(key, group, waiter)
    if (host.readWaiters.get(key) !== group) return
    group.timer = host.setTimeout(() => {
      if (host.readWaiters.get(key) !== group) return
      group.timer = null
      read.onTimeout?.()
      host._readTimedOut(key, group, options?.probe !== false)
    }, read.timeoutMs || host.readTimeoutMs)
    read.start(group)
  })
}

type ReadSubscriptionHost = {
  _subscriptionRoom(channel: string): Error | null
  subscribe(channels: string[]): unknown
}

export function holdReadSubscription(
  host: ReadSubscriptionHost,
  identity: WireRead["identity"],
  group: ReadWaitersGroup,
  hold: (channel: string) => void,
): Error | null {
  const channel = viewerSessionChannel("t", identity.machine, identity.session)
  const full = host._subscriptionRoom(channel)
  if (full) return full
  host.subscribe([channel])
  group.channel = channel
  hold(channel)
  return null
}

export type WirePublishHost = Pick<CatalogCloudClient, "closedFailure" | "readWaiters" | "pendingBySequence" | "_send">
export type WireCommandHost = WirePublishHost &
  Pick<CatalogCloudClient, "deviceID" | "devicePrivateKey" | "nextSequence" | "_offlineRefusal" | "_outboundMachinePairing"> &
  Partial<Pick<CatalogCloudClient, "ready">>

type WireRefusal = (code: string, message: string) => Error

interface WirePublish {
  envelope: CloudEnvelope
  machine: string
  request: unknown
  pending?: PublishPendingContext
  refuse: WireRefusal
  settledMessage?: string
  onSealed?(ref: PendingSequenceRegistration["ref"]): void
  sendDirect?(envelope: CloudEnvelope): void
}

// Register before sending: a relay can answer during the same send call.
export function sendWirePublish(host: WirePublishHost, publish: WirePublish): CloudEnvelope {
  const { envelope, machine, pending, refuse, sendDirect } = publish
  const { sender, seq } = envelope
  const ref = { sender, seq, request: typeof publish.request === "string" ? publish.request : null }
  const waiters = pending?.waiters
  const observe = publish.onSealed ? waiters?.observeBotRead : undefined
  if (pending) {
    if (waiters) {
      if (!pending.key || host.readWaiters.get(pending.key) !== waiters) {
        throw refuse("cloud_read_settled", publish.settledMessage ?? "the read settled before it was sent")
      }
      waiters.ref = ref
    }
    pending.registered = {
      ref, machine, key: pending.key || null, ack: pending.ack || null,
      observeBotRead: observe,
    }
    host.pendingBySequence.set(seq, pending.registered)
  }
  observe?.("sealed", undefined, seq)
  publish.onSealed?.(ref)
  try {
    if (sendDirect) sendDirect(envelope)
    else host._send({ type: "publish", envelope })
    observe?.("sent")
  } catch (error) {
    host.pendingBySequence.delete(seq)
    if (waiters) waiters.ref = null
    throw sendDirect ? error : (host.closedFailure || error)
  }
  return envelope
}

export function envelopeProbe(stage: string, routedMachine: string | null = null): EnvelopeProbe {
  return {
    stage, routedMachine, original: null, cause: null,
    senderKeyFound: null, senderKeySource: null, senderKeyLookupMs: null,
    pairing: undefined, pairingSource: null, pairingLookupMs: null, pairingFoundBefore: null,
  }
}

export type WireReceiveHost = Pick<CatalogCloudClient,
  "_machinePairing" | "_compareKeyID" | "_sawAuthenticatedEnvelope" | "_recordReceiveFailure" | "machineOffline">

export async function requireEnvelopePairing(
  host: Pick<WireReceiveHost, "_machinePairing" | "_compareKeyID">, envelope: CloudEnvelope, machine: string, probe: EnvelopeProbe,
  refuse: WireRefusal, missingMessage: string, mismatchMessage: string,
): Promise<MachinePairingRecord> {
  probe.stage = "machine_pairing_lookup"
  const pairing = await host._machinePairing(machine, probe)
  if (!pairing) throw refuse("machine_not_paired", missingMessage)
  probe.stage = "pairing_key_id"
  host._compareKeyID(envelope, machine, pairing.keyID)
  if (pairing.keyID !== envelope.key_id || pairing.senderID !== envelope.sender) {
    throw refuse("unknown_sender", mismatchMessage)
  }
  return pairing
}

// Retained rows advance their own channel floor without lowering the live sender floor.
export function advanceRelaySequence(
  floors: Pick<CatalogCloudClient, "sequenceBySender" | "realignSequenceByChannel">, envelope: CloudEnvelope, realign: boolean, replay: () => Error,
): void {
  const { sender, ch, seq } = envelope
  const previous = floors.sequenceBySender.get(sender)
  if (realign) {
    const key = sender + "\n" + ch
    const channelFloor = floors.realignSequenceByChannel.get(key)
    if (channelFloor !== undefined && seq <= channelFloor) throw replay()
    floors.realignSequenceByChannel.set(key, seq)
  } else if (previous !== undefined && seq <= previous) {
    throw replay()
  }
  if (previous === undefined || seq > previous) floors.sequenceBySender.set(sender, seq)
}

export async function wireMasterKey(key: MachinePairingRecord["masterKey"]): Promise<CryptoKey> {
  return typeof CryptoKey !== "undefined" && key instanceof CryptoKey
    ? key
    : importMasterSecret(key as Exclude<typeof key, CryptoKey>)
}

export async function prepareStatusCommand(
  host: WireCommandHost, machine: string, refuse: WireRefusal, beforePairing?: () => void,
) {
  const { deviceID, devicePrivateKey } = host
  if (!devicePrivateKey || !deviceID) throw refuse("missing_device_key", "the viewer key is unavailable")
  beforePairing?.()
  const pairing = await host._outboundMachinePairing(machine)
  if (!host.nextSequence) throw refuse("cloud_read_unavailable", "no sequence generator is configured")
  const sequence = await host.nextSequence(deviceID)
  if (!Number.isSafeInteger(sequence) || sequence < 0) throw refuse("bad_sequence", "invalid envelope sequence")
  return { sequence, pairing, deviceID, devicePrivateKey }
}

// The frozen sealer validates ctl/. There is no channel AAD, but the Ed25519
// signature must cover the final r/ or termi/ channel on the wire.
export async function sealRenamedCommand(
  fields: Omit<SealEnvelopeFields, "ch" | "ts">, machine: string, channel: string, body: unknown,
  masterKey: MachinePairingRecord["masterKey"], signingKey: CryptoKey,
): Promise<CloudEnvelope> {
  const master = await wireMasterKey(masterKey)
  const envelope = await sealEnvelope(
    { ...fields, ch: "ctl/" + channelSegment(machine), ts: Date.now() }, JSON.stringify(body), master, signingKey)
  envelope.ch = channel
  envelope.sig = bytesBase64(await crypto.subtle.sign(
    { name: "Ed25519" }, signingKey, envelopeSigningBytes(envelope),
  ))
  return envelope
}


export function wireRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : null
}

export function wireText(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined
}

export function wireCount(value: unknown, maximum = Infinity): number | undefined {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 && value <= maximum ? value : undefined
}

export function wireTimeSeconds(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value * 1000 : undefined
}

export function wireEnum<T extends string>(value: unknown, values: ReadonlySet<T>): T | undefined {
  return typeof value === "string" && values.has(value as T) ? value as T : undefined
}
