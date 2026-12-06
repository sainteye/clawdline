import { test } from "node:test"
import assert from "node:assert/strict"
import type { SessionRow } from "@clawdline/contract"
import {
  deriveAvailableRows,
  detailHistoryAction,
  initialShellPage,
  isFleetDetailPending,
  nextMoveIndex,
  pageDestinationHash,
  pickInitialDesktopSession,
  reconcileShellSelection,
  resolveCloseTarget,
  resolveHashRoute,
  type Page,
} from "./shell-navigation.ts"

const knownPages = new Set<Page>(["sessions", "work", "documents", "plan", "devices"])
const knowsHere = (name: string): name is Page => knownPages.has(name as Page)

test("nextMoveIndex handles empty lists, uninitialized highlights, and clamped bounds", () => {
  assert.equal(nextMoveIndex(0, 0, 1), -1)
  assert.equal(nextMoveIndex(-1, 3, 1), 0)
  assert.equal(nextMoveIndex(-1, 3, -1), 2)
  assert.equal(nextMoveIndex(0, 3, -1), 0)
  assert.equal(nextMoveIndex(2, 3, 1), 2)
  assert.equal(nextMoveIndex(1, 3, 1), 2)
})

test("detailHistoryAction preserves the list beneath deep-linked and remounted phone detail views", () => {
  assert.equal(detailHistoryAction(true, true, false), "replace_detail")
  assert.equal(detailHistoryAction(true, false, false), "replace_list_then_push")
  assert.equal(detailHistoryAction(false, false, true), "replace_list_then_push")
  assert.equal(detailHistoryAction(false, false, false), "push_detail")
})

test("page routing helpers compute initial page, target page, and destination hash", () => {
  assert.equal(initialShellPage("/billing/done", false), "plan")
  assert.equal(initialShellPage("/", true), "documents")
  assert.equal(initialShellPage("/", false), "sessions")

  assert.equal(
    resolveHashRoute("#page=work", { documentLink: false, hasFleetList: false, hasDestination: false, knowsHere }),
    "work",
  )
  assert.equal(
    resolveHashRoute("#doc=abc", { documentLink: true, hasFleetList: true, hasDestination: false, knowsHere }),
    "documents",
  )
  assert.equal(
    resolveHashRoute("#fleet=...", { documentLink: false, hasFleetList: true, hasDestination: true, knowsHere }),
    "sessions",
  )

  assert.equal(pageDestinationHash("sessions", "%14"), "#session=%2514")
  assert.equal(pageDestinationHash("sessions", null), "#page=sessions")
  assert.equal(pageDestinationHash("work", "%14"), "#page=work")
})

test("selection reconciliation prefers waiting sessions on desktop and clears disappeared rows", () => {
  assert.equal(pickInitialDesktopSession([]), null)
  assert.equal(
    pickInitialDesktopSession([
      { id: "steward", state: "idle" },
      { id: "needs-answer", state: "waiting" },
    ]),
    "needs-answer",
  )
  assert.equal(
    pickInitialDesktopSession([{ id: "top", state: "working" }]),
    "top",
  )

  assert.deepEqual(
    reconcileShellSelection({
      selected: "gone",
      openId: "gone",
      rows: [{ id: "stay" }],
      hasFleetList: false,
      hasFleetTarget: false,
    }),
    { clearSelected: true, openAction: "close_detail" },
  )
  assert.deepEqual(
    reconcileShellSelection({
      selected: "stay",
      openId: "gone",
      rows: [{ id: "stay" }],
      hasFleetList: true,
      hasFleetTarget: true,
    }),
    { clearSelected: false, openAction: "clear_only" },
  )
})

test("fleet pending, available rows, and close target respect execution generation and machine scope", () => {
  const rowA = { id: "%1", execution_generation: "g1", machine: "m1" } as unknown as SessionRow
  const rowPending = { id: "%2", execution_generation: "g2", machine: "m1" } as unknown as SessionRow

  assert.equal(deriveAvailableRows([rowA], rowA).length, 1)
  assert.equal(deriveAvailableRows([rowA], rowPending)[0]?.id, "%2")

  const target = { machineID: "m1", sessionID: "%1", executionGeneration: "g1" }
  assert.equal(
    isFleetDetailPending({
      hasFleetList: true,
      fleetTarget: target,
      fleetCloseBehindList: false,
      fleetReaderMachine: "m1",
      rows: [rowA],
    }),
    false,
  )
  assert.equal(
    isFleetDetailPending({
      hasFleetList: true,
      fleetTarget: { ...target, executionGeneration: "g2" },
      fleetCloseBehindList: false,
      fleetReaderMachine: "m1",
      rows: [rowA],
    }),
    true,
  )
  assert.equal(
    isFleetDetailPending({
      hasFleetList: false,
      fleetTarget: target,
      fleetCloseBehindList: false,
      fleetReaderMachine: "m2",
      rows: [],
    }),
    false,
  )
  assert.equal(
    isFleetDetailPending({
      hasFleetList: true,
      fleetTarget: target,
      fleetCloseBehindList: true,
      fleetReaderMachine: "m2",
      rows: [],
    }),
    false,
  )
  assert.equal(
    isFleetDetailPending({
      hasFleetList: true,
      fleetTarget: target,
      fleetCloseBehindList: false,
      fleetReaderMachine: "m2",
      rows: [rowA],
    }),
    true,
  )
  assert.equal(
    resolveCloseTarget({
      id: "%1",
      fleetCloseBehindList: true,
      page: "work",
      fleetTarget: target,
      hasFleetList: true,
      closeScope: "m1",
      unfilteredRows: [rowA],
      titleOf: () => "Session 1",
    }),
    null,
  )
  const matched = resolveCloseTarget({
    id: "%1",
    fleetCloseBehindList: false,
    page: "sessions",
    fleetTarget: target,
    hasFleetList: true,
    closeScope: "m1",
    unfilteredRows: [rowA],
    titleOf: () => "Session 1",
  })
  assert.equal(matched?.title, "Session 1")
  assert.equal(matched?.pinnedFleet, true)
})
