import { catalogFormat, catalogWord } from "../../catalog.js"
import { WorkIcon } from "./WorkIcon.js"
import type { ActiveBoardFilter, BoardEmptyState } from "./board-filter.js"

function countText(count: number, atLeast?: boolean): string {
  return atLeast ? `${count}+` : String(count)
}

/**
 * Visible active machine filter pill shown inside the Board on both phone
 * (390px) and desktop (1280px) whenever a multi-machine account is filtered
 * to one machine.
 */
export function ActiveMachineChip({ machineName, onClear }: {
  machineName: string
  onClear: () => void
}) {
  return <div className="work-active-filters" role="region" aria-label={catalogFormat("work", "activeMachineChip", [machineName])}>
    <span className="work-machine-chip">
      <span>{catalogFormat("work", "activeMachineChip", [machineName])}</span>
      <button
        type="button"
        className="work-machine-chip-clear"
        aria-label={catalogFormat("work", "activeMachineClearLabel", [machineName])}
        title={catalogWord("work", "activeMachineClear")}
        onClick={onClear}
      >
        <WorkIcon name="close" />
      </button>
    </span>
  </div>
}

function filterChipText(filter: ActiveBoardFilter): string {
  switch (filter.kind) {
    case "machine": return catalogFormat("work", "activeMachineChip", [filter.label])
    case "project": return catalogFormat("work", "filterChipProject", [filter.label])
    case "search": return catalogFormat("work", "filterChipSearch", [filter.label])
    case "status": return catalogWord("work", "filterChipStatusDone")
    case "plans": return catalogFormat("work", "filterChipPlansHidden", [filter.count])
  }
}

/**
 * Filter-aware empty state for both phone and desktop Boards: names active
 * filters, tells the person how many items are hidden (locally or on other
 * machines), and offers one-tap recovery buttons.
 */
export function BoardFilteredEmpty({ state, onClearMachine, onSwitchMachine, onClearFilters, onShowPlans }: {
  state: Extract<BoardEmptyState, { kind: "filtered_empty" }>
  onClearMachine: () => void
  onSwitchMachine: (machineID: string) => void
  onClearFilters: () => void
  onShowPlans: () => void
}) {
  const otherText = countText(state.otherTotal, state.otherTotalAtLeast)
  const hiddenText = countText(state.hiddenCount, state.hiddenAtLeast)
  let summary: string
  if (state.selectedMachine && state.otherTotal > 0 && state.hiddenCount > 0) {
    summary = catalogFormat("work", "filterEmptyMachineAndLocal", [
      state.selectedMachine.name, otherText, hiddenText,
    ])
  } else if (state.selectedMachine && state.otherTotal > 0) {
    summary = catalogFormat("work", "filterEmptyMachine", [state.selectedMachine.name, otherText])
  } else if (state.hiddenCount > 0) {
    summary = catalogFormat("work", "filterEmptyHidden", [hiddenText])
  } else if (state.selectedMachine && state.otherMachinesUnknown) {
    summary = catalogFormat("work", "filterEmptyMachineUnknown", [state.selectedMachine.name])
  } else if (state.selectedMachine) {
    summary = catalogFormat("work", "filterEmptyMachineZero", [state.selectedMachine.name])
  } else {
    summary = catalogWord("work", "filterEmptyNone")
  }

  return <div className="work-filter-empty-card" role="status">
    <h2 className="work-filter-empty-title">{catalogWord("work", "filterEmptyTitle")}</h2>
    <p className="work-filter-empty-summary">{summary}</p>
    {state.activeFilters.length > 0 && <div className="work-filter-empty-chips">
      {state.activeFilters.map((filter, index) => (
        <span key={`${filter.kind}-${index}`} className="work-filter-empty-chip">{filterChipText(filter)}</span>
      ))}
    </div>}
    <div className="work-filter-empty-actions">
      {state.canClearMachine && (
        <button className="chip on" type="button" onClick={onClearMachine}>
          {catalogWord("work", "activeMachineClear")}
        </button>
      )}
      {state.otherMachines.slice(0, 3).map((machine) => (
        <button key={machine.id} className="chip" type="button" onClick={() => onSwitchMachine(machine.id)}>
          {catalogFormat("work", "filterSwitchMachine", [machine.name, countText(machine.count, machine.atLeast)])}
        </button>
      ))}
      {(state.canClearLocalFilters || state.canShowPlans) && (
        <button className="chip on" type="button" onClick={() => {
          if (state.canClearLocalFilters) onClearFilters()
          if (state.canShowPlans) onShowPlans()
        }}>
          {catalogWord("work", "filterClearAll")}
        </button>
      )}
    </div>
  </div>
}
