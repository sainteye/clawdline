export type RefusalHours = 1 | 6 | 24 | 168 | 720
export type RefusalSource = "" | "http" | "bot_tool" | "cloud"
export type RefusalKind = "" | "permission_denied" | "error"

export const REFUSAL_HOURS: readonly RefusalHours[] = [1, 6, 24, 168, 720]
export const REFUSAL_STATS_LIMITS = { bodyBytes: 2 * 1024 * 1024, timeoutMs: 8000 } as const

export interface RefusalTotals {
  total: number
  permission_denied: number
  error: number
  by_source: Record<string, number>
}

export interface RefusalGroupRow {
  source: string
  kind: string
  status: number
  code: string
  target: string
  caller: string
  rule: string
  count: number
  last_at_ms: number
  machines?: string[]
}

export interface RefusalCodeRow {
  code: string
  kind: string
  source: string
  count: number
  last_at_ms: number
  machines?: string[]
}

export interface RefusalTimelinePoint {
  hour_ms: number
  permission_denied: number
  error: number
}

export interface RefusalRecentRow {
  at_ms: number
  source: string
  kind: string
  status: number
  code: string
  target: string
  caller: string
  rule: string
  subject?: string
  machine?: string
}

export interface RefusalSummary {
  schema: 1
  generated_at_ms: number
  from_ms: number
  until_ms: number
  hours: number
  build: string
  retention_hours: number
  dropped: number
  storage_state: string
  store_failures: number
  totals: RefusalTotals
  top_permissions: RefusalGroupRow[]
  top_errors: RefusalGroupRow[]
  top_codes: RefusalCodeRow[]
  timeline: RefusalTimelinePoint[]
  recent: RefusalRecentRow[]
}

export interface MachineStatsTarget {
  id: string
  name: string
  online: boolean
  clientKey?: string
  readStats: typeof fetch
}

export interface MachineReadOutcome {
  id: string
  name: string
  status: "ok" | "offline" | "unsupported" | "refused" | "failed"
  summary?: RefusalSummary
}

const bad = (): never => {
  throw new Error("refusal_stats_contract")
}
const obj = (v: unknown): Record<string, unknown> =>
  v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : bad()
const num = (v: unknown): number =>
  typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : bad()
const str = (v: unknown): string => (typeof v === "string" ? v : bad())
const optStr = (v: unknown): string => (typeof v === "string" ? v : "")
const list = <T>(v: unknown, parse: (x: unknown) => T): T[] =>
  Array.isArray(v) ? v.map(parse) : bad()

function parseGroupRow(v: unknown): RefusalGroupRow {
  const o = obj(v)
  return {
    source: str(o.source),
    kind: str(o.kind),
    status: num(o.status),
    code: str(o.code),
    target: str(o.target),
    caller: str(o.caller),
    rule: optStr(o.rule),
    count: num(o.count),
    last_at_ms: num(o.last_at_ms),
  }
}

function parseCodeRow(v: unknown): RefusalCodeRow {
  const o = obj(v)
  return {
    code: str(o.code),
    kind: str(o.kind),
    source: str(o.source),
    count: num(o.count),
    last_at_ms: num(o.last_at_ms),
  }
}

function parseTimelinePoint(v: unknown): RefusalTimelinePoint {
  const o = obj(v)
  return {
    hour_ms: num(o.hour_ms),
    permission_denied: num(o.permission_denied),
    error: num(o.error),
  }
}

function parseRecentRow(v: unknown): RefusalRecentRow {
  const o = obj(v)
  return {
    at_ms: num(o.at_ms),
    source: str(o.source),
    kind: str(o.kind),
    status: num(o.status),
    code: str(o.code),
    target: str(o.target),
    caller: str(o.caller),
    rule: optStr(o.rule),
    subject: optStr(o.subject) || undefined,
  }
}

export function parseRefusalSummary(v: unknown): RefusalSummary {
  const o = obj(v)
  if (o.schema !== 1) bad()
  const t = obj(o.totals)
  const rawBySource = obj(t.by_source)
  const by_source: Record<string, number> = {}
  for (const [k, val] of Object.entries(rawBySource)) {
    by_source[k] = num(val)
  }
  return {
    schema: 1,
    generated_at_ms: num(o.generated_at_ms),
    from_ms: num(o.from_ms),
    until_ms: num(o.until_ms),
    hours: num(o.hours),
    build: optStr(o.build),
    retention_hours: num(o.retention_hours),
    dropped: num(o.dropped),
    storage_state: str(o.storage_state),
    store_failures: num(o.store_failures),
    totals: {
      total: num(t.total),
      permission_denied: num(t.permission_denied),
      error: num(t.error),
      by_source,
    },
    top_permissions: list(o.top_permissions, parseGroupRow),
    top_errors: list(o.top_errors, parseGroupRow),
    top_codes: list(o.top_codes, parseCodeRow),
    timeline: list(o.timeline, parseTimelinePoint),
    recent: list(o.recent, parseRecentRow),
  }
}

export function refusalStatsQuery(hours: RefusalHours, source: RefusalSource, recentLimit = 200): string {
  const q = new URLSearchParams({ hours: String(hours), recent_limit: String(recentLimit) })
  if (source) q.set("source", source)
  return `/v1/refusal-stats?${q.toString()}`
}

function refusalErrorCode(body: string): string {
  if (!body) return ""
  try {
    const parsed = JSON.parse(body) as { error?: string | { code?: string }; code?: string }
    if (typeof parsed.code === "string" && parsed.code) return parsed.code
    if (typeof parsed.error === "string" && parsed.error) return parsed.error
    if (parsed.error && typeof parsed.error === "object" && typeof parsed.error.code === "string") {
      return parsed.error.code
    }
  } catch {
    return ""
  }
  return ""
}

export async function readRefusalStats(
  get: typeof fetch,
  url: string,
  signal: AbortSignal,
): Promise<RefusalSummary> {
  const ctl = new AbortController()
  const onAbort = () => ctl.abort()
  signal.addEventListener("abort", onAbort, { once: true })
  if (signal.aborted) ctl.abort()
  const timer = setTimeout(onAbort, REFUSAL_STATS_LIMITS.timeoutMs)
  try {
    const res = await get(url, { credentials: "same-origin", cache: "no-store", signal: ctl.signal })
    if (!res.ok) {
      const code = refusalErrorCode(await res.text().catch(() => ""))
      if (code === "unknown_command" || res.status === 404 || res.status === 501) {
        throw new Error("refusal_stats_unsupported")
      }
      if (code === "machine_offline") throw new Error("refusal_stats_offline")
      if (res.status === 401 || res.status === 403 || code === "forbidden" || code === "refusal_stats_owner_local") {
        throw new Error("refusal_stats_refused")
      }
      throw new Error("refusal_stats_unavailable")
    }
    const text = await res.text()
    if (text.length > REFUSAL_STATS_LIMITS.bodyBytes) throw new Error("refusal_stats_bound")
    return parseRefusalSummary(JSON.parse(text))
  } finally {
    clearTimeout(timer)
    signal.removeEventListener("abort", onAbort)
  }
}

function addMachine(list: string[] | undefined, name: string): string[] {
  const out = list ? [...list] : []
  if (name && !out.includes(name)) out.push(name)
  return out
}

function mergeGroupList(
  entries: readonly { machineName: string; rows: readonly RefusalGroupRow[] }[],
  limit = 50,
): RefusalGroupRow[] {
  const map = new Map<string, RefusalGroupRow>()
  for (const entry of entries) {
    for (const row of entry.rows) {
      const key = `${row.source}|${row.kind}|${row.status}|${row.code}|${row.target}|${row.caller}|${row.rule}`
      const prev = map.get(key)
      if (!prev) {
        map.set(key, { ...row, machines: addMachine(row.machines, entry.machineName) })
      } else {
        prev.count += row.count
        if (row.last_at_ms > prev.last_at_ms) prev.last_at_ms = row.last_at_ms
        prev.machines = addMachine(prev.machines, entry.machineName)
      }
    }
  }
  return [...map.values()]
    .sort((a, b) => b.count - a.count || b.last_at_ms - a.last_at_ms)
    .slice(0, limit)
}

function mergeCodeList(
  entries: readonly { machineName: string; rows: readonly RefusalCodeRow[] }[],
  limit = 50,
): RefusalCodeRow[] {
  const map = new Map<string, RefusalCodeRow>()
  for (const entry of entries) {
    for (const row of entry.rows) {
      const key = `${row.code}|${row.kind}|${row.source}`
      const prev = map.get(key)
      if (!prev) {
        map.set(key, { ...row, machines: addMachine(row.machines, entry.machineName) })
      } else {
        prev.count += row.count
        if (row.last_at_ms > prev.last_at_ms) prev.last_at_ms = row.last_at_ms
        prev.machines = addMachine(prev.machines, entry.machineName)
      }
    }
  }
  return [...map.values()]
    .sort((a, b) => b.count - a.count || b.last_at_ms - a.last_at_ms)
    .slice(0, limit)
}

export function mergeRefusalSummaries(
  entries: readonly { machineName: string; summary: RefusalSummary }[],
  hours: RefusalHours,
): RefusalSummary | null {
  if (entries.length === 0) return null
  const bySource: Record<string, number> = { http: 0, bot_tool: 0, cloud: 0 }
  let total = 0
  let permissionDenied = 0
  let error = 0
  let dropped = 0
  let storeFailures = 0
  let generatedAt = 0
  let fromMs = Number.MAX_SAFE_INTEGER
  let untilMs = 0
  let retentionHours = 0
  let storageState = "ok"

  const timelineMap = new Map<number, RefusalTimelinePoint>()
  const recent: RefusalRecentRow[] = []

  for (const { machineName, summary } of entries) {
    total += summary.totals.total
    permissionDenied += summary.totals.permission_denied
    error += summary.totals.error
    dropped += summary.dropped
    storeFailures += summary.store_failures
    if (summary.generated_at_ms > generatedAt) generatedAt = summary.generated_at_ms
    if (summary.from_ms < fromMs) fromMs = summary.from_ms
    if (summary.until_ms > untilMs) untilMs = summary.until_ms
    if (summary.retention_hours > retentionHours) retentionHours = summary.retention_hours
    if (summary.storage_state !== "ok") storageState = summary.storage_state

    for (const [src, cnt] of Object.entries(summary.totals.by_source)) {
      bySource[src] = (bySource[src] ?? 0) + cnt
    }
    for (const pt of summary.timeline) {
      const prev = timelineMap.get(pt.hour_ms)
      if (!prev) {
        timelineMap.set(pt.hour_ms, { ...pt })
      } else {
        prev.permission_denied += pt.permission_denied
        prev.error += pt.error
      }
    }
    for (const row of summary.recent) {
      recent.push({ ...row, machine: machineName })
    }
  }

  recent.sort((a, b) => b.at_ms - a.at_ms)
  const timeline = [...timelineMap.values()].sort((a, b) => a.hour_ms - b.hour_ms)

  return {
    schema: 1,
    generated_at_ms: generatedAt,
    from_ms: fromMs === Number.MAX_SAFE_INTEGER ? 0 : fromMs,
    until_ms: untilMs,
    hours,
    build: entries.length === 1 ? entries[0].summary.build : `${entries.length} machines`,
    retention_hours: retentionHours,
    dropped,
    storage_state: storageState,
    store_failures: storeFailures,
    totals: {
      total,
      permission_denied: permissionDenied,
      error,
      by_source: bySource,
    },
    top_permissions: mergeGroupList(entries.map((e) => ({ machineName: e.machineName, rows: e.summary.top_permissions }))),
    top_errors: mergeGroupList(entries.map((e) => ({ machineName: e.machineName, rows: e.summary.top_errors }))),
    top_codes: mergeCodeList(entries.map((e) => ({ machineName: e.machineName, rows: e.summary.top_codes }))),
    timeline,
    recent: recent.slice(0, 200),
  }
}

export function filterRecentRows(rows: readonly RefusalRecentRow[], search: string): RefusalRecentRow[] {
  const q = search.trim().toLowerCase()
  if (!q) return [...rows]
  return rows.filter((r) =>
    [r.code, r.target, r.caller, r.rule, r.source, r.kind, r.subject ?? "", r.machine ?? "", String(r.status)]
      .some((field) => field.toLowerCase().includes(q)),
  )
}
