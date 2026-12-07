import { test } from "node:test"
import assert from "node:assert/strict"
import {
  RESUBSCRIBE_LIMIT,
  SubscriptionLeaseManager,
  type SubscriptionFrame,
} from "./subscription-leases.ts"

const ch = (n: number) => `t/mac-a/s-${n}`

function makeManager(opts?: { limit?: number; idleMs?: number; startMs?: number }) {
  let nowMs = opts?.startMs ?? 1000
  const sent: SubscriptionFrame[] = []
  const mgr = new SubscriptionLeaseManager({
    limit: opts?.limit ?? 3,
    idleMs: opts?.idleMs ?? 1000,
    now: () => nowMs,
    sendFrame: (type, channels) => {
      sent.push({ type, channels: [...channels] })
    },
  })
  return {
    mgr,
    sent,
    advance(ms: number) {
      nowMs += ms
    },
  }
}

test("subscribe evicts idle and least-recently-used unheld channels before exceeding limit", () => {
  const { mgr, sent, advance } = makeManager({ limit: 3, idleMs: 500 })
  mgr.subscribe([ch(1), ch(2), ch(3)], true)
  assert.deepEqual(sent, [{ type: "subscribe", channels: [ch(1), ch(2), ch(3)] }])
  // Refresh ch(1) so ch(2) becomes oldest unheld
  advance(100)
  mgr.subscribe([ch(1)], true)
  assert.equal(sent.length, 1, "re-subscribing an active channel does not resend a frame")

  // Hold ch(2) so ch(3) must be evicted instead of ch(2)
  mgr.hold(ch(2))
  advance(100)
  mgr.subscribe([ch(4)], true)
  assert.deepEqual(sent.slice(1), [
    { type: "unsubscribe", channels: [ch(3)] },
    { type: "subscribe", channels: [ch(4)] },
  ])
  assert.equal(mgr.socketSubscriptions.has(ch(3)), false)
  assert.equal(mgr.socketSubscriptions.has(ch(2)), true)
  assert.equal(mgr.socketSubscriptions.has(ch(4)), true)

  // Idle channels drop lazily even when under limit
  advance(600)
  mgr.subscribe([ch(5)], true)
  assert.equal(mgr.socketSubscriptions.has(ch(1)), false)
  assert.equal(mgr.socketSubscriptions.has(ch(4)), false)
  assert.equal(mgr.socketSubscriptions.has(ch(2)), true, "held channel is never idle-evicted")
  assert.equal(mgr.socketSubscriptions.has(ch(5)), true)
})

test("hasRoom enforces held-channel ceiling while allowing shared holds on an already-held channel", () => {
  const { mgr } = makeManager({ limit: 2 })
  assert.equal(mgr.hasRoom(ch(1)), true)
  mgr.hold(ch(1))
  mgr.hold(ch(1))
  assert.equal(mgr.hasRoom(ch(2)), true)
  mgr.hold(ch(2))
  assert.equal(mgr.hasRoom(ch(1)), true, "additional hold on held channel is allowed")
  assert.equal(mgr.hasRoom(ch(3)), false, "new channel refused once all slots are held")

  mgr.release(ch(1))
  assert.equal(mgr.hasRoom(ch(3)), false, "one hold remains on ch(1)")
  mgr.release(ch(1))
  assert.equal(mgr.hasRoom(ch(3)), true, "slot opens after final hold releases")
})

test("pre-ready subscribe caps pending set without dropping held channels, then replayOnReady sends them", () => {
  const { mgr, sent } = makeManager({ limit: 2 })
  mgr.hold(ch(1))
  mgr.subscribe([ch(1), ch(2), ch(3)], false)
  assert.equal(sent.length, 0)
  assert.deepEqual([...mgr.pendingSubscriptions], [ch(1), ch(3)])

  const replayed = mgr.replayOnReady()
  assert.deepEqual(replayed, [ch(1), ch(3)])
  assert.deepEqual(sent, [{ type: "subscribe", channels: [ch(1), ch(3)] }])
  assert.equal(mgr.socketSubscriptions.size, 2)
})

test("reconcile retries dropped channels up to RESUBSCRIBE_LIMIT and ignores channels still in flight", () => {
  const { mgr, sent } = makeManager({ limit: 4 })
  mgr.subscribe([ch(1)], true)
  mgr.subscribe([ch(2)], true)
  // First answer only knows about ch(1); ch(2) is still in flight in subscriptionFrames
  const firstAgain = mgr.reconcile([ch(1)], true)
  assert.deepEqual(firstAgain, [])
  assert.equal(sent.length, 2)

  // Second answer drops ch(2) repeatedly -> bounded retries
  for (let i = 0; i < RESUBSCRIBE_LIMIT; i += 1) {
    const retried = mgr.reconcile([ch(1)], true)
    assert.deepEqual(retried, [ch(2)])
  }
  const finalRetry = mgr.reconcile([ch(1)], true)
  assert.deepEqual(finalRetry, [], "stops resubscribing once per-socket retry bound is reached")
  assert.equal(mgr.socketSubscriptions.has(ch(2)), false)
})

test("recordRefusal retracts only channels not carried by a later in-flight subscribe", () => {
  const { mgr } = makeManager({ limit: 4 })
  mgr.subscribe([ch(1), ch(2)], true)
  mgr.send("subscribe", [ch(2)])
  const retracted = mgr.recordRefusal()
  assert.deepEqual(retracted, [ch(1)])
  assert.equal(mgr.socketSubscriptions.has(ch(1)), false)
  assert.equal(mgr.socketSubscriptions.has(ch(2)), true)
})

test("terminal channels pass validation and forgetSocket preserves holds and pending set", () => {
  const { mgr } = makeManager({ limit: 4 })
  const termData = "termd/mac-a/conn-1/AAAAAAAAAAAAAAAAAAAAAA"
  const termReply = "termr/mac-a/conn-1/AAAAAAAAAAAAAAAAAAAAAA"
  mgr.hold(termReply)
  mgr.subscribe([termData, termReply], true)
  assert.equal(mgr.socketSubscriptions.size, 2)

  mgr.forgetSocket()
  assert.equal(mgr.socketSubscriptions.size, 0)
  assert.equal(mgr.subscriptionFrames.length, 0)
  assert.equal(mgr.resubscribes.size, 0)
  assert.equal(mgr.pendingSubscriptions.size, 2)
  assert.equal(mgr.subscriptionHolds.get(termReply), 1)
})
