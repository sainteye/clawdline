import assert from "node:assert/strict"
import { test } from "node:test"
import { ApiClient, LocalHttpTransport, type ApiTransport } from "./api-client.ts"
import { RefusalError } from "./refusal.ts"

test("the API client switches reads, streams and capabilities while captures keep their target", async () => {
  const localStream = { open: () => ({ close() {} }) }
  const local = new LocalHttpTransport(() => async (input) => Response.json({ served_by: "local", input }), () => localStream)
  const client = new ApiClient({ transport: local })
  const localTarget = client.captureTarget()
  const remoteFetch: typeof fetch = async () => Response.json({ error: "cloud_reconnecting" }, { status: 503 })
  const cloud: ApiTransport = {
    mode: "cloud",
    fetch: remoteFetch,
    stream: () => undefined,
    capabilities: () => ({
      mode: "cloud", mayWrite: () => false, supportsLocalScreen: () => false,
      supportsLocalStorage: () => false, isRemote: () => true,
    }),
    captureTarget: () => ({ mode: "cloud", fetch: remoteFetch, current: () => true }),
    forMachine: async () => cloud,
  }

  assert.deepEqual(await client.health(), { served_by: "local", input: "/v1/health" })
  assert.equal(client.transport().stream(), localStream)
  assert.equal(client.capabilities().supportsLocalScreen(), true)
  assert.equal(client.capabilities().supportsLocalStorage(), true)
  assert.equal(client.capabilities().mayWrite(), true)
  assert.equal(client.isCloud(), false)
  assert.equal(localTarget.current(), true)

  client.useTransport(cloud)
  const cloudTarget = client.captureTarget()
  assert.equal(client.isCloud(), true)
  assert.equal(client.capabilities().mode, "cloud")
  assert.equal(client.capabilities().isRemote(), true)
  assert.equal(client.capabilities().mayWrite(), false)
  assert.equal(client.capabilities().supportsLocalScreen(), false)
  assert.equal(client.capabilities().supportsLocalStorage(), false)
  assert.equal(client.transport().stream(), undefined)
  assert.equal(await client.forMachine("fixture-machine"), cloud)
  assert.equal(localTarget.current(), false)
  assert.equal(cloudTarget.current(), true)
  await assert.rejects(client.health(), (error) => error instanceof RefusalError && error.code === "cloud_reconnecting")

  client.useTransport(local)
  assert.equal(cloudTarget.current(), false)
  assert.equal(localTarget.current(), false, "revisiting the same transport does not resurrect an old capture")
  assert.deepEqual(await (await localTarget.fetch("/v1/test")).json(), { served_by: "local", input: "/v1/test" })
})
