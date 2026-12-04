import { test } from "node:test"
import assert from "node:assert/strict"
import {
  filterRouteRows,
  filterSlowLogRows,
  mergeLocalPerformances,
  slowCountAbove,
  slowRequestsQuery,
  sortMergedRoutes,
} from "./model.ts"
import type { Histogram, LocalPerformance, LocalTotals } from "../../machine/api-performance.ts"

const BOUNDS = [1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000, 10000, 30000, 60000]

function hist(bins: Partial<Record<number, number>>, sumMs: number, maxMs: number): Histogram {
  const arr = new Array(16).fill(0)
  let count = 0
  for (const [k, v] of Object.entries(bins)) {
    arr[Number(k)] = v ?? 0
    count += v ?? 0
  }
  return { bins: arr, count, sum_ms: sumMs, max_ms: maxMs }
}

function totals(h: Histogram, s5xx = 0, cancelled = 0): LocalTotals {
  return {
    completed: h.count,
    status_5xx: s5xx,
    cancelled,
    stream_opened: 0,
    stream_completed: 0,
    finite_latency_ms: h,
    stream_lifetime_ms: hist({}, 0, 0),
  }
}

function fixturePerf(overrides: Partial<LocalPerformance> = {}): LocalPerformance {
  const fast = totals(hist({ 5: 10 }, 400, 48))
  return {
    schema: 1,
    source: "owner_local",
    boot_id: "b1",
    build: "v3.4.0-dev",
    at_ms: 1_700_000_000_000,
    stale: false,
    from_ms: 1_699_996_400_000,
    until_ms: 1_700_000_000_000,
    resolution_seconds: 3600,
    points: [],
    recent_minutes: [],
    totals: fast,
    slow_routes: [{ route: "GET /v1/sessions", totals: fast }],
    recent_slow_routes: [],
    active: 1,
    open_streams: 2,
    oldest_active_age_ms: 120,
    active_coverage_complete: true,
    storage_state: "ok",
    persisted_at_ms: 1_700_000_000_000,
    unpersisted_seconds: 0,
    dropped: 0,
    queued_events: 0,
    loss_scope_known: true,
    route_overflow: 0,
    histogram_upper_bounds_ms: BOUNDS,
    ...overrides,
  }
}

test("slowCountAbove counts only bins strictly above thresholdMs", () => {
  // bin 8 is (200, 500], bin 9 is (500, 1000], bin 10 is (1000, 2000], bin 15 is >60000
  const h = hist({ 4: 5, 8: 7, 9: 3, 10: 2, 15: 1 }, 90000, 65000)
  assert.equal(slowCountAbove(h, BOUNDS, 500), 6)
  assert.equal(slowCountAbove(h, BOUNDS, 1000), 3)
  assert.equal(slowCountAbove(h, BOUNDS, 60000), 1)
})

test("mergeLocalPerformances merges histograms, routes, slow logs, and inflight across machines", () => {
  const m1 = fixturePerf({
    at_ms: 1_700_000_001_000,
    totals: totals(hist({ 5: 8, 9: 2 }, 1800, 900), 1, 0),
    slow_routes: [{ route: "GET /v1/orchestrator/inventory", totals: totals(hist({ 9: 2 }, 1600, 900)) }],
    slow_threshold_ms: 500,
    recent_slow: [
      { at_ms: 1_700_000_000_500, route: "GET /v1/orchestrator/inventory", caller: "local", status: 200, duration_ms: 900 },
    ],
    inflight: [
      { started_at_ms: 1_699_999_995_000, elapsed_ms: 6000, route: "POST /v1/orchestrator/tasks", caller: "local" },
    ],
  })
  const m2 = fixturePerf({
    at_ms: 1_700_000_002_000,
    totals: totals(hist({ 5: 4, 11: 1 }, 4200, 4100), 0, 1),
    slow_routes: [
      { route: "GET /v1/orchestrator/inventory", totals: totals(hist({ 11: 1 }, 4100, 4100)) },
      { route: "GET /v1/sessions", totals: totals(hist({ 5: 4 }, 100, 30)) },
    ],
    slow_threshold_ms: 500,
    recent_slow: [
      { at_ms: 1_700_000_001_500, route: "GET /v1/orchestrator/inventory", caller: "cloud", detail: "repo=2ms rows=4050ms", status: 504, duration_ms: 4100, cancelled: true },
    ],
    inflight: [
      { started_at_ms: 1_700_000_000_000, elapsed_ms: 2000, route: "GET /v1/update/fresh", caller: "device" },
    ],
  })

  const merged = mergeLocalPerformances([
    { machineName: "mac-a", data: m1 },
    { machineName: "linux-b", data: m2 },
  ], 24)
  assert.ok(merged)
  assert.equal(merged.supports_slow_log, true)
  assert.equal(merged.totals.completed, 15)
  assert.equal(merged.totals.status_5xx, 1)
  assert.equal(merged.totals.cancelled, 1)
  assert.equal(merged.totals.finite_latency_ms.max_ms, 4100)
  assert.equal(merged.slow_routes[0].route, "GET /v1/orchestrator/inventory")
  assert.deepEqual(merged.slow_routes[0].machines, ["linux-b", "mac-a"])
  assert.equal(merged.recent_slow.length, 2)
  assert.equal(merged.recent_slow[0].machine, "linux-b")
  assert.equal(merged.recent_slow[0].duration_ms, 4100)
  assert.equal(merged.inflight[0].route, "POST /v1/orchestrator/tasks")
  assert.equal(merged.inflight[0].elapsed_ms, 6000)

  const byMax = sortMergedRoutes(merged.slow_routes, BOUNDS, "max")
  assert.equal(byMax[0].route, "GET /v1/orchestrator/inventory")

  assert.equal(filterSlowLogRows(merged.recent_slow, "linux", 500).length, 1)
  assert.equal(filterSlowLogRows(merged.recent_slow, "rows=4050ms", 500).length, 1)
  assert.equal(filterSlowLogRows(merged.recent_slow, "", 2000).length, 1)
  assert.equal(filterRouteRows(merged.slow_routes, "sessions").length, 1)
})

test("mergeLocalPerformances handles older daemons without slow_log fields", () => {
  const older = fixturePerf()
  const merged = mergeLocalPerformances([{ machineName: "old-box", data: older }], 1)
  assert.ok(merged)
  assert.equal(merged.supports_slow_log, false)
  assert.deepEqual(merged.unsupported_machines, ["old-box"])
  assert.deepEqual(merged.recent_slow, [])
  assert.deepEqual(merged.inflight, [])
  assert.equal(slowRequestsQuery(24), "/v1/api-performance?hours=24")
})

test("mergeLocalPerformances preserves mixed-fleet warnings, exact totals before slicing, compatible bounds, and overflow ties", () => {
  const newer = fixturePerf({
    slow_threshold_ms: 500,
    active_coverage_complete: false,
    points: [
      { start_ms: 3600_000, end_ms: 7200_000, state: "ok", covered_seconds: 3600, totals: totals(hist({ 5: 3 }, 90, 30)), source: { mixed: false } },
      { start_ms: 7200_000, end_ms: 10800_000, state: "ok", covered_seconds: 3600, totals: totals(hist({ 5: 2 }, 60, 30)), source: { mixed: false } },
    ],
    slow_routes: [
      { route: "GET /v1/overflow-a", totals: totals(hist({ 15: 2 }, 130_000, 70_000)) },
      { route: "GET /v1/overflow-b", totals: totals(hist({ 15: 5 }, 350_000, 75_000)) },
    ],
    recent_slow: Array.from({ length: 150 }, (_, i) => ({
      at_ms: 1_700_000_100_000 + i,
      route: "GET /v1/fast-slow",
      caller: "local",
      status: 200,
      duration_ms: 600,
    })),
    inflight: Array.from({ length: 150 }, (_, i) => ({
      started_at_ms: 1_700_000_000_000 - i,
      elapsed_ms: 3000 + i,
      route: `GET /v1/stuck-${i}`,
      caller: "local",
    })),
  })
  const olderDiffBounds = fixturePerf({
    histogram_upper_bounds_ms: [1, 5, 10, 50, 100, 500, 1000, 5000, 10000, 20000, 30000, 40000, 50000, 55000, 60000],
    points: [
      { start_ms: 7200_000, end_ms: 10800_000, state: "ok", covered_seconds: 3600, totals: totals(hist({ 11: 4 }, 12_000, 4000)), source: { mixed: false } },
    ],
  })
  const extraNew = fixturePerf({
    slow_threshold_ms: 500,
    recent_slow: [
      { at_ms: 1_700_000_000_000, route: "POST /v1/very-slow", caller: "cloud", status: 504, duration_ms: 9500 },
      ...Array.from({ length: 100 }, (_, i) => ({
        at_ms: 1_700_000_200_000 + i,
        route: "GET /v1/other-slow",
        caller: "local",
        status: 200,
        duration_ms: 700,
      })),
    ],
  })

  const merged = mergeLocalPerformances([
    { machineName: "new-a", data: newer },
    { machineName: "old-b", data: olderDiffBounds },
    { machineName: "new-c", data: extraNew },
  ], 6)
  assert.ok(merged)
  assert.equal(merged.supports_slow_log, true)
  assert.deepEqual(merged.unsupported_machines, ["old-b"])
  assert.deepEqual(merged.histogram_incompatible_machines, ["old-b"])
  assert.equal(merged.active_coverage_complete, false)
  // Full counts are computed before display slicing.
  assert.equal(merged.inflight_total, 150)
  assert.equal(merged.stuck_total, 150)
  assert.equal(merged.inflight.length, 150)
  assert.equal(merged.recent_slow_total, 251)
  assert.equal(merged.recent_slow.length, 200)
  // Filtering across recent_slow_all still finds the 9.5s row beyond the top 200 newest rows.
  assert.equal(filterSlowLogRows(merged.recent_slow_all, "", 5000).length, 1)
  // Points missing machines are marked partial, not ok.
  assert.equal(merged.points[0].state, "partial")
  // Two overflow routes break ties deterministically by sum_ms.
  const byP95 = sortMergedRoutes(merged.slow_routes, BOUNDS, "p95")
  assert.equal(byP95[0].route, "GET /v1/overflow-b")
  assert.equal(byP95[1].route, "GET /v1/overflow-a")
})
