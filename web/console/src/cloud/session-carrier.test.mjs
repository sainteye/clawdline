// Session reads on the viewer's direct carrier: the subscription they do not
// spend, and every way the carrier can fail ending on the relay.
import { test } from "node:test"
import assert from "node:assert/strict"
import { StatusCloudClient } from "./status-client.ts"
import { bytesBase64, importMasterSecret, sealEnvelope } from "./crypto.ts"
import { accessProblemAfterRead, machineAccessProblem } from "./state.ts"

const genA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
/** Lets the reader's own promise chain run: a carrier publish and its fallback are both async. */
const flush = () => new Promise((resolve) => setImmediate(resolve))
const KEY = "m\u0000s\u0000transcript"

/** A client with the fields the carrier path touches, and a carrier it may or may not have. */
function carrierClient(carrier) {
  const client = Object.create(StatusCloudClient.prototype)
  const sent = []
  const subscribed = []
  Object.assign(client, {
    ready: true, retired: false, deviceID: "viewer", allowWrites: true, now: () => 1000,
    readTimeoutMs: 60_000, subscriptionLimit: 8, subscriptionIdleMs: 30_000,
    readWaiters: new Map(), pinnedReadProofs: new Map(), pendingBySequence: new Map(),
    carrierReads: new Map(), carrierSequences: new Map(), carrierCapabilities: new Map(),
    carrierRowSequences: new Map(),
    carrierWatched: new WeakMap(), carrierMachines: new Set(),
    machineOffline: new Map(), machineLacks: new Map(),
    orchestratorSnapshots: new Map(), machineDescriptors: new Map(), macCapabilities: new Map(),
    socketSubscriptions: new Map(), subscriptionHolds: new Map(), pendingSubscriptions: new Set(),
    resubscribes: new Map(), transcriptSnapshots: new Map(), sessionSequenceByKey: new Map(),
    listeners: new Set(), trail: { sealed() { }, step() { }, refused() { } },
    timers: [], sent, subscribed,
    setTimeout(fn, ms) { client.timers.push({ fn, ms }); return client.timers.length },
    clearTimeout(id) { client.timers[id - 1] = null },
    _sendSubscriptionFrame(type, channels) { subscribed.push({ type, channels }) },
    _observeMachine() { },
    readContentCapabilities: new Map(),
    classicSessionMachine: null, classicSessionReads: new Map(),
    // The one seam these tests stand in for: everything above it is the real reader.
    async _publishCommand(machine, type, body, envelopeClass, pending) {
      sent.push({ machine, type, body, carrier: pending?.carrier ?? null, key: pending?.key ?? null })
      if (client.publishFails) { client.publishFails = false; throw Object.assign(new Error("gone"), { code: "carrier_closed" }) }
      // What the real publisher leaves behind: a sequence registered for its ACK.
      const ref = { sender: "viewer", seq: sent.length }
      if (pending?.waiters) pending.waiters.ref = ref
      client.pendingBySequence.set(ref.seq, { ref, machine, key: pending?.key ?? null, ack: null })
    },
  })
  client.useDirectCarriers(carrier ? { for: () => carrier } : null)
  return client
}

/** A carrier that is open and records what was written to it. */
function openCarrier() {
  const down = []
  const interrupted = []
  return {
    open: true, interrupted: false, written: [], down, closed: null, generation: 1,
    get readReady() { return this.open && !this.interrupted },
    whenDown(listener) { down.push(listener); return () => { } },
    whenReadInterrupted(listener) { interrupted.push(listener); return () => { } },
    interrupt() {
      this.interrupted = true
      for (const listener of [...interrupted]) listener()
    },
    send(envelope) { this.written.push(envelope) },
    async ensure() { return this.open },
    current() { return this.open ? {} : null },
    // The real carrier's close: the channel goes, and everyone waiting on it is told once.
    close(code = "carrier_closed") {
      if (this.closed) return
      this.closed = code
      this.open = false
      for (const listener of [...down]) listener(code)
    },
    failed(generation, code) { if (generation === this.generation) this.close(code) },
  }
}

/** The carrier path with real envelopes: everything but the pairing and the snapshot is the reader's own. */
async function sealedClient() {
  const signing = await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])
  const raw = new Uint8Array(32).fill(7)
  const masterKey = await importMasterSecret(raw)
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  const applied = []
  Object.assign(client, {
    _machinePairing: async () => ({ masterKey, keyID: "mk", senderKey: signing.publicKey, senderID: "m" }),
    _compareKeyID() { },
    _sawAuthenticatedEnvelope() { },
    _applySnapshot(channel, payload, envelope, realign) {
      if (channel.kind === "session") { applied.push(["row", channel.session, realign]); return }
      applied.push([channel.kind, payload?.read])
    },
    _recordReceiveFailure(error) { applied.push(["failed", error.code ?? error.message]) },
  })
  const envelope = (seq, read) => sealEnvelope({ ch: "t/m/s", seq, ts: 1, class: "stream",
    key_id: "mk", sender: "m" }, JSON.stringify({ read, status: 200 }), masterKey, signing.privateKey)
  /** A rich Session row as the relay would deliver it, with the relay's own envelope number. */
  const row = (session, seq, body = { session: { id: session, label: "a row" }, at: 1 }) =>
    sealEnvelope({ ch: "s/m/" + session, seq, ts: 1, class: "stream", key_id: "mk", sender: "m" },
      JSON.stringify(body), masterKey, signing.privateKey)
  return { client, carrier, applied, envelope, row, masterKey, signing, raw }
}

const read = (client) => client._read({ machine: "m", session: "s" }, "transcript",
  { machine_id: "m", expected_generation: genA }, "transcript", 30_000, {})

test("a read on an open carrier spends no relay subscription channel", async () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  const answer = read(client)
  assert.equal(client.carrierReads.size, 1)
  await flush()
  assert.deepEqual([...client.subscribed], [], "the carrier read subscribed to a relay channel")
  assert.equal(client.subscriptionHolds.size, 0)
  assert.equal(client.socketSubscriptions.size, 0)
  assert.deepEqual(client.sent.map((row) => [row.type, row.carrier === carrier]), [["transcript", true]])
  client._settleRead(KEY, { entries: [] }, null)
  assert.deepEqual(await answer, { entries: [] })

  // Nothing is left behind: the next read of the same session is not refused as busy, and the
  // flight the carrier was given does not outlive the answer it was waiting for.
  assert.equal(client.readWaiters.size, 0)
  assert.equal(client.pendingBySequence.size, 0)
  assert.equal(client.carrierReads.size, 0)
})

test("a cold read finishes on the relay before trying a carrier, and a refused read does not open one", { timeout: 5_000 }, async () => {
  const carrier = openCarrier()
  carrier.open = false
  let offers = 0
  const warmed = Promise.withResolvers()
  carrier.ensure = async () => {
    offers++
    warmed.resolve()
    return false
  }
  const client = carrierClient(carrier)

  const first = read(client)
  await flush()
  assert.equal(offers, 0, "carrier negotiation competed with the foreground read")
  assert.equal(client.sent.length, 1)
  assert.equal(client.sent[0].carrier, null)
  client._settleRead(KEY, { entries: ["from relay"] }, null)
  assert.deepEqual(await first, { entries: ["from relay"] })
  await warmed.promise
  assert.equal(offers, 1, "a successful read must warm the optional path once")

  const failed = read(client)
  await flush()
  client._settleRead(KEY, null, Object.assign(new Error("refused"), { code: "cloud_read_unavailable" }))
  await assert.rejects(failed, /refused/)
  await new Promise((resolve) => setTimeout(resolve, 0))
  assert.equal(offers, 1, "a refused read opened another carrier")
})

test("transcriptForGeneration delivers foreground rows before warming an unopened carrier", { timeout: 5_000 }, async () => {
  const carrier = openCarrier()
  carrier.open = false
  const order = []
  const warmed = Promise.withResolvers()
  carrier.ensure = async () => {
    order.push("carrier_warm")
    warmed.resolve()
    return false
  }
  const client = carrierClient(carrier)
  client.pinnedTranscriptFlights = new Map()
  const destination = { machineID: "m", sessionID: "s", executionGeneration: "0123456789abcdef0123456789abcdef" }
  const controller = new AbortController()

  const pending = client.transcriptForGeneration(destination, controller.signal)
  await flush()
  assert.deepEqual(order, [])
  client._settleRead(KEY, { entries: ["from relay"] }, null)
  const page = await pending
  order.push("transcript_delivered")
  assert.deepEqual(page, { entries: ["from relay"] })
  await warmed.promise
  assert.deepEqual(order, ["transcript_delivered", "carrier_warm"])
})

test("fault injection: a carrier that dies holding a read has it asked again on the relay", async () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  const answer = read(client)
  await flush()
  assert.equal(client.sent.length, 1)
  const timers = client.timers.filter(Boolean).length

  // The channel is gone with the request already written to it. A read has no effect, so it is
  // asked again rather than failed: the page is never told "could not read".
  carrier.open = false
  for (const listener of carrier.down) listener("carrier_closed")
  await flush()
  assert.deepEqual([...client.subscribed], [{ type: "subscribe", channels: ["t/m/s"] }])
  assert.deepEqual(client.sent.map((row) => row.carrier === null), [false, true],
    "the second ask did not go to the relay")
  assert.equal(client.carrierReads.size, 0)
  assert.equal(client.timers.filter(Boolean).length, timers,
    "the fallback started a second timeout, so a carrier read could wait twice as long")
  assert.equal(client.pendingBySequence.size, 1, "the spent carrier sequence is still waiting for a relay ACK")
  client._settleRead(KEY, { entries: ["from the relay"] }, null)
  assert.deepEqual(await answer, { entries: ["from the relay"] })
})

test("a temporary ICE interruption sends reads over the relay and keeps the same carrier", async () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  const waiting = read(client)
  await flush()
  assert.equal(client.sent[0].carrier, carrier)
  const timer = client.readWaiters.get(KEY).timer

  carrier.interrupt()
  await flush()
  assert.deepEqual(client.sent.map((row) => row.carrier), [carrier, null])
  assert.equal(client.readWaiters.get(KEY).timer, timer)
  assert.equal(carrier.closed, null)
  client._settleRead(KEY, { entries: ["fallback"] }, null)
  assert.deepEqual(await waiting, { entries: ["fallback"] })

  const during = read(client)
  await flush()
  assert.equal(client.sent.at(-1).carrier, null)
  client._settleRead(KEY, { entries: ["during loss"] }, null)
  await during

  carrier.interrupted = false
  const after = read(client)
  await flush()
  assert.equal(client.sent.at(-1).carrier, carrier)
  client._settleRead(KEY, { entries: ["same carrier"] }, null)
  assert.deepEqual(await after, { entries: ["same carrier"] })
})

test("a read moved to the relay cannot publish on the old carrier after signing", { timeout: 10_000 }, async () => {
  const { client, carrier, masterKey, signing } = await sealedClient()
  let releasePairing
  const heldPairing = new Promise((resolve) => { releasePairing = resolve })
  let pairingCalls = 0
  let sequence = 100
  let finishDirect
  const directFinished = new Promise((resolve) => { finishDirect = resolve })
  let publishRelay
  const relayPublished = new Promise((resolve) => { publishRelay = resolve })
  Object.assign(client, {
    devicePrivateKey: signing.privateKey,
    nextSequence: async () => ++sequence,
    _outboundMachinePairing: async () => {
      if (++pairingCalls === 1) await heldPairing
      return { keyID: "mk", masterKey }
    },
    _send: (frame) => publishRelay(frame.envelope),
    async _publishCommand(...args) {
      try { return await StatusCloudClient.prototype._publishCommand.call(this, ...args) }
      finally { if (args[4]?.carrier) finishDirect() }
    },
  })
  const answer = read(client)
  await flush()
  carrier.interrupt()
  const relayEnvelope = await relayPublished
  releasePairing()
  await directFinished
  assert.equal(carrier.written.length, 0)
  assert.equal(client.pinnedReadProofs.get(KEY).seq, relayEnvelope.seq)
  client._settleRead(KEY, { entries: ["relay owns the read"] }, null)
  assert.deepEqual(await answer, { entries: ["relay owns the read"] })
})

test("a temporarily interrupted read stays pending when the relay has no subscription room", async () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  const answer = read(client)
  await flush()
  client._subscriptionRoom = () => new Error("relay full")
  carrier.interrupt()
  await flush()
  assert.equal(client.sent.length, 1)
  assert.equal(client.carrierReads.has(KEY), true)
  assert.equal(client.readWaiters.has(KEY), true)
  carrier.interrupted = false
  client._settleRead(KEY, { entries: ["recovered carrier"] }, null)
  assert.deepEqual(await answer, { entries: ["recovered carrier"] })
})

test("fault injection: a carrier that refuses the write loses nothing", async () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  client.publishFails = true
  const answer = read(client)
  await flush()
  assert.deepEqual([...client.subscribed], [{ type: "subscribe", channels: ["t/m/s"] }])
  assert.equal(client.sent.length, 2)
  assert.equal(client.sent[1].carrier, null)
  client._settleRead(KEY, { entries: [] }, null)
  assert.deepEqual(await answer, { entries: [] })
})

test("a machine that says nothing about carriers is never offered one, and its reads take the relay", async () => {
  const carrier = openCarrier()
  carrier.open = false
  carrier.current = () => null
  const client = carrierClient(carrier)
  assert.equal(client.carrierSupported("m"), false)
  assert.equal(client._machineImplements("m", "carrier-offer"), "no")

  // An older daemon publishes no flag at all, so a new page never sends it an offer.
  client._emit({ type: "orchestrator", machine: "m", data: { at: 1, machine: { read_content_v1: true } } })
  assert.equal(client.carrierSupported("m"), false)
  client._emit({ type: "orchestrator", machine: "m", data: { at: 2, machine: { session_carrier_v1: true } } })
  assert.equal(client.carrierSupported("m"), true)
  assert.equal(client._machineImplements("m", "carrier-offer"), "yes")

  // While the carrier is not open the read goes over the relay, with its subscription.
  read(client)
  await flush()
  assert.deepEqual([...client.subscribed], [{ type: "subscribe", channels: ["t/m/s"] }])
  assert.equal(client.sent[0].carrier, null)
})

test("the carrier numbers its envelopes apart from the relay, so a low one is not a replay", async () => {
  const { client, applied, envelope, masterKey, signing, raw } = await sealedClient()

  // The relay's sender sequence is far ahead; the carrier's own starts at one.
  client.sequenceBySender = new Map([["m", 900]])
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 1)
  await client.receiveCarrierEnvelope("m", await envelope(2, "info.full"), 1)
  assert.deepEqual(applied, [["transcript", "transcript"], ["transcript", "info.full"]])

  // Its own sequence still has to advance.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await envelope(2, "transcript"), 1)
  assert.deepEqual(applied, [["failed", "replay"]])

  // A channel the carrier may not carry is refused whatever its signature says. The machine's
  // descriptor is one of them: it is how a page learns what the machine can do, and it stays on
  // the road that reaches a page with no carrier at all.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await sealEnvelope({ ch: "orch/m", seq: 9, ts: 1,
    class: "stream", key_id: "mk", sender: "m" }, "{}", masterKey, signing.privateKey), 1)
  assert.deepEqual(applied, [["failed", "bad_channel"]])
  assert.equal(bytesBase64(raw).length, 44)
})

test("a carrier the page replaced counts from one again, and its answers are not replays", async () => {
  const { client, applied, envelope } = await sealedClient()

  // Two answers on the carrier this page opened first.
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 1)
  await client.receiveCarrierEnvelope("m", await envelope(2, "info.full"), 1)
  assert.deepEqual(applied, [["transcript", "transcript"], ["transcript", "info.full"]])

  // That channel died without this page hearing it go, and the page opened another. The machine
  // counts per peer, so the new channel's first answer is number one again. Measured on
  // 2026-10-11: a floor kept per machine read it as a replay, the answer was dropped, and the
  // read that was waiting for it timed out on a carrier that was open — which nothing falls
  // back from, because nothing had failed.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 2)
  assert.deepEqual(applied, [["transcript", "transcript"]])

  // The channel that was replaced cannot push the floor back under the one in use.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await envelope(9, "transcript"), 1)
  assert.deepEqual(applied, [["failed", "replay"]])

  // And the one in use still has to advance.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 2)
  assert.deepEqual(applied, [["failed", "replay"]])
})

test("fault injection: a carrier whose answer this page cannot accept is closed, and the read is asked again on the relay", async () => {
  const { client, carrier, applied, envelope } = await sealedClient()
  const answer = read(client)
  await flush()
  assert.equal(client.sent.length, 1)
  assert.equal(client.sent[0].carrier, carrier)

  // The machine's pairing is gone from under this page, so what the carrier delivers cannot be
  // opened. An open carrier whose envelopes this page refuses answers no read ever again, so it
  // is closed rather than left in place: closing it is what tells the machine, and what hands
  // every read it was holding back to the relay.
  client._machinePairing = async () => null
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 1)
  await flush()
  assert.deepEqual(applied, [["failed", "machine_not_paired"]])
  assert.equal(carrier.closed, "carrier_unusable")
  assert.deepEqual([...client.subscribed], [{ type: "subscribe", channels: ["t/m/s"] }])
  assert.deepEqual(client.sent.map((row) => row.carrier === null), [false, true],
    "the read was not asked again on the relay")
  client._settleRead(KEY, { entries: ["from the relay"] }, null)
  assert.deepEqual(await answer, { entries: ["from the relay"] })
})

test("a client that renews its credentials lets go of its carrier, so the machine hears it go", () => {
  const carrier = openCarrier()
  const client = carrierClient(carrier)
  Object.assign(client, {
    handlers: null, readyWaiters: [],
    _forgetSocketSubscriptions() { }, _disarmViewerEvents() { }, _closeTabChannel() { },
    _settleReady() { }, _endSessionRecovery() { }, _failAllReads() { },
  })
  assert.ok(client._carrierFor("m"))

  // A renewal hands the page to a replacement client, which opens its own carrier. The machine
  // keeps one carrier per viewer and has no idle bound, so the retired client's channel has to
  // go with it: measured on 2026-10-11, a channel left behind by a renewal was still held by the
  // machine, and the replacement's offer was refused as busy.
  client.retire()
  assert.equal(carrier.closed, "carrier_client_retired")
  assert.equal(client.retired, true)
})

test("a Session row the machine copies onto the carrier needs no subscription at all", async () => {
  const { client, carrier, applied, row } = await sealedClient()

  // The row the page would otherwise have to subscribe for, two sessions at a time. It arrives
  // as the machine published it — the relay's own envelope, number and seal — because the store
  // compares that number against the relay's, and it is not a realignment: the machine is
  // publishing now, which is the whole reason the copy exists.
  await client.receiveCarrierEnvelope("m", await row("s2", 40), 1)
  assert.deepEqual(applied, [["row", "s2", false]])
  assert.deepEqual([...client.subscribed], [], "a carried row spent a relay subscription")
  assert.equal(client.socketSubscriptions.size, 0)
  assert.equal(carrier.closed, null)

  // The whole-list channel is not one of them. An inventory this page believed would delete
  // every row it does not name, and it is the older recovery this list does not use.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await row("__clawdline_inventory_v1__", 41), 1)
  assert.deepEqual(applied, [["failed", "bad_channel"]])

  // Nothing waits for a row, the relay is still publishing it, and this page can still ask for
  // one itself, so a row it cannot use does not take the carrier — and the reads — down with it.
  assert.equal(carrier.closed, null)
  assert.equal(client.carrierReads.size, 0)
})

test("a copied row and the carrier's own answers do not share one sequence floor", async () => {
  const { client, applied, envelope, row } = await sealedClient()

  // A row carries the relay's number, which is as high as that machine has ever published; an
  // answer carries the carrier's own, which starts at one for every channel. One floor for both
  // would let the first row refuse every answer after it as a replay.
  await client.receiveCarrierEnvelope("m", await row("s2", 5000), 1)
  await client.receiveCarrierEnvelope("m", await envelope(1, "transcript"), 1)
  await client.receiveCarrierEnvelope("m", await envelope(2, "info.full"), 1)
  assert.deepEqual(applied, [["row", "s2", false], ["transcript", "transcript"], ["transcript", "info.full"]])

  // Each carried channel keeps its own floor, so one session's rows cannot hold back another's.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await row("s3", 12), 1)
  await client.receiveCarrierEnvelope("m", await row("s2", 5001), 1)
  assert.deepEqual(applied, [["row", "s3", false], ["row", "s2", false]])

  // A row the page has already applied is still refused, and a replaced channel does not reset
  // it: the relay's numbers belong to the machine, not to the road the copy took.
  applied.length = 0
  await client.receiveCarrierEnvelope("m", await row("s2", 5001), 2)
  assert.deepEqual(applied, [["failed", "replay"]])
})

test("a copied row lands in the list the relay's own row would have filled", async () => {
  const { client, row } = await sealedClient()
  // Everything the reader's own snapshot store needs, and the store itself is the real one.
  Object.assign(client, {
    handlers: null, sessionSnapshots: new Map(), sessionKeysHeard: new Set(),
    sessionInventoryByMachine: new Map(), inventoriesHeard: new Set(), sessionRecovery: new Map(),
    openedDetails: new Set(), detailSnapshots: new Map(), statusSnapshots: new Map(),
    statusSequences: new Map(), sessionsAtMs: 0,
  })
  delete client._applySnapshot

  await client.receiveCarrierEnvelope("m", await row("s2", 40), 1)
  assert.deepEqual(client.sessionSnapshots.get("m\u0000s2"), { id: "s2", label: "a row",
    machine: "m", session: "s2", identity: { machine: "m", session: "s2" } })
  assert.equal(client.sessionSequenceByKey.get("m\u0000s2"), 40)

  // The relay publishes the same envelope on its own road, so the copy cannot be what stops the
  // original from being applied: the store compares the relay's number and lands on the same row.
  await client._applySnapshot({ kind: "session", machine: "m", session: "s2" },
    { session: { id: "s2", label: "a row" }, at: 1 }, { seq: 40, ts: 1 }, true)
  assert.equal(client.sessionSnapshots.get("m\u0000s2").label, "a row")
  await client._applySnapshot({ kind: "session", machine: "m", session: "s2" },
    { session: { id: "s2", identity: "protocol", backend: "owned" }, at: 1 }, { seq: 41, ts: 1 }, true)
  const native = client.sessionSnapshots.get("m\u0000s2")
  assert.equal(native.sessionBinding, "protocol")
  assert.deepEqual(native.identity, { machine: "m", session: "s2" })
  assert.equal(native.backend, "owned")
})

test("fault injection: a read takes the carrier while this page's own socket is between connections", { timeout: 10_000 }, async () => {
  const { client, carrier, masterKey, signing } = await sealedClient()
  // The real publisher this time, because the refusal being tested is inside it.
  delete client._publishCommand
  Object.assign(client, {
    ready: false, devicePrivateKey: signing.privateKey,
    nextSequence: async () => 11,
    _outboundMachinePairing: async () => ({ keyID: "mk", masterKey }),
  })

  // Measured on 2026-10-11 at 08:39: while this page renewed its relay credentials, three reads
  // in a row were refused `offline` in under a second. A read on an open carrier never touches
  // the relay, so the socket being between connections is not its failure.
  //
  // WebCrypto completes on its own thread pool. Observe the send itself rather than
  // exhausting a fixed number of event-loop turns before the crypto worker finishes.
  const published = new Promise((resolve) => {
    const send = carrier.send.bind(carrier)
    carrier.send = (envelope) => { send(envelope); resolve() }
  })
  const answer = read(client)
  await Promise.race([published, answer.then(() => {
    throw new Error("read settled before its carrier published")
  })])
  assert.equal(carrier.written.length, 1, "the read was refused instead of taking the open carrier")
  assert.equal(carrier.written[0].ch, "r/m")
  assert.deepEqual([...client.subscribed], [], "the carrier read subscribed to a relay channel")
  client._settleRead(KEY, { entries: ["from the carrier"] }, null)
  assert.deepEqual(await answer, { entries: ["from the carrier"] })

  // Without a carrier there is nothing to read on, and the refusal stands.
  carrier.close("gone for this test")
  await assert.rejects(read(client), (error) => error.code === "offline")
})

test("same-network enable waits for a confirmed receipt before retiring its suggestion", async () => {
  const carrier = openCarrier()
  carrier.canEnableSameNetwork = true
  carrier.sameNetworkEnabled = () => { carrier.canEnableSameNetwork = false }
  const client = carrierClient(carrier)
  client.machineDescriptor = () => ({ machine: { commands: ["direct-local-network-enable"], operation_allowed: true } })
  assert.equal(client.sameNetworkAvailable("m"), true)
  client._machineRequestAs = async () => { throw new Error("lost receipt") }
  await assert.rejects(client.enableSameNetwork("m"), /lost receipt/)
  assert.equal(client.sameNetworkAvailable("m"), true)
  client._machineRequestAs = async () => ({ direct_local_network: false })
  await assert.rejects(client.enableSameNetwork("m"), /confirm/)
  assert.equal(client.sameNetworkAvailable("m"), true)
  client._machineRequestAs = async (request, machine, word, body, kind) => {
    assert.equal(machine, "m")
    assert.equal(word, "direct-local-network-enable")
    assert.equal(kind, "action")
    assert.deepEqual(body, {})
    return { direct_local_network: true }
  }
  await client.enableSameNetwork("m")
  assert.equal(client.sameNetworkAvailable("m"), false)
})


test("concurrent carrier replies keep arrival order when the first key lookup is slow", async () => {
  const { client, carrier, applied, envelope } = await sealedClient()
  const first = await envelope(1, "image.first")
  const second = await envelope(2, "image.second")
  const pairing = client._machinePairing.bind(client)
  let release
  const held = new Promise((resolve) => { release = resolve })
  let calls = 0
  client._machinePairing = async (...args) => {
    if (++calls === 1) await held
    return pairing(...args)
  }
  const one = client.receiveCarrierEnvelope("m", first, 1)
  const two = client.receiveCarrierEnvelope("m", second, 1)
  await flush()
  release()
  await Promise.all([one, two])
  assert.deepEqual(applied, [["transcript", "image.first"], ["transcript", "image.second"]])
  assert.equal(carrier.closed, null)
})


test("a stalled authentication queue is bounded and drains without leaking held bytes", async () => {
  const { client, carrier, envelope } = await sealedClient()
  let release
  const held = new Promise((resolve) => { release = resolve })
  const origPairing = client._machinePairing.bind(client)
  const failedCodes = []
  const origFailed = carrier.failed.bind(carrier)
  carrier.failed = (generation, code) => {
    failedCodes.push(code)
    return origFailed(generation, code)
  }
  client._machinePairing = async (...args) => {
    await held
    return origPairing(...args)
  }
  const raws = await Promise.all(Array.from({ length: 33 }, (_, i) => envelope(i + 1, "transcript")))
  const reads = raws.map((raw) => client.receiveCarrierEnvelope("m", raw, 1))
  assert.equal(client.carrierReceiveRows, 32)
  assert.equal(carrier.closed, "carrier_receive_full")
  release()
  await Promise.all(reads)
  assert.equal(client.carrierReceiveRows, 0)
  assert.equal(client.carrierReceiveBytes, 0)
  assert.equal(client.carrierReceiveQueues.size, 0)
  assert.deepEqual(failedCodes, ["carrier_receive_full"])
})

test("stop and retire cancel status recoveries and close carriers without triggering relay fallback", async () => {
  const { client, carrier } = await sealedClient()
  Object.assign(client, {
    handlers: null, readyWaiters: [],
    _forgetSocketSubscriptions() { }, _disarmViewerEvents() { }, _closeTabChannel() { },
    _settleReady() { }, _endSessionRecovery() { }, _failAllReads() { },
  })
  let relayFallbackCalls = 0
  client._carrierFor("m")
  client._relayAfterCarrier = () => { relayFallbackCalls++ }
  let recoveryFinished = false
  client.statusRecoveries ??= new Map()
  client.statusRecoveries.set("ss/m/s1", { finish: () => { recoveryFinished = true; client.statusRecoveries.delete("ss/m/s1") } })
  client.carrierReads.set("read:1", { identity: { machine: "m", session: "s1" } })

  client.stop()
  assert.equal(recoveryFinished, true)
  assert.equal(client.statusRecoveries.size, 0)
  assert.equal(carrier.closed, "carrier_client_stopped")
  assert.equal(relayFallbackCalls, 0)
})

function machineReads() {
  const client = carrierClient(null)
  client.carrierCapabilities.set("m", { supported: true })
  client.orchestratorSnapshots.set("m", { machine: { commands: ["project-assistants.list"] } })
  const events = []
  client.events(event => events.push(event))
  const channel = { kind: "transcript", machine: "m", session: "__clawdline_machine__" }
  function receive(payload) {
    client._applySnapshot(channel, payload, { seq: events.length + 1 }, false)
    return events.at(-1)
  }
  return {
    client, events,
    offer: request => client.publishCarrierOffer("m", {
      request, connection: "direct", keyID: "key", key: new Uint8Array(32), sdp: "v=0",
    }),
    list: request => client._machineRequestAs(request, "m", "project-assistants.list", {}, "read"),
    refuse: read => receive({ read, status: 403, error: { code: "machine_pairing_required", message: "Pairing required" } }),
    reply: (read, body) => receive({ read, status: 200, body }),
  }
}

test("a refused carrier offer leaves Bot access on the relay while a real roster refusal still applies", async () => {
  const reads = machineReads()
  const offer = reads.offer("offer")
  const list = reads.list("list")
  await flush()
  const direct = reads.refuse("read:offer")
  await assert.rejects(offer, { code: "machine_pairing_required" })
  assert.equal(machineAccessProblem(direct), null, "a direct-only refusal must not revoke Bots")
  const roster = reads.refuse("action:list")
  await assert.rejects(list, { code: "machine_pairing_required" })
  const problem = machineAccessProblem(roster)
  assert.equal(problem?.machine, "m")
  assert.equal(problem?.code, "machine_pairing_required", "legacy sibling replies still belong to their request")
})

test("only the successful roster read clears a machine warning when the carrier also answers", async () => {
  const reads = machineReads()
  const held = { machine: "m", code: "capability_denied" }
  const offer = reads.offer("open")
  const list = reads.list("bots")
  await flush()
  const direct = reads.reply("read:open", { carrier: "direct", sdp_sealed: "answer" })
  assert.equal((await offer).sdpSealed, "answer")
  assert.equal(accessProblemAfterRead(held, direct), held)
  const roster = reads.reply("read:bots", { bots: [] })
  assert.deepEqual(await list, { bots: [] })
  assert.equal(accessProblemAfterRead(held, roster), null)
})

test("a carrier timeout stays with the offer and a late reply cannot clear an access warning", async () => {
  const reads = machineReads()
  const offer = reads.offer("slow")
  await flush()
  reads.client.timers[0].fn()
  await assert.rejects(offer, { code: "cloud_read_timeout" })
  assert.deepEqual(reads.events.map(event => machineAccessProblem(event)).filter(Boolean), [])
  const held = { machine: "m", code: "capability_denied" }
  assert.equal(accessProblemAfterRead(held, reads.reply("read:slow", {})), held)
})

test("other viewers' machine replies cannot change this page's access", () => {
  const reads = machineReads()
  const held = { machine: "m", code: "capability_denied" }
  assert.equal(machineAccessProblem(reads.refuse("read:another")), null)
  assert.equal(accessProblemAfterRead(held, reads.reply("action:late", {})), held)
})

test("a pairing refusal on an unopened carrier stops later carrier attempts until pairing is restored", async () => {
  const carrier = openCarrier()
  carrier.open = false
  let offers = 0
  let cleared = 0
  carrier.clearPairingRefusal = () => { cleared++ }
  carrier.ensure = async () => {
    offers++
    for (const listener of [...carrier.down]) listener("machine_pairing_required")
    return false
  }
  const client = carrierClient(carrier)
  Object.assign(client, {
    machinePairings: new Map(), pairingAbsent: new Set(), pairingIncomplete: new Set(),
    pairingSeen: new Set(), pairingLookups: new Map(),
    _machinePairing: async () => ({ machineID: "m", keyID: "mk" }),
  })
  const first = client._carrierFor("m")
  assert.equal(first, carrier)
  assert.equal(await first.ensure(), false)
  assert.equal(offers, 1)
  assert.equal(client.carrierPairingRefusals?.has("m"), true)
  assert.equal(client._carrierFor("m"), null)

  // Completing pairing on the same page clears the refusal and carrier retry backoff.
  await client.restoreMachinePairing("m")
  assert.equal(client.carrierPairingRefusals?.has("m"), false)
  assert.equal(cleared, 1)
  assert.equal(client._carrierFor("m"), carrier)
})
