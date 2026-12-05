import type { MachineSessionProjection, ProjectedSession } from "./all-machine-sessions.js"
import { SESSION_INVENTORY_ID as INVENTORY } from "../legacy/js/net/client.js"
import { parseExecutionMode } from "../session/execution-mode-parse.ts"

// The machine restates its Cloud status every 240 seconds; the existing viewer
// freshness policy gives that heartbeat 300 seconds before it is stale.
export const STATUS_FRESH_MS = 300_000
type Held = { identity: { machine: string; session: string }; payload: unknown; observedAt: number; sequence: number }
export interface StatusProjectionClient {
  statusSnapshots?: ReadonlyMap<string, unknown>
  orchestratorSnapshots?: ReadonlyMap<string, unknown>
}

export function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : null
}

export function descriptorChildCloseDeadlines(client: StatusProjectionClient | null, machine: string, nowMs = Date.now()): ReadonlyMap<string, number | undefined> {
  const deadlines = new Map<string, number | undefined>()
  const snapshot = record(client?.orchestratorSnapshots?.get(machine))
  if (!snapshot || !Number.isFinite(snapshot.at) || Math.abs(nowMs - Number(snapshot.at) * 1000) > STATUS_FRESH_MS ||
    !Array.isArray(snapshot.tasks)) return deadlines
  for (const value of snapshot.tasks) {
    const task = record(value)
    if (task?.childHistory !== true || (task.state !== "success" && task.state !== "failure") ||
      typeof task.id !== "string" || typeof task.title !== "string" || typeof task.finishedAt !== "number" ||
      !Number.isSafeInteger(task.finishedAt) || task.finishedAt <= 0) continue
    const terminalId = record(task.child)?.terminalId
    if (typeof terminalId !== "string" || deadlines.has(terminalId)) continue
    const deadline = task.lingerCloseAt
    deadlines.set(terminalId, typeof deadline === "number" && Number.isSafeInteger(deadline) && deadline > 0 ? deadline : undefined)
  }
  return deadlines
}

/** The same signed machine descriptor already supplies task roots to the single-machine list. */
export function descriptorParents(client: StatusProjectionClient, machine: string, ids: readonly string[], nowMs: number): Map<string, string> {
  const snapshot = record(client.orchestratorSnapshots?.get(machine))
  if (!snapshot || !Number.isFinite(snapshot.at) || Math.abs(nowMs - Number(snapshot.at) * 1000) > STATUS_FRESH_MS ||
    !Array.isArray(snapshot.tasks)) return new Map()
  const visible = new Set(ids)
  const parents = new Map<string, string>()
  for (const value of snapshot.tasks) {
    const task = record(value)
    const child = record(task?.child)?.terminalId
    const root = record(task?.root)?.terminalId
    if (typeof child === "string" && typeof root === "string" && child !== root &&
      visible.has(child) && visible.has(root)) parents.set(child, root)
  }
  return parents
}

function held(client: StatusProjectionClient, machine: string, session: string): Held | undefined {
  const value = record(client.statusSnapshots?.get(JSON.stringify([machine, session])))
  const identity = record(value?.identity)
  if (!value || !identity || identity.machine !== machine || identity.session !== session ||
    !Number.isFinite(value.observedAt) || !Number.isSafeInteger(value.sequence)) return undefined
  return value as unknown as Held
}

/** The ss/ marker, not absence from a retained map, says which rows are complete. */
export function statusProjection(client: StatusProjectionClient | null, machine: string, nowMs = Date.now()): MachineSessionProjection {
  if (!client?.statusSnapshots) return { kind: "unavailable", reason: "old_version" }
  const marker = record(held(client, machine, INVENTORY)?.payload)
  const inventory = record(marker?.inventory)
  if (!marker || !inventory) return { kind: "unavailable", reason: "unknown" }
  const ids = inventory.sessions
  if (inventory.version !== 1 || !Array.isArray(ids) || ids.some((id) => typeof id !== "string" || !id || id === INVENTORY) ||
    new Set(ids).size !== ids.length || !Number.isFinite(marker.at) ||
    typeof marker.snapshot_generation !== "string" || !/^[0-9a-f]{32}$/u.test(marker.snapshot_generation)) {
    return { kind: "unavailable", reason: "bad_projection" }
  }
  if (typeof marker.complete !== "boolean") return { kind: "unavailable", reason: "bad_projection" }
  const complete = marker.complete
  // An expired but internally consistent pass remains a readable observation.
  // Its rows cannot authorize fresh content reads or changing operations.
  const stale = outsideFreshWindow(Number(marker.at) * 1000, nowMs)
  const rows: ProjectedSession[] = []
  let allRowsAged = ids.length > 0
  const taskParents = descriptorParents(client, machine, ids as string[], nowMs)
  let unknownTargets = 0
  // A gap makes the set uncertain, not each row: the rows that did arrive are
  // still the newest word on their own Session. They go back as `latest`, so a
  // list holding its previous set can redraw each of its Sessions from them.
  let gap = false
  for (const session of ids as string[]) {
    const entry = held(client, machine, session)
    if (!entry) {
      gap = true
      continue
    }
    const data = record(entry.payload)
    const source = record(data?.source)
    if (!data || data.machine_id !== machine || data.session_id !== session || data.inventory_complete !== complete ||
      !["working", "waiting", "idle", "unknown"].includes(String(data.state)) ||
      !Number.isFinite(data.projected_at) || !Number.isFinite(source?.observed_at) ||
      !["current", "unverified", "missing"].includes(String(source?.freshness))) {
      if (gap) continue
      return { kind: "unavailable", reason: "bad_projection" }
    }
    if (data.snapshot_generation !== marker.snapshot_generation) gap = true
    const rowStale = outsideFreshWindow(Number(data.projected_at) * 1000, nowMs) ||
      (source!.freshness === "current" && outsideFreshWindow(Number(source!.observed_at) * 1000, nowMs))
    allRowsAged &&= rowStale
    if (typeof data.execution_generation !== "string" || !/^[0-9a-f]{32}$/u.test(data.execution_generation)) {
      unknownTargets += 1
      continue
    }
    rows.push({
      destination: { machineID: machine, sessionID: session, executionGeneration: data.execution_generation },
      assistant: data.assistant === "claude" || data.assistant === "codex" || data.assistant === "antigravity" || data.assistant === "grok" ? data.assistant : undefined,
      backend: data.backend === "tmux" || data.backend === "iterm" || data.backend === "ps" || data.backend === "owned" || data.backend === "claude_remote" ? data.backend : undefined,
      executionMode: parseExecutionMode(data.execution_mode),
      parentSessionID: typeof data.parent_session_id === "string" && data.parent_session_id !== session
        ? data.parent_session_id : taskParents.get(session),
      machineScope: data.machine_scope === true,
      coordinatorBound: data.coordinator_bound === true,
      state: String(data.state),
      freshness: stale || rowStale ? "stale" : source!.freshness === "current" ? "current" :
        source!.freshness === "unverified" ? "stale" : "unknown",
      needsAttention: typeof data.attention_required === "boolean" ? data.attention_required : undefined,
      providerBlock: data.provider_block === "model_capacity" ? "model_capacity" : undefined,
      waitingForReply: data.waiting_for_reply === true ? true : undefined,
      observedAt: Number(source!.observed_at) * 1000,
      lastMovementAt: Number.isFinite(data.last_movement_at) ? Number(data.last_movement_at) * 1000 : undefined,
      completedUnconfirmed: typeof data.completed_unconfirmed === "boolean" ? data.completed_unconfirmed : undefined,
      snapshotGeneration: typeof data.snapshot_generation === "string" ? data.snapshot_generation : undefined,
      sourceProvenance: typeof source!.provenance === "string" ? source!.provenance : undefined,
      inventoryComplete: data.inventory_complete === true,
      noProgressAfterMs: Number.isFinite(data.no_progress_after_ms) ? Number(data.no_progress_after_ms) : undefined,
      noMovement: typeof data.no_movement === "boolean" ? data.no_movement : undefined,
      closeBlocked: typeof data.close_blocked === "boolean" ? data.close_blocked : undefined,
      runningAgentCount: Number.isSafeInteger(data.running_agent_count) && Number(data.running_agent_count) >= 0
        ? Number(data.running_agent_count) : undefined,
      agentCountUnknown: data.agent_count_unknown === true,
      contextPercent: Number.isSafeInteger(data.context_percent) && Number(data.context_percent) >= 0 && Number(data.context_percent) <= 100
        ? Number(data.context_percent) : undefined,
      shellCount: Number.isSafeInteger(data.shell_count) && Number(data.shell_count) >= 0 ? Number(data.shell_count) : undefined,
      failedAgentCount: Number.isSafeInteger(data.failed_agent_count) && Number(data.failed_agent_count) >= 0
        ? Number(data.failed_agent_count) : undefined,
    })
  }
  if (gap) return { kind: "unavailable", reason: "event_gap", observedAt: Number(marker.at) * 1000,
    latest: rows.map((row) => ({ ...row, freshness: "stale" })) }
  if (stale || allRowsAged) return { kind: "unavailable", reason: "stale", complete,
    observedAt: Number(marker.at) * 1000, snapshotGeneration: marker.snapshot_generation as string,
    rows: rows.map((row) => ({ ...row, freshness: "stale" })), unknownTargets }
  return { kind: "ready", complete, observedAt: Number(marker.at) * 1000,
    snapshotGeneration: marker.snapshot_generation as string,
    presentationGeneration: typeof marker.presentation_generation === "string" &&
      /^[0-9a-f]{32}$/u.test(marker.presentation_generation) ? marker.presentation_generation : undefined,
    rows, unknownTargets }
}

/** A signed, fresh inventory can complete a partial direct list only when their Session sets agree. */
export function statusInventoryIDs(client: StatusProjectionClient, machine: string, nowMs = Date.now()): readonly string[] | null {
  const marker = record(held(client, machine, INVENTORY)?.payload)
  const inventory = record(marker?.inventory)
  const ids = inventory?.sessions
  if (!marker || !inventory || inventory.version !== 1 || marker.complete !== true ||
    !Number.isFinite(marker.at) || outsideFreshWindow(Number(marker.at) * 1000, nowMs) ||
    typeof marker.snapshot_generation !== "string" || !/^[0-9a-f]{32}$/u.test(marker.snapshot_generation) ||
    !Array.isArray(ids) || ids.some((id) => typeof id !== "string" || !id || id === INVENTORY) ||
    new Set(ids).size !== ids.length) return null
  return ids as string[]
}

/** One exact retained row whose absence prevents this marker from settling. */
export function statusGapTarget(client: StatusProjectionClient, machine: string): { sessionID: string; snapshotGeneration: string } | null {
  const marker = record(held(client, machine, INVENTORY)?.payload)
  const inventory = record(marker?.inventory)
  if (!marker || !inventory || typeof marker.complete !== "boolean" || !Array.isArray(inventory.sessions) ||
    !/^[0-9a-f]{32}$/u.test(String(marker.snapshot_generation))) return null
  for (const sessionID of inventory.sessions) {
    if (typeof sessionID !== "string" || !sessionID || sessionID === INVENTORY) return null
    const row = record(held(client, machine, sessionID)?.payload)
    if (!row || row.snapshot_generation !== marker.snapshot_generation) {
      return { sessionID, snapshotGeneration: marker.snapshot_generation as string }
    }
  }
  return null
}

/** Rows from the next signed pass can arrive before its inventory marker. */
export function statusPassTransition(client: StatusProjectionClient, machine: string): boolean {
  const marker = held(client, machine, INVENTORY)
  const payload = record(marker?.payload)
  const inventory = record(payload?.inventory)
  if (!marker || !inventory || !Array.isArray(inventory.sessions) ||
    typeof payload?.snapshot_generation !== "string") return false
  return inventory.sessions.some((sessionID) => {
    if (typeof sessionID !== "string") return false
    const row = held(client, machine, sessionID)
    return !!row && row.sequence > marker.sequence &&
      record(row.payload)?.snapshot_generation !== payload.snapshot_generation
  })
}

function outsideFreshWindow(observedAt: number, nowMs: number): boolean {
  return !Number.isFinite(observedAt) || !Number.isFinite(nowMs) ||
    Math.abs(nowMs - observedAt) > STATUS_FRESH_MS
}
