/*
 * Pure state transitions and fleet projection/presentation buffer for CloudGate.
 *
 * Kept free of React, DOM, and legacy/js imports so every transition and buffer
 * invariant can be unit-tested directly under `node --test`.
 */
import type { SessionRow } from "@clawdline/contract"
import type { CloudMachine } from "./copied.js"
import type { Store } from "../reads/hooks.js"
import {
  copilotFleetRows,
  destinationKey,
  fleetMachineOffline,
  type MachineSessionProjection,
  type ProjectedSession,
  type SessionDestination,
  type SessionListPresentation,
} from "./all-machine-sessions.ts"
import { STATUS_FRESH_MS } from "./status-projection.ts"
import {
  accessProblemAfterRead,
  machineListAnswer,
  machineListRefusal,
  readProblemIsTransient,
  retryReason,
  screenAfterConnected,
  type AccessEvent,
  type AccessProblem,
  type MachineListAnswer,
  type MachineListState,
  type RetryReason,
} from "./state.ts"
import {
  withAccountNames,
  withAccountRegistrations,
  type AccountName,
} from "./unpaired-rows.ts"

/** Minimal screen union shared with CloudGate and GateCard. */
export type CloudGateScreen =
  | { at: "install" }
  | { at: "checking" }
  | { at: "sign_in"; url: string }
  | { at: "pairing"; account: string }
  | { at: "device_limit"; tier: string; limit: number | null }
  | { at: "retrying"; reason: RetryReason; seconds: number }
  | { at: "failed"; code: string }
  | { at: "roster_failed" }
  | { at: "revoked"; url: string }
  | { at: "machines" }
  | { at: "console" }
  | { at: "blocked"; origin: string }
  | { at: "misdeclared"; reason: string }

export type FleetPresentationEntry = SessionListPresentation & {
  destination: SessionDestination
  projection?: ProjectedSession
}

export interface HeldFleetProjection {
  reading: MachineSessionProjection
  receivedAt: number
}

export interface CloudGateFleetSnapshot {
  readonly version: number
  readonly titleVersion: number
  readonly wakeMachines: ReadonlySet<string>
}

export interface FleetCopilotMachine {
  id: string
  name: string
  online: boolean
  current: boolean
}

/**
 * Holds verified fleet presentations, machine projections, confirmed titles, and
 * wake-availability flags behind one `Store` so CloudGate does not juggle
 * separate refs and manual redraw revision counters.
 */
export class CloudGateFleetBuffer implements Store<CloudGateFleetSnapshot> {
  readonly presentations = new Map<string, FleetPresentationEntry>()
  readonly presentationReceivedAt = new Map<string, number>()
  readonly projections = new Map<string, HeldFleetProjection>()
  readonly confirmedTitles = new Map<string, string>()

  private wakeMachines: ReadonlySet<string> = new Set()
  private snapshot: CloudGateFleetSnapshot = {
    version: 0,
    titleVersion: 0,
    wakeMachines: this.wakeMachines,
  }
  private readonly listeners = new Set<() => void>()

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  get(): CloudGateFleetSnapshot {
    return this.snapshot
  }

  private bump(titleChanged = false): void {
    this.snapshot = {
      version: this.snapshot.version + 1,
      titleVersion: titleChanged ? this.snapshot.titleVersion + 1 : this.snapshot.titleVersion,
      wakeMachines: this.wakeMachines,
    }
    for (const listener of this.listeners) listener()
  }

  setWakeAvailability(machineID: string, ready: boolean): boolean {
    if (this.wakeMachines.has(machineID) === ready) return false
    const next = new Set(this.wakeMachines)
    if (ready) next.add(machineID)
    else next.delete(machineID)
    this.wakeMachines = next
    this.bump(false)
    return true
  }

  recordProjection(machineID: string, reading: MachineSessionProjection, now = Date.now()): boolean {
    if (this.projections.get(machineID)?.reading === reading) return false
    this.projections.set(machineID, { reading, receivedAt: now })
    this.bump(false)
    return true
  }

  recordPresentations(machineID: string, rows: readonly FleetPresentationEntry[], now = Date.now()): void {
    for (const row of rows) {
      for (const [key, held] of this.presentations) {
        if (
          held.destination.machineID === machineID &&
          held.destination.sessionID === row.destination.sessionID &&
          held.destination.executionGeneration !== row.destination.executionGeneration
        ) {
          this.presentations.delete(key)
          this.presentationReceivedAt.delete(key)
          this.confirmedTitles.delete(key)
        }
      }
      const key = destinationKey(row.destination)
      if (this.confirmedTitles.get(key) === row.title) this.confirmedTitles.delete(key)
      this.presentations.set(key, row)
      this.presentationReceivedAt.set(key, now)
    }
    this.bump(false)
  }

  recordConfirmedTitle(target: SessionDestination | null, sessionID: string, title: unknown): void {
    if (target?.sessionID === sessionID && typeof title === "string") {
      this.confirmedTitles.set(destinationKey(target), title)
    }
    this.bump(true)
  }

  confirmedTitle(target: SessionDestination | null): string | undefined {
    return target ? this.confirmedTitles.get(destinationKey(target)) : undefined
  }

  freshPresentations(machineID: string, now = Date.now()): FleetPresentationEntry[] {
    const out: FleetPresentationEntry[] = []
    for (const [key, row] of this.presentations) {
      if (
        row.destination.machineID === machineID &&
        !!row.projection &&
        now - (this.presentationReceivedAt.get(key) ?? 0) <= STATUS_FRESH_MS
      ) {
        out.push(row)
      }
    }
    return out
  }

  heldPresentation(target: SessionDestination): FleetPresentationEntry | null {
    return this.presentations.get(destinationKey(target)) ?? null
  }

  heldProjection(machineID: string): HeldFleetProjection | undefined {
    return this.projections.get(machineID)
  }

  resolveCachedProjection(
    machineID: string,
    liveProjection: () => MachineSessionProjection,
    now = Date.now(),
  ): MachineSessionProjection | null {
    const held = this.projections.get(machineID)
    if (!held || now - held.receivedAt > STATUS_FRESH_MS) return null
    const live = liveProjection()
    if (live.kind === "ready" && live.observedAt > (held.reading.observedAt ?? 0)) {
      return live
    }
    return held.reading
  }

  buildFleetTargetRow(target: SessionDestination | null): SessionRow | null {
    if (!target) return null
    const key = destinationKey(target)
    const presentation = this.presentations.get(key)
    const status = presentation?.status
    if (
      !presentation ||
      !status ||
      typeof status.work_state !== "string" ||
      typeof status.state !== "string" ||
      presentation.projection?.freshness !== "current" ||
      presentation.projection.state !== status.state
    ) {
      return null
    }
    // The pinned list deliberately omits closeability and terminal internals.
    // Unknown closeability opens content only without authorizing an end action
    // while the rich stream catches up (`session/Waiting.tsx`).
    const closeability: SessionRow["closeability"] = {
      activity_generation: 0,
      attestation_id: null,
      mover: null,
      obligation_generation: 0,
      observed_at: 0,
      provenance: [],
      reasons: [],
      session_generation: 0,
      source: {
        freshness: "unknown",
        max_age_seconds: 0,
        observed_at: 0,
        provenance: "pinned_list",
      },
      state: "unknown",
      version: "",
    }
    return {
      ...status,
      id: target.sessionID,
      session: target.sessionID,
      machine: target.machineID,
      execution_generation: target.executionGeneration,
      label: this.confirmedTitles.get(key) ?? presentation.title,
      cwd: presentation.cwd,
      icon: presentation.icon,
      backend: presentation.projection.backend,
      assistant: presentation.projection.assistant,
      isClaude: presentation.projection.assistant === "claude",
      evidence: "none",
      closeability,
    } as SessionRow
  }

  findFleetTargetIdentity(target: SessionDestination | null): ProjectedSession | null {
    if (!target) return null
    const reading = this.projections.get(target.machineID)?.reading
    if (reading?.kind !== "ready") return null
    const key = destinationKey(target)
    return reading.rows.find((row) => destinationKey(row.destination) === key && row.freshness === "current") ?? null
  }

  dashboardSessions(machineID: string): SessionRow[] {
    const rows: SessionRow[] = []
    for (const row of this.presentations.values()) {
      if (row.destination.machineID === machineID && row.projection?.freshness === "current") {
        rows.push({
          ...row.status,
          id: row.destination.sessionID,
          label: row.title,
          machine_scope: row.projection.machineScope,
          coordinator_bound: row.projection.coordinatorBound,
        } as SessionRow)
      }
    }
    return rows
  }

  buildCopilotFleetAnswer(
    machines: readonly FleetCopilotMachine[],
    liveProjectionOf: (machineID: string, now: number) => MachineSessionProjection,
    now = Date.now(),
  ) {
    const names = new Map(machines.map((m) => [m.id, m.name]))
    const readings = machines
      .filter((m) => m.online)
      .map(({ id }) => {
        const live = liveProjectionOf(id, now)
        const held = this.projections.get(id)
        if (
          held?.reading.kind === "ready" &&
          now - held.reading.observedAt <= STATUS_FRESH_MS &&
          held.reading.observedAt >= (live.observedAt ?? 0)
        ) {
          return held.reading
        }
        return live
      })
    const rows = copilotFleetRows(this.presentations.values(), names, readings)
    const confirmedEmpty =
      readings.length === machines.length &&
      readings.every(
        (reading) =>
          reading.kind === "ready" &&
          reading.complete &&
          !reading.rows.length &&
          now - reading.observedAt <= STATUS_FRESH_MS,
      )
    return rows.length || confirmedEmpty ? rows : { error: "voice_fleet_directory_unavailable" }
  }
}

export const REVOKE_ASSISTANT_ACCESS_CODES: ReadonlySet<string> = new Set([
  "revoked",
  "device_revoked",
  "unauthorized",
  "forbidden",
  "machine_pairing_required",
  "unknown_key",
  "unknown_sender",
  "missing_capability",
  "capability_denied",
])

export function isRevokingAccessCode(code: string): boolean {
  return REVOKE_ASSISTANT_ACCESS_CODES.has(code)
}

export interface CloudGateState {
  readonly screen: CloudGateScreen
  readonly who: { account: string; device: string } | null
  readonly handoverAccount: string | null
  readonly managingMachines: boolean
  readonly machineList: MachineListState
  readonly problem: AccessProblem | null
  readonly chosen: CloudMachine | null
  readonly forgotten: readonly string[]
  readonly names: ReadonlyMap<string, AccountName>
  readonly registered: ReadonlyMap<string, AccountName>
  readonly rosterPending: boolean
  readonly rosterFailed: boolean
  readonly operationsAccess: boolean
  readonly clientEpoch: number
  readonly connectionVersion: number
}

export type CloudGateAction =
  | { type: "set_screen"; screen: CloudGateScreen }
  | { type: "set_operations_access"; allowed: boolean }
  | { type: "connected"; account: string; device: string; hasReader: boolean }
  | { type: "sign_in"; url: string }
  | { type: "pairing_required"; account: string }
  | { type: "device_limit"; tier: string; limit: number | null }
  | { type: "retrying"; error: unknown; afterMs: number; browserOnline: boolean; hasReader: boolean }
  | { type: "terminal_error"; code: string }
  | { type: "revoked"; url: string }
  | { type: "machine_list_loading" }
  | { type: "machine_list_set"; state: MachineListState }
  | { type: "machine_list_answered"; answer: MachineListAnswer }
  | { type: "machine_list_refused"; error: unknown }
  | { type: "roster_loading" }
  | { type: "roster_failed" }
  | { type: "roster_loaded"; names: ReadonlyMap<string, AccountName>; registered: ReadonlyMap<string, AccountName>; revoked: readonly string[] }
  | { type: "machine_renamed"; machineID: string; name: string }
  | { type: "machine_forgotten"; machineID: string; backToList: boolean }
  | { type: "machine_chosen"; machine: CloudMachine }
  | { type: "leave_machine" }
  | { type: "close_picker" }
  | { type: "open_forget_from_console" }
  | { type: "access_event"; event: AccessEvent }
  | { type: "access_problem"; problem: AccessProblem }
  | { type: "bump_connection_version" }

export function initialCloudGateState(
  transport:
    | { kind: "cloud" }
    | { kind: "blocked"; config: { appOrigin: string } }
    | { kind: "misdeclared"; reason: string },
): CloudGateState {
  const screen: CloudGateScreen =
    transport.kind === "misdeclared"
      ? { at: "misdeclared", reason: transport.reason }
      : transport.kind === "blocked"
        ? { at: "blocked", origin: transport.config.appOrigin }
        : { at: "checking" }
  return {
    screen,
    who: null,
    handoverAccount: null,
    managingMachines: false,
    machineList: { phase: "loading" },
    problem: null,
    chosen: null,
    forgotten: [],
    names: new Map(),
    registered: new Map(),
    rosterPending: transport.kind === "cloud",
    rosterFailed: false,
    operationsAccess: false,
    clientEpoch: 0,
    connectionVersion: 0,
  }
}

function reduceConnectionAction(state: CloudGateState, action: CloudGateAction): CloudGateState | null {
  switch (action.type) {
    case "set_screen":
      return { ...state, screen: action.screen }
    case "set_operations_access":
      return state.operationsAccess === action.allowed ? state : { ...state, operationsAccess: action.allowed }
    case "connected":
      return {
        ...state,
        clientEpoch: state.clientEpoch + 1,
        who: { account: action.account, device: action.device },
        handoverAccount: action.account || null,
        screen: screenAfterConnected(state.screen, action.hasReader),
      }
    case "sign_in":
      return { ...state, operationsAccess: false, handoverAccount: null, screen: { at: "sign_in", url: action.url } }
    case "pairing_required":
      return { ...state, screen: { at: "pairing", account: action.account }, handoverAccount: action.account || null }
    case "device_limit":
      return { ...state, screen: { at: "device_limit", tier: action.tier, limit: action.limit } }
    case "retrying":
      if (action.hasReader) return state
      return {
        ...state,
        screen: {
          at: "retrying",
          reason: retryReason(action.error, action.browserOnline),
          seconds: Math.max(1, Math.ceil(action.afterMs / 1000)),
        },
      }
    case "terminal_error":
      return { ...state, screen: { at: "failed", code: action.code } }
    case "revoked":
      return { ...state, operationsAccess: false, handoverAccount: null, screen: { at: "revoked", url: action.url } }
    case "bump_connection_version":
      return { ...state, connectionVersion: state.connectionVersion + 1 }
    default:
      return null
  }
}

export function cloudGateReducer(state: CloudGateState, action: CloudGateAction): CloudGateState {
  const conn = reduceConnectionAction(state, action)
  if (conn) return conn
  switch (action.type) {
    case "machine_list_loading":
      return { ...state, machineList: { phase: "loading" } }
    case "machine_list_set":
      return { ...state, machineList: action.state }
    case "machine_list_answered":
      return { ...state, machineList: machineListAnswer(action.answer) }
    case "machine_list_refused":
      return { ...state, machineList: machineListRefusal(action.error) }
    case "roster_loading":
      return { ...state, rosterPending: true, rosterFailed: false }
    case "roster_failed":
      return { ...state, rosterPending: false, rosterFailed: true, names: new Map(), registered: new Map() }
    case "roster_loaded":
      return {
        ...state,
        rosterPending: false,
        rosterFailed: false,
        names: action.names,
        registered: action.registered,
        forgotten: [...new Set([...state.forgotten, ...action.revoked])],
      }
    case "machine_renamed": {
      const account: AccountName = {
        name: action.name,
        platform: state.registered.get(action.machineID)?.platform ?? "",
      }
      const nextRegistered = new Map(state.registered).set(action.machineID, account)
      const nextNames = new Map(state.names).set(action.machineID, account)
      return {
        ...state,
        registered: nextRegistered,
        names: nextNames,
        rosterPending: false,
        rosterFailed: false,
      }
    }
    case "machine_forgotten": {
      const forgotten = state.forgotten.includes(action.machineID)
        ? state.forgotten
        : [...state.forgotten, action.machineID]
      return {
        ...state,
        forgotten,
        screen: action.backToList ? { at: "machines" } : state.screen,
      }
    }
    case "machine_chosen":
      return { ...state, chosen: action.machine, managingMachines: false, screen: { at: "console" } }
    case "leave_machine":
      return { ...state, managingMachines: true, screen: { at: "machines" } }
    case "close_picker":
      return { ...state, managingMachines: false, screen: { at: "console" } }
    case "open_forget_from_console":
      return { ...state, managingMachines: true, screen: { at: "machines" } }
    case "access_event": {
      const next = accessProblemAfterRead(state.problem, action.event)
      return next === state.problem ? state : { ...state, problem: next }
    }
    case "access_problem":
      return { ...state, problem: action.problem }
    default:
      return state
  }
}

export function deriveShownMachines(
  machineList: MachineListState,
  names: ReadonlyMap<string, AccountName>,
  registered: ReadonlyMap<string, AccountName>,
  forgotten: readonly string[],
  present: (id: string, name: string, platform: string) => { name: string; label: string; kind: string },
  operationAllowedOf: (machineID: string) => boolean | null,
): MachineListState {
  if (machineList.phase === "refused") return machineList
  const relay = machineList.phase === "ready" ? machineList.machines : []
  const visible = withAccountNames(withAccountRegistrations(relay, registered, present), names, present)
    .filter((machine) => !forgotten.includes(machine.id))
    .map((machine) => ({
      ...machine,
      operationAllowed: operationAllowedOf(machine.id),
    }))
  if (visible.length) return { phase: "ready", machines: visible }
  return machineList.phase === "ready" ? { phase: "empty_authoritative" } : machineList
}

export function deriveGateCardScreen(
  screen: CloudGateScreen,
  managingMachines: boolean,
  rosterPending: boolean,
  rosterFailed: boolean,
  machineListPhase: MachineListState["phase"],
  openingAt: string | null,
): CloudGateScreen {
  if (screen.at !== "machines") return screen
  if (!managingMachines && (rosterPending || machineListPhase === "loading" || openingAt === "console")) {
    return { at: "checking" }
  }
  if (rosterFailed) return { at: "roster_failed" }
  return screen
}

export function shouldSuppressTransientReadProblem(
  fleetScope: boolean,
  problem: AccessProblem,
  quickMachines: readonly CloudMachine[],
  projectionOf: (machineID: string) => MachineSessionProjection | undefined,
): boolean {
  if (!fleetScope || !readProblemIsTransient(problem.code)) return false
  return quickMachines.some(
    (machine) =>
      machine.id === problem.machine &&
      fleetMachineOffline(machine.freshness, projectionOf(machine.id)),
  )
}
