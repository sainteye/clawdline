import test from "node:test"
import assert from "node:assert/strict"
import { localQuantile, parseLocalPerformance, readLocalPerformance } from "./api-performance.ts"

test("owner percentiles use merged counts and keep empty and overflow unavailable",()=>{
  const bounds=[1,2,5,10,20,50,100,200,500,1000,2000,5000,10000,30000,60000]
  const bins=Array(16).fill(0);bins[0]=99;bins[15]=1
  assert.equal(localQuantile({bins,count:100,sum_ms:90000,max_ms:80000},bounds,95),1)
  assert.equal(localQuantile({bins,count:100,sum_ms:90000,max_ms:80000},bounds,100),null)
  assert.equal(localQuantile({bins:Array(16).fill(0),count:0,sum_ms:0,max_ms:0},bounds,95),null)
})
test("owner reads use only their explicit machine URL and refuse authorization loss",async()=>{
  let seen="",options:RequestInit|undefined
  const get=(async(url,init)=>{seen=String(url);options=init;return new Response("",{status:403})}) as typeof fetch
  await assert.rejects(readLocalPerformance(get,"/v1/api-performance?hours=1",new AbortController().signal),/api_performance_refused/)
  assert.equal(seen,"/v1/api-performance?hours=1");assert.equal(options?.credentials,"same-origin");assert.equal(options?.cache,"no-store")
})
test("parseLocalPerformance accepts optional slow_threshold_ms, recent_slow and inflight rows", () => {
  const emptyHist = { bins: Array(16).fill(0), count: 0, sum_ms: 0, max_ms: 0 }
  const emptyTotals = { completed: 0, status_5xx: 0, cancelled: 0, stream_opened: 0, stream_completed: 0, finite_latency_ms: emptyHist, stream_lifetime_ms: emptyHist }
  const base = {
    schema: 1, source: "owner_local", boot_id: "b1", build: "dev", at_ms: 1000, stale: false,
    from_ms: 0, until_ms: 1000, resolution_seconds: 60, points: [], recent_minutes: [],
    totals: emptyTotals, slow_routes: [], recent_slow_routes: [], active: 1, open_streams: 0,
    oldest_active_age_ms: 100, active_coverage_complete: true, storage_state: "ok",
    persisted_at_ms: 1000, unpersisted_seconds: 0, dropped: 0, queued_events: 0,
    loss_scope_known: true, route_overflow: 0,
    histogram_upper_bounds_ms: [1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000, 10000, 30000, 60000],
  }
  const legacy = parseLocalPerformance(base)
  assert.equal(legacy.slow_threshold_ms, undefined)
  assert.equal(legacy.recent_slow, undefined)
  assert.equal(legacy.inflight, undefined)

  const current = parseLocalPerformance({
    ...base,
    slow_threshold_ms: 500,
    recent_slow: [{ at_ms: 900, route: "GET /v1/slow", caller: "local", status: 200, duration_ms: 820.5, cancelled: false }],
    inflight: [{ started_at_ms: 700, elapsed_ms: 300, route: "GET /v1/busy", caller: "device" }],
  })
  assert.equal(current.slow_threshold_ms, 500)
  assert.equal(current.recent_slow?.length, 1)
  assert.equal(current.recent_slow?.[0].route, "GET /v1/slow")
  assert.equal(current.inflight?.length, 1)
  assert.equal(current.inflight?.[0].elapsed_ms, 300)
})
