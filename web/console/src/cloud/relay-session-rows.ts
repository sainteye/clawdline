import { resolveProjectedExecutionMode } from "../session/execution-mode-parse.ts"
import type { MachineListPresentation, MachineSessionProjection, SessionDestination, SessionListPresentation } from "./all-machine-sessions.ts"
import { SESSION_INVENTORY_ID } from "./client-identity.ts"
import type { CloudReadClient, CloudRow, CloudSessions } from "./cloud-client-contract.ts"
import { inventoryRowKeys, statusActivity, statusEnvelope, type PresentationWant } from "./relay-read-helpers.ts"
import type { RelayReaderOptions } from "./relay-reader.ts"

export type RelaySessionRows = NonNullable<Awaited<ReturnType<typeof projectedSessionRows>>> |
  Awaited<ReturnType<typeof retainedSessionRows>>

type ReadPresentations = (pass: string, count: number | null, expected: readonly PresentationWant[] | null) =>
  Promise<MachineListPresentation[] | null>

function presentedRow({ machineID, sessionID, executionGeneration }: SessionDestination,
  presentation: SessionListPresentation | undefined, status: SessionListPresentation["status"], facts: CloudRow): CloudRow {
  const { identity: _displayIdentity, ...display } = status ?? {}
  const owned = presentation?.status?.identity === "protocol" &&
    (presentation.assistant === "antigravity" || presentation.assistant === "grok")
  return { ...display, sessionBinding: presentation?.status?.identity,
    id: sessionID, session: sessionID, machine: machineID, identity: { machine: machineID, session: sessionID },
    execution_generation: executionGeneration, label: presentation?.title ?? sessionID, cwd: presentation?.cwd,
    project_key: presentation?.projectKey, icon: presentation?.icon, bot_dispatch: presentation?.botDispatch,
    ...facts, backend: facts.backend ?? (owned ? "owned" : undefined) }
}

export async function projectedSessionRows(machine: string, options: RelayReaderOptions, now: () => number,
  presentationsForPass: ReadPresentations, fresh: boolean) {
  if (!options.classicStatus || !options.machineProjection) return null
  let projection: MachineSessionProjection
  try { projection = await options.machineProjection(machine, fresh) } catch { return null }
  if (projection.kind !== "ready" && !projection.rows?.length) return null
  const projectedRows = projection.rows ?? []
  const pass = String(projection.snapshotGeneration ?? "") + ":" +
    String(projection.kind === "ready" ? projection.presentationGeneration ?? "" : "")
  const presentations = projectedRows.length && options.listPresentations
    ? await presentationsForPass(pass, projectedRows.length,
      projectedRows.map((row) => ({ sessionID: row.destination.sessionID, executionGeneration: row.destination.executionGeneration })))
    : null
  const executionKey = ({ sessionID, executionGeneration }: SessionDestination) => sessionID + "\u0000" + executionGeneration
  const byExecution = new Map((presentations ?? []).map((row) => [executionKey(row.destination), row]))
  const missingTitles = projectedRows.some((row) => !byExecution.has(executionKey(row.destination)))
  const rows = projectedRows.map((row) => {
    const presentation = byExecution.get(executionKey(row.destination))
    const status = presentation?.status?.state === row.state ? presentation?.status : undefined
    return presentedRow({ ...row.destination, machineID: machine }, presentation, status, {
      // Keep the conversation ID across activity changes within the same execution.
      ...(presentation?.status?.sessionId ? { sessionId: presentation.status.sessionId } : {}),
      running_agent_count: row.runningAgentCount, agent_count_unknown: row.agentCountUnknown,
      context_percent: row.contextPercent ?? status?.context_percent, parent_session_id: row.parentSessionID,
      machine_scope: row.machineScope === true, coordinator_bound: row.coordinatorBound === true,
      assistant: row.assistant ?? presentation?.assistant, backend: row.backend,
      execution_mode: row.executionMode ?? status?.execution_mode, state: row.state,
      source: { freshness: row.freshness === "current" ? "current" : "unverified", observed_at: row.observedAt / 1000 },
    })
  })
  const whole = projection.kind === "ready" && projection.complete && !missingTitles
  return { kind: "projected" as const, rows, whole, at: Math.floor((projection.observedAt ?? now()) / 1000) }
}

export async function retainedSessionRows(client: CloudReadClient, all: CloudSessions, machine: string,
  options: RelayReaderOptions, now: () => number, presentationsForPass: ReadPresentations) {
  const classic = options.classicStatus
  const recovering = (all.scan.recovering ?? []).includes(machine)
  const failed = (all.scan.failures ?? []).some((f) => f.machine === machine)
  const statusMarker = statusEnvelope(client, machine, SESSION_INVENTORY_ID)
  const statusIDs = statusMarker?.payload?.complete === true && statusMarker.payload.inventory?.version === 1 &&
    Array.isArray(statusMarker.payload.inventory.sessions)
    ? statusMarker.payload.inventory.sessions.filter((id): id is string => typeof id === "string" && !!id) : null
  const inventory = client.sessionInventoryByMachine?.get(machine)
  const inventoryKeys = inventoryRowKeys(inventory)
  let expected: Set<string> | null = classic
    ? statusIDs === null ? null : new Set(statusIDs.map((id) => machine + "\u0000" + id))
    : inventoryKeys ? new Set(inventoryKeys) : null
  const hasInventory = classic ? expected !== null : inventory !== undefined
  let newerFleetRows = false
  const newerFleetExecutions = new Map<string, string>()
  if (classic && expected && typeof statusMarker?.payload?.at === "number" &&
    Number.isFinite(statusMarker.payload.at)) {
    const markerAt = Number(statusMarker!.payload!.at) * 1000
    for (const row of options.fleetPresentations?.(machine) ?? []) {
      const projection = row.projection
      if (projection?.freshness !== "current" || projection.observedAt <= markerAt ||
        projection.destination.machineID !== machine ||
        projection.destination.sessionID !== row.destination.sessionID ||
        projection.destination.executionGeneration !== row.destination.executionGeneration) continue
      const key = machine + "\u0000" + row.destination.sessionID
      newerFleetExecutions.set(row.destination.sessionID, row.destination.executionGeneration)
      if (!expected.has(key)) {
        expected.add(key)
        newerFleetRows = true
      }
    }
  }
  const machineRows = all.sessions.filter((row) => {
    if (row.machine !== machine) return false
    if (!classic) return true
    const id = typeof row.session === "string" ? row.session : row.id
    if (typeof id !== "string" || !expected?.has(machine + "\u0000" + id)) return false
    const status = statusEnvelope(client, machine, id)
    return typeof status?.payload?.execution_generation === "string" &&
      row.execution_generation === status.payload.execution_generation
  })
  for (let index = machineRows.length - 1; index >= 0; index--) {
    const row = machineRows[index]
    const id = typeof row.session === "string" ? row.session : row.id
    const newer = typeof id === "string" ? newerFleetExecutions.get(id) : undefined
    if (newer && row.execution_generation !== newer) {
      machineRows.splice(index, 1)
      newerFleetRows = true
    }
  }
  let recoveredFromList = false
  if (classic && options.listPresentations &&
    (!expected || machineRows.length < expected.size)) {
    const pass = String(statusMarker?.payload?.snapshot_generation ?? "") + ":" +
      String((statusMarker?.payload as { presentation_generation?: unknown } | undefined)?.presentation_generation ?? "")
    const presentations = await presentationsForPass(pass, expected?.size ?? null,
      expected ? [...expected].map((key) => ({ sessionID: key.slice(machine.length + 1) })) : null)
    if (!expected && presentations?.length) {
      expected = new Set(presentations.map((row) => machine + "\u0000" + row.destination.sessionID))
    }
    recoveredFromList = !!presentations?.length
    const held = new Set(machineRows.map((row) => machine + "\u0000" + (row.session ?? row.id)))
    for (const presentation of presentations ?? []) {
      const target = presentation.destination
      const key = machine + "\u0000" + target.sessionID
      if (target.machineID !== machine || !expected?.has(key) || held.has(key)) continue
      const status = statusEnvelope(client, machine, target.sessionID)
      const data = status?.payload
      const signedRow = data?.machine_id === machine && data.session_id === target.sessionID &&
        data.execution_generation === target.executionGeneration &&
        data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
        ["current", "unverified", "missing"].includes(String(data.source?.freshness))
      const pinnedRow = presentation.projection?.freshness === "current" &&
        presentation.projection.destination.machineID === machine &&
        presentation.projection.destination.sessionID === target.sessionID &&
        presentation.projection.destination.executionGeneration === target.executionGeneration &&
        presentation.projection.state === presentation.status?.state &&
        (presentation.projection.snapshotGeneration?.startsWith("direct:") &&
          (typeof statusMarker?.payload?.at !== "number" ||
            presentation.projection.observedAt >= statusMarker.payload.at * 1000) ||
          presentation.projection.snapshotGeneration === statusMarker?.payload?.snapshot_generation)
      if (hasInventory && !signedRow && !pinnedRow) continue
      const projection = presentation.projection
      const signed = signedRow ? data : undefined
      machineRows.push(presentedRow(target, presentation, presentation.status, {
        parent_session_id: signed && typeof signed.parent_session_id === "string" ? signed.parent_session_id : projection?.parentSessionID,
        assistant: (signed ? signed.assistant : projection?.assistant) ?? presentation.assistant,
        backend: signed ? signed.backend : projection?.backend,
        state: signed ? signed.state : presentation.status?.state ?? "unknown",
        execution_mode: resolveProjectedExecutionMode(signedRow, data?.execution_mode, projection?.executionMode, presentation.status?.execution_mode),
        ...(signed ? statusActivity(signed) : {}),
        source: signed ? signed.source : { freshness: projection?.freshness === "current" ? "current" : "unverified",
          observed_at: (projection?.observedAt ?? now()) / 1000 },
      }))
      held.add(key)
    }
  }
  const target = classic ? options.fleetTarget?.() : null
  if (target?.machineID === machine && expected?.has(machine + "\u0000" + target.sessionID) &&
    !machineRows.some((row) => (row.session ?? row.id) === target.sessionID &&
      row.execution_generation === target.executionGeneration)) {
    const presentation = options.fleetPresentation?.(target)
    const status = statusEnvelope(client, machine, target.sessionID)
    const data = status?.payload
    if (presentation?.title && data?.machine_id === machine && data.session_id === target.sessionID &&
      data.execution_generation === target.executionGeneration &&
      data.snapshot_generation === statusMarker?.payload?.snapshot_generation &&
      data.source?.freshness === "current") {
      // The fleet has already paid for an authorized display read and a
      // signed ss/ pass. The old Session pane still needs a row to open its
      // transcript; a missing rich s/ replay must not hide that answer.
      machineRows.push(presentedRow(target, presentation, presentation.status, {
        parent_session_id: typeof data.parent_session_id === "string" ? data.parent_session_id : undefined,
        assistant: data.assistant ?? presentation.assistant, backend: data.backend,
        execution_mode: data.execution_mode ?? presentation.status?.execution_mode, state: data.state,
        source: data.source, ...statusActivity(data),
      }))
    }
  }
  // The marker can arrive before another retained channel. Its id set is the
  // receipt: a marker alone is not yet the whole list it describes.
  const heldKeys = new Set(machineRows.map((row) => {
    const id = typeof row.session === "string" ? row.session : typeof row.id === "string" ? row.id : ""
    return machine + "\u0000" + id
  }))
  const hasEveryRow = expected === null ? !classic : [...expected].every((key) => heldKeys.has(key))
  const whole = hasInventory && hasEveryRow && !newerFleetRows && !recovering && !failed
  // A gap can show verified rich rows without claiming an empty list.
  return { kind: "retained" as const, rows: machineRows, whole, at: all.at || Math.floor(now() / 1000),
    settled: whole || failed || (classic === true && (hasInventory || recoveredFromList) && machineRows.length > 0) }
}
