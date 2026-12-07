import assert from "node:assert/strict"
import { describe, it } from "node:test"
import {
  MACHINE_OFFLINE_FIRST_MS,
  MACHINE_OFFLINE_MAX_ENTRIES,
  MACHINE_OFFLINE_MAX_MS,
  MachineOfflineBackoff,
  PendingRequestTable,
  ctlChannelMachine,
  type PendingRequestEntry,
} from "./pending-requests.ts"

function sampleEntry(seq: number, machine: string, withAck = false): PendingRequestEntry {
  return {
    ref: { sender: "viewer-1", seq, request: `req-${seq}` },
    machine,
    key: withAck ? null : `read-${seq}`,
    ack: withAck ? { settle() {} } : null,
  }
}

describe("PendingRequestTable", () => {
  it("registers, retrieves, takes, and deletes entries by sequence", () => {
    const table = new PendingRequestTable()
    const entry = sampleEntry(7, "mac-a")
    table.register(7, entry)

    assert.equal(table.size, 1)
    assert.equal(table.get(7), entry)
    assert.equal(table.take(7), entry)
    assert.equal(table.size, 0)
    assert.equal(table.take(7), null)
  })

  it("validates relay channel names using the configured encoder", () => {
    const table = new PendingRequestTable((m) => `enc(${m})`)
    const entry = sampleEntry(1, "mac/1")

    assert.equal(table.matchesChannel(entry, "ctl/enc(mac/1)"), true)
    assert.equal(table.matchesChannel(entry, "ctl/other"), false)
    // Non-string channel fields do not reject matching frames (preserves legacy semantics).
    assert.equal(table.matchesChannel(entry, undefined), true)
    assert.equal(table.matchesChannel(entry, null), true)
    assert.equal(ctlChannelMachine("ctl/mac%2F1"), "mac/1")
    assert.equal(ctlChannelMachine("s/mac-1"), null)
    assert.equal(ctlChannelMachine("ctl/%ZZ"), null)
    assert.equal(ctlChannelMachine(null), null)
  })

  it("snapshots ACK-only sequences independently of read waiters", () => {
    const table = new PendingRequestTable()
    table.register(10, sampleEntry(10, "mac-a", false))
    table.register(11, sampleEntry(11, "mac-a", true))
    table.register(12, sampleEntry(12, "mac-b", true))

    const seqs = table.ackSequences()
    assert.deepEqual(seqs, [11, 12])
    // Mutating the table while iterating the snapshot is safe.
    for (const seq of seqs) {
      table.delete(seq)
    }
    assert.equal(table.size, 1)
    assert.ok(table.get(10))
  })
})

describe("MachineOfflineBackoff", () => {
  it("doubles the offline window per strike up to the cap and expires cleanly", () => {
    let clock = 100_000
    const backoff = new MachineOfflineBackoff({ now: () => clock })

    assert.equal(backoff.isOffline("mac-1"), false)

    const s1 = backoff.remember("mac-1")
    assert.equal(s1.strikes, 1)
    assert.equal(s1.until, clock + MACHINE_OFFLINE_FIRST_MS)
    assert.equal(backoff.isOffline("mac-1"), true)

    clock += MACHINE_OFFLINE_FIRST_MS - 1
    assert.equal(backoff.isOffline("mac-1"), true)
    clock += 1
    assert.equal(backoff.isOffline("mac-1"), false)

    const s2 = backoff.remember("mac-1")
    assert.equal(s2.strikes, 2)
    assert.equal(s2.until, clock + MACHINE_OFFLINE_FIRST_MS * 2)

    let latest = s2
    for (let i = 0; i < 20; i++) {
      latest = backoff.remember("mac-1")
    }
    assert.equal(latest.strikes, 16)
    assert.equal(latest.until, clock + MACHINE_OFFLINE_MAX_MS)

    backoff.clear("mac-1")
    assert.equal(backoff.isOffline("mac-1"), false)
  })

  it("bounds stored machines to maxEntries with LRU eviction on repeated remember", () => {
    const backoff = new MachineOfflineBackoff({ now: () => 1_000 })
    for (let i = 0; i < MACHINE_OFFLINE_MAX_ENTRIES; i++) {
      backoff.remember(`mac-${i}`)
    }
    assert.equal(backoff.size, MACHINE_OFFLINE_MAX_ENTRIES)
    // Refreshing mac-0 promotes it to newest, so mac-1 becomes the eviction victim.
    backoff.remember("mac-0")
    backoff.remember("mac-new")
    assert.equal(backoff.size, MACHINE_OFFLINE_MAX_ENTRIES)
    assert.equal(backoff.isOffline("mac-0"), true)
    assert.equal(backoff.isOffline("mac-1"), false)
    assert.equal(backoff.isOffline("mac-new"), true)
  })

  it("clones entries without sharing mutable state across client renewals", () => {
    let clock = 5_000
    const first = new MachineOfflineBackoff({ now: () => clock })
    first.remember("mac-a")

    const renewed = first.clone(() => clock)
    assert.equal(renewed.isOffline("mac-a"), true)

    renewed.clear("mac-a")
    assert.equal(renewed.isOffline("mac-a"), false)
    assert.equal(first.isOffline("mac-a"), true)
    assert.equal(renewed.isOffline(null), false)
  })
})
