import {
  localQuantile,
  type Histogram,
  type InflightRequestRow,
  type LocalPerformance,
  type LocalPoint,
  type LocalTotals,
  type SlowRequestRow,
} from "../../machine/api-performance.ts"

export const SLOW_HOURS = [1, 6, 24, 168] as const
export type SlowHours = (typeof SLOW_HOURS)[number]

export const SLOW_THRESHOLDS = [500, 1000, 2000, 5000] as const
export type SlowThreshold = (typeof SLOW_THRESHOLDS)[number]

export type RouteSortKey = "sum" | "p95" | "max" | "slow_count" | "count"

export type SlowLogRow = SlowRequestRow & { machine?: string }
export type InflightLogRow = InflightRequestRow & { machine?: string }

export type MergedRouteRow = {
  route: string
  totals: LocalTotals
  machines?: string[]
}

export type MergedPerformance = {
  hours: SlowHours
  at_ms: number
  from_ms: number
  until_ms: number
  resolution_seconds: number
  bounds: number[]
  totals: LocalTotals
  points: LocalPoint[]
  slow_routes: MergedRouteRow[]
  recent_slow_routes: MergedRouteRow[]
  recent_slow: SlowLogRow[]
  inflight: InflightLogRow[]
  active: number
  open_streams: number
  oldest_active_age_ms: number | null
  dropped: number
  storage_state: string
  slow_threshold_ms: number
  supports_slow_log: boolean
  stale: boolean
}

export type SlowMachineOutcome = {
  id: string
  name: string
  status: "ok" | "offline" | "unsupported" | "refused" | "failed"
  data?: LocalPerformance
}

export function slowRequestsQuery(hours: SlowHours): string {
  return `/v1/api-performance?hours=${hours}`
}

function emptyHistogram(): Histogram {
  return { bins: new Array(16).fill(0), count: 0, sum_ms: 0, max_ms: 0 }
}

function emptyTotals(): LocalTotals {
  return {
    completed: 0,
    status_5xx: 0,
    cancelled: 0,
    stream_opened: 0,
    stream_completed: 0,
    finite_latency_ms: emptyHistogram(),
    stream_lifetime_ms: emptyHistogram(),
  }
}

function mergeHistogram(target: Histogram, add: Histogram) {
  for (let i = 0; i < 16; i++) {
    target.bins[i] = (target.bins[i] ?? 0) + (add.bins[i] ?? 0)
  }
  target.count += add.count
  target.sum_ms += add.sum_ms
  if (add.max_ms > target.max_ms) target.max_ms = add.max_ms
}

function mergeTotals(target: LocalTotals, add: LocalTotals) {
  target.completed += add.completed
  target.status_5xx += add.status_5xx
  target.cancelled += add.cancelled
  target.stream_opened += add.stream_opened
  target.stream_completed += add.stream_completed
  mergeHistogram(target.finite_latency_ms, add.finite_latency_ms)
  mergeHistogram(target.stream_lifetime_ms, add.stream_lifetime_ms)
}

/** Exact count of finite requests strictly slower than thresholdMs from histogram bins. */
export function slowCountAbove(h: Histogram, bounds: readonly number[], thresholdMs: number): number {
  let count = 0
  for (let i = 0; i < h.bins.length; i++) {
    // Bin i holds values <= bounds[i] (or > last bound when i === bounds.length).
    // Include bin i when its lower bound is >= thresholdMs, i.e., previous upper bound >= thresholdMs.
    const prevBound = i === 0 ? 0 : (bounds[i - 1] ?? Infinity)
    if (prevBound >= thresholdMs) count += h.bins[i] ?? 0
  }
  return count
}

export function mergeLocalPerformances(
  items: ReadonlyArray<{ machineName: string; data: LocalPerformance }>,
  hours: SlowHours,
): MergedPerformance | null {
  if (items.length === 0) return null
  const first = items[0].data
  const bounds = first.histogram_upper_bounds_ms
  const totals = emptyTotals()
  const pointMap = new Map<number, LocalPoint>()
  const routeMap = new Map<string, { totals: LocalTotals; machines: Set<string> }>()
  const recentRouteMap = new Map<string, { totals: LocalTotals; machines: Set<string> }>()
  const recentSlow: SlowLogRow[] = []
  const inflight: InflightLogRow[] = []

  let atMS = 0
  let fromMS = first.from_ms
  let untilMS = first.until_ms
  let active = 0
  let openStreams = 0
  let oldestActive: number | null = null
  let dropped = 0
  let storageState = "ok"
  let slowThresholdMS = 500
  let supportsSlowLog = false
  let stale = false

  const addRoutes = (
    dest: Map<string, { totals: LocalTotals; machines: Set<string> }>,
    rows: readonly { route: string; totals: LocalTotals }[],
    machineName: string,
  ) => {
    for (const r of rows) {
      let held = dest.get(r.route)
      if (!held) {
        held = { totals: emptyTotals(), machines: new Set() }
        dest.set(r.route, held)
      }
      mergeTotals(held.totals, r.totals)
      if (machineName) held.machines.add(machineName)
    }
  }

  for (const { machineName, data } of items) {
    if (data.at_ms > atMS) atMS = data.at_ms
    if (data.from_ms < fromMS) fromMS = data.from_ms
    if (data.until_ms > untilMS) untilMS = data.until_ms
    mergeTotals(totals, data.totals)
    active += data.active
    openStreams += data.open_streams
    if (data.oldest_active_age_ms !== null && (oldestActive === null || data.oldest_active_age_ms > oldestActive)) {
      oldestActive = data.oldest_active_age_ms
    }
    dropped += data.dropped
    if (data.stale) stale = true
    if (data.storage_state !== "ok") storageState = data.storage_state
    if (data.slow_threshold_ms !== undefined) {
      supportsSlowLog = true
      slowThresholdMS = data.slow_threshold_ms
    }
    for (const p of data.points) {
      let held = pointMap.get(p.start_ms)
      if (!held) {
        held = {
          start_ms: p.start_ms,
          end_ms: p.end_ms,
          state: p.state,
          covered_seconds: p.covered_seconds,
          totals: emptyTotals(),
          source: { mixed: p.source.mixed },
        }
        pointMap.set(p.start_ms, held)
      }
      mergeTotals(held.totals, p.totals)
      if (p.covered_seconds > held.covered_seconds) held.covered_seconds = p.covered_seconds
      if (held.state === "missing" && p.state !== "missing") held.state = p.state
      else if (p.state === "partial") held.state = "partial"
    }
    addRoutes(routeMap, data.slow_routes, machineName)
    addRoutes(recentRouteMap, data.recent_slow_routes, machineName)
    if (data.recent_slow) {
      for (const row of data.recent_slow) {
        recentSlow.push(machineName ? { ...row, machine: machineName } : { ...row })
      }
    }
    if (data.inflight) {
      for (const row of data.inflight) {
        inflight.push(machineName ? { ...row, machine: machineName } : { ...row })
      }
    }
  }

  const toRoutes = (map: Map<string, { totals: LocalTotals; machines: Set<string> }>): MergedRouteRow[] =>
    [...map.entries()]
      .map(([route, v]) => ({ route, totals: v.totals, ...(v.machines.size > 0 ? { machines: [...v.machines].sort() } : {}) }))
      .sort((a, b) => b.totals.finite_latency_ms.sum_ms - a.totals.finite_latency_ms.sum_ms || a.route.localeCompare(b.route))

  recentSlow.sort((a, b) => b.at_ms - a.at_ms || b.duration_ms - a.duration_ms)
  inflight.sort((a, b) => b.elapsed_ms - a.elapsed_ms || a.started_at_ms - b.started_at_ms)

  return {
    hours,
    at_ms: atMS,
    from_ms: fromMS,
    until_ms: untilMS,
    resolution_seconds: first.resolution_seconds,
    bounds,
    totals,
    points: [...pointMap.values()].sort((a, b) => a.start_ms - b.start_ms),
    slow_routes: toRoutes(routeMap),
    recent_slow_routes: toRoutes(recentRouteMap),
    recent_slow: recentSlow.slice(0, 200),
    inflight: inflight.slice(0, 100),
    active,
    open_streams: openStreams,
    oldest_active_age_ms: oldestActive,
    dropped,
    storage_state: storageState,
    slow_threshold_ms: slowThresholdMS,
    supports_slow_log: supportsSlowLog,
    stale,
  }
}

export function sortMergedRoutes(
  rows: readonly MergedRouteRow[],
  bounds: readonly number[],
  sortBy: RouteSortKey,
  thresholdMs = 500,
): MergedRouteRow[] {
  const p95Score = (h: Histogram): number => {
    if (h.count === 0) return -1
    const q = localQuantile(h, [...bounds], 95)
    return q === null ? Infinity : q
  }
  return [...rows].sort((a, b) => {
    const ha = a.totals.finite_latency_ms
    const hb = b.totals.finite_latency_ms
    let diff = 0
    if (sortBy === "p95") diff = p95Score(hb) - p95Score(ha)
    else if (sortBy === "max") diff = hb.max_ms - ha.max_ms
    else if (sortBy === "slow_count") diff = slowCountAbove(hb, bounds, thresholdMs) - slowCountAbove(ha, bounds, thresholdMs)
    else if (sortBy === "count") diff = b.totals.completed - a.totals.completed
    else diff = hb.sum_ms - ha.sum_ms
    if (diff !== 0) return diff
    return hb.sum_ms - ha.sum_ms || a.route.localeCompare(b.route)
  })
}

export function filterSlowLogRows(
  rows: readonly SlowLogRow[],
  search: string,
  minDurationMs: number,
): SlowLogRow[] {
  const q = search.trim().toLowerCase()
  return rows.filter((r) => {
    if (r.duration_ms < minDurationMs) return false
    if (!q) return true
    return (
      r.route.toLowerCase().includes(q) ||
      (r.caller ?? "").toLowerCase().includes(q) ||
      String(r.status).includes(q) ||
      (r.machine ?? "").toLowerCase().includes(q)
    )
  })
}

export function filterRouteRows(rows: readonly MergedRouteRow[], search: string): MergedRouteRow[] {
  const q = search.trim().toLowerCase()
  if (!q) return [...rows]
  return rows.filter(
    (r) =>
      r.route.toLowerCase().includes(q) ||
      (r.machines ?? []).some((m) => m.toLowerCase().includes(q)),
  )
}
