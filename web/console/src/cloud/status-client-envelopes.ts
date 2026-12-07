import { channelSegment } from "./client-identity.ts"
import {
  base64Bytes,
  envelopeSigningBytes,
  type CloudEnvelope,
} from "./crypto.ts"
import type {
  CatalogCloudClient,
  PublishPendingContext,
  ReadWaitersGroup,
} from "./refusal-client.d.ts"
import {
  pinnedGeneration,
  pinnedReadName,
  refused,
  statusChannel,
} from "./status-client-protocol.ts"
import type { StatusClientCarrierHandle, CarrierReadFlight } from "./status-client-carrier.ts"
import type { StatusSnapshotEntry } from "./status-client-reads.ts"

import {
  advanceRelaySequence, envelopeProbe, prepareStatusCommand, requireEnvelopePairing, sealRenamedCommand,
  sendWirePublish, wireMasterKey, type WireCommandHost, type WireReceiveHost,
} from "./cloud-wire-shared.ts"

const decoder = new TextDecoder()

export interface PinnedReadProof {
  machineID: string
  sessionID: string
  generation: string | null
  read: string
  seq: number | null
  waiters: ReadWaitersGroup | null
}

type EnvelopeClient = Pick<CatalogCloudClient,
  "sequenceBySender" | "realignSequenceByChannel" | "trail" | "_unsupportedRefusal" | "_observeMachine" | "_emit">

export interface StatusEnvelopesHost extends WireCommandHost, WireReceiveHost, EnvelopeClient {
  pinnedReadProofs: Map<string, PinnedReadProof>
  carrierReads: Map<string, CarrierReadFlight>
  statusSequences: Map<string, number>
  statusSnapshots: Map<string, StatusSnapshotEntry>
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
  const session = body?.session
  const generation = typeof session === "string"
    ? pinnedGeneration(type, session, body.expected_generation, botDirect, true) : undefined
  const read = pinnedReadName(type, body)
  if (envelopeClass !== "ctl" || body?.machine_id !== machine || !session || generation === undefined || !read) {
    throw refused("execution_target_required", "an exact Session execution is required")
  }
  const unsupported = host._unsupportedRefusal(machine, type)
  if (unsupported) throw unsupported
  const carrier = pending?.carrier as StatusClientCarrierHandle | undefined
  if (!carrier) {
    const offline = host._offlineRefusal(machine)
    if (offline) throw offline
    if (!host.ready) throw host.closedFailure || refused("offline", "the Cloud connection is not ready")
  }
  const { sequence, pairing, deviceID, devicePrivateKey } =
    await prepareStatusCommand(host, machine, refused)
  const envelope = await sealRenamedCommand({
    seq: sequence, class: "ctl", key_id: pairing.keyID, sender: deviceID,
  }, machine, "r/" + channelSegment(machine), { type, ...body }, pairing.masterKey, devicePrivateKey)
  if (carrier && (!pending?.key || host.carrierReads.get(pending.key)?.waiters !== pending.waiters)) {
    throw refused("cloud_read_settled", "the carrier no longer owns this read")
  }
  if (pending?.key) {
    const proof = host.pinnedReadProofs.get(pending.key)
    if (!proof || proof.waiters !== pending.waiters || proof.machineID !== machine ||
      proof.sessionID !== session || proof.generation !== generation || proof.read !== read) {
      throw refused("read_reply_mismatch", "the pinned read no longer owns its reply")
    }
    proof.seq = sequence
  }
  return sendWirePublish(host, {
    envelope, machine, request: body.request, pending, refuse: refused,
    onSealed: (ref) => host.trail.sealed({ ...ref, type, machine }),
    sendDirect: carrier && ((sealed) => carrier.send(sealed)),
  })
}

/** Verify, decrypt, replay-check, and apply one content-free ss/ status envelope. */
export async function receiveStatusEnvelope(
  host: StatusEnvelopesHost,
  envelope: CloudEnvelope,
  realign: boolean,
): Promise<void> {
  const probe = envelopeProbe("channel_parse")
  try {
    const identity = statusChannel(envelope)
    if (!identity?.machine || !identity.session) throw refused("bad_payload", "the status channel has no identity")
    probe.routedMachine = identity.machine
    const pairing = await requireEnvelopePairing(host, envelope, identity.machine, probe, refused,
      "this browser is not paired with the status source", "status source does not match its pairing")
    probe.stage = "signature_verify"
    const valid = await crypto.subtle.verify(
      { name: "Ed25519" },
      pairing.senderKey,
      base64Bytes(envelope.sig, "sig"),
      envelopeSigningBytes(envelope),
    )
    if (!valid) throw refused("unreadable_envelope", "status signature did not verify")
    probe.stage = "decrypt"
    const master = await wireMasterKey(pairing.masterKey)
    const clear = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: base64Bytes(envelope.nonce, "nonce"), tagLength: 128 },
      master,
      base64Bytes(envelope.ct, "ct"),
    )
    probe.stage = "sequence"
    advanceRelaySequence(host, envelope, realign, () => refused("replay", "status sequence did not advance"))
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
