import { useMemo, useState, useSyncExternalStore } from "react"
import type * as W from "@clawdline/contract"
import type { SessionRow } from "@clawdline/contract"
import { choosesMachine, onScheduleFleet, scheduleFleet, type ScheduleFleet } from "../../cloud/schedule-machines.js"
import { machineManager, watchMachineManager } from "../../cloud/machine-manager.js"
import { boardMachineScopeSnapshot, subscribeBoardMachineScope } from "../../cloud/board-machine-switch.js"
import { useBotDirectory } from "../../project-assistants/open-bot.js"
import { workProjectID } from "../../page-route.js"
import { RefusalError } from "@clawdline/core"
import { arrangeWorkItems, workItemPlaces } from "./board-order.js"
import { decisionsForWorkItem, withoutAnsweredWait } from "./board-attention.js"
import { announceWorkItemChanged } from "./item-changed.js"
import { failureWords } from "./shared.js"
import { effectiveItemAttention, sessionsForItem } from "./board-card-facts.js"
import { describeBoardEmptyState, type BoardEmptyState, type BoardMachineCount } from "./board-filter.js"
import type { DesktopBoardVisibility } from "./DesktopBoard.js"
import {
  readDecisions,
  readProjectPlaces,
  readWorkV2Cards,
  readWorkV2Proposals,
  type Decision,
  type ProjectPlace,
  type WorkV2Card,
  type WorkV2Item,
  type WorkV2Proposal,
  type WorkV2Status,
} from "./api.js"

const FLEET_CURSOR_PREFIX = "fleet:"

export function encodeFleetCursor(cursors: Record<string, string>): string | null {
  const entries = Object.entries(cursors).filter(([, value]) => Boolean(value))
  if (!entries.length) return null
  return FLEET_CURSOR_PREFIX + JSON.stringify(Object.fromEntries(entries))
}

export function decodeFleetCursor(cursor: string | null): Record<string, string> {
  if (!cursor || !cursor.startsWith(FLEET_CURSOR_PREFIX)) return {}
  try {
    const parsed = JSON.parse(cursor.slice(FLEET_CURSOR_PREFIX.length)) as unknown
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {}
    const out: Record<string, string> = {}
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === "string" && v) out[k] = v
    }
    return out
  } catch {
    return {}
  }
}

/** Preserve machine origin metadata when replacing a modal card with a daemon mutation reply. */
export function preserveCardOrigin<T extends WorkV2Card>(current: T | null, changed: WorkV2Item): T | null {
  if (!current || current.id !== changed.id) return current
  return {
    ...changed,
    ...(current.machine_id ? { machine_id: current.machine_id } : {}),
    ...(current.machine_name ? { machine_name: current.machine_name } : {}),
  } as unknown as T
}

/** Read and merge Project places across all online machines in the fleet. */
export async function readAllMachinesPlaces(fleet: ScheduleFleet): Promise<ProjectPlace[]> {
  const online = fleet.machines.filter((m) => m.online)
  const targets = online.length ? online : fleet.machines
  const placeResults = await Promise.allSettled(targets.map(async (m) => ({
    places: (await readProjectPlaces(m.id)).places.map((p) => ({ ...p, machine_id: m.id })),
  })))
  const places: ProjectPlace[] = []
  const seen = new Set<string>()
  for (const result of placeResults) {
    if (result.status !== "fulfilled") continue
    for (const place of result.value.places) {
      if (seen.has(place.id)) continue
      seen.add(place.id)
      places.push(place)
    }
  }
  return places
}

export interface AllMachinesBoardResult {
  places: ProjectPlace[]
  selectedProject: string
  rows: WorkV2Card[]
  nextCursor: string | null
  proposalsPromise: Promise<WorkV2Proposal[]>
  decisionsPromise: Promise<Decision[]>
  unfilteredProbe: Promise<{ count: number; atLeast: boolean }> | null
}

/** Read Board items, places, proposals, and decisions across all online machines. */
export async function loadAllMachinesBoard(
  fleet: ScheduleFleet,
  routeProject: string,
  status: WorkV2Status,
  search: string,
): Promise<AllMachinesBoardResult> {
  const online = fleet.machines.filter((m) => m.online)
  const targets = online.length ? online : fleet.machines
  const proposalsPromise = Promise.allSettled(targets.map(async (m) =>
    (await readWorkV2Proposals(m.id)).rows.map((p) => ({ ...p, machine_id: m.id })),
  )).then((results) => results.flatMap((r) => r.status === "fulfilled" ? r.value : []))
  const decisionsPromise = Promise.allSettled(targets.map(async (m) =>
    (await readDecisions(m.id)).rows.map((d) => ({ ...d, machine_id: m.id, machine_name: m.name })),
  )).then((results) => results.flatMap((r) => r.status === "fulfilled" ? r.value : []))

  const places = await readAllMachinesPlaces(fleet)
  const selectedProject = workProjectID(routeProject, places)
  const selectedPlace = selectedProject ? places.find((p) => p.id === selectedProject) : undefined
  const readTargets = selectedPlace?.machine_id ? targets.filter((m) => m.id === selectedPlace.machine_id) : targets
  const itemResults = await Promise.allSettled(readTargets.map(async (m) => {
    const page = await readWorkV2Cards(selectedProject || undefined, status, search, "", m.id)
    return {
      machineID: m.id,
      rows: page.rows.map((row) => ({ ...row, machine_id: m.id, machine_name: m.name })),
      nextCursor: page.next_cursor ?? null,
    }
  }))
  const rows: WorkV2Card[] = []
  const cursors: Record<string, string> = {}
  let firstError: unknown = null
  let anySuccess = false
  for (const result of itemResults) {
    if (result.status === "fulfilled") {
      anySuccess = true
      rows.push(...result.value.rows)
      if (result.value.nextCursor) cursors[result.value.machineID] = result.value.nextCursor
    } else if (!firstError) firstError = result.reason
  }
  if (!anySuccess && firstError) throw firstError
  rows.sort((a, b) => (b.updated_at - a.updated_at) || a.id.localeCompare(b.id))
  const unfilteredProbe = rows.length === 0 && (selectedProject || search || status === "done")
    ? Promise.allSettled(targets.map((m) => readWorkV2Cards(undefined, "open", "", "", m.id)))
      .then((probes) => {
        let count = 0
        let atLeast = false
        for (const r of probes) {
          if (r.status === "fulfilled") {
            count += r.value.rows.length
            if (r.value.next_cursor) atLeast = true
          }
        }
        return { count, atLeast }
      })
    : null
  return { places, selectedProject, rows, nextCursor: encodeFleetCursor(cursors), proposalsPromise, decisionsPromise, unfilteredProbe }
}

/** Continue paginating an All-machines Board using per-machine cursors. */
export async function loadMoreAllMachinesBoard(
  fleet: ScheduleFleet,
  cursor: string,
  project: string,
  status: WorkV2Status,
  search: string,
): Promise<{ rows: WorkV2Card[]; nextCursor: string | null }> {
  const cursors = decodeFleetCursor(cursor)
  const machineEntries = Object.entries(cursors)
  if (!machineEntries.length) return { rows: [], nextCursor: null }
  const byID = new Map(fleet.machines.map((m) => [m.id, m]))
  const results = await Promise.allSettled(machineEntries.map(async ([machineID, machineCursor]) => {
    const machine = byID.get(machineID)
    const page = await readWorkV2Cards(project || undefined, status, search, machineCursor, machineID)
    return {
      machineID,
      rows: page.rows.map((row) => ({ ...row, machine_id: machineID, machine_name: machine?.name ?? machineID })),
      nextCursor: page.next_cursor ?? null,
    }
  }))
  const rows: WorkV2Card[] = []
  const nextCursors: Record<string, string> = {}
  let firstError: unknown = null
  let anySuccess = false
  for (const result of results) {
    if (result.status === "fulfilled") {
      anySuccess = true
      rows.push(...result.value.rows)
      if (result.value.nextCursor) nextCursors[result.value.machineID] = result.value.nextCursor
    } else if (!firstError) firstError = result.reason
  }
  if (!anySuccess && firstError) throw firstError
  rows.sort((a, b) => (b.updated_at - a.updated_at) || a.id.localeCompare(b.id))
  return { rows, nextCursor: encodeFleetCursor(nextCursors) }
}

/** Continue paginating either All-machines or single-machine Board lists. */
export async function loadMoreBoardPage(input: {
  allMachinesMode: boolean
  headerMachineID: string | null
  fleet: ScheduleFleet | null
  cursor: string
  project: string
  status: WorkV2Status
  search: string
}): Promise<{ rows: WorkV2Card[]; nextCursor: string | null; viewKey: string }> {
  const viewKey = `${input.allMachinesMode ? "all" : (input.headerMachineID ?? "local")}\n${input.project}\n${input.status}\n${input.search}`
  if (input.allMachinesMode && input.fleet) {
    const page = await loadMoreAllMachinesBoard(input.fleet, input.cursor, input.project, input.status, input.search)
    return { rows: page.rows, nextCursor: page.nextCursor, viewKey }
  }
  const page = await readWorkV2Cards(input.project || undefined, input.status, input.search, input.cursor)
  return { rows: page.rows, nextCursor: page.next_cursor, viewKey }
}

/** Read Project places for the active single-machine or All-machines Board scope with generation guard. */
export async function refreshScopedBoardPlaces(input: {
  allMachinesMode: boolean
  fleet: ScheduleFleet | null
  loadGeneration: { current: number }
  setPlaces: (places: ProjectPlace[]) => void
  setFailure: (value: string) => void
}): Promise<void> {
  const generation = input.loadGeneration.current
  try {
    const nextPlaces = input.allMachinesMode && input.fleet
      ? await readAllMachinesPlaces(input.fleet)
      : (await readProjectPlaces()).places
    if (generation !== input.loadGeneration.current) return
    input.setPlaces(nextPlaces); input.setFailure("")
  } catch (e) {
    if (generation === input.loadGeneration.current) input.setFailure(failureWords(e))
    throw e
  }
}

/** Probe hidden item counts locally and on other machines when a filtered view is empty. */
export function probeEmptyBoardCounts(input: {
  rowCount: number
  selectedProject: string
  search: string
  status: WorkV2Status
  selectedMachine: { id: string; name: string } | null
  fleet: ScheduleFleet | null
  onUnfiltered: (count: number | null, atLeast?: boolean) => void
  onOtherMachines: (counts: BoardMachineCount[], unknown?: boolean) => void
  isCurrent: () => boolean
}): void {
  if (input.rowCount > 0) {
    input.onUnfiltered(null, false)
    input.onOtherMachines([], false)
    return
  }
  if (input.selectedProject || input.search || input.status === "done") {
    void readWorkV2Cards(undefined, "open", "").then((probe) => {
      if (input.isCurrent()) input.onUnfiltered(probe.rows.length, Boolean(probe.next_cursor))
    }).catch(() => undefined)
  } else {
    input.onUnfiltered(null, false)
  }
  if (input.selectedMachine && input.fleet) {
    const allOthers = input.fleet.machines.filter((m) => m.id !== input.selectedMachine?.id)
    const onlineOthers = allOthers.filter((m) => m.online)
    const hasOfflineOther = onlineOthers.length < allOthers.length
    if (!onlineOthers.length) {
      input.onOtherMachines([], hasOfflineOther)
      return
    }
    input.onOtherMachines([], true)
    void Promise.allSettled(onlineOthers.map(async (m) => {
      const probe = await readWorkV2Cards(undefined, "open", "", "", m.id)
      return { id: m.id, name: m.name, count: probe.rows.length, atLeast: Boolean(probe.next_cursor) }
    })).then((results) => {
      if (!input.isCurrent()) return
      const anyFailed = results.some((r) => r.status === "rejected")
      const counts = results.flatMap((r) => r.status === "fulfilled" && r.value.count > 0 ? [r.value] : [])
      input.onOtherMachines(counts, hasOfflineOther || anyFailed)
    })
  } else {
    input.onOtherMachines([], false)
  }
}

export function computeBoardDisplayState(input: {
  desktop: boolean
  items: WorkV2Card[]
  visibleItems: WorkV2Card[]
  hiddenPlans: number
  desktopVisibility: DesktopBoardVisibility
  showPlans: boolean
  sessions: SessionRow[]
  sessionsComplete: boolean
  allMachinesMode: boolean
  sessionsMachineID: string | null
  nowSeconds: number
  decisions: Decision[]
  selectedMachine: { id: string; name: string } | null
  otherMachineCounts: BoardMachineCount[]
  otherMachinesUnknown: boolean
  project: string
  places: ProjectPlace[]
  search: string
  status: WorkV2Status
  unfilteredCount: number | null
  unfilteredAtLeast: boolean
}): {
  mobileAttention: WorkV2Card[]
  mobileAttentionIDs: Set<string>
  emptyState: BoardEmptyState
} {
  const mobileAttention = input.visibleItems.filter((item) => {
    if (item.closed_at || item.area === "planning") return false
    const scoped = sessionsForItem(item, input.sessions, input.sessionsComplete, input.allMachinesMode, input.sessionsMachineID)
    return effectiveItemAttention(item, scoped.sessions, input.nowSeconds, scoped.sessionsComplete,
      decisionsForWorkItem(input.decisions, item.id).length).needsAttention
  })
  const mobileAttentionIDs = new Set(mobileAttention.map((item) => item.id))
  const activeProject = input.project
    ? (input.places.find((p) => p.id === input.project) ?? { id: input.project, label: input.project })
    : null
  const desktopVisibleCount = input.desktop
    ? input.items.filter((item) => {
      if (item.phase === "cancelled") return false
      if (item.closed_at || item.phase === "done") return input.desktopVisibility.done && item.phase === "done"
      if (item.kind === "plan" || item.area === "planning") return input.desktopVisibility.plans
      return true
    }).length
    : input.visibleItems.length
  const desktopHiddenPlans = input.desktop && !input.desktopVisibility.plans
    ? input.items.filter((item) => !item.closed_at && (item.kind === "plan" || item.area === "planning")).length
    : input.hiddenPlans
  const emptyState = describeBoardEmptyState({
    visibleCount: desktopVisibleCount,
    selectedMachine: input.selectedMachine,
    otherMachineCounts: input.otherMachineCounts,
    otherMachinesUnknown: input.otherMachinesUnknown,
    project: activeProject ? { id: activeProject.id, label: activeProject.label } : null,
    search: input.search,
    status: input.status,
    showPlans: input.desktop ? input.desktopVisibility.plans : input.showPlans,
    hiddenPlans: desktopHiddenPlans,
    unfilteredCount: input.unfilteredCount,
    unfilteredAtLeast: input.unfilteredAtLeast,
  })
  return { mobileAttention, mobileAttentionIDs, emptyState }
}

export function useBoardFleetScope(): {
  fleet: ScheduleFleet | null
  allMachinesMode: boolean
  headerMachineID: string | null
  sessionsMachineID: string | null
  selectedMachine: { id: string; name: string } | null
  bots: readonly W.ProjectAssistantBot[]
  unfilteredCount: number | null
  unfilteredAtLeast: boolean
  setUnfilteredProbe: (count: number | null, atLeast?: boolean) => void
  otherMachineCounts: BoardMachineCount[]
  otherMachinesUnknown: boolean
  setOtherMachinesProbe: (counts: BoardMachineCount[], unknown?: boolean) => void
  clearMachineFilter: () => void
  switchMachineFilter: (machineID: string) => void
  resetEmptyCounts: () => void
} {
  const [unfiltered, setUnfiltered] = useState<{ count: number | null; atLeast: boolean }>({ count: null, atLeast: false })
  const [otherMachines, setOtherMachines] = useState<{ counts: BoardMachineCount[]; unknown: boolean }>({ counts: [], unknown: false })
  const fleet = useSyncExternalStore(onScheduleFleet, scheduleFleet, scheduleFleet)
  const manager = useSyncExternalStore(watchMachineManager, machineManager, machineManager)
  const publishedScope = useSyncExternalStore(subscribeBoardMachineScope, boardMachineScopeSnapshot, boardMachineScopeSnapshot)
  const multiMachine = choosesMachine(fleet)
  const headerMachineID = multiMachine ? (publishedScope.headerMachineID ?? manager?.headerMachine?.() ?? null) : null
  const allMachinesMode = multiMachine && headerMachineID === null
  const sessionsMachineID = headerMachineID ?? publishedScope.readingMachineID
  const selectedMachine = useMemo(() => {
    if (!multiMachine || !headerMachineID) return null
    const match = fleet?.machines.find((m) => m.id === headerMachineID)
    return { id: headerMachineID, name: match?.name ?? headerMachineID }
  }, [multiMachine, headerMachineID, fleet])
  const { bots } = useBotDirectory(headerMachineID)
  return {
    fleet, allMachinesMode, headerMachineID, sessionsMachineID, selectedMachine, bots,
    unfilteredCount: unfiltered.count,
    unfilteredAtLeast: unfiltered.atLeast,
    setUnfilteredProbe: (count, atLeast = false) => setUnfiltered({ count, atLeast }),
    otherMachineCounts: otherMachines.counts,
    otherMachinesUnknown: otherMachines.unknown,
    setOtherMachinesProbe: (counts, unknown = false) => setOtherMachines({ counts, unknown }),
    clearMachineFilter: () => { manager?.selectMachine?.(null) },
    switchMachineFilter: (machineID: string) => { manager?.selectMachine?.(machineID) },
    resetEmptyCounts: () => { setUnfiltered({ count: null, atLeast: false }); setOtherMachines({ counts: [], unknown: false }) },
  }
}

export async function applyAllMachinesBoard(input: {
  fleet: ScheduleFleet
  machineScopeKey: string
  requestedView: string
  routeProject: string
  status: WorkV2Status
  search: string
  isCurrent: () => boolean
  refreshSessions: () => Promise<{ applied: boolean; error?: string }>
  rearrange: { current: boolean }
  arrangement: { current: { view: string; places: Map<string, number> } | null }
  loadedView: { current: string }
  answeredDecisionIDs: { current: Set<string> }
  setProject: (value: string) => void
  setItems: (rows: WorkV2Card[]) => void
  setNextCursor: (cursor: string | null) => void
  setLoaded: (value: boolean) => void
  setLoading: (value: boolean) => void
  setPlaces: (places: ProjectPlace[]) => void
  setFailure: (value: string) => void
  setOtherMachinesProbe: (counts: BoardMachineCount[], unknown?: boolean) => void
  setUnfilteredProbe: (count: number | null, atLeast?: boolean) => void
  setProposals: (rows: WorkV2Proposal[]) => void
  setDecisions: (rows: Decision[]) => void
  setOpenedItem: (fn: (current: WorkV2Card | null) => WorkV2Card | null) => void
}): Promise<void> {
  const sessionRefresh = input.refreshSessions()
  const multi = await loadAllMachinesBoard(input.fleet, input.routeProject, input.status, input.search)
  if (!input.isCurrent()) return
  input.setProject(multi.selectedProject)
  const view = `${input.machineScopeKey}\n${multi.selectedProject}\n${input.status}\n${input.search}`
  const kept = input.rearrange.current || input.arrangement.current?.view !== view ? null : input.arrangement.current.places
  input.rearrange.current = false
  const rows = arrangeWorkItems(multi.rows, kept)
  input.arrangement.current = { view, places: workItemPlaces(rows) }
  input.setItems(rows.map((item) => [...input.answeredDecisionIDs.current].reduce(withoutAnsweredWait, item)))
  input.setNextCursor(multi.nextCursor); input.setLoaded(true); input.setLoading(false)
  input.loadedView.current = input.requestedView
  input.setPlaces(multi.places); input.setFailure(""); input.setOtherMachinesProbe([], false)
  if (multi.unfilteredProbe) {
    void multi.unfilteredProbe.then((probe) => { if (input.isCurrent()) input.setUnfilteredProbe(probe.count, probe.atLeast) })
  } else input.setUnfilteredProbe(null, false)
  void Promise.allSettled([sessionRefresh, multi.proposalsPromise, multi.decisionsPromise]).then(([live, suggestions, questions]) => {
    if (!input.isCurrent()) return
    if (suggestions.status === "fulfilled") input.setProposals(suggestions.value)
    if (questions.status === "fulfilled") input.setDecisions(questions.value.filter((row) => !input.answeredDecisionIDs.current.has(row.id)))
    const sessionFailure = live.status === "fulfilled" && live.value.applied ? live.value.error : undefined
    if (sessionFailure) input.setFailure(sessionFailure)
  })
  input.setOpenedItem((current) => current ? [...input.answeredDecisionIDs.current].reduce(withoutAnsweredWait, current) : null)
}

export async function runBoardMutation(input: {
  key: string
  task: () => Promise<unknown>
  refreshInBackground: boolean
  busy: string
  setBusy: (value: string) => void
  setFailure: (value: string) => void
  setCreatedItem: (fn: (current: WorkV2Item | null) => WorkV2Item | null) => void
  setOpenedItem: (fn: (current: WorkV2Card | null) => WorkV2Card | null) => void
  load: () => Promise<void>
}): Promise<boolean> {
  if (input.busy) return false
  input.setBusy(input.key); input.setFailure("")
  let succeeded = false
  try {
    const answer = await input.task()
    announceWorkItemChanged()
    if (answer && typeof answer === "object" && "item" in answer) {
      const changed = (answer as { item?: WorkV2Item }).item
      if (changed) {
        input.setCreatedItem((current) => preserveCardOrigin(current, changed))
        input.setOpenedItem((current) => preserveCardOrigin(current, changed))
      }
    }
    if (!input.refreshInBackground) await input.load()
    succeeded = true
    return true
  } catch (e) {
    input.setFailure(failureWords(e))
    if (e instanceof RefusalError && e.code === "field_conflict") void input.load()
    return false
  } finally {
    input.setBusy("")
    if (succeeded && input.refreshInBackground) void input.load()
  }
}
