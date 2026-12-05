import assert from "node:assert/strict"
import test from "node:test"
import { STATUS_FRESH_MS, statusProjection } from "./status-projection.ts"

const INVENTORY = "__clawdline_inventory_v1__"
const execution = "0123456789abcdef0123456789abcdef"
const passOne = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const passTwo = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

test("a partial status pass exposes healthy new Sessions without claiming absence", () => {
  const source = fleet("a", ["old", "new"])
  const marker = source.statusSnapshots.get(JSON.stringify(["a", INVENTORY])) as { payload: Record<string, unknown> }
  marker.payload.complete = false
  for (const id of ["old", "new"]) {
    const entry = source.statusSnapshots.get(JSON.stringify(["a", id])) as { payload: Record<string, unknown> }
    entry.payload.inventory_complete = false
  }
  const old = source.statusSnapshots.get(JSON.stringify(["a", "old"])) as { payload: Record<string, unknown> }
  old.payload.source = { provenance: "ps", observed_at: 1, freshness: "unverified" }
  old.payload.projected_at = -1000
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind, "ready")
  if (reading.kind !== "ready") return
  assert.equal(reading.complete, false)
  assert.equal(reading.rows.find((row) => row.destination.sessionID === "old")?.freshness, "stale")
  assert.equal(reading.rows.find((row) => row.destination.sessionID === "new")?.freshness, "current")
})

test("capacity refusal crosses the status projection without inventing a menu", () => {
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: Record<string, unknown> }
  Object.assign(entry.payload, { state: "idle", provider_block: "model_capacity", waiting_for_reply: false })
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind, "ready")
  if (reading.kind !== "ready") return
  assert.equal(reading.rows[0].providerBlock, "model_capacity")
  assert.equal(reading.rows[0].needsAttention, true)
  assert.equal(reading.rows[0].waitingForReply, undefined)
  delete entry.payload.provider_block
  const recovered = statusProjection(source, "a", 2000)
  assert.equal(recovered.rows?.[0].providerBlock, undefined)
})
function fleet(machine: string, sessions: string[], generation = passOne, missing = "") {
  const statusSnapshots = new Map<string, unknown>()
  const hold = (session: string, payload: unknown, sequence: number) => statusSnapshots.set(JSON.stringify([machine, session]), {
    identity: { machine, session }, payload, observedAt: 1000, sequence,
  })
  sessions.filter((id) => id !== missing).forEach((id, index) => hold(id, {
    machine_id: machine, session_id: id, execution_generation: execution, assistant: "codex", backend: "tmux",
    state: "waiting", source: { provenance: "session_watch", observed_at: 1, freshness: "current" },
    inventory_complete: true, projected_at: 2, snapshot_generation: generation,
    attention_required: true, waiting_for_reply: true, completed_unconfirmed: false, last_movement_at: 1,
    no_progress_after_ms: 1800000, no_movement: true,
    close_blocked: true, failed_agent_count: 2,
    parent_session_id: "root", machine_scope: true, coordinator_bound: true,
  }, index + 1))
  hold(INVENTORY, { inventory: { version: 1, sessions }, at: 2, complete: true, snapshot_generation: generation }, sessions.length + 1)
  return { statusSnapshots }
}

test("a complete ss pass with the same Session id on two machines stays scoped", () => {
  const a = statusProjection(fleet("a", ["same"]), "a", 2000)
  const b = statusProjection(fleet("b", ["same"]), "b", 2000)
  assert.equal(a.kind, "ready")
  assert.equal(b.kind, "ready")
  if (a.kind !== "ready" || b.kind !== "ready") return
  assert.equal(a.rows[0].destination.machineID, "a")
  assert.equal(b.rows[0].destination.machineID, "b")
  assert.equal(a.rows[0].needsAttention, true)
  assert.equal(a.rows[0].assistant, "codex")
  assert.equal(a.rows[0].backend, "tmux")
  assert.equal(a.rows[0].waitingForReply, true)
  assert.equal(a.rows[0].lastMovementAt, 1000)
  assert.equal(a.rows[0].noProgressAfterMs, 1800000)
  assert.equal(a.rows[0].noMovement, true)
  assert.equal(a.rows[0].closeBlocked, true)
  assert.equal(a.rows[0].failedAgentCount, 2)
  assert.equal(a.rows[0].parentSessionID, "root")
  assert.equal(a.rows[0].machineScope, true)
  assert.equal(a.rows[0].coordinatorBound, true)
  assert.equal(a.rows[0].sourceProvenance, "session_watch")
  assert.equal(a.rows[0].inventoryComplete, true)
  assert.equal(a.snapshotGeneration, passOne)
})

test("Remote Control stays read-only in the fleet projection", () => {
  const source = fleet("a", ["remote"])
  const held = source.statusSnapshots.get(JSON.stringify(["a", "remote"])) as { payload: Record<string, unknown> }
  held.payload.backend = "claude_remote"
  held.payload.assistant = "claude"
  const projected = statusProjection(source, "a", 2000)
  assert.equal(projected.kind, "ready")
  if (projected.kind === "ready") assert.equal(projected.rows[0].backend, "claude_remote")
})

test("non-interactive CLI execution_mode projects cleanly in the fleet projection", () => {
  const source = fleet("a", ["ttys014"])
  const held = source.statusSnapshots.get(JSON.stringify(["a", "ttys014"])) as { payload: Record<string, unknown> }
  held.payload.execution_mode = "codex_review"
  held.payload.assistant = "codex"
  held.payload.state = "working"
  const projected = statusProjection(source, "a", 2000)
  assert.equal(projected.kind, "ready")
  if (projected.kind === "ready") assert.equal(projected.rows[0].executionMode, "codex_review")
  held.payload.execution_mode = "unrecognized"
  const filtered = statusProjection(source, "a", 2000)
  assert.equal(filtered.kind, "ready")
  if (filtered.kind === "ready") assert.equal(filtered.rows[0].executionMode, undefined)
})

test("a current machine task descriptor places a child when ss lacks its parent", () => {
  const source = fleet("a", ["root", "child"])
  const child = source.statusSnapshots.get(JSON.stringify(["a", "child"])) as { payload: Record<string, unknown> }
  delete child.payload.parent_session_id
  child.payload.machine_scope = false
  const orch = new Map<string, unknown>([["a", { at: 2, tasks: [
    { child: { terminalId: "child" }, root: { terminalId: "root" } },
  ] }]])
  const reading = statusProjection({ ...source, orchestratorSnapshots: orch }, "a", 2000)
  assert.equal(reading.kind === "ready" && reading.rows.find((row) => row.destination.sessionID === "child")?.parentSessionID, "root")
  child.payload.parent_session_id = "other"
  const signed = statusProjection({ ...source, orchestratorSnapshots: orch }, "a", 2000)
  assert.equal(signed.kind === "ready" && signed.rows.find((row) => row.destination.sessionID === "child")?.parentSessionID, "other")
  delete child.payload.parent_session_id
  const old = statusProjection({ ...source, orchestratorSnapshots: orch }, "a", STATUS_FRESH_MS + 3000)
  assert.equal(old.rows?.find((row) => row.destination.sessionID === "child")?.parentSessionID, undefined)
})

test("a content-free row carries no name, and never the Session id as one", () => {
  // The id was written into `title` so the list always had something to draw,
  // and what the fleet drew was `%12` where a person expected the Session
  // they had named. A name is content; this projection carries none.
  const a = statusProjection(fleet("a", ["%12"]), "a", 2000)
  assert.equal(a.kind, "ready")
  if (a.kind !== "ready") return
  assert.equal(a.rows[0].destination.sessionID, "%12", "the id is still the destination's")
  assert.equal("title" in a.rows[0], false, "nothing here may be mistaken for a name")
})

test("old rows cannot complete a new inventory pass", () => {
  const source = fleet("a", ["same"])
  const marker = source.statusSnapshots.get(JSON.stringify(["a", INVENTORY])) as { payload: { snapshot_generation: string } }
  marker.payload.snapshot_generation = passTwo
  const reading = statusProjection(source, "a", 2000)
  assert.deepEqual(reading.kind === "unavailable" && reading.reason, "event_gap")
})

test("a missing row is an event gap, not an empty list", () => {
  const reading = statusProjection(fleet("a", ["same"], passOne, "same"), "a", 2000)
  assert.equal(reading.kind, "unavailable")
  assert.equal(reading.kind === "unavailable" && reading.reason, "event_gap")
  const empty = statusProjection(fleet("a", []), "a", 2000)
  assert.equal(empty.kind, "ready")
  assert.equal(empty.kind === "ready" && empty.rows.length, 0)
  assert.equal(empty.kind === "ready" && empty.snapshotGeneration, passOne)
})

test("an unverified execution generation cannot be a navigable row", () => {
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: { execution_generation?: string } }
  delete entry.payload.execution_generation
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind, "ready")
  if (reading.kind !== "ready") return
  assert.equal(reading.rows.length, 0)
  assert.equal(reading.unknownTargets, 1)
})

test("a current row preserves explicit negative attention facts", () => {
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: {
    close_blocked: boolean; failed_agent_count: number
  } }
  entry.payload.close_blocked = false
  entry.payload.failed_agent_count = 0
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind, "ready")
  if (reading.kind !== "ready") return
  assert.equal(reading.rows[0].closeBlocked, false)
  assert.equal(reading.rows[0].failedAgentCount, 0)
})

test("waiting state alone does not imply a reply is needed", () => {
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: { waiting_for_reply?: boolean } }
  delete entry.payload.waiting_for_reply
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind, "ready")
  if (reading.kind !== "ready") return
  assert.equal(reading.rows[0].state, "waiting")
  assert.equal(reading.rows[0].waitingForReply, undefined)
})

test("an old client and an absent marker never become authoritative emptiness", () => {
  assert.equal(statusProjection(null, "a").kind, "unavailable")
  const absent = statusProjection({ statusSnapshots: new Map() }, "a", 2000)
  assert.equal(absent.kind, "unavailable")
  assert.equal(absent.kind === "unavailable" && absent.reason, "unknown")
})

test("an old marker or projected row is stale even when the source says current", () => {
  const expired = statusProjection(fleet("a", ["same"]), "a", 302001)
  assert.equal(expired.kind === "unavailable" && expired.reason, "stale")
  assert.equal(expired.rows?.[0].destination.sessionID, "same")
  assert.equal(expired.rows?.[0].freshness, "stale")
  assert.equal(expired.observedAt, 2000)
  assert.equal(expired.snapshotGeneration, passOne)
  assert.equal(expired.complete, true)
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: { projected_at: number } }
  entry.payload.projected_at = -400
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind === "unavailable" && reading.reason, "stale")
  assert.equal(reading.rows?.[0].freshness, "stale")
})

test("an expired pass with a missing or mismatched row still reports a gap", () => {
  const missing = statusProjection(fleet("a", ["same"], passOne, "same"), "a", 302001)
  assert.equal(missing.kind === "unavailable" && missing.reason, "event_gap")
  assert.equal(missing.rows, undefined)
  const mismatched = fleet("a", ["same"])
  const marker = mismatched.statusSnapshots.get(JSON.stringify(["a", INVENTORY])) as { payload: { snapshot_generation: string } }
  marker.payload.snapshot_generation = passTwo
  const gap = statusProjection(mismatched, "a", 302001)
  assert.equal(gap.kind === "unavailable" && gap.reason, "event_gap")
  assert.equal(gap.rows, undefined)
})

test("a gap still hands back every row that did arrive, as stale", () => {
  const source = fleet("a", ["one", "two"], passOne, "two")
  const reading = statusProjection(source, "a", 2000)
  assert.equal(reading.kind === "unavailable" && reading.reason, "event_gap")
  assert.equal(reading.rows, undefined, "a gap never decides the set")
  const latest = reading.kind === "unavailable" ? reading.latest : undefined
  assert.deepEqual(latest?.map((row) => row.destination.sessionID), ["one"])
  assert.equal(latest?.[0].freshness, "stale")
  const moved = fleet("a", ["one"])
  const marker = moved.statusSnapshots.get(JSON.stringify(["a", INVENTORY])) as { payload: { snapshot_generation: string } }
  marker.payload.snapshot_generation = passTwo
  const behind = statusProjection(moved, "a", 2000)
  assert.equal(behind.kind === "unavailable" && behind.reason, "event_gap")
  assert.equal(behind.kind === "unavailable" && behind.latest?.[0].state, "waiting")
})


test("provider counts preserve zero and unknown without accepting malformed counts", () => {
  const source = fleet("a", ["same"])
  const entry = source.statusSnapshots.get(JSON.stringify(["a", "same"])) as { payload: Record<string, unknown> }
  for (const count of [6, 0, undefined, -1, 1.5, "6", null]) {
    entry.payload.running_agent_count = count
    entry.payload.agent_count_unknown = count === undefined
    const reading = statusProjection(source, "a", 2000)
    assert.equal(reading.kind, "ready")
    if (reading.kind !== "ready") continue
    assert.equal(reading.rows[0].runningAgentCount, typeof count === "number" && Number.isSafeInteger(count) && count >= 0 ? count : undefined)
    assert.equal(reading.rows[0].agentCountUnknown, count === undefined)
  }
})

test("owned ACP Gemini sessions retain their backend in the fleet projection", () => {
  const source = fleet("a", ["owned:acp:one"])
  const held = source.statusSnapshots.get(JSON.stringify(["a", "owned:acp:one"])) as { payload: Record<string, unknown> }
  held.payload.backend = "owned"
  held.payload.assistant = "antigravity"
  const projected = statusProjection(source, "a", 2000)
  assert.equal(projected.kind, "ready")
  if (projected.kind === "ready") {
    assert.equal(projected.rows[0].backend, "owned")
    assert.equal(projected.rows[0].assistant, "antigravity")
  }
})
