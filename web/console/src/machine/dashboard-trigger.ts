export type MachineDashboardPane = "resources" | "api" | "storage"

type Opener = (pane: MachineDashboardPane) => void

let currentOpener: Opener | null = null

/** Registers the active App-level handler that opens MachineDashboard on a chosen tab. */
export function registerMachineDashboardOpener(opener: Opener | null): () => void {
  currentOpener = opener
  return () => {
    if (currentOpener === opener) currentOpener = null
  }
}

/** Opens MachineDashboard directly on the requested tab when mounted. */
export function openMachineDashboard(pane: MachineDashboardPane = "resources"): boolean {
  if (!currentOpener) return false
  currentOpener(pane)
  return true
}
