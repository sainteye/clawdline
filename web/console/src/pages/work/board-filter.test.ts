import assert from "node:assert/strict"
import test from "node:test"
import { describeBoardEmptyState } from "./board-filter.ts"
import { openingFor } from "../../cloud/opening.ts"
import {
  boardMachineScopeSnapshot,
  isBoardHash,
  publishBoardMachineSwitch,
  subscribeBoardMachineScope,
  syncCloudScopeForPage,
} from "../../cloud/board-machine-switch.ts"

test("an empty board with no active filters shows the first-time empty state", () => {
  const result = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: null,
    otherMachineCounts: [],
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 0,
  })
  assert.equal(result.kind, "first_empty")
})

test("a single-machine filter with items on another machine never shows first_empty", () => {
  const result = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: { id: "linux-pilot", name: "linux-pilot" },
    otherMachineCounts: [{ id: "mac-pro", name: "workstation-mac", count: 6 }],
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 0,
  })
  assert.equal(result.kind, "filtered_empty")
  assert.equal(result.canClearMachine, true)
  assert.equal(result.otherTotal, 6)
  assert.deepEqual(result.otherMachines, [{ id: "mac-pro", name: "workstation-mac", count: 6 }])
  assert.deepEqual(result.activeFilters.map((f) => f.kind), ["machine"])
})

test("a Project, search, status, or plan filter reports how many items are hidden and offers clear", () => {
  const byProject = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: null,
    otherMachineCounts: [],
    project: { id: "p-empty", label: "empty-repo" },
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 8,
  })
  assert.equal(byProject.kind, "filtered_empty")
  assert.equal(byProject.hiddenCount, 8)
  assert.equal(byProject.canClearLocalFilters, true)
  assert.deepEqual(byProject.activeFilters.map((f) => f.kind), ["project"])

  const byPlans = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: null,
    otherMachineCounts: [],
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 3,
    unfilteredCount: 3,
  })
  assert.equal(byPlans.kind, "filtered_empty")
  assert.equal(byPlans.hiddenCount, 3)
  assert.equal(byPlans.canShowPlans, true)
  assert.deepEqual(byPlans.activeFilters.map((f) => f.kind), ["plans"])

  const bySearch = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: null,
    otherMachineCounts: [],
    project: null,
    search: "nonexistent",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 5,
  })
  assert.equal(bySearch.kind, "filtered_empty")
  assert.equal(bySearch.hiddenCount, 5)
  assert.equal(bySearch.canClearLocalFilters, true)
})

test("non-empty boards return kind none", () => {
  const result = describeBoardEmptyState({
    visibleCount: 2,
    selectedMachine: { id: "mac-pro", name: "workstation-mac" },
    otherMachineCounts: [],
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 2,
  })
  assert.equal(result.kind, "none")
})

test("a single-machine filter stays filtered_empty even when other machines are unknown or empty", () => {
  const unknown = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: { id: "linux-pilot", name: "linux-pilot" },
    otherMachineCounts: [],
    otherMachinesUnknown: true,
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 0,
  })
  assert.equal(unknown.kind, "filtered_empty")
  assert.equal(unknown.canClearMachine, true)
  assert.equal(unknown.otherMachinesUnknown, true)

  const confirmedZero = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: { id: "linux-pilot", name: "linux-pilot" },
    otherMachineCounts: [],
    otherMachinesUnknown: false,
    project: null,
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 0,
  })
  assert.equal(confirmedZero.kind, "filtered_empty")
  assert.equal(confirmedZero.otherMachinesUnknown, false)
})

test("paginated probes preserve lower-bound atLeast markers", () => {
  const result = describeBoardEmptyState({
    visibleCount: 0,
    selectedMachine: { id: "linux-pilot", name: "linux-pilot" },
    otherMachineCounts: [{ id: "mac-pro", name: "workstation-mac", count: 25, atLeast: true }],
    project: { id: "p1", label: "empty-repo" },
    search: "",
    status: "open",
    showPlans: false,
    hiddenPlans: 0,
    unfilteredCount: 25,
    unfilteredAtLeast: true,
  })
  assert.equal(result.kind, "filtered_empty")
  assert.equal(result.otherTotal, 25)
  assert.equal(result.otherTotalAtLeast, true)
  assert.equal(result.hiddenCount, 25)
  assert.equal(result.hiddenAtLeast, true)
})

test("opening #page=work on a multi-machine account enters All machines even when a single machine was remembered", () => {
  assert.equal(isBoardHash("#page=work"), true)
  assert.equal(isBoardHash("#page=work&project=p1"), true)
  assert.equal(isBoardHash("#page=sessions"), false)

  const opening = openingFor({
    machines: [
      { id: "linux-pilot", selectable: true, pairing: "paired" },
      { id: "mac-pro", selectable: true, pairing: "paired" },
    ],
    everyMachineAddressed: isBoardHash("#page=work"),
    remembered: "linux-pilot",
  })
  assert.equal(opening.at, "console")
  assert.equal(opening.fleet, true)
})

test("selecting a single machine on Board is not undone by mount route sync and notifies Board scope subscribers", async () => {
  let enteredAll = 0
  let notified = 0
  const unsub = subscribeBoardMachineScope(() => { notified++ })
  try {
    const machines = [
      { id: "linux-pilot", selectable: true },
      { id: "mac-pro", selectable: true },
    ] as never[]
    publishBoardMachineSwitch(machines, () => { enteredAll++ }, () => undefined, "linux-pilot", "linux-pilot")
    // Mount-time route sync (`hashOption === false`) must keep the selected single machine.
    syncCloudScopeForPage("work", false, false)
    assert.equal(enteredAll, 0)
    // Explicit sidebar navigation to Board (`hashOption === undefined`) enters All machines.
    syncCloudScopeForPage("work", false, undefined)
    assert.equal(enteredAll, 1)
    await Promise.resolve()
    assert.equal(notified > 0, true)
    assert.deepEqual(boardMachineScopeSnapshot(), { headerMachineID: "linux-pilot", readingMachineID: "linux-pilot" })
  } finally {
    unsub()
  }
})
