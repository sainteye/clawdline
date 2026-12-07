import { channelSegment } from "./client-identity.ts"
import {
  base64Bytes,
  bytesBase64,
  envelopeSigningBytes,
  importMasterSecret,
  sealEnvelope,
  type CloudEnvelope,
} from "./crypto.ts"
import type {
  EnvelopeProbe,
  MachinePairingRecord,
  PendingSequenceRegistration,
  PublishPendingContext,
  ReadWaitersGroup,
} from "./refusal-client.d.ts"
import {
  pinnedReadName,
  refused,
  statusChannel,
} from "./status-client-protocol.ts"
import type { StatusClientCarrierHandle, CarrierReadFlight } from "./status-client-carrier.ts"
import type { StatusSnapshotEntry } from "./status-client-reads.ts"
import type { CloudEvent } from "./cloud-client-contract.ts"

const decoder = new TextDecoder()
const GENERATION = /^[0-9a-f]{32}$/u

export interface PinnedReadProof {
  machineID: string
  sessionID: string
  generation: string | null
  read: string
  seq: number | null
  waiters: ReadWaitersGroup | null
}

export interface StatusEnvelopesHost {
  deviceID: string | null
  devicePrivateKey?: CryptoKey | null
  ready?: boolean
  closedFailure?: Error | null
  machineOffline?: Map<string, unknown>
  readWaiters: Map<string, ReadWaitersGroup>
  pendingBySequence: Map<number, PendingSequenceRegistration>
  pinnedReadProofs: Map<string, PinnedReadProof>
  carrierReads: Map<string, CarrierReadFlight>
  sequenceBySender: Map<string, number>
  realignSequenceByChannel: Map<string, number>
  statusSequences: Map<string, number>
  statusSnapshots: Map<string, StatusSnapshotEntry>
  trail: {
    sealed(entry: { sender: string; seq: number; request: string | null; type: string; machine: string }): void
  }

  nextSequence?: ((sender: string) => Promise<number>) | null
  _unsupportedRefusal(machine: string, type: string): Error | null
  _offlineRefusal(machine: string): Error | null
  _outboundMachinePairing(machine: string): Promise<MachinePairingRecord>
  _machinePairing(machine: string, probe?: EnvelopeProbe): Promise<MachinePairingRecord | null>
  _compareKeyID(envelope: CloudEnvelope, machine: string, keyID: string): void
  _observeMachine(machine: string, observedAt: number): void
  _sawAuthenticatedEnvelope(envelope: CloudEnvelope, channel: { kind: string }, machine: string): void
  _recordReceiveFailure(error: unknown, envelope: unknown, realign: boolean, probe?: EnvelopeProbe | Record<string, unknown>): void
  _send(frame: Record<string, unknown>): void
  _emit(event: CloudEvent & Record<string, unknown>): unknown
}

/** Seal and publish a pinned content read onto the read_transcript-authorized r/ channel. */
export async function publishPinnedReadCommand(
  host: StatusEnvelopesHost,
  machine: string,
  type: string,
  body: Record<string, unknown>,
  envelopeClass: "ctl",
  botDirect: boolean,
  pending?: PublishPendingContext,
): Promise<CloudEnvelope> {
  const expectedGen = typeof body?.expected_generation === "string" ? body.expected_generation : null
  const machineList = (type === "sessions.list" || botDirect) && body.session === "__clawdline_machine__" &&
    body.expected_generation === undefined
  if (envelopeClass !== "ctl" || body.machine_id !== machine || typeof body.session !== "string" || !body.session ||
    (!machineList && (!expectedGen || !GENERATION.test(expectedGen))) || !pinnedReadName(type, body)) {
    throw refused("execution_target_required", "an exact Session execution is required")
  }
  const unsupported = host._unsupportedRefusal(machine, type)
  if (unsupported) throw unsupported
  const carrier = pending?.carrier as StatusClientCarrierHandle | undefined
  if (!carrier) {
    const offline = host._offlineRefusal(machine)
    if (offline) throw offline
  }
  if (!host.ready && !carrier) {
    throw host.closedFailure || refused("offline", "the Cloud connection is not ready")
  }
  if (!host.devicePrivateKey || !host.deviceID) throw refused("missing_device_key", "the viewer key is unavailable")
  const pairing = await host._outboundMachinePairing(machine)
  if (!host.nextSequence) throw refused("cloud_read_unavailable", "no sequence generator is configured")
  const sequence = await host.nextSequence(host.deviceID)
  if (!Number.isSafeInteger(sequence) || sequence < 0) throw refused("bad_sequence", "invalid envelope sequence")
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
  }, JSON.stringify({ type, ...body }), master, host.devicePrivateKey)
  // The byte-frozen sealer validates only the older ctl/ vocabulary. Its
  // ciphertext has no channel AAD, so name r/ and sign those exact wire bytes.
  envelope.ch = "r/" + channelSegment(machine)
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
  if (carrier && (!pending?.key || host.carrierReads.get(pending.key)?.waiters !== pending.waiters)) {
    throw refused("cloud_read_settled", "the carrier no longer owns this read")
  }
  if (pending?.key) {
    const proof = host.pinnedReadProofs.get(pending.key)
    if (!proof || proof.waiters !== pending.waiters || proof.machineID !== machine ||
      proof.sessionID !== body.session || proof.generation !== (machineList ? null : expectedGen) ||
      proof.read !== pinnedReadName(type, body)) {
      throw refused("read_reply_mismatch", "the pinned read no longer owns its reply")
    }
    proof.seq = sequence
  }
  if (pending) {
    if (pending.waiters) {
      if (!pending.key || host.readWaiters.get(pending.key) !== pending.waiters) {
        throw refused("cloud_read_settled", "the read settled before it was sent")
      }
      pending.waiters.ref = ref
    }
    pending.registered = {
      ref,
      machine,
      key: pending.key || null,
      ack: pending.ack || null,
      observeBotRead: pending.waiters?.observeBotRead,
    }
    host.pendingBySequence.set(sequence, pending.registered)
  }
  pending?.waiters?.observeBotRead?.("sealed", undefined, sequence)
  host.trail.sealed({ sender: ref.sender, seq: sequence, request: ref.request, type, machine })
  try {
    if (carrier) carrier.send(envelope)
    else host._send({ type: "publish", envelope })
    pending?.waiters?.observeBotRead?.("sent")
  } catch (error) {
    host.pendingBySequence.delete(sequence)
    if (pending?.waiters) pending.waiters.ref = null
    throw carrier ? error : (host.closedFailure || error)
  }
  return envelope
}

/** Verify, decrypt, replay-check, and apply one content-free ss/ status envelope. */
export async function receiveStatusEnvelope(
  host: StatusEnvelopesHost,
  envelope: CloudEnvelope,
  realign: boolean,
): Promise<void> {
  const probe: EnvelopeProbe = {
    stage: "channel_parse",
    original: null,
    cause: null,
    senderKeyFound: null,
    senderKeySource: null,
    senderKeyLookupMs: null,
    routedMachine: null,
    pairing: undefined,
    pairingSource: null,
    pairingLookupMs: null,
    pairingFoundBefore: null,
  }
  try {
    const identity = statusChannel(envelope)
    if (!identity?.machine || !identity.session) throw refused("bad_payload", "the status channel has no identity")
    probe.routedMachine = identity.machine
    probe.stage = "machine_pairing_lookup"
    const pairing = await host._machinePairing(identity.machine, probe)
    if (!pairing) throw refused("machine_not_paired", "this browser is not paired with the status source")
    probe.stage = "pairing_key_id"
    host._compareKeyID(envelope, identity.machine, pairing.keyID)
    if (pairing.keyID !== envelope.key_id || pairing.senderID !== envelope.sender) {
      throw refused("unknown_sender", "status source does not match its pairing")
    }
    probe.stage = "signature_verify"
    const valid = await crypto.subtle.verify(
      { name: "Ed25519" },
      pairing.senderKey,
      base64Bytes(envelope.sig, "sig"),
      envelopeSigningBytes(envelope),
    )
    if (!valid) throw refused("unreadable_envelope", "status signature did not verify")
    probe.stage = "decrypt"
    const master = typeof CryptoKey !== "undefined" && pairing.masterKey instanceof CryptoKey
      ? pairing.masterKey
      : await importMasterSecret(pairing.masterKey as Exclude<typeof pairing.masterKey, CryptoKey>)
    const clear = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: base64Bytes(envelope.nonce, "nonce"), tagLength: 128 },
      master,
      base64Bytes(envelope.ct, "ct"),
    )
    probe.stage = "sequence"
    const sequenceKey = envelope.sender + "\n" + envelope.ch
    const previous = realign ? host.realignSequenceByChannel.get(sequenceKey) : host.sequenceBySender.get(envelope.sender)
    if (previous !== undefined && envelope.seq <= previous) throw refused("replay", "status sequence did not advance")
    if (realign) host.realignSequenceByChannel.set(sequenceKey, envelope.seq)
    if ((host.sequenceBySender.get(envelope.sender) ?? -1) < envelope.seq) {
      host.sequenceBySender.set(envelope.sender, envelope.seq)
    }
    probe.stage = "payload"
    const payload = JSON.parse(decoder.decode(clear)) as Record<string, unknown> | null
    const key = JSON.stringify([identity.machine, identity.session])
    if ((host.statusSequences.get(key) ?? -1) > envelope.seq) return
    host.statusSequences.set(key, envelope.seq)
    host._observeMachine(identity.machine, envelope.ts)
    if (!realign) host.machineOffline?.delete(identity.machine)
    if (payload === null || payload?.deleted === true) host.statusSnapshots.delete(key)
    else host.statusSnapshots.set(key, { identity, payload, observedAt: envelope.ts, sequence: envelope.seq })
    host._sawAuthenticatedEnvelope(envelope, { kind: "session_status" }, identity.machine)
    host._emit({ type: "session_status", identity, envelope, realign })
  } catch (error) {
    host._recordReceiveFailure(error, envelope, realign, probe)
    throw error
  }
}
