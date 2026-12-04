import type { CloudMachine } from "./copied.js"

/** Reset single-machine storage and hash when entering "All machines". */
export function prepareAllMachinesScope(accountKey: string, hash: string): void {
  try {
    sessionStorage.removeItem(accountKey)
  } catch {
    /* a tab that cannot forget still shows the fleet until it is reloaded */
  }
  if (!hash.startsWith("#page=work")) {
    history.pushState({ view: "all-machines" }, "", "#all-machines")
  }
}

let currentHandlers: {
  machines: readonly CloudMachine[]
  openAll: () => void
  switchTo: (machine: CloudMachine) => void
} = { machines: [], openAll: () => undefined, switchTo: () => undefined }

export function publishBoardMachineSwitch(
  machines: readonly CloudMachine[],
  openAll: () => void,
  switchTo: (machine: CloudMachine) => void,
): void {
  currentHandlers = { machines, openAll, switchTo }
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
