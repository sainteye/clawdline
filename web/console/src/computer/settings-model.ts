import type { ComputerSettingsUpdate, ComputerStatus } from "./api.ts"
import type { ComputerWord } from "./words.ts"

/** The time-limit choices, as the save each one sends. */
export const GRANT_CHOICES: { key: ComputerWord; update: ComputerSettingsUpdate }[] = [
  { key: "grantNone", update: { clear_grant: true } },
  { key: "grant15", update: { grant_duration_minutes: 15 } },
  { key: "grant60", update: { grant_duration_minutes: 60 } },
  { key: "grant240", update: { grant_duration_minutes: 240 } },
]

/** The list with `entry` added once, trimmed; the same list when it adds nothing. */
export function withApp(apps: string[], entry: string): string[] {
  const app = entry.trim()
  return !app || apps.includes(app) ? apps : [...apps, app]
}

export function withoutApp(apps: string[], entry: string): string[] {
  return apps.filter((app) => app !== entry)
}

/** A Bot's app list as typed: one per line or comma separated, trimmed and unique. */
export function parseAppList(text: string): string[] {
  return text.split(/[\n,]/u).map((s) => s.trim()).filter((s, i, all) => s && all.indexOf(s) === i)
}

export type GrantState = { kind: "none" } | { kind: "until"; at: Date } | { kind: "expired" }

export function grantState(expiresAt: string | undefined, now = Date.now()): GrantState {
  if (!expiresAt) return { kind: "none" }
  const at = new Date(expiresAt)
  if (Number.isNaN(at.getTime())) return { kind: "none" }
  return at.getTime() <= now ? { kind: "expired" } : { kind: "until", at }
}

/** The driver row's word: quarantine wins over what the driver says of itself. */
export function driverWord(status: Pick<ComputerStatus, "driver" | "quarantined"> | null): ComputerWord {
  if (!status) return "unknown"
  if (status.quarantined) return "driverQuarantined"
  switch (status.driver?.state) {
    case "running": return "driverRunning"
    case "stopped": return "driverStopped"
    case "missing": return "driverMissing"
  }
  return "unknown"
}

/** A permission the daemon checked, or unknown when it could not look. */
export function permissionWord(status: ComputerStatus | null, which: "accessibility" | "screen_recording"): ComputerWord {
  const p = status?.platform?.permissions
  if (!p || typeof p[which] !== "boolean") return "unknown"
  return p[which] ? "granted" : "notGranted"
}
