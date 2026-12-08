import assert from "node:assert/strict"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import { computerApi, ComputerRefusal } from "../computer/api.ts"
import { ApiClient, LocalHttpTransport } from "../../../core/src/api-client.ts"
import { RefusalError } from "../../../core/src/refusal.ts"
import { SESSION_INVENTORY_ID } from "./client-identity.ts"
import { statusProjection } from "./status-projection.ts"
import { CloudRelayTransport, relayWithWrites } from "./api-transport.ts"
import { CARRY_TABLE } from "./carry.ts"
import type { CloudWriteClient } from "./relay-writer.ts"

const settings = "/v1/computer/settings"
const stop = "/v1/computer/stop"

test("the Cloud API transport keeps reads, keyed writes and renewal on the pinned machine", async () => {
  const calls: unknown[][] = []
  const client = {
    account: "account", deviceID: "viewer", ready: true, allowWrites: true,
    _machineRequest: async (...args) => { calls.push(args.slice(0, 4)); return { ok: true } },
    _machineRequestAs: async (...args) => { calls.push(args.slice(0, 5)); return { ok: true } },
  } as CloudWriteClient
  const initial = Proxy.revocable(client, {})
  let connection: CloudWriteClient | null = initial.proxy
  const reader = relayWithWrites("selected", { carry: CARRY_TABLE })
  reader.attach(initial.proxy)
  const active = new CloudRelayTransport(reader, () => connection)
  const pinned = await active.forMachine("pinned")
  const write = { method: "POST", headers: { "Idempotency-Key": "receipt" }, body: "{}" }

  assert.equal((await active.fetch(settings)).status, 200)
  assert.equal(pinned.capabilities().mayWrite(), true)
  assert.equal((await pinned.fetch(settings)).status, 200)
  assert.equal((await pinned.fetch(stop, write)).status, 200)
  assert.equal((await pinned.fetch("/v1/orchestrator/schedules?machine=selected")).status, 501)
  initial.revoke()
  connection = { ...client, allowWrites: false, _machineRequest: async (...args) => {
    calls.push(["renewed", ...args.slice(0, 4)])
    return { ok: true }
  } }
  assert.equal(pinned.capabilities().mayWrite(), false)
  assert.equal((await pinned.fetch(settings)).status, 200)
  for (const changed of [{ account: "different" }, { deviceID: "different" }]) {
    connection = { ...client, ...changed }
    assert.equal(pinned.captureTarget().current(), false)
    assert.equal(pinned.capabilities().mayWrite(), false)
    assert.equal((await pinned.fetch(stop, write)).status, 503)
  }
  assert.deepEqual(calls, [
    ["selected", "computer-settings-read", {}, "read"],
    ["pinned", "computer-settings-read", {}, "read"],
    ["receipt", "pinned", "computer-stop", { item: {} }, "action"],
    ["renewed", "pinned", "computer-settings-read", {}, "read"],
  ])
})

test("a machine pinned without an authenticated identity cannot adopt a later connection", async () => {
  let requests = 0
  const client = {
    account: "account", deviceID: "viewer", ready: true, allowWrites: true,
    _machineRequest: async () => { requests++; return { ok: true } },
  } as unknown as CloudWriteClient
  let connection: CloudWriteClient | null = null
  const active = new CloudRelayTransport(relayWithWrites("selected", { carry: CARRY_TABLE }), () => connection)
  for (const unauthenticated of [null, { ...client, deviceID: null }, { ...client, account: null }]) {
    connection = unauthenticated
    const pinned = await active.forMachine("pinned")
    connection = client
    assert.equal(pinned.captureTarget().current(), false)
    assert.equal(pinned.capabilities().mayWrite(), false)
    assert.equal((await pinned.fetch(settings)).status, 503)
  }
  assert.equal(requests, 0)
  const authenticated = await active.forMachine("pinned")
  assert.equal((await authenticated.fetch(settings)).status, 200)
  assert.equal(requests, 1)
  connection = null
  const api = computerApi((path, init) => authenticated.fetch(path, init))
  await assert.rejects(api.settings(), (error) => error instanceof ComputerRefusal &&
    error.status === 503 && error.code === "cloud_reconnecting" && /renewing/.test(error.message))
  const uncarried = await authenticated.fetch("/v1/computer/not-carried")
  assert.equal(uncarried.status, 501)
  assert.deepEqual(await uncarried.json(), {
    ok: false, code: "cloud_not_carried", error: "This computer route is not carried over Clawdline Cloud.",
  })
})

test("the same Bot computer fetch resumes after a disconnect and refuses a changed viewer", async () => {
  const { outputFiles } = await build({
    stdin: {
      contents: `
        export { botComputerFetch } from "./computer/machine.ts"
        export { readThroughRelay } from "./cloud/install.ts"
        export { setTerminalHost } from "./cloud/terminal-host.ts"
        export { relayWithWrites } from "./cloud/api-transport.ts"
      `,
      resolveDir: fileURLToPath(new URL("../", import.meta.url)),
    },
    bundle: true, format: "esm", write: false,
  })
  const fixture = await import("data:text/javascript;base64," + Buffer.from(outputFiles[0].contents).toString("base64"))
  const fetchBefore = globalThis.fetch
  const calls: string[] = []
  const viewer = {
    account: "fixture-account", deviceID: "fixture-viewer", ready: true,
    _machineRequest: async (machine: string) => { calls.push(machine); return { ok: true } },
  }
  let current = true
  try {
    fixture.setTerminalHost({ machine: "selected", client: viewer })
    fixture.readThroughRelay(fixture.relayWithWrites("selected", {}))
    const fetchBot = fixture.botComputerFetch("bot-host", { machineID: "bot-host", browserRemote: true, current: () => current })
    fixture.setTerminalHost(null)
    current = false
    assert.equal((await fetchBot(settings)).status, 503)
    fixture.setTerminalHost({ machine: "selected", client: { ...viewer } })
    current = true
    assert.equal((await fetchBot(settings)).status, 200)
    fixture.setTerminalHost({ machine: "selected", client: { ...viewer, account: "other-account" } })
    assert.equal((await fetchBot(settings)).status, 503)
    fixture.setTerminalHost({ machine: "selected", client: viewer })
    current = false
    assert.equal((await fetchBot(settings)).status, 409)
    assert.deepEqual(calls, ["bot-host"])
  } finally {
    globalThis.fetch = fetchBefore
  }
})

test("the Cloud API transport refuses offline, reconnecting, and uncarried requests without fallback", async () => {
  const reader = relayWithWrites("selected", { carry: CARRY_TABLE })
  const active = new CloudRelayTransport(reader, () => null)
  const reconnecting = await active.fetch(settings)
  assert.equal(reconnecting.status, 503)
  assert.equal((await reconnecting.json()).code, "cloud_reconnecting")
  assert.equal(active.capabilities().mayWrite(), false)

  reader.attach({
    ready: true,
    _machineRequest: async () => { throw Object.assign(new Error("offline"), { code: "machine_offline" }) },
  } as unknown as CloudWriteClient)
  const offline = await active.fetch(settings)
  assert.equal(offline.status, 503)
  assert.equal((await offline.json()).code, "machine_offline")

  const uncarried = await active.fetch("/v1/not-in-vocabulary")
  assert.equal(uncarried.status, 501)
  assert.equal((await uncarried.json()).error, "cloud_not_carried")
})

test("the selected API transport intercepts only same-origin API requests and preserves captured targets", async () => {
  const { outputFiles } = await build({
    entryPoints: [fileURLToPath(new URL("../api-client.ts", import.meta.url))],
    bundle: true, format: "esm", write: false,
  })
  const { apiClient, captureApiTarget, installCloudTransport } = await import(
    "data:text/javascript;base64," + Buffer.from(outputFiles[0].contents).toString("base64")
  )
  const fetchBefore = globalThis.fetch
  const locationBefore = Object.getOwnPropertyDescriptor(globalThis, "location")
  Object.defineProperty(globalThis, "location", { configurable: true, value: new URL("https://console.invalid/") })
  globalThis.fetch = async () => Response.json({ served_by: "network" })
  try {
    const a = transportFixture("a")
    const b = transportFixture("b")
    const local = captureApiTarget()
    installCloudTransport(a)
    const pinned = captureApiTarget()
    assert.equal(local.current(), false)
    assert.deepEqual(await apiClient.health(), { served_by: "a" })
    assert.deepEqual(await (await fetch(new URL("https://console.invalid/v1/health"))).json(), { served_by: "a" })
    installCloudTransport(b)
    assert.equal(pinned.current(), false)
    assert.deepEqual(await (await pinned.fetch("/v1/health")).json(), { served_by: "a" })
    assert.deepEqual(await (await fetch(new Request("https://console.invalid/v1/health"))).json(), { served_by: "b" })
    for (const path of ["/catalog.json", "https://other.invalid/v1/health"]) {
      assert.deepEqual(await (await fetch(path)).json(), { served_by: "network" })
    }
  } finally {
    globalThis.fetch = fetchBefore
    if (locationBefore) Object.defineProperty(globalThis, "location", locationBefore)
    else Reflect.deleteProperty(globalThis, "location")
  }
})

function transportFixture(served_by: string) {
  const fetch = async () => Response.json({ served_by })
  return { mode: "cloud" as const, fetch, captureTarget: () => ({ fetch, current: () => true, mode: "cloud" }) }
}

test("one API client preserves Local and Cloud reads, keyed writes and typed refusals", async () => {
  const machine = "selected"
  const generation = "a".repeat(32)
  const session = { id: "fixture", machine, session: "fixture", execution_generation: generation, state: "idle" }
  const board = { board: { items: [], schemaVersion: 1 } }
  const schedules = { at: 2, schedules: [], unanswered: [] }
  const sent = { ok: true, id: session.id, action: "sent" }
  const writes: unknown[][] = []
  const effectiveWrites = new Set<string>()
  let localCalls = 0
  let remoteAttempts = 0
  let offline = false
  const local = new LocalHttpTransport(() => async (input, init) => {
    localCalls++
    if (input === "/v1/board") return Response.json(board)
    if (input === "/v1/orchestrator/schedules") return Response.json(schedules)
    if (input === "/v1/sessions") return Response.json({ sessions: [session], scan: { complete: true } })
    assert.equal(input, "/v1/sessions/fixture/send")
    assert.equal(init?.method, "POST")
    const key = new Headers(init?.headers).get("Idempotency-Key")
    const body = JSON.parse(String(init?.body))
    writes.push(["local", key, body.text])
    if (!body.text) return Response.json({ error: "bad_request" }, { status: 400 })
    return Response.json(sent)
  })
  const client = {
    ready: true, allowWrites: true,
    events: () => () => {},
    transcript: async () => assert.fail("unexpected legacy transcript read"),
    sessions: async () => ({ sessions: [session], at: 2, scan: {} }),
    schedules: async () => schedules,
    sessionInventoryByMachine: new Map([[machine, { ids: [machine + "\u0000" + session.id] }]]),
    orchestratorSnapshots: new Map([[machine, { machine: { commands: ["send", "session-receipt"] } }]]),
    _machineRequest: async (selected: string, word: string, fields: unknown) => {
      assert.deepEqual([selected, word, fields], [machine, "board", { project: "", item: "" }])
      return board
    },
    _read: async (identity: unknown, word: string, fields: Record<string, unknown>, reply: string) => {
      remoteAttempts++
      assert.deepEqual(identity, { machine, session: session.id })
      assert.equal(word, "send")
      assert.equal(reply, "action:" + fields.request)
      assert.equal(fields.execution_generation, generation)
      if (offline) throw Object.assign(new Error("Machine is offline"), { code: "machine_offline", layer: "relay", status: 503 })
      if (!fields.text) throw Object.assign(new Error("Text is required"), { code: "bad_request", layer: "mac_route", status: 400 })
      writes.push(["cloud", fields.request, fields.text])
      effectiveWrites.add(String(fields.request))
      return sent
    },
  }
  const reader = relayWithWrites(machine, { carry: CARRY_TABLE, now: () => 2000 })
  const cloud = new CloudRelayTransport(reader, () => client, undefined, () => true)
  const api = new ApiClient({ transport: local })
  const refusal = (code: string, status: number) =>
    (error: unknown) => error instanceof RefusalError && error.code === code && error.status === status

  for (const transport of [local, cloud]) {
    api.useTransport(transport)
    assert.deepEqual(await api.board(), board)
    assert.deepEqual(await api.schedules(), schedules)
    const list = await api.sessions()
    assert.equal(list.scan.complete, true)
    assert.deepEqual(list.sessions, [session])
    assert.deepEqual(await api.send(session.id, "Fixture text", "receipt"), sent)
    await assert.rejects(api.send(session.id, "", "invalid"), refusal("bad_request", 400))
  }
  assert.deepEqual(await api.send(session.id, "Fixture text", "receipt"), sent)
  assert.deepEqual(writes, [
    ["local", "receipt", "Fixture text"], ["local", "invalid", ""],
    ["cloud", "receipt", "Fixture text"], ["cloud", "receipt", "Fixture text"],
  ])
  assert.deepEqual([...effectiveWrites], ["receipt"])

  const lastLocalCall = localCalls
  offline = true
  await assert.rejects(api.send(session.id, "Offline text", "offline"), refusal("machine_offline", 503))
  assert.equal(remoteAttempts, 4, "the offline refusal is observed exactly once")

  const reconnecting = new CloudRelayTransport(reader, () => null, undefined, () => true)
  api.useTransport(reconnecting)
  await assert.rejects(api.send(session.id, "Offline text", "reconnecting"), refusal("cloud_reconnecting", 503))
  offline = false
  api.useTransport(cloud)
  await assert.rejects(api.coordinator(), refusal("cloud_not_carried", 501))
  assert.deepEqual(await api.board(), board)
  assert.equal(remoteAttempts, 4, "connection recovery cannot send a refused write")
  assert.equal(localCalls, lastLocalCall, "Cloud does not fall back to local HTTP")
})

test("Cloud API session status cannot supply transcript or display content", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] })
  const machine = "selected", session = "fixture", generation = "a".repeat(32)
  const now = 2000
  const content = "must stay behind the content grant"
  const statusSnapshots = new Map<string, unknown>()
  const hold = (id: string, payload: unknown) => statusSnapshots.set(JSON.stringify([machine, id]), {
    identity: { machine, session: id }, observedAt: now, sequence: statusSnapshots.size + 1, payload,
  })
  const source = { freshness: "current", observed_at: 2 }
  hold(SESSION_INVENTORY_ID, { at: 2, complete: true, inventory: { version: 1, sessions: [session] },
    snapshot_generation: generation })
  hold(session, {
    machine_id: machine, session_id: session, state: "waiting", inventory_complete: true,
    snapshot_generation: generation, execution_generation: generation, projected_at: 2, source,
    title: content, cwd: content, transcript: content, menu: { options: [content] },
  })
  let contentReads = 0
  const client = {
    events: () => () => {},
    transcript: async () => assert.fail("unexpected legacy transcript read"),
    sessions: async () => ({ sessions: [], at: 2, scan: {} }),
    statusSnapshots, ready: true,
    transcriptForGeneration: async (destination: unknown) => {
      contentReads++
      assert.deepEqual(destination, { machineID: machine, sessionID: session, executionGeneration: generation })
      throw Object.assign(new Error("Content grant required"), { code: "read_transcript_required", status: 403 })
    },
  }
  const reader = relayWithWrites(machine, { carry: CARRY_TABLE, now: () => now, classicStatus: true,
    machineProjection: async () => statusProjection(client, machine, now) })
  const api = new ApiClient({ transport: new CloudRelayTransport(reader, () => client, undefined, () => true) })
  const list = await api.sessions()
  assert.deepEqual(list.sessions.map((row) => [row.id, row.state]), [[session, "waiting"]])
  assert.equal(JSON.stringify(list).includes(content), false)
  assert.equal(contentReads, 0)
  await assert.rejects(api.transcript(session), (error) =>
    error instanceof RefusalError && error.code === "read_transcript_required" && error.status === 403)
  assert.equal(contentReads, 1)
})
