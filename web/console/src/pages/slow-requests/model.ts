import {
  LOCAL_PERFORMANCE_LIMITS,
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

export const STUCK_THRESHOLD_MS = 2000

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
  recent_slow_all: SlowLogRow[]
  recent_slow: SlowLogRow[]
  recent_slow_total: number
  inflight: InflightLogRow[]
  inflight_total: number
  stuck_total: number
  active: number
  open_streams: number
  oldest_active_age_ms: number | null
  active_coverage_complete: boolean
  dropped: number
  storage_state: string
  slow_threshold_ms: number
  supports_slow_log: boolean
  unsupported_machines: string[]
  histogram_incompatible_machines: string[]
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

function emptyHistogram(len = 16): Histogram {
  return { bins: new Array(len).fill(0), count: 0, sum_ms: 0, max_ms: 0 }
}

function emptyTotals(binLen = 16): LocalTotals {
  return {
    completed: 0,
    status_5xx: 0,
    cancelled: 0,
    stream_opened: 0,
    stream_completed: 0,
    finite_latency_ms: emptyHistogram(binLen),
    stream_lifetime_ms: emptyHistogram(binLen),
  }
}

function sameBounds(a: readonly number[], b: readonly number[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false
  }
  return true
}

function mergeHistogram(target: Histogram, add: Histogram, mergeBins: boolean) {
  if (mergeBins) {
    for (let i = 0; i < target.bins.length; i++) {
      target.bins[i] = (target.bins[i] ?? 0) + (add.bins[i] ?? 0)
    }
  }
  target.count += add.count
  target.sum_ms += add.sum_ms
  if (add.max_ms > target.max_ms) target.max_ms = add.max_ms
}

function mergeTotals(target: LocalTotals, add: LocalTotals, mergeBins: boolean) {
  target.completed += add.completed
  target.status_5xx += add.status_5xx
  target.cancelled += add.cancelled
  target.stream_opened += add.stream_opened
  target.stream_completed += add.stream_completed
  mergeHistogram(target.finite_latency_ms, add.finite_latency_ms, mergeBins)
  mergeHistogram(target.stream_lifetime_ms, add.stream_lifetime_ms, mergeBins)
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
  const binLen = bounds.length + 1
  const totals = emptyTotals(binLen)
  const pointMap = new Map<number, { point: LocalPoint; contributors: number }>()
  const routeMap = new Map<string, { totals: LocalTotals; machines: Set<string> }>()
  const recentSlow: SlowLogRow[] = []
  const inflight: InflightLogRow[] = []
  const unsupportedMachines: string[] = []
  const incompatibleBoundsMachines: string[] = []

  let atMS = 0
  let fromMS = first.from_ms
  let untilMS = first.until_ms
  let active = 0
  let openStreams = 0
  let oldestActive: number | null = null
  let activeCoverageComplete = true
  let dropped = 0
  let storageState = "ok"
  let slowThresholdMS = 500
  let supportsSlowLog = false
  let stale = false

  const addRoutes = (
    dest: Map<string, { totals: LocalTotals; machines: Set<string> }>,
    rows: readonly { route: string; totals: LocalTotals }[],
    machineName: string,
    mergeBins: boolean,
  ) => {
    for (const r of rows) {
      let held = dest.get(r.route)
      if (!held) {
        held = { totals: emptyTotals(binLen), machines: new Set() }
        dest.set(r.route, held)
      }
      mergeTotals(held.totals, r.totals, mergeBins)
      if (machineName) held.machines.add(machineName)
    }
  }

  for (const { machineName, data } of items) {
    const label = machineName || "local"
    const boundsMatch = sameBounds(bounds, data.histogram_upper_bounds_ms)
    if (!boundsMatch) incompatibleBoundsMachines.push(label)

    if (data.at_ms > atMS) atMS = data.at_ms
    if (data.from_ms < fromMS) fromMS = data.from_ms
    if (data.until_ms > untilMS) untilMS = data.until_ms
    mergeTotals(totals, data.totals, boundsMatch)
    active += data.active
    openStreams += data.open_streams
    if (!data.active_coverage_complete) activeCoverageComplete = false
    if (data.oldest_active_age_ms !== null && (oldestActive === null || data.oldest_active_age_ms > oldestActive)) {
      oldestActive = data.oldest_active_age_ms
    }
    dropped += data.dropped
    if (data.stale) stale = true
    if (data.storage_state !== "ok") storageState = data.storage_state
    if (data.slow_threshold_ms !== undefined) {
      supportsSlowLog = true
      slowThresholdMS = data.slow_threshold_ms
    } else {
      unsupportedMachines.push(label)
    }
    for (const p of data.points) {
      let held = pointMap.get(p.start_ms)
      if (!held) {
        held = {
          contributors: 0,
          point: {
            start_ms: p.start_ms,
            end_ms: p.end_ms,
            state: p.state,
            covered_seconds: p.covered_seconds,
            totals: emptyTotals(binLen),
            source: { mixed: p.source.mixed },
          },
        }
        pointMap.set(p.start_ms, held)
      }
      held.contributors += 1
      mergeTotals(held.point.totals, p.totals, boundsMatch)
      if (p.covered_seconds > held.point.covered_seconds) held.point.covered_seconds = p.covered_seconds
      if (held.point.state === "missing" && p.state !== "missing") held.point.state = p.state
      else if (p.state === "partial" || (held.point.state !== p.state && (held.point.state === "missing" || p.state === "missing"))) {
        held.point.state = "partial"
      }
    }
    addRoutes(routeMap, data.slow_routes, machineName, boundsMatch)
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

  const maxPoints = hours === 1 ? 60 : hours
  const sortedPoints = [...pointMap.values()]
    .sort((a, b) => a.point.start_ms - b.point.start_ms)
    .slice(-maxPoints)
    .map(({ point, contributors }) => {
      if (items.length > 1 && contributors < items.length && point.state !== "missing") {
        return { ...point, state: "partial" as const }
      }
      return point
    })

  const toRoutes = (map: Map<string, { totals: LocalTotals; machines: Set<string> }>): MergedRouteRow[] =>
    [...map.entries()]
      .map(([route, v]) => ({ route, totals: v.totals, ...(v.machines.size > 0 ? { machines: [...v.machines].sort() } : {}) }))
      .sort((a, b) => b.totals.finite_latency_ms.sum_ms - a.totals.finite_latency_ms.sum_ms || a.route.localeCompare(b.route))

  recentSlow.sort((a, b) => b.at_ms - a.at_ms || b.duration_ms - a.duration_ms)
  inflight.sort((a, b) => b.elapsed_ms - a.elapsed_ms || a.started_at_ms - b.started_at_ms)

  const recentSlowTotal = recentSlow.length
  const inflightTotal = inflight.length
  const stuckTotal = inflight.reduce((n, r) => (r.elapsed_ms >= STUCK_THRESHOLD_MS ? n + 1 : n), 0)

  return {
    hours,
    at_ms: atMS,
    from_ms: fromMS,
    until_ms: untilMS,
    resolution_seconds: first.resolution_seconds,
    bounds,
    totals,
    points: sortedPoints,
    slow_routes: toRoutes(routeMap),
    recent_slow_all: recentSlow,
    recent_slow: recentSlow.slice(0, LOCAL_PERFORMANCE_LIMITS.slowRows),
    recent_slow_total: recentSlowTotal,
    inflight: inflight.slice(0, LOCAL_PERFORMANCE_LIMITS.inflight),
    inflight_total: inflightTotal,
    stuck_total: stuckTotal,
    active,
    open_streams: openStreams,
    oldest_active_age_ms: oldestActive,
    active_coverage_complete: activeCoverageComplete,
    dropped,
    storage_state: storageState,
    slow_threshold_ms: slowThresholdMS,
    supports_slow_log: supportsSlowLog,
    unsupported_machines: unsupportedMachines,
    histogram_incompatible_machines: incompatibleBoundsMachines,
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
    if (sortBy === "p95") {
      const pa = p95Score(ha)
      const pb = p95Score(hb)
      diff = pa === pb ? 0 : pb > pa ? 1 : -1
    } else if (sortBy === "max") diff = hb.max_ms - ha.max_ms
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
      (r.detail ?? "").toLowerCase().includes(q) ||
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
