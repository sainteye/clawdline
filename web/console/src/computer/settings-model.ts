import type { ComputerSettings, ComputerStatus } from "./api.ts"
import type { ComputerWord } from "./words.ts"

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

export type ReadinessItem = "driver" | "accessibility" | "screen_recording"

/**
 * What still stands between this machine and computer control, in the order
 * the person fixes it. A check the daemon could not make is not counted as
 * missing; it shows as unknown on its row. A stopped driver is installed and
 * starts on the first command, so it is not missing either.
 */
export function missingReadiness(status: ComputerStatus | null): ReadinessItem[] {
  if (!status || status.platform?.supported !== true) return []
  const missing: ReadinessItem[] = []
  if (status.quarantined || status.driver?.state === "missing") missing.push("driver")
  if (permissionWord(status, "accessibility") === "notGranted") missing.push("accessibility")
  if (permissionWord(status, "screen_recording") === "notGranted") missing.push("screen_recording")
  return missing
}

export type ComputerHeadline =
  | { kind: "checking" } | { kind: "off" } | { kind: "stopped" } | { kind: "quarantined" }
  | { kind: "unsupported" } | { kind: "expired" } | { kind: "needs"; count: number } | { kind: "ready" }

/** The one line under the switch: what most needs saying about the machine right now. */
export function computerHeadline(settings: ComputerSettings, status: ComputerStatus | null, now = Date.now()): ComputerHeadline {
  if (settings.stopped || status?.stopped) return { kind: "stopped" }
  if (!settings.enabled) return { kind: "off" }
  if (!status) return { kind: "checking" }
  if (status.platform?.supported !== true) return { kind: "unsupported" }
  if (status.quarantined) return { kind: "quarantined" }
  if (grantState(settings.grant_expires_at, now).kind === "expired") return { kind: "expired" }
  const count = missingReadiness(status).length
  return count ? { kind: "needs", count } : { kind: "ready" }
}
