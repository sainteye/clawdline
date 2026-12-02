/** Stable pane names for machine controls embedded in website Settings. */
export const MACHINE_PANES = ["general", "voice", "remote", "orchestrator", "dispatch-policy"] as const
export type SettingsPane = typeof MACHINE_PANES[number]

export function settingsPanes(cloud: boolean, owner: boolean): readonly string[] {
  const common = ["browser", "work", "status", "workflow", "chrome", "computer"]
  if (cloud) return [...common, "remote", "voice"]
  return [...common, ...MACHINE_PANES.filter((pane) => owner || pane !== "dispatch-policy")]
}

/** The Computer tab's position, the same with and without Cloud. */
export const COMPUTER_TAB = 5
/** Where this machine's own panes begin on a local console. */
export const MACHINE_FROM = 6

/** The address that opens Settings at the Computer tab, e.g. from a Session's disabled computer panel. */
export const COMPUTER_SETTINGS_HASH = "#page=settings&focus=computer"

export function asksForComputerSettings(hash: string): boolean {
  const parts = String(hash || "").replace(/^#/, "").split("&")
  return parts.includes("page=settings") && parts.includes("focus=computer")
}

/** A tablist's automatic activation, including wraparound and direct endpoint keys. */
export function nextSettingsTab(index: number, key: string, count: number): number | null {
  if (key === "Home") return 0
  if (key === "End") return count - 1
  if (key === "ArrowLeft") return (index + count - 1) % count
  if (key === "ArrowRight") return (index + 1) % count
  return null
}
