import assert from "node:assert/strict"
import { describe, it } from "node:test"
import {
  MACHINE_OFFLINE_FIRST_MS,
  MACHINE_OFFLINE_MAX_ENTRIES,
  MACHINE_OFFLINE_MAX_MS,
  cloneMachineOfflineMap,
  ctlChannelMachine,
  isMachineOffline,
  pendingAckSequences,
  pendingMatchesChannel,
  rememberMachineOffline,
  takePendingSequence,
  type MachineOfflineRecord,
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

describe("pending request helpers", () => {
  it("takes and removes entries by sequence on a native Map", () => {
    const table = new Map<number, PendingRequestEntry>()
    const entry = sampleEntry(7, "mac-a")
    table.set(7, entry)

    assert.equal(takePendingSequence(table, 7), entry)
    assert.equal(table.size, 0)
    assert.equal(takePendingSequence(table, 7), null)
  })

  it("validates relay channel names and extracts ctl machine segments", () => {
    const entry = sampleEntry(1, "mac/1")

    assert.equal(pendingMatchesChannel(entry, "ctl/enc(mac/1)", (m) => `enc(${m})`), true)
    assert.equal(pendingMatchesChannel(entry, "ctl/other", (m) => `enc(${m})`), false)
    assert.equal(pendingMatchesChannel(entry, undefined), true)
    assert.equal(pendingMatchesChannel(entry, null), true)
    assert.equal(ctlChannelMachine("ctl/mac%2F1"), "mac/1")
    assert.equal(ctlChannelMachine("s/mac-1"), null)
    assert.equal(ctlChannelMachine("ctl/%ZZ"), null)
    assert.equal(ctlChannelMachine(null), null)
  })

  it("snapshots ACK-only sequences independently of read waiters", () => {
    const table = new Map<number, PendingRequestEntry>([
      [10, sampleEntry(10, "mac-a", false)],
      [11, sampleEntry(11, "mac-a", true)],
      [12, sampleEntry(12, "mac-b", true)],
    ])

    const seqs = pendingAckSequences(table)
    assert.deepEqual(seqs, [11, 12])
    for (const seq of seqs) {
      table.delete(seq)
    }
    assert.equal(table.size, 1)
    assert.ok(table.get(10))
  })
})

describe("machine offline backoff helpers", () => {
  it("doubles the offline window per strike up to the cap and expires cleanly", () => {
    let clock = 100_000
    const store = new Map<string, MachineOfflineRecord>()

    assert.equal(isMachineOffline(store, "mac-1", clock), false)

    const s1 = rememberMachineOffline(store, "mac-1", clock)
    assert.equal(s1.strikes, 1)
    assert.equal(s1.until, clock + MACHINE_OFFLINE_FIRST_MS)
    assert.equal(isMachineOffline(store, "mac-1", clock), true)

    clock += MACHINE_OFFLINE_FIRST_MS - 1
    assert.equal(isMachineOffline(store, "mac-1", clock), true)
    clock += 1
    assert.equal(isMachineOffline(store, "mac-1", clock), false)

    const s2 = rememberMachineOffline(store, "mac-1", clock)
    assert.equal(s2.strikes, 2)
    assert.equal(s2.until, clock + MACHINE_OFFLINE_FIRST_MS * 2)

    let latest = s2
    for (let i = 0; i < 20; i++) {
      latest = rememberMachineOffline(store, "mac-1", clock)
    }
    assert.equal(latest.strikes, 16)
    assert.equal(latest.until, clock + MACHINE_OFFLINE_MAX_MS)

    store.delete("mac-1")
    assert.equal(isMachineOffline(store, "mac-1", clock), false)
  })

  it("bounds stored machines to maxEntries with LRU eviction on repeated remember", () => {
    const store = new Map<string, MachineOfflineRecord>()
    for (let i = 0; i < MACHINE_OFFLINE_MAX_ENTRIES; i++) {
      rememberMachineOffline(store, `mac-${i}`, 1_000)
    }
    assert.equal(store.size, MACHINE_OFFLINE_MAX_ENTRIES)
    // Refreshing mac-0 promotes it to newest, so mac-1 becomes the eviction victim.
    rememberMachineOffline(store, "mac-0", 1_000)
    rememberMachineOffline(store, "mac-new", 1_000)
    assert.equal(store.size, MACHINE_OFFLINE_MAX_ENTRIES)
    assert.equal(isMachineOffline(store, "mac-0", 1_000), true)
    assert.equal(isMachineOffline(store, "mac-1", 1_000), false)
    assert.equal(isMachineOffline(store, "mac-new", 1_000), true)
  })

  it("clones entries into an independent native Map across client renewals", () => {
    const clock = 5_000
    const first = new Map<string, MachineOfflineRecord>()
    rememberMachineOffline(first, "mac-a", clock)

    const renewed = cloneMachineOfflineMap(first)
    assert.equal(renewed instanceof Map, true)
    assert.equal(isMachineOffline(renewed, "mac-a", clock), true)

    renewed.delete("mac-a")
    assert.equal(isMachineOffline(renewed, "mac-a", clock), false)
    assert.equal(isMachineOffline(first, "mac-a", clock), true)
    assert.equal(isMachineOffline(renewed, null, clock), false)
    assert.equal(cloneMachineOfflineMap(null).size, 0)
  })
})
