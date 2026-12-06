/*
 * Pure shell navigation, selection reconciliation, and fleet-row derivation
 * extracted from App.tsx so every routing and selection rule can be tested
 * directly under `node --test` without DOM or React.
 */
import type { SessionRow } from "@clawdline/contract"
import { pageFromHash } from "./page-route.ts"
import { sessionFragment } from "./session/address.ts"
import type { SessionDestination } from "./cloud/all-machine-sessions.ts"
import type { SidebarIconName } from "./SidebarIcon.js"

export type Page =
  | "voice-assistant"
  | "usage"
  | "sessions"
  | "devices"
  | "projects"
  | "playbook"
  | "ops"
  | "plan"
  | "settings"
  | "notifications"
  | "work"
  | "archive"
  | "squad"
  | "documents"
  | "peer-access"
  | "transparency"
  | "refusal-stats"
  | "slow-requests"

/** What became of a session the address asked for: see `openAsked`. */
export type Asked = "none" | "waiting" | "opened" | "gone"

export interface ShellPageEntry {
  id: Page
  nav: string
  icon: SidebarIconName
  key?: string
  text?: string
  ready: boolean
}

export const PAGES: ShellPageEntry[] = [
  { id: "sessions", nav: "nav-sessions", icon: "sessions", key: "webSessions", ready: true },
  { id: "projects", nav: "nav-projects", icon: "projects", key: "webProjects", ready: false },
  { id: "usage", nav: "nav-usage", icon: "usage", ready: false },
  { id: "voice-assistant", nav: "nav-voice-assistant", icon: "voice", ready: true },
  { id: "playbook", nav: "nav-playbook", icon: "playbook", ready: false },
  { id: "ops", nav: "nav-ops", icon: "ops", ready: false },
  { id: "plan", nav: "nav-plan", icon: "plan", key: "webPlan", ready: false },
  { id: "devices", nav: "nav-devices", icon: "devices", key: "webDevices", ready: false },
  { id: "notifications", nav: "nav-notifications", icon: "notifications", ready: false },
  { id: "refusal-stats", nav: "nav-refusal-stats", icon: "verify", ready: false },
  { id: "slow-requests", nav: "nav-slow-requests", icon: "clock", ready: false },
  { id: "transparency", nav: "nav-transparency", icon: "access", ready: false },
  { id: "settings", nav: "nav-settings", icon: "settings", key: "webSettings", ready: false },
]

/** Next focused index for list keyboard navigation (`move`). */
export function nextMoveIndex(at: number, count: number, delta: number): number {
  if (count <= 0) return -1
  if (at < 0) return delta > 0 ? 0 : count - 1
  return Math.min(count - 1, Math.max(0, at + delta))
}

/** Browser history action when stepping into a phone detail screen. */
export type DetailHistoryAction = "replace_detail" | "replace_list_then_push" | "push_detail"

export function detailHistoryAction(
  wasDetail: boolean,
  established: boolean,
  arrived: boolean,
): DetailHistoryAction {
  if (wasDetail && established) return "replace_detail"
  if (arrived || wasDetail) return "replace_list_then_push"
  return "push_detail"
}

/** Address hash written when moving to `to` (preserving open session on `sessions`). */
export function pageDestinationHash(to: Page, openId: string | null): string {
  return to === "sessions" && openId ? sessionFragment(openId) : "#page=" + encodeURIComponent(to)
}

/** Initial page on cold boot from pathname + hash. */
export function initialShellPage(pathname: string, hasDocumentPage: boolean): Page {
  if (pathname === "/billing/done") return "plan"
  if (hasDocumentPage) return "documents"
  return "sessions"
}

/** Target page resolved from a URL hash change. */
export function resolveHashRoute(
  hash: string,
  options: {
    documentLink: boolean
    hasFleetList: boolean
    hasDestination: boolean
    knowsHere: (name: string) => name is Page
  },
): Page {
  if (options.documentLink) return "documents"
  if (options.hasFleetList && options.hasDestination) return "sessions"
  return pageFromHash(hash, options.knowsHere)
}

/**
 * First-list desktop courtesy open: prefer the first waiting Session so a
 * pinned machine steward does not hide a conversation needing an answer.
 */
export function pickInitialDesktopSession<T extends { id: string; state?: string }>(ordered: readonly T[]): string | null {
  const top = ordered[0]
  if (!top) return null
  return (ordered.find((row) => row.state === "waiting") ?? top).id
}

export interface SelectionReconciliation {
  clearSelected: boolean
  openAction: "keep" | "clear_only" | "close_detail"
}

/** Reconcile highlight and open detail against the latest session rows. */
export function reconcileShellSelection(params: {
  selected: string | null
  openId: string | null
  rows: readonly { id: string }[]
  hasFleetList: boolean
  hasFleetTarget: boolean
}): SelectionReconciliation {
  const hasSelected = params.selected !== null && params.rows.some((r) => r.id === params.selected)
  const hasOpen = params.openId !== null && params.rows.some((r) => r.id === params.openId)
  let openAction: SelectionReconciliation["openAction"] = "keep"
  if (params.openId !== null && !hasOpen) {
    openAction = params.hasFleetList && params.hasFleetTarget ? "clear_only" : "close_detail"
  }
  return {
    clearSelected: params.selected !== null && !hasSelected,
    openAction,
  }
}

/** Prepend a provisionally started Session until the authoritative list includes it. */
export function deriveAvailableRows(
  receivedRows: SessionRow[],
  pendingRow: SessionRow | null,
): SessionRow[] {
  if (!pendingRow || receivedRows.some((row) => row.id === pendingRow.id)) return receivedRows
  return [pendingRow, ...receivedRows]
}

/** Whether an opened fleet Session is still waiting for its matching rich row. */
export function isFleetDetailPending(params: {
  hasFleetList: boolean
  fleetTarget: SessionDestination | null
  fleetCloseBehindList: boolean
  fleetReaderMachine: string | null
  rows: readonly Pick<SessionRow, "id" | "execution_generation">[]
}): boolean {
  if (!params.hasFleetList || !params.fleetTarget || params.fleetCloseBehindList) return false
  if (params.fleetReaderMachine !== params.fleetTarget.machineID) return true
  return !params.rows.some(
    (row) =>
      row.id === params.fleetTarget!.sessionID &&
      row.execution_generation === params.fleetTarget!.executionGeneration,
  )
}

/** Match the exact row authorized for close confirmation in local or fleet scope. */
export function resolveCloseTarget(params: {
  id: string
  fleetCloseBehindList: boolean
  page: Page
  fleetTarget: SessionDestination | null
  hasFleetList: boolean
  closeScope: string | null
  unfilteredRows: readonly SessionRow[]
  titleOf: (row: SessionRow) => string
}) {
  if (params.fleetCloseBehindList && params.page !== "sessions") return null
  if (params.fleetTarget && (params.fleetTarget.machineID !== params.closeScope || params.fleetTarget.sessionID !== params.id)) {
    return null
  }
  const row = params.unfilteredRows.find(
    (candidate) =>
      candidate.id === params.id &&
      (!params.fleetTarget || candidate.execution_generation === params.fleetTarget.executionGeneration) &&
      (!("machine" in candidate) || (candidate as { machine?: unknown }).machine === params.closeScope),
  )
  return row
    ? {
        machine: params.closeScope,
        row,
        title: params.titleOf(row),
        pinnedFleet: params.hasFleetList && !!params.fleetTarget,
      }
    : null
}
