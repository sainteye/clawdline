import { test } from "node:test"
import assert from "node:assert/strict"
import {
  CloudGateFleetBuffer,
  cloudGateReducer,
  deriveGateCardScreen,
  deriveShownMachines,
  initialCloudGateState,
  isRevokingAccessCode,
  shouldSuppressTransientReadProblem,
} from "./cloud-gate-state.ts"
import type { CloudMachine } from "./copied.js"
import type { MachineSessionProjection, SessionDestination } from "./all-machine-sessions.ts"
import { STATUS_FRESH_MS } from "./status-projection.ts"

function machine(id: string, extra: Partial<CloudMachine> = {}): CloudMachine {
  return {
    id,
    name: id,
    label: id,
    kind: "macos",
    freshness: "current",
    pairing: "paired",
    selectable: true,
    sessions: 0,
    ...extra,
  } as CloudMachine
}

test("CloudGateFleetBuffer evicts superseded executions and tracks confirmed titles via one store", () => {
  const buf = new CloudGateFleetBuffer()
  let notifications = 0
  const unsub = buf.subscribe(() => { notifications += 1 })

  const gen1: SessionDestination = { machineID: "m1", sessionID: "%1", executionGeneration: "a".repeat(32) }
  const gen2: SessionDestination = { machineID: "m1", sessionID: "%1", executionGeneration: "b".repeat(32) }

  buf.recordPresentations("m1", [{
    destination: gen1,
    title: "Old Title",
    assistant: "claude",
    status: { state: "working", work_state: "working" },
    projection: { destination: gen1, assistant: "claude", state: "working", freshness: "current", observedAt: 1000 },
  }], 1000)
  buf.recordConfirmedTitle(gen1, "%1", "Renamed Title")
  assert.equal(buf.confirmedTitle(gen1), "Renamed Title")
  assert.equal(buf.buildFleetTargetRow(gen1)?.label, "Renamed Title")
  assert.equal(buf.buildFleetTargetRow(gen1)?.closeability?.state, "unknown")

  // Superseding execution generation drops the old presentation and its confirmed title.
  buf.recordPresentations("m1", [{
    destination: gen2,
    title: "Fresh Title",
    assistant: "claude",
    status: { state: "idle", work_state: "working" },
    projection: { destination: gen2, assistant: "claude", state: "idle", freshness: "current", observedAt: 2000 },
  }], 2000)
  assert.equal(buf.heldPresentation(gen1), null)
  assert.equal(buf.confirmedTitle(gen1), undefined)
  assert.equal(buf.freshPresentations("m1", 2000 + STATUS_FRESH_MS).length, 1)
  assert.equal(buf.freshPresentations("m1", 2000 + STATUS_FRESH_MS + 1).length, 0)

  // Wake availability deduplicates identical updates.
  assert.equal(buf.setWakeAvailability("m1", true), true)
  assert.equal(buf.setWakeAvailability("m1", true), false)
  assert.equal(buf.get().wakeMachines.has("m1"), true)
  assert.equal(buf.setWakeAvailability("m1", false), true)
  assert.equal(buf.get().wakeMachines.has("m1"), false)

  unsub()
  assert.ok(notifications >= 5)
})

test("CloudGateFleetBuffer prefers fresher live projection over cached projection", () => {
  const buf = new CloudGateFleetBuffer()
  const held: MachineSessionProjection = { kind: "ready", complete: true, observedAt: 5000, snapshotGeneration: "a".repeat(32), rows: [] }
  const liveOlder: MachineSessionProjection = { kind: "ready", complete: true, observedAt: 4000, snapshotGeneration: "a".repeat(32), rows: [] }
  const liveNewer: MachineSessionProjection = { kind: "ready", complete: true, observedAt: 6000, snapshotGeneration: "b".repeat(32), rows: [] }

  assert.equal(buf.recordProjection("m1", held, 5000), true)
  assert.equal(buf.recordProjection("m1", held, 5001), false)
  assert.equal(buf.resolveCachedProjection("m1", () => liveOlder, 5100), held)
  assert.equal(buf.resolveCachedProjection("m1", () => liveNewer, 5100), liveNewer)
  assert.equal(buf.resolveCachedProjection("m1", () => liveNewer, 5000 + STATUS_FRESH_MS + 1), null)
})

test("cloudGateReducer handles connection lifecycle, rename, forget, and revocation cleanly", () => {
  let state = initialCloudGateState({ kind: "cloud" })
  assert.deepEqual(state.screen, { at: "checking" })
  assert.equal(state.rosterPending, true)

  state = cloudGateReducer(state, { type: "connected", account: "acct-1", device: "dev-1", hasReader: false })
  assert.equal(state.clientEpoch, 1)
  assert.deepEqual(state.who, { account: "acct-1", device: "dev-1" })
  assert.equal(state.handoverAccount, "acct-1")
  assert.deepEqual(state.screen, { at: "machines" })

  state = cloudGateReducer(state, {
    type: "roster_loaded",
    names: new Map([["m1", { name: "Studio", platform: "macos" }]]),
    registered: new Map([["m1", { name: "Studio", platform: "macos" }]]),
    revoked: ["m-old"],
  })
  assert.equal(state.rosterPending, false)
  assert.deepEqual(state.forgotten, ["m-old"])

  state = cloudGateReducer(state, { type: "machine_renamed", machineID: "m1", name: "Office Workstation" })
  assert.equal(state.names.get("m1")?.name, "Office Workstation")
  assert.equal(state.registered.get("m1")?.platform, "macos")

  state = cloudGateReducer(state, { type: "machine_chosen", machine: machine("m1") })
  assert.deepEqual(state.screen, { at: "console" })
  assert.equal(state.managingMachines, false)

  // Retrying while a reader is mounted keeps the console on screen.
  const duringRetry = cloudGateReducer(state, { type: "retrying", error: { code: "offline" }, afterMs: 2500, browserOnline: false, hasReader: true })
  assert.deepEqual(duringRetry.screen, { at: "console" })
  const retryingCold = cloudGateReducer(state, { type: "retrying", error: null, afterMs: 2500, browserOnline: false, hasReader: false })
  assert.deepEqual(retryingCold.screen, { at: "retrying", reason: { kind: "browser_offline" }, seconds: 3 })

  // Forgetting the active machine returns to machines and records the id once.
  state = cloudGateReducer(state, { type: "machine_forgotten", machineID: "m1", backToList: true })
  assert.deepEqual(state.screen, { at: "machines" })
  assert.deepEqual(state.forgotten, ["m-old", "m1"])

  // Revocation clears operations access and handover account.
  state = cloudGateReducer(state, { type: "set_operations_access", allowed: true })
  state = cloudGateReducer(state, { type: "revoked", url: "https://example.invalid/sign-in" })
  assert.equal(state.operationsAccess, false)
  assert.equal(state.handoverAccount, null)
  assert.deepEqual(state.screen, { at: "revoked", url: "https://example.invalid/sign-in" })

  // sign_in and roster_failed and machine_list_set transitions preserve exact state invariants.
  state = cloudGateReducer(state, { type: "set_operations_access", allowed: true })
  state = cloudGateReducer(state, { type: "sign_in", url: "https://example.invalid/login" })
  assert.equal(state.operationsAccess, false)
  assert.equal(state.handoverAccount, null)
  assert.deepEqual(state.screen, { at: "sign_in", url: "https://example.invalid/login" })

  state = cloudGateReducer(state, { type: "roster_failed" })
  assert.equal(state.rosterPending, false)
  assert.equal(state.rosterFailed, true)
  assert.equal(state.names.size, 0)
  assert.equal(state.registered.size, 0)

  state = cloudGateReducer(state, { type: "machine_list_set", state: { phase: "empty_authoritative" } })
  assert.deepEqual(state.machineList, { phase: "empty_authoritative" })
  state = cloudGateReducer(state, { type: "machine_list_set", state: { phase: "loading" } })
  assert.deepEqual(state.machineList, { phase: "loading" })
})

test("deriveShownMachines, deriveGateCardScreen, and transient read problem suppression", () => {
  const shown = deriveShownMachines(
    { phase: "ready", machines: [machine("m1"), machine("m2")] },
    new Map([["m1", { name: "Alpha", platform: "macos" }]]),
    new Map([["m1", { name: "Alpha", platform: "macos" }], ["m2", { name: "Beta", platform: "macos" }]]),
    ["m2"],
    (_id, name, kind) => ({ name, label: name, kind }),
    (id) => (id === "m1" ? true : null),
  )
  assert.equal(shown.phase, "ready")
  if (shown.phase === "ready") {
    assert.equal(shown.machines.length, 1)
    assert.equal(shown.machines[0]?.id, "m1")
    assert.equal(shown.machines[0]?.operationAllowed, true)
  }

  assert.deepEqual(
    deriveGateCardScreen({ at: "machines" }, false, true, false, "ready", null),
    { at: "checking" },
  )
  assert.deepEqual(
    deriveGateCardScreen({ at: "machines" }, true, false, true, "ready", null),
    { at: "roster_failed" },
  )
  assert.equal(isRevokingAccessCode("capability_denied"), true)
  assert.equal(isRevokingAccessCode("cloud_read_timeout"), false)
  assert.equal(
    shouldSuppressTransientReadProblem(
      true,
      { machine: "m1", code: "offline" },
      [machine("m1", { freshness: "stale" })],
      () => undefined,
    ),
    true,
  )
  assert.equal(
    shouldSuppressTransientReadProblem(
      true,
      { machine: "m1", code: "capability_denied" },
      [machine("m1", { freshness: "stale" })],
      () => undefined,
    ),
    false,
  )
})
