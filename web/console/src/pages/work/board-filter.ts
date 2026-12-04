import type { WorkV2Status } from "./api.js"

export interface BoardMachineCount {
  id: string
  name: string
  count: number
}

export type ActiveBoardFilter =
  | { kind: "machine"; label: string }
  | { kind: "project"; label: string }
  | { kind: "search"; label: string }
  | { kind: "status"; label: WorkV2Status }
  | { kind: "plans"; count: number }

export interface BoardEmptyInput {
  visibleCount: number
  selectedMachine: { id: string; name: string } | null
  otherMachineCounts: readonly BoardMachineCount[]
  project: { id: string; label: string } | null
  search: string
  status: WorkV2Status
  showPlans: boolean
  hiddenPlans: number
  unfilteredCount: number | null
}

export type BoardEmptyState =
  | { kind: "none" }
  | { kind: "first_empty" }
  | {
      kind: "filtered_empty"
      activeFilters: ActiveBoardFilter[]
      hiddenCount: number
      otherTotal: number
      otherMachines: BoardMachineCount[]
      selectedMachine: { id: string; name: string } | null
      canClearMachine: boolean
      canClearLocalFilters: boolean
      canShowPlans: boolean
    }

/**
 * Distinguish a genuinely empty Board from one whose items are hidden by an
 * active machine, Project, search, status, or Plan-visibility filter.
 */
export function describeBoardEmptyState(input: BoardEmptyInput): BoardEmptyState {
  if (input.visibleCount > 0) return { kind: "none" }

  const activeFilters: ActiveBoardFilter[] = []
  if (input.selectedMachine) {
    activeFilters.push({ kind: "machine", label: input.selectedMachine.name })
  }
  if (input.project) {
    activeFilters.push({ kind: "project", label: input.project.label })
  }
  if (input.search) {
    activeFilters.push({ kind: "search", label: input.search })
  }
  if (input.status === "done") {
    activeFilters.push({ kind: "status", label: "done" })
  }
  if (!input.showPlans && input.hiddenPlans > 0) {
    activeFilters.push({ kind: "plans", count: input.hiddenPlans })
  }

  const otherMachines = input.otherMachineCounts.filter((row) => row.count > 0)
  const otherTotal = otherMachines.reduce((sum, row) => sum + row.count, 0)
  const canClearLocalFilters = Boolean(input.project || input.search || input.status === "done")
  const canShowPlans = !input.showPlans && input.hiddenPlans > 0
  const canClearMachine = Boolean(input.selectedMachine)

  // Only show the first-time empty prompt when nothing is filtering the view
  // (or a single-machine filter has zero items anywhere across the fleet and no
  // local filters are active).
  const hasFilteringEffect = canClearLocalFilters || canShowPlans || (canClearMachine && otherTotal > 0)
  if (!hasFilteringEffect) {
    return { kind: "first_empty" }
  }

  const hiddenCount = Math.max(
    canShowPlans ? input.hiddenPlans : 0,
    canClearLocalFilters ? (input.unfilteredCount ?? 0) : 0,
  )

  return {
    kind: "filtered_empty",
    activeFilters,
    hiddenCount,
    otherTotal,
    otherMachines,
    selectedMachine: input.selectedMachine,
    canClearMachine,
    canClearLocalFilters,
    canShowPlans,
  }
}
