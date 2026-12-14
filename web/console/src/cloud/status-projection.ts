import type { MachineSessionProjection, ProjectedSession } from "./all-machine-sessions.js"
import { SESSION_INVENTORY_ID as INVENTORY } from "./client-identity.ts"
import { parseExecutionMode } from "../session/execution-mode-parse.ts"
import { wireCount, wireEnum, wireRecord as record, wireText, wireTimeSeconds } from "./cloud-wire-shared.ts"

export { wireRecord as record } from "./cloud-wire-shared.ts"
export const statusAssistants = new Set(["claude", "codex", "antigravity", "grok"] as const)
export const statusBackends = new Set(["tmux", "iterm", "ps", "owned", "claude_remote"] as const)
export const statusStates = new Set(["working", "waiting", "idle", "unknown"] as const)

// The machine restates its Cloud status every 240 seconds; the existing viewer
// freshness policy gives that heartbeat 300 seconds before it is stale.
export const STATUS_FRESH_MS = 300_000
type Held = { identity: { machine: string; session: string }; payload: unknown; observedAt: number; sequence: number }
export interface StatusProjectionClient {
  statusSnapshots?: ReadonlyMap<string, unknown>
  orchestratorSnapshots?: ReadonlyMap<string, unknown>
}

function liveDescriptorTasks(client: StatusProjectionClient | null, machine: string, nowMs: number): unknown[] {
  const snapshot = record(client?.orchestratorSnapshots?.get(machine))
  const observedAt = wireTimeSeconds(snapshot?.at)
  return observedAt !== undefined && Math.abs(nowMs - observedAt) <= STATUS_FRESH_MS && Array.isArray(snapshot?.tasks)
    ? snapshot.tasks : []
}

export function descriptorChildCloseDeadlines(client: StatusProjectionClient | null, machine: string, nowMs = Date.now()): ReadonlyMap<string, number | undefined> {
  const deadlines = new Map<string, number | undefined>()
  for (const value of liveDescriptorTasks(client, machine, nowMs)) {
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
  const visible = new Set(ids)
  const parents = new Map<string, string>()
  for (const value of liveDescriptorTasks(client, machine, nowMs)) {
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

function signedInventoryIDs(inventory: Record<string, unknown>): string[] | null {
  const ids = inventory.sessions
  return inventory.version === 1 && Array.isArray(ids) && new Set(ids).size === ids.length &&
    ids.every((id): id is string => typeof id === "string" && !!id && id !== INVENTORY) ? ids : null
}

/** The ss/ marker, not absence from a retained map, says which rows are complete. */
export function statusProjection(client: StatusProjectionClient | null, machine: string, nowMs = Date.now()): MachineSessionProjection {
  if (!client?.statusSnapshots) return { kind: "unavailable", reason: "old_version" }
  const marker = record(held(client, machine, INVENTORY)?.payload)
  const inventory = record(marker?.inventory)
  if (!marker || !inventory) return { kind: "unavailable", reason: "unknown" }
  const ids = signedInventoryIDs(inventory)
  if (!ids || !Number.isFinite(marker.at) ||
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
  const taskParents = descriptorParents(client, machine, ids, nowMs)
  let unknownTargets = 0
  // A gap makes the set uncertain, not each row: the rows that did arrive are
  // still the newest word on their own Session. They go back as `latest`, so a
  // list holding its previous set can redraw each of its Sessions from them.
  let gap = false
  for (const session of ids) {
    const entry = held(client, machine, session)
    if (!entry) {
      gap = true
      continue
    }
    const data = record(entry.payload)
    const source = record(data?.source)
    if (!data || data.machine_id !== machine || data.session_id !== session || data.inventory_complete !== complete ||
      !wireEnum(String(data.state), statusStates) ||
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
      assistant: wireEnum(data.assistant, statusAssistants),
      backend: wireEnum(data.backend, statusBackends),
      executionMode: parseExecutionMode(data.execution_mode),
      parentSessionID: typeof data.parent_session_id === "string" && data.parent_session_id !== session
        ? data.parent_session_id : taskParents.get(session),
      machineScope: data.machine_scope === true,
      coordinatorBound: data.coordinator_bound === true,
      state: String(data.state),
      freshness: stale || rowStale ? "stale" : source!.freshness === "current" ? "current" :
        source!.freshness === "unverified" ? "stale" : "unknown",
      needsAttention: typeof data.attention_required === "boolean" ? data.attention_required : undefined,
      providerBlock: data.provider_block === "model_capacity" || data.provider_block === "sign_in_required" ? data.provider_block : undefined,
      waitingForReply: data.waiting_for_reply === true ? true : undefined,
      observedAt: Number(source!.observed_at) * 1000,
      lastMovementAt: wireTimeSeconds(data.last_movement_at),
      completedUnconfirmed: typeof data.completed_unconfirmed === "boolean" ? data.completed_unconfirmed : undefined,
      snapshotGeneration: wireText(data.snapshot_generation),
      sourceProvenance: wireText(source!.provenance),
      inventoryComplete: data.inventory_complete === true,
      noProgressAfterMs: Number.isFinite(data.no_progress_after_ms) ? Number(data.no_progress_after_ms) : undefined,
      noMovement: typeof data.no_movement === "boolean" ? data.no_movement : undefined,
      closeBlocked: typeof data.close_blocked === "boolean" ? data.close_blocked : undefined,
      runningAgentCount: wireCount(data.running_agent_count),
      agentCountUnknown: data.agent_count_unknown === true,
      contextPercent: wireCount(data.context_percent, 100),
      shellCount: wireCount(data.shell_count),
      failedAgentCount: wireCount(data.failed_agent_count),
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
  if (!marker || !inventory || marker.complete !== true ||
    !Number.isFinite(marker.at) || outsideFreshWindow(Number(marker.at) * 1000, nowMs) ||
    typeof marker.snapshot_generation !== "string" || !/^[0-9a-f]{32}$/u.test(marker.snapshot_generation)) return null
  return signedInventoryIDs(inventory)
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
