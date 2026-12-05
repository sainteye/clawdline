import assert from "node:assert/strict"
import test from "node:test"
import type { CloudClientHandle } from "./copied.ts"
import { CloudRuntimeController, type CloudRuntimeSinks } from "./runtime-controller.ts"
import {
  answerSchedulePresence,
  publishScheduleFleet,
  recheckSchedulePresence,
  scheduleFleet,
} from "./schedule-machines.ts"

interface RecordedCalls {
  accountMachines: Array<unknown>
  rosterStatus: Array<{ status: string; hasRetry: boolean }>
  machineManager: Array<unknown>
  diagnosticsSource: Array<unknown>
  diagnosticsCleared: Array<string>
  projectSyncSeam: Array<unknown>
  terminalHost: Array<{ machine: string; client: unknown } | null>
  retry: Array<(() => void) | null>
  schedulePresence: Array<unknown>
  scheduleFleet: Array<unknown>
  pushInstalled: Array<{ apiOrigin: string; connected: () => unknown; uninstalled: number }>
  webhooksInstalled: Array<{ apiOrigin: string; machineID: string; connected: () => unknown; uninstalled: number }>
}

function makeFakeSinks(): { sinks: CloudRuntimeSinks; calls: RecordedCalls } {
  const calls: RecordedCalls = {
    accountMachines: [],
    rosterStatus: [],
    machineManager: [],
    diagnosticsSource: [],
    diagnosticsCleared: [],
    projectSyncSeam: [],
    terminalHost: [],
    retry: [],
    schedulePresence: [],
    scheduleFleet: [],
    pushInstalled: [],
    webhooksInstalled: [],
  }
  const sinks: CloudRuntimeSinks = {
    setAccountMachines(source) {
      calls.accountMachines.push(source)
    },
    setAccountRosterStatus(status, retry = null) {
      calls.rosterStatus.push({ status, hasRetry: typeof retry === "function" })
    },
    setMachineManager(manager) {
      calls.machineManager.push(manager)
    },
    setOwnerDiagnosticsSource(source) {
      calls.diagnosticsSource.push(source)
    },
    clearOwnerDiagnostics(reason) {
      calls.diagnosticsCleared.push(reason)
    },
    setProjectSyncSeam(seam) {
      calls.projectSyncSeam.push(seam)
    },
    setTerminalHost(host) {
      calls.terminalHost.push(host ? { machine: host.machine, client: host.client } : null)
    },
    setCloudConnectionRetry(retry) {
      calls.retry.push(retry)
    },
    installCloudPush(options) {
      const record = { apiOrigin: options.apiOrigin, connected: options.connected, uninstalled: 0 }
      calls.pushInstalled.push(record)
      return () => {
        record.uninstalled += 1
      }
    },
    installScheduleWebhookManagement(options) {
      const record = {
        apiOrigin: options.apiOrigin,
        machineID: options.machineID,
        connected: options.connected,
        uninstalled: 0,
      }
      calls.webhooksInstalled.push(record)
      return () => {
        record.uninstalled += 1
      }
    },
    answerSchedulePresence(ask) {
      calls.schedulePresence.push(ask)
    },
    publishScheduleFleet(fleet) {
      calls.scheduleFleet.push(fleet)
    },
  }
  return { sinks, calls }
}

function fakeClient(tag: string): CloudClientHandle {
  return { account: "acc-1", deviceID: "dev-" + tag } as unknown as CloudClientHandle
}

test("connection generations isolate stale async callbacks across reconnects and clearConnection", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)

  const clientA = fakeClient("A")
  const conn1 = controller.attachConnection({
    client: clientA,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
  })
  assert.equal(controller.isCurrentConnection(conn1), true)
  assert.equal(controller.currentConnectionGeneration(), conn1)

  // Renew connection: old generation becomes stale and terminal host reattaches to active reader.
  const clientB = fakeClient("B")
  const conn2 = controller.attachConnection({
    client: clientB,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
    readerMachine: "machine-2",
  })
  assert.equal(controller.isCurrentConnection(conn1), false)
  assert.equal(controller.isCurrentConnection(conn2), true)
  assert.deepEqual(calls.terminalHost.at(-1), { machine: "machine-2", client: clientB })

  controller.clearConnection()
  assert.equal(controller.isCurrentConnection(conn2), false)
  assert.equal(calls.retry.at(-1), null)
  assert.equal(calls.terminalHost.at(-1), null)
})

test("stale roster requests and post-dispose updates cannot overwrite global status", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)

  const req1 = controller.beginRosterRequest()
  assert.ok(req1 !== null)
  assert.equal(controller.setRosterStatus(req1, "loading"), true)

  const req2 = controller.beginRosterRequest()
  assert.equal(controller.isCurrentRosterRequest(req1), false)
  assert.equal(controller.setRosterStatus(req1, "failed", () => {}), false)
  assert.equal(controller.setRosterStatus(req2, "ready"), true)

  // clearConnection invalidates any in-flight roster read.
  const req3 = controller.beginRosterRequest()
  controller.clearConnection()
  assert.equal(controller.isCurrentRosterRequest(req3), false)
  assert.equal(controller.setRosterStatus(req3, "ready"), false)

  // invalidateAuth also invalidates in-flight roster reads.
  const req4 = controller.beginRosterRequest()
  controller.invalidateAuth("sign_out")
  assert.equal(controller.isCurrentRosterRequest(req4), false)

  // Authoritative rename updates pass null generation while active.
  controller.invalidateRosterRequests()
  assert.equal(controller.setRosterStatus(null, "ready"), true)

  // After dispose, neither a stale retry closure nor a late rename can resurrect the controller.
  controller.dispose()
  assert.equal(controller.beginRosterRequest(), null)
  assert.equal(controller.setRosterStatus(null, "ready"), false)

  assert.deepEqual(calls.rosterStatus, [
    { status: "loading", hasRetry: false },
    { status: "ready", hasRetry: false },
    { status: "ready", hasRetry: false },
  ])
})

test("account push survives same-account machine switches while webhooks follow the chosen machine", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)
  let activeClient: CloudClientHandle | null = fakeClient("1")

  controller.pointMachine("mac-a", activeClient)
  controller.ensureMachineSubscriptions({
    machineID: "mac-a",
    apiOrigin: "https://api.example.test",
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled.length, 1)
  assert.equal(calls.webhooksInstalled.length, 1)
  assert.equal(calls.webhooksInstalled[0]!.machineID, "mac-a")

  // Re-choosing the same machine does not tear down either registration.
  controller.ensureMachineSubscriptions({
    machineID: "mac-a",
    apiOrigin: "https://api.example.test",
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled.length, 1)
  assert.equal(calls.webhooksInstalled.length, 1)
  assert.equal(calls.pushInstalled[0]!.uninstalled, 0)
  assert.equal(calls.webhooksInstalled[0]!.uninstalled, 0)

  // Fleet repointing moves terminal host to mac-b without touching subscriptions,
  // and explicitly choosing mac-b afterwards still updates webhook management to mac-b
  // while keeping the account-wide push subscription intact.
  controller.pointMachine("mac-b", activeClient)
  controller.ensureMachineSubscriptions({
    machineID: "mac-b",
    apiOrigin: "https://api.example.test",
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled.length, 1)
  assert.equal(calls.pushInstalled[0]!.uninstalled, 0)
  assert.equal(calls.pushInstalled[0]!.connected(), activeClient)
  assert.equal(calls.webhooksInstalled.length, 2)
  assert.equal(calls.webhooksInstalled[0]!.uninstalled, 1)
  assert.equal(calls.webhooksInstalled[1]!.machineID, "mac-b")
  assert.throws(() => calls.webhooksInstalled[0]!.connected(), { code: "offline" })
  assert.equal(calls.webhooksInstalled[1]!.connected(), activeClient)

  // Auth revocation tears down both push and webhook registrations.
  controller.invalidateAuth("revoked")
  assert.equal(calls.pushInstalled[0]!.uninstalled, 1)
  assert.equal(calls.webhooksInstalled[1]!.uninstalled, 1)
  assert.throws(() => calls.pushInstalled[0]!.connected(), { code: "offline" })
  assert.throws(() => calls.webhooksInstalled[1]!.connected(), { code: "offline" })

  // Missing client throws offline even for an active subscription.
  controller.ensureMachineSubscriptions({
    machineID: "mac-b",
    apiOrigin: "https://api.example.test",
    getClient: () => activeClient,
  })
  activeClient = null
  assert.throws(() => calls.pushInstalled[1]!.connected(), { code: "offline" })
})

test("dispose is idempotent and explicit setup reactivates cleanly after StrictMode cleanup", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)
  const client = fakeClient("strict")

  const seams = {
    manager: {} as never,
    diagnosticsSource: {} as never,
    schedulePresence: async () => [],
  }
  controller.installTransportSeams(seams)
  controller.setRetry(() => {})
  const conn = controller.attachConnection({
    client,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
    readerMachine: "mac-1",
  })
  controller.ensureMachineSubscriptions({
    machineID: "mac-1",
    apiOrigin: "https://api.example.test",
    getClient: () => client,
  })

  controller.dispose()
  const afterFirstDispose = {
    fleetCalls: calls.scheduleFleet.length,
    accountCalls: calls.accountMachines.length,
    diagClears: calls.diagnosticsCleared.length,
  }
  assert.equal(controller.isCurrentConnection(conn), false)
  assert.equal(calls.accountMachines.at(-1), null)
  assert.equal(calls.projectSyncSeam.at(-1), null)
  assert.equal(calls.terminalHost.at(-1), null)
  assert.equal(calls.retry.at(-1), null)
  assert.equal(calls.machineManager.at(-1), null)
  assert.equal(calls.diagnosticsSource.at(-1), null)
  assert.equal(calls.schedulePresence.at(-1), null)
  assert.equal(calls.scheduleFleet.at(-1), null)
  assert.deepEqual(calls.diagnosticsCleared, ["source_removed"])

  // Second dispose and clearTransportSeams are strict no-ops.
  controller.dispose()
  controller.clearTransportSeams("source_removed")
  assert.equal(calls.scheduleFleet.length, afterFirstDispose.fleetCalls)
  assert.equal(calls.accountMachines.length, afterFirstDispose.accountCalls)
  assert.equal(calls.diagnosticsCleared.length, afterFirstDispose.diagClears)

  // StrictMode remount re-runs setup and restores active connection generation.
  controller.installTransportSeams(seams)
  const conn2 = controller.attachConnection({
    client,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
  })
  assert.equal(controller.isCurrentConnection(conn2), true)
  assert.ok(conn2 > conn)
})

test("recheckSchedulePresence ignores a stale answer resolved after the presence source was replaced", async () => {
  let resolveOld!: (rows: readonly { id: string; online: boolean; seenAt: number | null }[]) => void
  const oldPromise = new Promise<readonly { id: string; online: boolean; seenAt: number | null }[]>((resolve) => {
    resolveOld = resolve
  })

  publishScheduleFleet({
    current: "mac-1",
    machines: [{ id: "mac-1", name: "Workstation", platform: "macOS", online: true, seenAt: 300 }],
  })
  answerSchedulePresence(() => oldPromise)
  const pending = recheckSchedulePresence()

  // Gate tears down and a fresh gate publishes newer presence.
  answerSchedulePresence(null)
  publishScheduleFleet({
    current: "mac-1",
    machines: [{ id: "mac-1", name: "Workstation", platform: "macOS", online: true, seenAt: 500 }],
  })

  resolveOld([{ id: "mac-1", online: false, seenAt: 100 }])
  const answer = await pending
  assert.equal(answer, null)
  assert.deepEqual(scheduleFleet()?.machines, [
    { id: "mac-1", name: "Workstation", platform: "macOS", online: true, seenAt: 500 },
  ])

  publishScheduleFleet(null)
  answerSchedulePresence(null)
})
