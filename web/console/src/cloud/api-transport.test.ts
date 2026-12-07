import assert from "node:assert/strict"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
// The console suite discovers tests under src, including the shared client's contract cases.
import "../../../core/src/api-client.test.ts"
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
  let connection: CloudWriteClient | null = client
  const reader = relayWithWrites("selected", { carry: CARRY_TABLE })
  reader.attach(client)
  const active = new CloudRelayTransport(reader, () => connection)
  const pinned = await active.forMachine("pinned")
  const write = { method: "POST", headers: { "Idempotency-Key": "receipt" }, body: "{}" }

  assert.equal((await active.fetch(settings)).status, 200)
  assert.equal((await pinned.fetch(settings)).status, 200)
  assert.equal((await pinned.fetch(stop, write)).status, 200)
  assert.equal((await pinned.fetch("/v1/orchestrator/schedules?machine=selected")).status, 501)
  connection = { ...client }
  assert.equal((await pinned.fetch(settings)).status, 200)
  connection = { ...client, account: "different" }
  assert.equal((await pinned.fetch(stop, write)).status, 503)
  assert.deepEqual(calls, [
    ["selected", "computer-settings-read", {}, "read"],
    ["pinned", "computer-settings-read", {}, "read"],
    ["receipt", "pinned", "computer-stop", { item: {} }, "action"],
    ["pinned", "computer-settings-read", {}, "read"],
  ])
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
