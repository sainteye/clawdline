import { useContext, useMemo, useState } from "react"
import { catalogWord } from "../../catalog.js"
import { client } from "../../client.js"
import {
  LOCAL_PERFORMANCE_LIMITS,
  localQuantile,
  readLocalPerformance,
  type Histogram,
  type LocalPoint,
} from "../../machine/api-performance.js"
import { useRead } from "../../reads/hooks.js"
import { RefusalStatsMachinesContext, type MachineStatsTarget } from "../refusal-stats/context.js"
import {
  filterRouteRows,
  filterSlowLogRows,
  mergeLocalPerformances,
  SLOW_HOURS,
  SLOW_THRESHOLDS,
  STUCK_THRESHOLD_MS,
  slowCountAbove,
  slowRequestsQuery,
  sortMergedRoutes,
  type InflightLogRow,
  type MergedPerformance,
  type MergedRouteRow,
  type RouteSortKey,
  type SlowHours,
  type SlowLogRow,
  type SlowMachineOutcome,
  type SlowThreshold,
} from "./model.js"
import "./slow-requests.css"

type ViewTab = "routes" | "logs" | "inflight"

const POLL_EVERY_MS = 5000

const say = (key: string) => catalogWord("slowRequests", key)
const fmtNum = (n: number) => n.toLocaleString()
const fmtMs = (ms: number | null | undefined) => {
  if (ms == null || !Number.isFinite(ms)) return "—"
  if (ms >= 1000) return `${(ms / 1000).toLocaleString(undefined, { maximumFractionDigits: 2 })} s`
  return `${Math.round(ms).toLocaleString()} ms`
}
const fmtTime = (ms: number) => (ms > 0 ? new Date(ms).toLocaleString(undefined, { hour12: false }) : "—")

function fmtQuantile(h: Histogram, bounds: readonly number[], p: number): string {
  if (!h.count) return "—"
  const val = localQuantile(h, [...bounds], p)
  if (val === null) return `>${fmtMs(bounds[bounds.length - 1] ?? 60000)}`
  return fmtMs(val)
}

function durationTone(ms: number): string {
  if (ms >= 3000) return "slow-pill slow-pill-hot"
  if (ms >= 1000) return "slow-pill slow-pill-warn"
  return "slow-pill"
}

async function fetchSingleMachine(
  m: MachineStatsTarget,
  path: string,
  signal: AbortSignal,
): Promise<SlowMachineOutcome> {
  if (!m.online) return { id: m.id, name: m.name, status: "offline" }
  try {
    const data = await readLocalPerformance(m.readStats, path, signal)
    return { id: m.id, name: m.name, status: "ok", data }
  } catch (err) {
    const msg = err instanceof Error ? err.message : ""
    if (msg === "api_performance_unsupported") return { id: m.id, name: m.name, status: "unsupported" }
    if (msg === "api_performance_refused") return { id: m.id, name: m.name, status: "refused" }
    return { id: m.id, name: m.name, status: "failed" }
  }
}

type LoadedData =
  | { kind: "local"; data: ReturnType<typeof mergeLocalPerformances> }
  | { kind: "fleet"; outcomes: SlowMachineOutcome[] }

export default function SlowRequestsView({ shown }: { shown: boolean }) {
  const fleetMachines = useContext(RefusalStatsMachinesContext)
  const [hours, setHours] = useState<SlowHours>(24)
  const [scope, setScope] = useState<string>("all")
  const [tab, setTab] = useState<ViewTab>("routes")
  const [sortBy, setSortBy] = useState<RouteSortKey>("sum")
  const [minDuration, setMinDuration] = useState<SlowThreshold>(500)
  const [search, setSearch] = useState("")

  const effectiveScope = useMemo(() => {
    if (!fleetMachines || scope === "all") return "all"
    return fleetMachines.some((m) => m.id === scope) ? scope : "all"
  }, [fleetMachines, scope])

  const machineSignature = useMemo(
    () => (fleetMachines ? fleetMachines.map((m) => `${m.id}:${m.online ? 1 : 0}:${m.clientKey ?? ""}`).join(",") : "local"),
    [fleetMachines],
  )
  const readKey = shown ? `${hours}|${effectiveScope}|${machineSignature}` : null

  const read = useRead<LoadedData>(
    readKey,
    async (signal) => {
      const path = slowRequestsQuery(hours)
      if (!fleetMachines) {
        const data = await readLocalPerformance(globalThis.fetch, client.url(path), signal)
        return { kind: "local", data: mergeLocalPerformances([{ machineName: "", data }], hours) }
      }
      const targets = effectiveScope === "all" ? fleetMachines : fleetMachines.filter((m) => m.id === effectiveScope)
      const outcomes = await Promise.all(targets.map((m) => fetchSingleMachine(m, path, signal)))
      return { kind: "fleet", outcomes }
    },
    { everyMs: POLL_EVERY_MS, keep: true },
  )

  const loading = read.status === "loading" || read.reading
  const localError = read.status === "failed"
    ? (read.error instanceof Error ? read.error.message : "api_performance_unavailable")
    : null
  const localRefused = localError === "api_performance_refused"
  const outcomes = read.data?.kind === "fleet" ? read.data.outcomes : []
  // Never keep a stale snapshot when access was refused (401/403).
  const localMerged = localRefused ? null : (read.data?.kind === "local" ? read.data.data : null)
  const snapshotStale = !localRefused && !!localError && !!localMerged

  const merged = useMemo(() => {
    if (!fleetMachines) return localMerged
    const ok = outcomes
      .filter((o): o is SlowMachineOutcome & { data: NonNullable<SlowMachineOutcome["data"]> } => o.status === "ok" && !!o.data)
      .map((o) => ({ machineName: o.name, data: o.data }))
    return mergeLocalPerformances(ok, hours)
  }, [fleetMachines, localMerged, outcomes, hours])

  const problems = useMemo(() => outcomes.filter((o) => o.status !== "ok"), [outcomes])
  const showMachines = !!fleetMachines && effectiveScope === "all"

  const sortedRoutes = useMemo(() => {
    if (!merged) return []
    const filtered = filterRouteRows(merged.slow_routes, search)
    return sortMergedRoutes(filtered, merged.bounds, sortBy, merged.slow_threshold_ms)
  }, [merged, search, sortBy])

  const filteredLogsAll = useMemo(
    () => (merged ? filterSlowLogRows(merged.recent_slow_all, search, minDuration) : []),
    [merged, search, minDuration],
  )
  const visibleLogs = useMemo(
    () => filteredLogsAll.slice(0, LOCAL_PERFORMANCE_LIMITS.slowRows),
    [filteredLogsAll],
  )

  const longestStuck = useMemo(
    () => (merged && merged.stuck_total > 0 ? merged.inflight[0] ?? null : null),
    [merged],
  )

  if (!shown) return null

  return (
    <section className="page slow-page" aria-label={say("title")}>
      <header className="slow-head">
        <h1>{say("title")}</h1>
        <p className="slow-sub">{say("subtitle")}</p>
      </header>

      <div className="slow-controls">
        {fleetMachines && fleetMachines.length > 0 ? (
          <select
            className="slow-select"
            aria-label={say("machineScope")}
            value={effectiveScope}
            onChange={(e) => setScope(e.target.value)}
          >
            <option value="all">{say("allOnlineMachines")}</option>
            {fleetMachines.map((m) => (
              <option key={m.id} value={m.id}>
                {m.name} {m.online ? "" : `(${say("offline")})`}
              </option>
            ))}
          </select>
        ) : null}

        <div className="slow-group" role="group" aria-label={say("timeRange")}>
          {SLOW_HOURS.map((h) => (
            <button
              key={h}
              type="button"
              className="slow-btn"
              aria-pressed={hours === h}
              onClick={() => setHours(h)}
            >
              {say(`hours_${h}`)}
            </button>
          ))}
        </div>

        <button type="button" className="slow-btn" disabled={loading} onClick={() => void read.refresh()}>
          {loading ? say("refreshing") : say("refresh")}
        </button>
      </div>

      {localError ? (
        <p className="slow-notice" role="alert">
          {say(localRefused ? "errorRefused" : localError === "api_performance_unsupported" ? "errorUnsupported" : "errorUnavailable")}
          {snapshotStale ? ` ${say("snapshotStale")}` : ""}
        </p>
      ) : null}

      {problems.length > 0 ? (
        <p className="slow-notice" role="status">
          <span>
            {say("partialMachines")}{" "}
            {problems.map((p) => `${p.name} (${say(`status_${p.status}`)})`).join(", ")}
          </span>
        </p>
      ) : null}

      {merged && merged.histogram_incompatible_machines.length > 0 ? (
        <p className="slow-notice" role="status">
          {say("incompatibleBoundsNotice")} {merged.histogram_incompatible_machines.join(", ")}
        </p>
      ) : null}

      {merged && merged.stuck_total > 0 && longestStuck ? (
        <div className="slow-notice slow-notice-stuck" role="alert">
          <span>
            {say("stuckBannerPrefix")} <strong>{fmtNum(merged.stuck_total)}</strong> {say("stuckBannerMiddle")}{" "}
            <code>{longestStuck.route}</code> ({fmtMs(longestStuck.elapsed_ms)})
          </span>
          <button type="button" className="slow-btn" onClick={() => setTab("inflight")}>
            {say("inspectInflight")}
          </button>
        </div>
      ) : null}

      {!merged && loading ? <p className="slow-empty" role="status">{say("loading")}</p> : null}

      {merged ? (
        <>
          <SummaryCards summary={merged} />
          <LatencyChart points={merged.points} bounds={merged.bounds} thresholdMs={merged.slow_threshold_ms} />

          <div className="slow-tabs" role="group" aria-label={say("viewTabs")}>
            <button type="button" className="slow-btn" aria-pressed={tab === "routes"} onClick={() => setTab("routes")}>
              {say("tabRoutes")} ({fmtNum(merged.slow_routes.length)})
            </button>
            <button type="button" className="slow-btn" aria-pressed={tab === "logs"} onClick={() => setTab("logs")}>
              {say("tabLogs")} ({fmtNum(merged.recent_slow_total)})
            </button>
            <button type="button" className="slow-btn" aria-pressed={tab === "inflight"} onClick={() => setTab("inflight")}>
              {say("tabInflight")} ({fmtNum(merged.inflight_total)})
            </button>
          </div>

          {!merged.supports_slow_log && (tab === "logs" || tab === "inflight") ? (
            <p className="slow-notice" role="status">{say("upgradeForSlowLog")}</p>
          ) : merged.unsupported_machines.length > 0 && (tab === "logs" || tab === "inflight") ? (
            <p className="slow-notice" role="status">
              {say("partialSlowLogMachines")} {merged.unsupported_machines.join(", ")}
            </p>
          ) : null}

          {!merged.active_coverage_complete && tab === "inflight" ? (
            <p className="slow-notice" role="status">{say("activeIncompleteNotice")}</p>
          ) : null}

          {tab === "routes" ? (
            <RouteTable
              rows={sortedRoutes}
              bounds={merged.bounds}
              thresholdMs={merged.slow_threshold_ms}
              sortBy={sortBy}
              onSort={setSortBy}
              search={search}
              onSearch={setSearch}
              showMachines={showMachines}
            />
          ) : null}

          {tab === "logs" ? (
            <SlowLogTable
              rows={visibleLogs}
              totalMatched={filteredLogsAll.length}
              search={search}
              onSearch={setSearch}
              minDuration={minDuration}
              onMinDuration={setMinDuration}
              showMachine={showMachines}
            />
          ) : null}

          {tab === "inflight" ? (
            <InflightTable
              rows={merged.inflight}
              totalCount={merged.inflight_total}
              showMachine={showMachines}
            />
          ) : null}

          <div className="slow-meta">
            <span>{say("updatedAt")}: {fmtTime(merged.at_ms)}</span>
            <span>{say("autoRefreshHint")}</span>
            <span>{say("thresholdLabel")}: ≥ {fmtMs(merged.slow_threshold_ms)}</span>
            <span>{say("openStreams")}: {fmtNum(merged.open_streams)}</span>
            <span>{say("storageState")}: {merged.storage_state}</span>
            {merged.dropped > 0 ? <span>{say("dropped")}: {fmtNum(merged.dropped)}</span> : null}
          </div>
        </>
      ) : !loading && !localError ? (
        <p className="slow-empty">{say("noOnlineMachines")}</p>
      ) : null}
    </section>
  )
}

function SummaryCards({ summary }: { summary: MergedPerformance }) {
  const { completed, status_5xx, cancelled, finite_latency_ms } = summary.totals
  const slowCount = slowCountAbove(finite_latency_ms, summary.bounds, summary.slow_threshold_ms)
  const slowPct = finite_latency_ms.count > 0 ? Math.round((slowCount / finite_latency_ms.count) * 1000) / 10 : 0
  const longestInflight = summary.inflight[0]?.elapsed_ms ?? null
  return (
    <div className="slow-cards">
      <div className="slow-card">
        <span>{say("cardCompleted")}</span>
        <strong>{fmtNum(completed)}</strong>
        <small>5xx {fmtNum(status_5xx)} · {say("cancelledShort")} {fmtNum(cancelled)}</small>
      </div>
      <div className="slow-card">
        <span>{say("cardSlowCount")}</span>
        <strong>{fmtNum(slowCount)}</strong>
        <small>{slowPct}% (&gt; {fmtMs(summary.slow_threshold_ms)})</small>
      </div>
      <div className="slow-card">
        <span>{say("cardLatency")}</span>
        <strong>{fmtQuantile(finite_latency_ms, summary.bounds, 95)}</strong>
        <small>P99 {fmtQuantile(finite_latency_ms, summary.bounds, 99)} · max {fmtMs(finite_latency_ms.max_ms)}</small>
      </div>
      <div className="slow-card">
        <span>{say("cardInflight")}</span>
        <strong>{fmtNum(summary.inflight_total)}{!summary.active_coverage_complete ? "+" : ""}</strong>
        <small>
          {longestInflight !== null ? `${say("longestShort")} ${fmtMs(longestInflight)}` : `${say("openStreams")} ${fmtNum(summary.open_streams)}`}
        </small>
      </div>
    </div>
  )
}

function LatencyChart({
  points,
  bounds,
  thresholdMs,
}: {
  points: readonly LocalPoint[]
  bounds: readonly number[]
  thresholdMs: number
}) {
  if (points.length === 0) return null
  const overflowCap = bounds[bounds.length - 1] ?? 60000
  const p95Entries = points.map((p) => {
    if (p.state === "missing" || p.totals.finite_latency_ms.count === 0) {
      return { value: null as number | null, overflow: false }
    }
    const q = localQuantile(p.totals.finite_latency_ms, [...bounds], 95)
    return q === null ? { value: overflowCap, overflow: true } : { value: q, overflow: false }
  })
  const slowVals = points.map((p) => slowCountAbove(p.totals.finite_latency_ms, bounds, thresholdMs))
  const measuredSlowMax = slowVals.reduce((m, v) => (v > m ? v : m), 0)
  const scaleMaxSlow = Math.max(1, measuredSlowMax)

  let measuredP95Max: number | null = null
  let hasOverflow = false
  for (const entry of p95Entries) {
    if (entry.overflow) hasOverflow = true
    else if (entry.value !== null && (measuredP95Max === null || entry.value > measuredP95Max)) {
      measuredP95Max = entry.value
    }
  }
  const scaleMaxP95 = Math.max(10, measuredP95Max ?? 0, hasOverflow ? overflowCap : 0)
  const p95Headline = hasOverflow
    ? `>${fmtMs(overflowCap)}`
    : measuredP95Max !== null
      ? fmtMs(measuredP95Max)
      : "—"

  const width = 800
  const height = 148
  const padX = 24
  const usableW = width - padX * 2
  const step = usableW / Math.max(1, points.length)
  const barW = Math.min(step, Math.max(1, step - 1))

  let p95Path = ""
  let open = false
  const p95Dots: Array<{ key: number; x: number; y: number; overflow: boolean }> = []
  p95Entries.forEach((entry, idx) => {
    if (entry.value === null) {
      open = false
      return
    }
    const x = padX + ((idx + 0.5) / Math.max(1, points.length)) * usableW
    const y = entry.overflow ? 24 : 118 - (entry.value / scaleMaxP95) * 94
    p95Dots.push({ key: points[idx].start_ms, x, y, overflow: entry.overflow })
    if (entry.overflow) {
      open = false
      return
    }
    p95Path += `${open ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)} `
    open = true
  })

  const chartSummary = `${say("timelineHeading")}: P95 max ${p95Headline}, ${say("legendSlowBars")} max ${fmtNum(measuredSlowMax)}`

  return (
    <section className="slow-panel slow-chart">
      <div className="slow-panel-head">
        <h2>{say("timelineHeading")}</h2>
        <div className="slow-legend">
          <span><i className="slow-dot slow-dot-slow" />{say("legendSlowBars")}</span>
          <span><i className="slow-dot slow-dot-p95" />{say("legendP95Line")}</span>
        </div>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={chartSummary}>
        <line x1={padX} x2={width - padX} y1={118} y2={118} stroke="currentColor" opacity="0.2" />
        {slowVals.map((count, idx) => {
          if (count <= 0) return null
          const x = padX + (idx / Math.max(1, points.length)) * usableW
          const h = (count / scaleMaxSlow) * 90
          return <rect key={points[idx].start_ms} x={x} y={118 - h} width={barW} height={h} fill="#e57373" opacity="0.55" />
        })}
        {p95Path ? <path d={p95Path} fill="none" stroke="#e49b72" strokeWidth="2" vectorEffect="non-scaling-stroke" /> : null}
        {p95Dots.map((dot) => (
          <circle
            key={dot.key}
            cx={dot.x}
            cy={dot.y}
            r={dot.overflow ? 3.5 : 2.5}
            fill={dot.overflow ? "#e57373" : "#e49b72"}
          />
        ))}
        <text x={padX} y={14}>P95 max {p95Headline}</text>
        <text x={width - padX} y={14} textAnchor="end">{say("legendSlowBars")} max {fmtNum(measuredSlowMax)}</text>
        <text x={padX} y={138}>{fmtTime(points[0].start_ms)}</text>
        <text x={width - padX} y={138} textAnchor="end">{fmtTime(points[points.length - 1].end_ms)}</text>
      </svg>
    </section>
  )
}

function RouteTable({
  rows,
  bounds,
  thresholdMs,
  sortBy,
  onSort,
  search,
  onSearch,
  showMachines,
}: {
  rows: readonly MergedRouteRow[]
  bounds: readonly number[]
  thresholdMs: number
  sortBy: RouteSortKey
  onSort: (k: RouteSortKey) => void
  search: string
  onSearch: (v: string) => void
  showMachines: boolean
}) {
  return (
    <section className="slow-panel">
      <div className="slow-panel-head">
        <h2>{say("routesHeading")}</h2>
        <div className="slow-group">
          <input
            type="search"
            className="slow-search"
            value={search}
            onChange={(e) => onSearch(e.target.value)}
            placeholder={say("searchRoutesPlaceholder")}
            aria-label={say("searchRoutesPlaceholder")}
          />
          <select
            className="slow-select"
            aria-label={say("sortBy")}
            value={sortBy}
            onChange={(e) => onSort(e.target.value as RouteSortKey)}
          >
            <option value="sum">{say("sortSum")}</option>
            <option value="p95">{say("sortP95")}</option>
            <option value="max">{say("sortMax")}</option>
            <option value="slow_count">{say("sortSlowCount")}</option>
            <option value="count">{say("sortCount")}</option>
          </select>
        </div>
      </div>

      {rows.length === 0 ? (
        <p className="slow-empty">{say("emptyRoutes")}</p>
      ) : (
        <div className="slow-table-wrap" role="region" aria-label={say("routesHeading")} tabIndex={0}>
          <table className="slow-table">
            <thead>
              <tr>
                <th>{say("colRoute")}</th>
                <th className="slow-num">{say("colCount")}</th>
                <th className="slow-num">{say("colSlowCount")}</th>
                <th className="slow-num">{say("colAvg")}</th>
                <th className="slow-num">P95</th>
                <th className="slow-num">P99</th>
                <th className="slow-num">{say("colMax")}</th>
                <th className="slow-num">{say("colTotalMs")}</th>
                <th className="slow-num">5xx / 499</th>
                {showMachines ? <th>{say("colMachine")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => {
                const h = r.totals.finite_latency_ms
                const slowN = slowCountAbove(h, bounds, thresholdMs)
                const avg = h.count > 0 ? h.sum_ms / h.count : null
                return (
                  <tr key={r.route}>
                    <td><code>{r.route}</code></td>
                    <td className="slow-num">{fmtNum(r.totals.completed)}</td>
                    <td className="slow-num">
                      {slowN > 0 ? <span className={durationTone(h.max_ms)}>{fmtNum(slowN)}</span> : "0"}
                    </td>
                    <td className="slow-num">{fmtMs(avg)}</td>
                    <td className="slow-num">{fmtQuantile(h, bounds, 95)}</td>
                    <td className="slow-num">{fmtQuantile(h, bounds, 99)}</td>
                    <td className="slow-num"><span className={durationTone(h.max_ms)}>{fmtMs(h.max_ms)}</span></td>
                    <td className="slow-num"><strong>{fmtMs(h.sum_ms)}</strong></td>
                    <td className="slow-num">{fmtNum(r.totals.status_5xx)} / {fmtNum(r.totals.cancelled)}</td>
                    {showMachines ? <td>{r.machines?.join(", ") || "—"}</td> : null}
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function SlowLogTable({
  rows,
  totalMatched,
  search,
  onSearch,
  minDuration,
  onMinDuration,
  showMachine,
}: {
  rows: readonly SlowLogRow[]
  totalMatched: number
  search: string
  onSearch: (v: string) => void
  minDuration: SlowThreshold
  onMinDuration: (ms: SlowThreshold) => void
  showMachine: boolean
}) {
  return (
    <section className="slow-panel">
      <div className="slow-panel-head">
        <h2>
          {say("logsHeading")}
          {totalMatched > rows.length ? ` (${say("showingCount")} ${fmtNum(rows.length)} / ${fmtNum(totalMatched)})` : ""}
        </h2>
        <div className="slow-group">
          <input
            type="search"
            className="slow-search"
            value={search}
            onChange={(e) => onSearch(e.target.value)}
            placeholder={say("searchPlaceholder")}
            aria-label={say("searchPlaceholder")}
          />
          <div className="slow-group" role="group" aria-label={say("thresholdFilter")}>
            {SLOW_THRESHOLDS.map((ms) => (
              <button
                key={ms}
                type="button"
                className="slow-btn"
                aria-pressed={minDuration === ms}
                onClick={() => onMinDuration(ms)}
              >
                ≥ {fmtMs(ms)}
              </button>
            ))}
          </div>
        </div>
      </div>

      {rows.length === 0 ? (
        <p className="slow-empty">{say("emptyLogs")}</p>
      ) : (
        <div className="slow-table-wrap" role="region" aria-label={say("logsHeading")} tabIndex={0}>
          <table className="slow-table">
            <thead>
              <tr>
                <th>{say("colTime")}</th>
                <th className="slow-num">{say("colDuration")}</th>
                <th>{say("colStatus")}</th>
                <th>{say("colCaller")}</th>
                <th>{say("colRoute")}</th>
                {showMachine ? <th>{say("colMachine")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.at_ms}-${r.route}-${r.machine ?? ""}-${i}`}>
                  <td>{fmtTime(r.at_ms)}</td>
                  <td className="slow-num"><span className={durationTone(r.duration_ms)}>{fmtMs(r.duration_ms)}</span></td>
                  <td>
                    <code>{r.status}</code>
                    {r.cancelled ? <> <span className="slow-pill slow-pill-warn">{say("cancelledShort")}</span></> : null}
                  </td>
                  <td><code>{r.caller || "—"}</code></td>
                  <td>
                    <code>{r.route}</code>
                    {r.detail ? <div className="slow-detail">{r.detail}</div> : null}
                  </td>
                  {showMachine ? <td>{r.machine || "—"}</td> : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function InflightTable({
  rows,
  totalCount,
  showMachine,
}: {
  rows: readonly InflightLogRow[]
  totalCount: number
  showMachine: boolean
}) {
  return (
    <section className="slow-panel">
      <div className="slow-panel-head">
        <h2>
          {say("inflightHeading")}
          {totalCount > rows.length ? ` (${say("showingCount")} ${fmtNum(rows.length)} / ${fmtNum(totalCount)})` : ""}
        </h2>
      </div>

      {rows.length === 0 ? (
        <p className="slow-empty">{say("emptyInflight")}</p>
      ) : (
        <div className="slow-table-wrap" role="region" aria-label={say("inflightHeading")} tabIndex={0}>
          <table className="slow-table">
            <thead>
              <tr>
                <th className="slow-num">{say("colElapsed")}</th>
                <th>{say("colStartedAt")}</th>
                <th>{say("colCaller")}</th>
                <th>{say("colRoute")}</th>
                {showMachine ? <th>{say("colMachine")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.started_at_ms}-${r.route}-${r.machine ?? ""}-${i}`}>
                  <td className="slow-num">
                    <span className={r.elapsed_ms >= STUCK_THRESHOLD_MS ? "slow-pill slow-pill-hot" : "slow-pill slow-pill-live"}>
                      {fmtMs(r.elapsed_ms)}
                    </span>
                  </td>
                  <td>{fmtTime(r.started_at_ms)}</td>
                  <td><code>{r.caller || "—"}</code></td>
                  <td><code>{r.route}</code></td>
                  {showMachine ? <td>{r.machine || "—"}</td> : null}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
