import type { CloudMachine } from "./copied.js"
import { pageFromHash } from "../page-route.ts"
import { clearAllLazyIntents } from "../pages/lazy-intents.ts"

/** True when a hash routes directly to the Board page (`#page=work` or `#page=work&...`). */
export function isBoardHash(hash: string): boolean {
  return pageFromHash(hash, (name): name is "work" => name === "work") === "work"
}

/** Drop the tab's chosen machine and clear any unclaimed cross-page intents. */
export function leaveMachineScope(accountKey: string): void {
  clearAllLazyIntents()
  try {
    sessionStorage.removeItem(accountKey)
  } catch {
    /* nothing remembered */
  }
}

/** Stable console scope key for isolating lazy page intents across accounts, machines, and fleet mode. */
export function consoleScopeKey(account: string, fleetScope: boolean, reading: string | null, chosenID: string): string {
  return `${account}:${fleetScope ? "fleet" : reading ?? chosenID}`
}

/** Reset single-machine storage and hash when entering "All machines". */
export function prepareAllMachinesScope(accountKey: string, hash: string): void {
  clearAllLazyIntents()
  try {
    sessionStorage.removeItem(accountKey)
  } catch {
    /* a tab that cannot forget still shows the fleet until it is reloaded */
  }
  if (!isBoardHash(hash)) {
    history.pushState({ view: "all-machines" }, "", "#all-machines")
  }
}

export interface BoardMachineScopeSnapshot {
  headerMachineID: string | null
  readingMachineID: string | null
}

let currentHandlers: {
  machines: readonly CloudMachine[]
  reading: string | null
  openAll: () => void
  switchTo: (machine: CloudMachine) => void
} = { machines: [], reading: null, openAll: () => undefined, switchTo: () => undefined }

let scopeSnapshot: BoardMachineScopeSnapshot = { headerMachineID: null, readingMachineID: null }
const scopeListeners = new Set<() => void>()
let notifyQueued = false

function notifyScopeListeners(): void {
  if (notifyQueued || scopeListeners.size === 0) return
  notifyQueued = true
  queueMicrotask(() => {
    notifyQueued = false
    for (const listener of scopeListeners) listener()
  })
}

export function subscribeBoardMachineScope(listener: () => void): () => void {
  scopeListeners.add(listener)
  return () => { scopeListeners.delete(listener) }
}

export function boardMachineScopeSnapshot(): BoardMachineScopeSnapshot {
  return scopeSnapshot
}

export function publishBoardMachineSwitch(
  machines: readonly CloudMachine[],
  openAll: () => void,
  switchTo: (machine: CloudMachine) => void,
  reading: string | null = null,
  headerMachineID: string | null = null,
): void {
  currentHandlers = { machines, reading, openAll, switchTo }
  if (scopeSnapshot.headerMachineID !== headerMachineID || scopeSnapshot.readingMachineID !== reading) {
    scopeSnapshot = { headerMachineID, readingMachineID: reading }
    notifyScopeListeners()
  }
}

/** The single machine ID that the shared Cloud Session reader currently reads underneath fleet mode. */
export function focusedConsoleMachine(): string | null {
  return currentHandlers.reading
}

/** Switch a multi-machine account to "All machines" when navigating into the Board page. */
export function enterBoardFleetMode(): void {
  const readable = currentHandlers.machines.filter((machine) => machine.selectable)
  if (readable.length >= 2) {
    currentHandlers.openAll()
  }
}

/**
 * Synchronize Cloud single-machine vs All-machines scope when switching console pages.
 * Only explicit in-app navigation (`hashOption !== false`) enters All-machines on Board;
 * mount-time route sync (`hashOption === false`, e.g. after switching machines) keeps
 * the machine the person just picked.
 */
export function syncCloudScopeForPage(
  to: string,
  focusCloudSessions: boolean,
  hashOption: boolean | undefined,
  onLeaveCloudSessions?: () => void,
): void {
  if (focusCloudSessions && to !== "sessions" && to !== "work") {
    onLeaveCloudSessions?.()
  } else if (to === "work" && !focusCloudSessions && hashOption !== false) {
    enterBoardFleetMode()
  }
}

/** Dispatch a machine selection from a page (such as the Board's filter chip). */
export function selectConsoleMachine(machineID: string | null): void {
  if (machineID === null) {
    currentHandlers.openAll()
    return
  }
  const target = currentHandlers.machines.find((candidate) => candidate.id === machineID)
  if (target) currentHandlers.switchTo(target)
}
