import { test } from "node:test"
import assert from "node:assert/strict"
import {
  MachineKeyRing,
  type KeyLookupProbe,
  type MachinePairingRecord,
} from "./machine-key-ring.ts"

const fakeKey = (extractable = false) => ({ extractable } as unknown as CryptoKey)

function makeError(code: string, message: string): Error {
  return Object.assign(new Error(message), { code })
}

function makeFailure(code: string, message: string, options?: { detail?: Record<string, unknown> }): Error {
  return Object.assign(new Error(message), { code, detail: options?.detail ?? {} })
}

function pairingFor(machine: string, overrides?: Partial<MachinePairingRecord>): MachinePairingRecord {
  return {
    machineID: machine,
    senderID: `sender-${machine}`,
    keyID: "mk-1",
    masterKey: fakeKey(false),
    senderKey: fakeKey(false),
    ...overrides,
  }
}

test("strict machineKeyScoping refuses outbound target without pairing while legacy unscoped falls back to master key", async () => {
  const scoped = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    masterKey: fakeKey(false),
    now: () => 1000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })
  await assert.rejects(() => scoped.resolveOutboundPairing("m-unknown"), (err: { code?: string }) => {
    assert.equal(err.code, "machine_pairing_required")
    return true
  })

  const unscoped = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: false,
    masterKey: fakeKey(false),
    now: () => 1000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })
  const fallback = await unscoped.resolveOutboundPairing("m-legacy")
  assert.equal(fallback.machineID, "m-legacy")
  assert.equal(fallback.keyID, "ms-1")
})

test("forgetMachinePairing bumps generation and prevents stale in-flight lookup from repopulating cache", async () => {
  let resolveLookup!: (value: MachinePairingRecord | null) => void
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveMachinePairing: () => new Promise((resolve) => {
      resolveLookup = resolve
    }),
    now: () => 2000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  const pending = ring.resolveMachinePairingRecord("m-1")
  ring.forgetMachinePairing("m-1")
  resolveLookup(pairingFor("m-1"))

  await assert.rejects(pending, (err: { code?: string }) => {
    assert.equal(err.code, "cloud_reconnecting")
    return true
  })
  assert.equal(ring.machinePairings.has("m-1"), false)
})

test("incomplete pairing distinguishes inbound machine_not_paired from outbound machine_key_incomplete", async () => {
  const broken = pairingFor("m-broken", { senderID: "" })
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    machinePairings: { "m-broken": broken },
    now: () => 3000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  const probe: KeyLookupProbe = {}
  await assert.rejects(() => ring.resolveMachinePairingRecord("m-broken", probe), (err: { code?: string }) => {
    assert.equal(err.code, "machine_not_paired")
    return true
  })
  assert.equal(ring.machineAccess("m-broken")?.code, "machine_key_incomplete")

  await assert.rejects(() => ring.resolveMachinePairingRecord("m-broken"), (err: { code?: string }) => {
    assert.equal(err.code, "machine_key_incomplete")
    return true
  })
})

test("extractable keys are rejected for both master keys and machine pairings", async () => {
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    masterKey: fakeKey(true),
    machinePairings: { "m-ext": pairingFor("m-ext", { masterKey: fakeKey(true) }) },
    now: () => 4000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  await assert.rejects(() => ring.resolveMasterKey("ms-1"), (err: { code?: string }) => {
    assert.equal(err.code, "extractable_key")
    return true
  })
  await assert.rejects(() => ring.resolveMachinePairingRecord("m-ext"), (err: { code?: string }) => {
    assert.equal(err.code, "extractable_key")
    return true
  })
})

test("absent cache avoids redundant lookups for never-seen machines, while seen machines re-query on resume", async () => {
  let calls = 0
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveMachinePairing: async (machine) => {
      calls += 1
      return machine === "m-seen" ? pairingFor("m-seen") : null
    },
    now: () => 5000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  assert.equal(await ring.resolveMachinePairingRecord("m-absent"), null)
  assert.equal(await ring.resolveMachinePairingRecord("m-absent"), null)
  assert.equal(calls, 1, "second lookup served from pairingAbsent")

  // Machine seen once then renewed: pairingSeen carries across renewal so null is not cached as absent
  const firstSeen = await ring.resolveMachinePairingRecord("m-seen")
  assert.equal(firstSeen?.machineID, "m-seen")
  let renewedCalls = 0
  const renewed = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resumeFrom: ring,
    resolveMachinePairing: async () => {
      renewedCalls += 1
      return null
    },
    now: () => 6000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })
  assert.equal(await renewed.resolveMachinePairingRecord("m-seen"), null)
  assert.equal(await renewed.resolveMachinePairingRecord("m-seen"), null)
  assert.equal(renewedCalls, 2, "previously seen machine is never pinned into pairingAbsent")
})

test("storeSenderKeys negative cache clears on forgetMachinePairing and invalid key forgets on mismatch", async () => {
  const key = fakeKey(false)
  let resolveCount = 0
  let answer: CryptoKey | null = null
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveSenderKey: async () => {
      resolveCount += 1
      return answer
    },
    now: () => 7000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  assert.equal(await ring.resolveSender("s-1", {}), null)
  assert.equal(await ring.resolveSender("s-1", {}), null)
  assert.equal(resolveCount, 1)

  answer = key
  ring.forgetMachinePairing("m-1")
  assert.equal(await ring.resolveSender("s-1", {}), key)
  assert.equal(resolveCount, 2)

  ring.forgetStoreSenderKeyIfMatches("s-1", key)
  assert.equal(ring.storeSenderKeys.has("s-1"), false)
})

test("pairingIncomplete cache short-circuits repeat store lookups and clears on forgetMachinePairing", async () => {
  let calls = 0
  let shouldFail = true
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveMachinePairing: async (machine) => {
      calls += 1
      if (shouldFail) throw makeError("machine_key_incomplete", "half written")
      return pairingFor(machine)
    },
    now: () => 8000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  await assert.rejects(() => ring.resolveMachinePairingRecord("m-half"), (err: { code?: string }) => {
    assert.equal(err.code, "machine_key_incomplete")
    return true
  })
  const probe: KeyLookupProbe = {}
  await assert.rejects(() => ring.resolveMachinePairingRecord("m-half", probe), (err: { code?: string }) => {
    assert.equal(err.code, "machine_key_incomplete")
    return true
  })
  assert.equal(calls, 1, "second lookup served from pairingIncomplete cache")
  assert.equal(probe.pairingSource, "memory")

  shouldFail = false
  ring.forgetMachinePairing("m-half")
  const recovered = await ring.resolveMachinePairingRecord("m-half")
  assert.equal(recovered?.machineID, "m-half")
  assert.equal(calls, 2)
})

test("forgetMachinePairing during a rejected lookup or same-microtask incomplete return never repopulates unpairedMachines", async () => {
  let rejectLookup!: (err: Error) => void
  const ring1 = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveMachinePairing: () => new Promise((_, reject) => { rejectLookup = reject }),
    now: () => 9000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })
  const p1 = ring1.resolveMachinePairingRecord("m-rej")
  ring1.forgetMachinePairing("m-rej")
  rejectLookup(makeError("machine_key_incomplete", "stale"))
  await assert.rejects(p1, (err: { code?: string }) => {
    assert.equal(err.code, "cloud_reconnecting")
    return true
  })
  assert.equal(ring1.pairingIncomplete.has("m-rej"), false)

  // Incomplete pairing returned by resolver: generation check + validation run in one synchronous turn
  let resolveIncomplete!: (value: MachinePairingRecord) => void
  const ring2 = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveMachinePairing: () => new Promise((resolve) => { resolveIncomplete = resolve }),
    now: () => 9100,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })
  const probe: KeyLookupProbe = {}
  const p2 = ring2.resolveMachinePairingRecord("m-race", probe)
  resolveIncomplete(pairingFor("m-race", { senderID: "" }))
  queueMicrotask(() => ring2.forgetMachinePairing("m-race"))
  await assert.rejects(p2)
  await new Promise<void>((r) => queueMicrotask(() => r()))
  assert.equal(ring2.machineAccess("m-race"), null, "stale incomplete pairing must not recreate unpaired state after forget")
})

test("diagnosticSummary merges live pairings, lookup history, and sender keys, and resolverContext binds this", async () => {
  const host = { token: "bound-host" }
  let seenThis: unknown = null
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolverContext: host,
    machinePairings: { "m-a": pairingFor("m-a") },
    senderKeys: { "s-a": fakeKey(false) },
    resolveMachinePairing: async function (this: unknown) {
      seenThis = this
      return null
    },
    resolveSenderKey: async function (this: unknown) {
      seenThis = this
      return null
    },
    now: () => 10000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  await ring.resolveMachinePairingRecord("m-missing")
  assert.equal(seenThis, host)
  seenThis = null
  await ring.resolveSender("s-missing", {})
  assert.equal(seenThis, host)

  const summary = ring.diagnosticSummary()
  assert.deepEqual(summary.withPairing, ["m-a"])
  assert.deepEqual(summary.withoutPairing, ["m-missing"])
  assert.deepEqual(summary.senderKeysFound, ["s-a"])
  assert.deepEqual(summary.senderKeysMissing, ["s-missing"])
})

test("forgetMachinePairing during resolveSender never caches stale null or CryptoKey", async () => {
  let resolveLookup!: (value: CryptoKey | null) => void
  const ring = new MachineKeyRing({
    keyID: () => "ms-1",
    machineKeyScoping: true,
    resolveSenderKey: () => new Promise((resolve) => { resolveLookup = resolve }),
    now: () => 11000,
    createError: makeError,
    createFailure: makeFailure,
    machinePairingRequiredMessage: "pairing required",
  })

  const pending = ring.resolveSender("sender-race", {})
  ring.forgetMachinePairing("m-race")
  resolveLookup(null)
  assert.equal(await pending, null)
  assert.equal(ring.senderKeyAbsent.has("sender-race"), false, "stale negative result must not be cached")
  assert.equal(ring.storeSenderKeys.has("sender-race"), false)
})
