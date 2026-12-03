/**
 * The Settings page's areas, named rather than numbered so an address, a test
 * or another page can land on one without knowing where it sits in the list.
 *
 * Areas are grouped by what a change reaches: this browser alone, this
 * machine's Sessions, the tools an agent drives, and connection and upkeep.
 */
export const SETTINGS_SECTIONS = [
  "appearance",
  "session",
  "permissions",
  "dispatch",
  "board",
  "chrome",
  "computer",
  "voice",
  "remote",
  "updates",
  "advanced",
] as const
export type SettingsSection = typeof SETTINGS_SECTIONS[number]

export type SettingsGroup = "browser" | "machine" | "tools" | "upkeep"

export const SETTINGS_GROUPS: readonly { group: SettingsGroup; sections: readonly SettingsSection[] }[] = [
  { group: "browser", sections: ["appearance"] },
  { group: "machine", sections: ["session", "permissions", "dispatch", "board"] },
  { group: "tools", sections: ["chrome", "computer", "voice"] },
  { group: "upkeep", sections: ["remote", "updates", "advanced"] },
]

/** Whether a change in this area stays in this browser or reaches the machine. */
export function sectionScope(section: SettingsSection): "browser" | "machine" {
  return section === "appearance" ? "browser" : "machine"
}

/** Stable pane names for machine controls embedded in website Settings. */
export const MACHINE_PANES = ["general", "voice", "remote", "orchestrator", "dispatch-policy"] as const
export type SettingsPane = typeof MACHINE_PANES[number]

/** The address that opens Settings at the Computer area, e.g. from a Session's disabled computer panel. */
export const COMPUTER_SETTINGS_HASH = "#page=settings&focus=computer"

function hashParts(hash: string): string[] {
  return String(hash || "").replace(/^#/, "").split("&")
}

export function asksForComputerSettings(hash: string): boolean {
  const parts = hashParts(hash)
  return parts.includes("page=settings") && parts.includes("focus=computer")
}

/**
 * The area a Settings address names: `section=<name>`, or the older
 * `focus=update` and `focus=computer` addresses other pages still send.
 * Null when the address names none or is not a Settings address.
 */
export function addressedSection(hash: string, asksForUpdate: (hash: string) => boolean): SettingsSection | null {
  const parts = hashParts(hash)
  if (!parts.includes("page=settings")) return null
  const named = parts.find((part) => part.startsWith("section="))?.slice("section=".length)
  const known = SETTINGS_SECTIONS.find((section) => section === named)
  if (known) return known
  if (asksForUpdate(hash)) return "updates"
  if (asksForComputerSettings(hash)) return "computer"
  return null
}
