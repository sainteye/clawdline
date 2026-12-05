import assert from "node:assert/strict"
import test from "node:test"
import type { CloudClientHandle } from "./copied.ts"
import { CloudRuntimeController, type CloudRuntimeSinks } from "./runtime-controller.ts"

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

test("connection and machine generations isolate stale callbacks across reconnects and machine switches", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)
  const snapshots: Array<{ conn: number; machine: number; active: string | null }> = []
  const unsubscribe = controller.subscribe((s) =>
    snapshots.push({ conn: s.connectionGeneration, machine: s.machineGeneration, active: s.activeMachineID }),
  )

  const clientA = fakeClient("A")
  const conn1 = controller.attachConnection({
    client: clientA,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
  })
  assert.equal(controller.isCurrentConnection(conn1), true)

  const m1 = controller.pointMachine("machine-1", clientA)
  assert.equal(controller.isCurrentMachine(m1), true)
  assert.equal(controller.guardMachine(m1, () => "ok"), "ok")

  // Switch machine: old machine generation is rejected while connection stays current.
  const m2 = controller.pointMachine("machine-2", clientA)
  assert.equal(controller.isCurrentMachine(m1), false)
  assert.equal(controller.guardMachine(m1, () => "stale"), undefined)
  assert.equal(controller.isCurrentMachine(m2), true)
  assert.equal(controller.isCurrentConnection(conn1), true)

  // Renew connection: old connection generation is rejected, terminal host reattaches to active machine.
  const clientB = fakeClient("B")
  const conn2 = controller.attachConnection({
    client: clientB,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
    readerMachine: "machine-2",
  })
  assert.equal(controller.isCurrentConnection(conn1), false)
  assert.equal(controller.guardConnection(conn1, () => "stale"), undefined)
  assert.equal(controller.isCurrentConnection(conn2), true)
  assert.deepEqual(calls.terminalHost.at(-1), { machine: "machine-2", client: clientB })

  unsubscribe()
  assert.equal(snapshots.length, 4)
})

test("stale roster requests cannot overwrite newer roster status or survive dispose", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)

  const req1 = controller.beginRosterRequest()
  assert.equal(controller.setRosterStatus(req1, "loading"), true)

  const req2 = controller.beginRosterRequest()
  assert.equal(controller.isCurrentRosterRequest(req1), false)
  assert.equal(controller.setRosterStatus(req1, "failed", () => {}), false)
  assert.equal(controller.setRosterStatus(req2, "ready"), true)

  controller.invalidateRosterRequests()
  assert.equal(controller.isCurrentRosterRequest(req2), false)
  assert.equal(controller.setRosterStatus(req2, "failed"), false)
  // Authoritative rename updates pass null generation directly.
  assert.equal(controller.setRosterStatus(null, "ready"), true)

  const req3 = controller.beginRosterRequest()
  controller.dispose()
  assert.equal(controller.isCurrentRosterRequest(req3), false)
  assert.equal(controller.setRosterStatus(req3, "ready"), false)

  assert.deepEqual(calls.rosterStatus, [
    { status: "loading", hasRetry: false },
    { status: "ready", hasRetry: false },
    { status: "ready", hasRetry: false },
  ])
})

test("ensureMachineSubscriptions preserves in-flight registrations on same machine, swaps cleanly on switch, and rejects stale callbacks", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)
  let activeClient: CloudClientHandle | null = fakeClient("1")

  controller.pointMachine("mac-a", activeClient)
  controller.ensureMachineSubscriptions({
    machineID: "mac-a",
    apiOrigin: "https://api.example.test",
    reinstall: false,
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled.length, 1)
  assert.equal(calls.webhooksInstalled.length, 1)
  assert.equal(calls.webhooksInstalled[0]!.connected(), activeClient)

  // Re-choosing the same machine does not tear down in-flight registrations.
  controller.ensureMachineSubscriptions({
    machineID: "mac-a",
    apiOrigin: "https://api.example.test",
    reinstall: false,
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled.length, 1)
  assert.equal(calls.pushInstalled[0]!.uninstalled, 0)
  assert.equal(calls.webhooksInstalled[0]!.uninstalled, 0)

  // Fleet repointing keeps existing account push / webhook subscriptions usable.
  controller.pointMachine("mac-b", activeClient)
  assert.equal(calls.pushInstalled[0]!.connected(), activeClient)

  // Explicit machine switch reinstalls and invalidates previous subscription handles.
  controller.ensureMachineSubscriptions({
    machineID: "mac-b",
    apiOrigin: "https://api.example.test",
    reinstall: true,
    getClient: () => activeClient,
  })
  assert.equal(calls.pushInstalled[0]!.uninstalled, 1)
  assert.equal(calls.webhooksInstalled[0]!.uninstalled, 1)
  assert.equal(calls.pushInstalled.length, 2)
  assert.equal(calls.webhooksInstalled.length, 2)
  assert.throws(() => calls.webhooksInstalled[0]!.connected(), { code: "offline" })
  assert.throws(() => calls.pushInstalled[0]!.connected(), { code: "offline" })
  assert.equal(calls.webhooksInstalled[1]!.connected(), activeClient)

  // Missing client throws offline even for the active subscription.
  activeClient = null
  assert.throws(() => calls.webhooksInstalled[1]!.connected(), { code: "offline" })
})

test("dispose tears down every seam atomically and allows clean StrictMode reactivation", () => {
  const { sinks, calls } = makeFakeSinks()
  const controller = new CloudRuntimeController(sinks)
  const client = fakeClient("strict")

  controller.installTransportSeams({
    manager: {} as never,
    diagnosticsSource: {} as never,
    schedulePresence: async () => [],
  })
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
    reinstall: false,
    getClient: () => client,
  })

  controller.dispose()
  const disposed = controller.getSnapshot()
  assert.equal(disposed.disposed, true)
  assert.equal(disposed.connected, false)
  assert.equal(disposed.transportInstalled, false)
  assert.equal(disposed.subscriptionsInstalled, false)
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
  assert.equal(calls.pushInstalled[0]!.uninstalled, 1)
  assert.equal(calls.webhooksInstalled[0]!.uninstalled, 1)
  assert.throws(() => calls.pushInstalled[0]!.connected(), { code: "offline" })

  // Calling clearTransportSeams after dispose is a safe no-op (no duplicate clear).
  controller.clearTransportSeams("source_removed")
  assert.deepEqual(calls.diagnosticsCleared, ["source_removed"])

  // Reactivating after StrictMode cleanup works cleanly under a new generation.
  const conn2 = controller.attachConnection({
    client,
    accountMachines: async () => ({ machines: [], syncing: false, retryAfterMs: 0 }),
    projectSyncSeam: {} as never,
  })
  assert.equal(controller.getSnapshot().disposed, false)
  assert.equal(controller.isCurrentConnection(conn2), true)
  assert.ok(conn2 > conn)
})
