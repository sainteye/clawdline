import assert from "node:assert/strict"
import test from "node:test"
import { describeBoardEmptyState } from "./board-filter.ts"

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
