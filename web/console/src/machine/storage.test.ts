import { test } from "node:test"
import assert from "node:assert/strict"
import { RefusalError, TransportError } from "../../../core/src/refusal.ts"
import { openMachineDashboard, registerMachineDashboardOpener } from "./dashboard-trigger.ts"
import {
  readMachineStorageBreakdown,
  reclaimReasonWord,
  storageBreakdownPath,
  storageCategoryWord,
  storageManagedByWord,
  storageSharePercent,
} from "./storage.ts"

test("readMachineStorageBreakdown reads cached and refresh endpoints", async () => {
  const seen: string[] = []
  const payload = {
    known: true,
    refreshing: false,
    measured_at: 1700000000,
    total_bytes: 1024,
    is_lower_bound: false,
    disk: { known: true, free_bytes: 99999, at: 1700000000 },
    reclaim: { known: true, kept: 0, failures: 0, removing: 0, deferred: 0, reasons: [] },
    buckets: [
      { category: "build_cache", known: true, bytes: 1024, is_lower_bound: false, managed_by: "automatic", item_count: 0 },
    ],
  }
  const fakeFetch = (async (input: RequestInfo | URL) => {
    seen.push(String(input))
    return new Response(JSON.stringify(payload), { status: 200, headers: { "Content-Type": "application/json" } })
  }) as typeof fetch

  const first = await readMachineStorageBreakdown(storageBreakdownPath(false), fakeFetch)
  assert.equal(first.total_bytes, 1024)
  assert.equal(first.buckets.length, 1)
  const second = await readMachineStorageBreakdown(storageBreakdownPath(true), fakeFetch)
  assert.equal(second.known, true)
  assert.deepEqual(seen, ["/v1/machine/storage/breakdown", "/v1/machine/storage/breakdown?refresh=1"])
})

test("readMachineStorageBreakdown surfaces typed refusal and transport errors", async () => {
  const refusalFetch = (async () =>
    new Response(JSON.stringify({ error: "cloud_not_carried", detail: "local only" }), { status: 501 })
  ) as typeof fetch
  await assert.rejects(
    () => readMachineStorageBreakdown(storageBreakdownPath(false), refusalFetch),
    (err: unknown) => err instanceof RefusalError && err.code === "cloud_not_carried",
  )

  const badJsonFetch = (async () => new Response("not-json", { status: 200 })) as typeof fetch
  await assert.rejects(
    () => readMachineStorageBreakdown(storageBreakdownPath(false), badJsonFetch),
    (err: unknown) => err instanceof TransportError,
  )
})

test("storageSharePercent and category/managed/reason labels handle edge cases", () => {
  assert.equal(storageSharePercent(0, 100), 0)
  assert.equal(storageSharePercent(10, 0), 0)
  assert.equal(storageSharePercent(1, 10000), 2)
  assert.equal(storageSharePercent(50, 100), 50)
  assert.equal(storageSharePercent(200, 100), 100)

  assert.ok(storageCategoryWord("build_cache").length > 0)
  assert.ok(storageManagedByWord("automatic").length > 0)
  assert.ok(reclaimReasonWord("within_grace").length > 0)
  assert.equal(storageCategoryWord("unknown_future_category"), storageManagedByWord("unknown_mode"))
})

test("dashboard trigger opens requested pane and cleans up on unregister", () => {
  const opened: string[] = []
  const unregister = registerMachineDashboardOpener((pane) => opened.push(pane))
  assert.equal(openMachineDashboard("storage"), true)
  assert.equal(openMachineDashboard(), true)
  assert.deepEqual(opened, ["storage", "resources"])
  unregister()
  assert.equal(openMachineDashboard("storage"), false)
})
