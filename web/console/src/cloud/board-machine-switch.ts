import type { CloudMachine } from "./copied.js"
import { pageFromHash } from "../page-route.ts"

/** True when a hash routes directly to the Board page (`#page=work` or `#page=work&...`). */
export function isBoardHash(hash: string): boolean {
  return pageFromHash(hash, (name): name is "work" => name === "work") === "work"
}

/** Reset single-machine storage and hash when entering "All machines". */
export function prepareAllMachinesScope(accountKey: string, hash: string): void {
  try {
    sessionStorage.removeItem(accountKey)
  } catch {
    /* a tab that cannot forget still shows the fleet until it is reloaded */
  }
  if (!isBoardHash(hash)) {
    history.pushState({ view: "all-machines" }, "", "#all-machines")
  }
}

let currentHandlers: {
  machines: readonly CloudMachine[]
  reading: string | null
  openAll: () => void
  switchTo: (machine: CloudMachine) => void
} = { machines: [], reading: null, openAll: () => undefined, switchTo: () => undefined }

export function publishBoardMachineSwitch(
  machines: readonly CloudMachine[],
  openAll: () => void,
  switchTo: (machine: CloudMachine) => void,
  reading: string | null = null,
): void {
  currentHandlers = { machines, reading, openAll, switchTo }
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

/** Synchronize Cloud single-machine vs All-machines scope when switching console pages. */
export function syncCloudScopeForPage(
  to: string,
  focusCloudSessions: boolean,
  onLeaveCloudSessions?: () => void,
): void {
  if (focusCloudSessions && to !== "sessions" && to !== "work") {
    onLeaveCloudSessions?.()
  } else if (to === "work" && !focusCloudSessions) {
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
