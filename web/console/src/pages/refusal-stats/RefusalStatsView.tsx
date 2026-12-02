import { useContext, useMemo, useState } from "react"
import { catalogWord } from "../../catalog.js"
import { client } from "../../client.js"
import { useRead } from "../../reads/hooks.js"
import { RefusalStatsMachinesContext } from "./context.js"
import {
  filterRecentRows,
  mergeRefusalSummaries,
  readRefusalStats,
  REFUSAL_HOURS,
  refusalStatsQuery,
  type MachineReadOutcome,
  type MachineStatsTarget,
  type RefusalCodeRow,
  type RefusalGroupRow,
  type RefusalHours,
  type RefusalRecentRow,
  type RefusalSource,
  type RefusalSummary,
  type RefusalTimelinePoint,
} from "./model.js"
import "./refusal-stats.css"

type ViewTab = "permissions" | "errors" | "recent"

const say = (key: string) => catalogWord("refusalStats", key)
const fmtNum = (n: number) => n.toLocaleString()
const fmtTime = (ms: number) => (ms > 0 ? new Date(ms).toLocaleString(undefined, { hour12: false }) : "—")

function sourceLabel(src: string): string {
  if (src === "http") return say("sourceHttp")
  if (src === "bot_tool") return say("sourceBot")
  if (src === "cloud") return say("sourceCloud")
  return src || "—"
}

async function fetchSingleMachine(
  m: MachineStatsTarget,
  path: string,
  signal: AbortSignal,
): Promise<MachineReadOutcome> {
  if (!m.online) return { id: m.id, name: m.name, status: "offline" }
  try {
    const summary = await readRefusalStats(m.readStats, path, signal)
    return { id: m.id, name: m.name, status: "ok", summary }
  } catch (err) {
    const msg = err instanceof Error ? err.message : ""
    if (msg === "refusal_stats_unsupported") return { id: m.id, name: m.name, status: "unsupported" }
    if (msg === "refusal_stats_offline") return { id: m.id, name: m.name, status: "offline" }
    if (msg === "refusal_stats_refused") return { id: m.id, name: m.name, status: "refused" }
    return { id: m.id, name: m.name, status: "failed" }
  }
}

type LoadedStats =
  | { kind: "local"; summary: RefusalSummary }
  | { kind: "fleet"; outcomes: MachineReadOutcome[] }

export default function RefusalStatsView({ shown }: { shown: boolean }) {
  const fleetMachines = useContext(RefusalStatsMachinesContext)
  const [hours, setHours] = useState<RefusalHours>(24)
  const [source, setSource] = useState<RefusalSource>("")
  const [scope, setScope] = useState<string>("all")
  const [tab, setTab] = useState<ViewTab>("permissions")
  const [search, setSearch] = useState("")

  const effectiveScope = useMemo(() => {
    if (!fleetMachines || scope === "all") return "all"
    return fleetMachines.some((m) => m.id === scope) ? scope : "all"
  }, [fleetMachines, scope])

  const machineSignature = useMemo(
    () => (fleetMachines ? fleetMachines.map((m) => `${m.id}:${m.online ? 1 : 0}:${m.clientKey ?? ""}`).join(",") : "local"),
    [fleetMachines],
  )
  const readKey = shown ? `${hours}|${source}|${effectiveScope}|${machineSignature}` : null

  const read = useRead<LoadedStats>(
    readKey,
    async (signal) => {
      const path = refusalStatsQuery(hours, source, 200)
      if (!fleetMachines) {
        const summary = await readRefusalStats(globalThis.fetch, client.url(path), signal)
        return { kind: "local", summary }
      }
      const targets = effectiveScope === "all" ? fleetMachines : fleetMachines.filter((m) => m.id === effectiveScope)
      const outcomes = await Promise.all(targets.map((m) => fetchSingleMachine(m, path, signal)))
      return { kind: "fleet", outcomes }
    },
    { keep: false },
  )

  const loading = read.status === "loading" || read.reading
  const localError = read.status === "failed"
    ? (read.error instanceof Error ? read.error.message : "refusal_stats_unavailable")
    : null
  const outcomes = read.data?.kind === "fleet" ? read.data.outcomes : []
  const localSummary = read.data?.kind === "local" ? read.data.summary : null

  const merged = useMemo(() => {
    if (!fleetMachines) return localSummary
    const ok = outcomes
      .filter((o): o is MachineReadOutcome & { summary: RefusalSummary } => o.status === "ok" && !!o.summary)
      .map((o) => ({ machineName: o.name, summary: o.summary }))
    return mergeRefusalSummaries(ok, hours)
  }, [fleetMachines, localSummary, outcomes, hours])

  const problems = useMemo(() => outcomes.filter((o) => o.status !== "ok"), [outcomes])
  const filteredRecent = useMemo(
    () => (merged ? filterRecentRows(merged.recent, search) : []),
    [merged, search],
  )

  if (!shown) return null

  return (
    <section className="page refusal-page" aria-label={say("title")}>
      <header className="refusal-head">
        <h1>{say("title")}</h1>
        <p className="refusal-sub">{say("subtitle")}</p>
      </header>

      <div className="refusal-controls">
        {fleetMachines && fleetMachines.length > 0 ? (
          <select
            className="refusal-select"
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

        <div className="refusal-group" role="group" aria-label={say("timeRange")}>
          {REFUSAL_HOURS.map((h) => (
            <button
              key={h}
              type="button"
              className="refusal-btn"
              aria-pressed={hours === h}
              onClick={() => setHours(h)}
            >
              {say(`hours_${h}`)}
            </button>
          ))}
        </div>

        <div className="refusal-group" role="group" aria-label={say("sourceFilter")}>
          {(["", "http", "bot_tool", "cloud"] as const).map((s) => (
            <button
              key={s || "all"}
              type="button"
              className="refusal-btn"
              aria-pressed={source === s}
              onClick={() => setSource(s)}
            >
              {s === "" ? say("sourceAll") : sourceLabel(s)}
            </button>
          ))}
        </div>

        <button type="button" className="refusal-btn" disabled={loading} onClick={() => void read.refresh()}>
          {loading ? say("refreshing") : say("refresh")}
        </button>
      </div>

      {localError ? (
        <p className="refusal-notice" role="alert">
          {say(localError === "refusal_stats_refused" ? "errorRefused" : localError === "refusal_stats_unsupported" ? "errorUnsupported" : "errorUnavailable")}
        </p>
      ) : null}

      {problems.length > 0 ? (
        <p className="refusal-notice" role="status">
          {say("partialMachines")}{" "}
          {problems.map((p) => `${p.name} (${say(`status_${p.status}`)})`).join(", ")}
        </p>
      ) : null}

      {!merged && loading ? <p className="refusal-empty" role="status">{say("loading")}</p> : null}

      {merged ? (
        <>
          <SummaryCards summary={merged} />
          <TimelineChart points={merged.timeline} />

          <div className="refusal-tabs" role="group" aria-label={say("viewTabs")}>
            <button type="button" className="refusal-btn" aria-pressed={tab === "permissions"} onClick={() => setTab("permissions")}>
              {say("tabPermissions")} ({fmtNum(merged.totals.permission_denied)})
            </button>
            <button type="button" className="refusal-btn" aria-pressed={tab === "errors"} onClick={() => setTab("errors")}>
              {say("tabErrors")} ({fmtNum(merged.totals.error)})
            </button>
            <button type="button" className="refusal-btn" aria-pressed={tab === "recent"} onClick={() => setTab("recent")}>
              {say("tabRecent")} ({fmtNum(merged.recent.length)})
            </button>
          </div>

          {tab === "permissions" ? (
            <GroupTable
              title={say("permissionsHeading")}
              emptyText={say("emptyPermissions")}
              rows={merged.top_permissions}
              showMachines={!!fleetMachines && effectiveScope === "all"}
            />
          ) : null}

          {tab === "errors" ? (
            <>
              <CodeTable rows={merged.top_codes} showMachines={!!fleetMachines && effectiveScope === "all"} />
              <GroupTable
                title={say("errorsDetailHeading")}
                emptyText={say("emptyErrors")}
                rows={merged.top_errors}
                showMachines={!!fleetMachines && effectiveScope === "all"}
              />
            </>
          ) : null}

          {tab === "recent" ? (
            <RecentTable
              rows={filteredRecent}
              search={search}
              onSearch={setSearch}
              showMachine={!!fleetMachines && effectiveScope === "all"}
            />
          ) : null}

          <div className="refusal-meta">
            <span>{say("updatedAt")}: {fmtTime(merged.generated_at_ms)}</span>
            <span>{say("retention")}: {Math.round(merged.retention_hours / 24)} {say("daysUnit")}</span>
            <span>{say("storageState")}: {say(`storage_${merged.storage_state === "ok" || merged.storage_state === "degraded" || merged.storage_state === "unavailable" ? merged.storage_state : "unavailable"}`)}</span>
            {fleetMachines && effectiveScope === "all" ? <span>{say("fleetTopNote")}</span> : null}
            {merged.dropped > 0 ? <span>{say("dropped")}: {fmtNum(merged.dropped)}</span> : null}
          </div>
        </>
      ) : !loading && !localError ? (
        <p className="refusal-empty">{say("noOnlineMachines")}</p>
      ) : null}
    </section>
  )
}

function SummaryCards({ summary }: { summary: RefusalSummary }) {
  const { total, permission_denied, error, by_source } = summary.totals
  return (
    <div className="refusal-cards">
      <div className="refusal-card">
        <span>{say("cardTotal")}</span>
        <strong>{fmtNum(total)}</strong>
        <small>{say(`hours_${summary.hours}`)}</small>
      </div>
      <div className="refusal-card">
        <span>{say("cardPermissions")}</span>
        <strong>{fmtNum(permission_denied)}</strong>
        <small>{total > 0 ? `${Math.round((permission_denied / total) * 100)}%` : "0%"}</small>
      </div>
      <div className="refusal-card">
        <span>{say("cardErrors")}</span>
        <strong>{fmtNum(error)}</strong>
        <small>{total > 0 ? `${Math.round((error / total) * 100)}%` : "0%"}</small>
      </div>
      <div className="refusal-card">
        <span>{say("cardBySource")}</span>
        <strong>{fmtNum(by_source.http ?? 0)} / {fmtNum(by_source.bot_tool ?? 0)} / {fmtNum(by_source.cloud ?? 0)}</strong>
        <small>HTTP / Bot / Cloud</small>
      </div>
    </div>
  )
}

function TimelineChart({ points }: { points: readonly RefusalTimelinePoint[] }) {
  if (points.length === 0) return null
  const maxVal = Math.max(1, ...points.map((p) => p.permission_denied + p.error))
  const width = 800
  const height = 140
  const padX = 24
  const usableW = width - padX * 2
  const step = usableW / Math.max(1, points.length)
  const barW = Math.min(step, Math.max(0.8, step - 0.5))
  return (
    <section className="refusal-panel refusal-chart">
      <div className="refusal-panel-head">
        <h2>{say("timelineHeading")}</h2>
        <div className="refusal-legend">
          <span><i className="refusal-dot refusal-dot-perm" />{say("cardPermissions")}</span>
          <span><i className="refusal-dot refusal-dot-err" />{say("cardErrors")}</span>
        </div>
      </div>
      <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={say("timelineHeading")}>
        <line x1={padX} x2={width - padX} y1={112} y2={112} stroke="currentColor" opacity="0.2" />
        {points.map((pt, idx) => {
          const x = padX + (idx / Math.max(1, points.length)) * usableW
          const errH = (pt.error / maxVal) * 94
          const permH = (pt.permission_denied / maxVal) * 94
          return (
            <g key={pt.hour_ms}>
              {errH > 0 ? <rect x={x} y={112 - errH} width={barW} height={errH} fill="#e57373" /> : null}
              {permH > 0 ? <rect x={x} y={112 - errH - permH} width={barW} height={permH} fill="#e49b72" /> : null}
            </g>
          )
        })}
        <text x={padX} y={14}>{fmtNum(maxVal)}</text>
        <text x={padX} y={132}>{fmtTime(points[0].hour_ms)}</text>
        <text x={width - padX} y={132} textAnchor="end">{fmtTime(points[points.length - 1].hour_ms)}</text>
      </svg>
    </section>
  )
}

function GroupTable({
  title,
  emptyText,
  rows,
  showMachines,
}: {
  title: string
  emptyText: string
  rows: readonly RefusalGroupRow[]
  showMachines: boolean
}) {
  return (
    <section className="refusal-panel">
      <div className="refusal-panel-head">
        <h2>{title}</h2>
      </div>
      {rows.length === 0 ? (
        <p className="refusal-empty">{emptyText}</p>
      ) : (
        <div className="refusal-table-wrap" role="region" aria-label={title} tabIndex={0}>
          <table className="refusal-table">
            <thead>
              <tr>
                <th className="refusal-num">{say("colCount")}</th>
                <th>{say("colCode")}</th>
                <th>{say("colTarget")}</th>
                <th>{say("colCaller")}</th>
                <th>{say("colRule")}</th>
                <th>{say("colSource")}</th>
                {showMachines ? <th>{say("colMachine")}</th> : null}
                <th>{say("colLastAt")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.source}-${r.code}-${r.target}-${r.caller}-${r.rule}-${i}`}>
                  <td className="refusal-num"><strong>{fmtNum(r.count)}</strong></td>
                  <td>
                    <code>{r.code}</code>
                    {r.status > 0 ? <small> ({r.status})</small> : null}
                  </td>
                  <td><code>{r.target}</code></td>
                  <td><code>{r.caller}</code></td>
                  <td><code>{r.rule || "—"}</code></td>
                  <td>{sourceLabel(r.source)}</td>
                  {showMachines ? <td>{r.machines?.join(", ") || "—"}</td> : null}
                  <td>{fmtTime(r.last_at_ms)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function CodeTable({ rows, showMachines }: { rows: readonly RefusalCodeRow[]; showMachines: boolean }) {
  return (
    <section className="refusal-panel">
      <div className="refusal-panel-head">
        <h2>{say("topCodesHeading")}</h2>
      </div>
      {rows.length === 0 ? (
        <p className="refusal-empty">{say("emptyErrors")}</p>
      ) : (
        <div className="refusal-table-wrap" role="region" aria-label={say("topCodesHeading")} tabIndex={0}>
          <table className="refusal-table">
            <thead>
              <tr>
                <th className="refusal-num">{say("colCount")}</th>
                <th>{say("colCode")}</th>
                <th>{say("colKind")}</th>
                <th>{say("colSource")}</th>
                {showMachines ? <th>{say("colMachine")}</th> : null}
                <th>{say("colLastAt")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.code}-${r.kind}-${r.source}-${i}`}>
                  <td className="refusal-num"><strong>{fmtNum(r.count)}</strong></td>
                  <td><code>{r.code}</code></td>
                  <td>
                    <span className={`refusal-pill ${r.kind === "permission_denied" ? "refusal-pill-perm" : "refusal-pill-err"}`}>
                      {r.kind === "permission_denied" ? say("kindPermission") : say("kindError")}
                    </span>
                  </td>
                  <td>{sourceLabel(r.source)}</td>
                  {showMachines ? <td>{r.machines?.join(", ") || "—"}</td> : null}
                  <td>{fmtTime(r.last_at_ms)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

function RecentTable({
  rows,
  search,
  onSearch,
  showMachine,
}: {
  rows: readonly RefusalRecentRow[]
  search: string
  onSearch: (v: string) => void
  showMachine: boolean
}) {
  return (
    <section className="refusal-panel">
      <div className="refusal-panel-head">
        <h2>{say("recentHeading")}</h2>
        <input
          type="search"
          className="refusal-search"
          aria-label={say("searchPlaceholder")}
          placeholder={say("searchPlaceholder")}
          value={search}
          onChange={(e) => onSearch(e.target.value)}
        />
      </div>
      {rows.length === 0 ? (
        <p className="refusal-empty">{say("emptyRecent")}</p>
      ) : (
        <div className="refusal-table-wrap" role="region" aria-label={say("recentHeading")} tabIndex={0}>
          <table className="refusal-table">
            <thead>
              <tr>
                <th>{say("colTime")}</th>
                {showMachine ? <th>{say("colMachine")}</th> : null}
                <th>{say("colKind")}</th>
                <th>{say("colCode")}</th>
                <th>{say("colTarget")}</th>
                <th>{say("colCaller")}</th>
                <th>{say("colRule")}</th>
                <th>{say("colSubject")}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={`${r.at_ms}-${r.code}-${r.target}-${i}`}>
                  <td>{fmtTime(r.at_ms)}</td>
                  {showMachine ? <td>{r.machine || "—"}</td> : null}
                  <td>
                    <span className={`refusal-pill ${r.kind === "permission_denied" ? "refusal-pill-perm" : "refusal-pill-err"}`}>
                      {r.kind === "permission_denied" ? say("kindPermission") : say("kindError")}
                    </span>
                  </td>
                  <td>
                    <code>{r.code}</code>
                    {r.status > 0 ? <small> ({r.status})</small> : null}
                  </td>
                  <td><code>{r.target}</code></td>
                  <td><code>{r.caller}</code></td>
                  <td><code>{r.rule || "—"}</code></td>
                  <td><code>{r.subject || "—"}</code></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
