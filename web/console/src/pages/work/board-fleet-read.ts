import { useMemo, useState, useSyncExternalStore } from "react"
import type * as W from "@clawdline/contract"
import type { SessionRow } from "@clawdline/contract"
import { choosesMachine, onScheduleFleet, scheduleFleet, type ScheduleFleet } from "../../cloud/schedule-machines.js"
import { machineManager, watchMachineManager } from "../../cloud/machine-manager.js"
import { useBotDirectory } from "../../project-assistants/open-bot.js"
import { workProjectID } from "../../page-route.js"
import { RefusalError } from "@clawdline/core"
import { arrangeWorkItems, workItemPlaces } from "./board-order.js"
import { decisionsForWorkItem, withoutAnsweredWait } from "./board-attention.js"
import { announceWorkItemChanged } from "./item-changed.js"
import { failureWords } from "./shared.js"
import { effectiveItemAttention } from "./board-card-facts.js"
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

export interface AllMachinesBoardResult {
  places: ProjectPlace[]
  selectedProject: string
  rows: WorkV2Card[]
  proposalsPromise: Promise<WorkV2Proposal[]>
  decisionsPromise: Promise<Decision[]>
  unfilteredProbe: Promise<number> | null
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
  const decisionsPromise = Promise.allSettled(targets.map(async (m) => (await readDecisions(m.id)).rows))
    .then((results) => results.flatMap((r) => r.status === "fulfilled" ? r.value : []))

  const placeResults = await Promise.allSettled(targets.map(async (m) => ({
    machine: m,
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
  const selectedProject = workProjectID(routeProject, places)
  const selectedPlace = selectedProject ? places.find((p) => p.id === selectedProject) : undefined
  const readTargets = selectedPlace?.machine_id ? targets.filter((m) => m.id === selectedPlace.machine_id) : targets
  const itemResults = await Promise.allSettled(readTargets.map(async (m) => {
    const page = await readWorkV2Cards(selectedProject || undefined, status, search, "", m.id)
    return page.rows.map((row) => ({ ...row, machine_id: m.id, machine_name: m.name }))
  }))
  const rows: WorkV2Card[] = []
  let firstError: unknown = null
  let anySuccess = false
  for (const result of itemResults) {
    if (result.status === "fulfilled") { anySuccess = true; rows.push(...result.value) }
    else if (!firstError) firstError = result.reason
  }
  if (!anySuccess && firstError) throw firstError
  rows.sort((a, b) => (b.updated_at - a.updated_at) || a.id.localeCompare(b.id))
  const unfilteredProbe = rows.length === 0 && (selectedProject || search || status === "done")
    ? Promise.allSettled(targets.map((m) => readWorkV2Cards(undefined, "open", "", "", m.id)))
      .then((probes) => probes.reduce((sum, r) => sum + (r.status === "fulfilled" ? r.value.rows.length : 0), 0))
    : null
  return { places, selectedProject, rows, proposalsPromise, decisionsPromise, unfilteredProbe }
}

/** Probe hidden item counts locally and on other online machines when a filtered view is empty. */
export function probeEmptyBoardCounts(input: {
  rowCount: number
  selectedProject: string
  search: string
  status: WorkV2Status
  selectedMachine: { id: string; name: string } | null
  fleet: ScheduleFleet | null
  onUnfiltered: (count: number | null) => void
  onOtherMachines: (counts: BoardMachineCount[]) => void
  isCurrent: () => boolean
}): void {
  if (input.rowCount > 0) {
    input.onUnfiltered(null)
    input.onOtherMachines([])
    return
  }
  if (input.selectedProject || input.search || input.status === "done") {
    void readWorkV2Cards(undefined, "open", "").then((probe) => {
      if (input.isCurrent()) input.onUnfiltered(probe.rows.length)
    }).catch(() => undefined)
  } else {
    input.onUnfiltered(null)
  }
  if (input.selectedMachine && input.fleet) {
    const others = input.fleet.machines.filter((m) => m.id !== input.selectedMachine?.id && m.online)
    if (!others.length) { input.onOtherMachines([]); return }
    void Promise.allSettled(others.map(async (m) => {
      const probe = await readWorkV2Cards(undefined, "open", "", "", m.id)
      return { id: m.id, name: m.name, count: probe.rows.length }
    })).then((results) => {
      if (!input.isCurrent()) return
      input.onOtherMachines(results.flatMap((r) => r.status === "fulfilled" && r.value.count > 0 ? [r.value] : []))
    })
  } else {
    input.onOtherMachines([])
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
  nowSeconds: number
  decisions: Decision[]
  selectedMachine: { id: string; name: string } | null
  otherMachineCounts: BoardMachineCount[]
  project: string
  places: ProjectPlace[]
  search: string
  status: WorkV2Status
  unfilteredCount: number | null
}): {
  mobileAttention: WorkV2Card[]
  mobileAttentionIDs: Set<string>
  emptyState: BoardEmptyState
} {
  const mobileAttention = input.visibleItems.filter((item) => !item.closed_at && item.area !== "planning" &&
    effectiveItemAttention(item, input.sessions, input.nowSeconds, input.sessionsComplete,
      decisionsForWorkItem(input.decisions, item.id).length).needsAttention)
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
    project: activeProject ? { id: activeProject.id, label: activeProject.label } : null,
    search: input.search,
    status: input.status,
    showPlans: input.desktop ? input.desktopVisibility.plans : input.showPlans,
    hiddenPlans: desktopHiddenPlans,
    unfilteredCount: input.unfilteredCount,
  })
  return { mobileAttention, mobileAttentionIDs, emptyState }
}

export function useBoardFleetScope(): {
  fleet: ScheduleFleet | null
  allMachinesMode: boolean
  headerMachineID: string | null
  selectedMachine: { id: string; name: string } | null
  bots: readonly W.ProjectAssistantBot[]
  unfilteredCount: number | null
  setUnfilteredCount: (value: number | null) => void
  otherMachineCounts: BoardMachineCount[]
  setOtherMachineCounts: (value: BoardMachineCount[]) => void
  clearMachineFilter: () => void
  switchMachineFilter: (machineID: string) => void
  resetEmptyCounts: () => void
} {
  const [unfilteredCount, setUnfilteredCount] = useState<number | null>(null)
  const [otherMachineCounts, setOtherMachineCounts] = useState<BoardMachineCount[]>([])
  const fleet = useSyncExternalStore(onScheduleFleet, scheduleFleet, scheduleFleet)
  const manager = useSyncExternalStore(watchMachineManager, machineManager, machineManager)
  const multiMachine = choosesMachine(fleet)
  const headerMachineID = multiMachine ? (manager?.headerMachine?.() ?? null) : null
  const allMachinesMode = multiMachine && headerMachineID === null
  const selectedMachine = useMemo(() => {
    if (!multiMachine || !headerMachineID) return null
    const match = fleet?.machines.find((m) => m.id === headerMachineID)
    return { id: headerMachineID, name: match?.name ?? headerMachineID }
  }, [multiMachine, headerMachineID, fleet])
  const { bots } = useBotDirectory(headerMachineID)
  return {
    fleet, allMachinesMode, headerMachineID, selectedMachine, bots,
    unfilteredCount, setUnfilteredCount, otherMachineCounts, setOtherMachineCounts,
    clearMachineFilter: () => { manager?.selectMachine?.(null) },
    switchMachineFilter: (machineID: string) => { manager?.selectMachine?.(machineID) },
    resetEmptyCounts: () => { setUnfilteredCount(null); setOtherMachineCounts([]) },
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
  setOtherMachineCounts: (counts: BoardMachineCount[]) => void
  setUnfilteredCount: (count: number | null) => void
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
  input.setNextCursor(null); input.setLoaded(true); input.setLoading(false)
  input.loadedView.current = input.requestedView
  input.setPlaces(multi.places); input.setFailure(""); input.setOtherMachineCounts([])
  if (multi.unfilteredProbe) {
    void multi.unfilteredProbe.then((total) => { if (input.isCurrent()) input.setUnfilteredCount(total) })
  } else input.setUnfilteredCount(null)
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
        input.setCreatedItem((current) => current?.id === changed.id ? changed : current)
        input.setOpenedItem((current) => current?.id === changed.id ? changed : current)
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
