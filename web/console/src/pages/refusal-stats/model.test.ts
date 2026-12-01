import { test } from "node:test"
import assert from "node:assert/strict"
import {
  filterRecentRows,
  mergeRefusalSummaries,
  parseRefusalSummary,
  readRefusalStats,
  refusalStatsQuery,
  type RefusalSummary,
} from "./model.ts"

function sampleSummary(over: Partial<RefusalSummary> = {}): RefusalSummary {
  return {
    schema: 1,
    generated_at_ms: 1796112000000,
    from_ms: 1796025600000,
    until_ms: 1796112000000,
    hours: 24,
    build: "v1.2.3",
    retention_hours: 720,
    dropped: 0,
    storage_state: "ok",
    store_failures: 0,
    totals: {
      total: 3,
      permission_denied: 2,
      error: 1,
      by_source: { http: 2, bot_tool: 1, cloud: 0 },
    },
    top_permissions: [
      {
        source: "http",
        kind: "permission_denied",
        status: 403,
        code: "forbidden",
        target: "POST /v1/settings",
        caller: "device_readonly",
        rule: "gate.write_readonly",
        count: 2,
        last_at_ms: 1796111000000,
      },
    ],
    top_errors: [
      {
        source: "bot_tool",
        kind: "error",
        status: 0,
        code: "pa_invalid",
        target: "message_work",
        caller: "bot",
        rule: "task_id",
        count: 1,
        last_at_ms: 1796111500000,
      },
    ],
    top_codes: [
      { code: "forbidden", kind: "permission_denied", source: "http", count: 2, last_at_ms: 1796111000000 },
      { code: "pa_invalid", kind: "error", source: "bot_tool", count: 1, last_at_ms: 1796111500000 },
    ],
    timeline: [{ hour_ms: 1796108400000, permission_denied: 2, error: 1 }],
    recent: [
      {
        at_ms: 1796111500000,
        source: "bot_tool",
        kind: "error",
        status: 0,
        code: "pa_invalid",
        target: "message_work",
        caller: "bot",
        rule: "task_id",
        subject: "bot-atlas",
      },
    ],
    ...over,
  }
}

test("parseRefusalSummary validates schema and rejects malformed payloads", () => {
  const parsed = parseRefusalSummary(sampleSummary())
  assert.equal(parsed.totals.permission_denied, 2)
  assert.equal(parsed.top_permissions[0].rule, "gate.write_readonly")
  assert.throws(() => parseRefusalSummary({ ...sampleSummary(), schema: 2 }))
  assert.throws(() => parseRefusalSummary(null))
})

test("mergeRefusalSummaries sums counts and preserves contributing machine names", () => {
  const m1 = sampleSummary()
  const m2 = sampleSummary({
    generated_at_ms: 1796112500000,
    totals: {
      total: 4,
      permission_denied: 3,
      error: 1,
      by_source: { http: 3, bot_tool: 0, cloud: 1 },
    },
    top_permissions: [
      {
        source: "http",
        kind: "permission_denied",
        status: 403,
        code: "forbidden",
        target: "POST /v1/settings",
        caller: "device_readonly",
        rule: "gate.write_readonly",
        count: 3,
        last_at_ms: 1796112400000,
      },
    ],
    top_errors: [],
    top_codes: [
      { code: "forbidden", kind: "permission_denied", source: "http", count: 3, last_at_ms: 1796112400000 },
    ],
    timeline: [{ hour_ms: 1796108400000, permission_denied: 3, error: 1 }],
    recent: [
      {
        at_ms: 1796112400000,
        source: "http",
        kind: "permission_denied",
        status: 403,
        code: "forbidden",
        target: "POST /v1/settings",
        caller: "device_readonly",
        rule: "gate.write_readonly",
      },
    ],
  })

  const merged = mergeRefusalSummaries(
    [
      { machineName: "Studio", summary: m1 },
      { machineName: "Laptop", summary: m2 },
    ],
    24,
  )
  assert.ok(merged)
  assert.equal(merged.totals.total, 7)
  assert.equal(merged.totals.permission_denied, 5)
  assert.equal(merged.totals.by_source.http, 5)
  assert.equal(merged.totals.by_source.cloud, 1)
  assert.equal(merged.top_permissions.length, 1)
  assert.equal(merged.top_permissions[0].count, 5)
  assert.deepEqual(merged.top_permissions[0].machines, ["Studio", "Laptop"])
  assert.equal(merged.recent[0].machine, "Laptop")
  assert.equal(merged.recent[1].machine, "Studio")
  assert.equal(merged.timeline[0].permission_denied, 5)
})

test("refusalStatsQuery and filterRecentRows narrow accurately", () => {
  assert.equal(refusalStatsQuery(24, ""), "/v1/refusal-stats?hours=24&recent_limit=200")
  assert.equal(refusalStatsQuery(168, "bot_tool", 50), "/v1/refusal-stats?hours=168&recent_limit=50&source=bot_tool")
  assert.equal(refusalStatsQuery(24, "", 100), "/v1/refusal-stats?hours=24&recent_limit=100")
  const rows = [
    {
      at_ms: 1,
      source: "http",
      kind: "permission_denied",
      status: 403,
      code: "forbidden",
      target: "POST /v1/settings",
      caller: "device_readonly",
      rule: "gate.write_readonly",
      machine: "Studio",
    },
    {
      at_ms: 2,
      source: "bot_tool",
      kind: "error",
      status: 0,
      code: "pa_invalid",
      target: "message_work",
      caller: "bot",
      rule: "task_id",
      subject: "bot-atlas",
      machine: "Laptop",
    },
  ]
  assert.equal(filterRecentRows(rows, "atlas").length, 1)
  assert.equal(filterRecentRows(rows, "write_readonly").length, 1)
  assert.equal(filterRecentRows(rows, "nope").length, 0)
})

test("readRefusalStats classifies relay error codes accurately", async () => {
  const mkFetch = (status: number, body: unknown): typeof fetch =>
    (async () => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })) as typeof fetch

  await assert.rejects(
    readRefusalStats(mkFetch(400, { error: "unknown_command" }), "/v1/refusal-stats?hours=24", new AbortController().signal),
    /refusal_stats_unsupported/,
  )
  await assert.rejects(
    readRefusalStats(mkFetch(503, { error: "machine_offline" }), "/v1/refusal-stats?hours=24", new AbortController().signal),
    /refusal_stats_offline/,
  )
  await assert.rejects(
    readRefusalStats(mkFetch(403, { error: "forbidden" }), "/v1/refusal-stats?hours=24", new AbortController().signal),
    /refusal_stats_refused/,
  )
})
