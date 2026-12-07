import * as L from "../session/fleet-bridge.js"
import { nextWord, type NextWord } from "../next-strings.js"
import {
  chooseTransport,
  cloudOnboardingMode,
  cloudViewerDeviceMetadata,
  readCloudConfig,
  type CloudConfig,
  type CloudMachine,
} from "./copied.js"
import { machinePresentation } from "../legacy/js/session/selection.js"
import { machineIdentityFacts } from "./unpaired-rows.js"
import type { PairDevice } from "./PairPanel.js"
import { bundledCatalog } from "./strings.js"
import type { PendingMachineAction } from "./CloudSessionSheets.js"
import type { FleetDetailProblem, SessionContent, SessionDestination } from "./all-machine-sessions.js"
import type { RetryReason } from "./state.js"

/** How long a read problem must last before the banner names it. */
export const READ_PROBLEM_SHOW_AFTER_MS = 8_000

export type Declared =
  | { kind: "cloud"; config: CloudConfig }
  | { kind: "blocked"; config: CloudConfig }
  | { kind: "misdeclared"; reason: string }

/**
 * The build's declaration, checked as the Swift console checks its own
 * (`readCloudConfig`, `chooseTransport`). A declaration that cannot be used is
 * refused on the screen rather than quietly becoming a console for a daemon
 * that is not there.
 */
export function readDeclaration(declared: string): Declared {
  let raw: unknown
  try {
    raw = JSON.parse(declared)
  } catch {
    return { kind: "misdeclared", reason: "not JSON" } // refusal-ok: a build declaration that will not parse carries no code; this names the reason itself
  }
  let config: CloudConfig | null
  try {
    config = readCloudConfig({ __clawdlineCloud: raw })
  } catch (error) {
    return { kind: "misdeclared", reason: error instanceof Error ? error.message : String(error) }
  }
  if (!config) return { kind: "misdeclared", reason: "empty" }
  return chooseTransport({ mock: false, origin: location.origin, config }) === "cloud"
    ? { kind: "cloud", config }
    : { kind: "blocked", config }
}

/**
 * Why this Session's conversation is not on screen, and what the person can do
 * about it. One place decides both, so no caller invents a sentence of its own.
 */
export function fleetDetailAnswer(
  reason: Extract<SessionContent, { kind: "unavailable" }>["reason"] | "no_row",
  machine: string,
  running: SessionDestination | null,
  presses: { open: (target: SessionDestination) => void; close: () => void; again: () => void },
): FleetDetailProblem {
  const again = { label: nextWord("cloudAllTryAgain"), run: presses.again }
  switch (reason) {
    case "changed": return running
      ? {
        text: nextWord("cloudAllChanged", { machine }),
        action: { label: nextWord("cloudAllOpenCurrent"), run: () => presses.open(running) },
      }
      : {
        text: nextWord("cloudAllGone", { machine }),
        action: { label: nextWord("cloudAllCloseGone"), run: presses.close },
      }
    case "no_row": return { text: nextWord("cloudAllNoRow", { machine }), action: again }
    case "no_permission": return { text: nextWord("cloudAllContentNoPermission", { machine }) }
    case "old_version": return { text: nextWord("cloudAllContentOldVersion", { machine }) }
    case "unconfirmed": return { text: nextWord("cloudAllUnconfirmed", { machine }), action: again }
    case "offline": return { text: nextWord("cloudAllOffline") }
    case "stale": return { text: nextWord("cloudAllStaleSource"), action: again }
    default: return { text: nextWord("cloudAllContentUnknown"), action: again }
  }
}

export type Screen =
  | { at: "install" }
  | { at: "checking" }
  | { at: "sign_in"; url: string }
  | { at: "pairing"; account: string }
  | { at: "device_limit"; tier: string; limit: number | null }
  | { at: "retrying"; reason: RetryReason; seconds: number }
  | { at: "failed"; code: string }
  | { at: "roster_failed" }
  | { at: "revoked"; url: string }
  | { at: "machines" }
  | { at: "console" }
  | { at: "blocked"; origin: string }
  | { at: "misdeclared"; reason: string }

/**
 * Which pairing way the card leads with. The Home Screen app and a phone
 * browser scan the machine's QR inside the page; anything else is a computer,
 * which copies a code to paste on the machine. An iPhone's Safari never gets
 * here: it is sent to install the Home Screen app first.
 */
export function pairDevice(): PairDevice {
  if (cloudOnboardingMode(window) === "pwa") return "app"
  return cloudViewerDeviceMetadata(window).kind === "android" ? "phone" : "desktop"
}

export const CHOSEN = "clawdline.cloud.machine:"

/**
 * A toolbar press that a reload used to be in the middle of.
 * Still read and cleared once so a tab replacing an older build honours it.
 */
export const PENDING_TOOL = "clawdline.cloud.pending-session-tool"

export function pendingMachineTool(): PendingMachineAction | null {
  try {
    const value = JSON.parse(sessionStorage.getItem(PENDING_TOOL) ?? "null") as PendingMachineAction | null
    return value && typeof value.machineID === "string" &&
      ["terminal", "voice", "work", "start", "start_terminal"].includes(value.action) &&
      Number.isFinite(value.at) && Math.abs(Date.now() - value.at) <= 30_000 ? value : null
  } catch { return null }
}

/**
 * How often the machine list is worked out again while some machine on it is
 * current, so one that goes quiet turns offline within this of the roster's
 * own five-minute window (`cloud-client.js` `MACHINE_INVENTORY_FRESH_MS`).
 */
export const MACHINE_PRESENCE_RECHECK_MS = 30_000

/** The screens on which this browser is signed in with a device key, so a pairing can start. */
export const SIGNED_IN = new Set<Screen["at"]>(["machines", "console", "pairing"])

/** The copied presentation of a machine the account names (`selection.js`), so it reads like any other row. */
export function present(id: string, name: string, platform: string) {
  const shown = (machinePresentation as (value: unknown, copy: unknown) => { name: string; label: string; kind: string })(
    { id, machineName: name, machinePlatform: platform },
    L.strings,
  )
  return { name: shown.name, label: shown.label, kind: shown.kind }
}

/** A platform word only when this browser or the account actually supplied one. */
export function platformWord(platform: ReturnType<typeof machineIdentityFacts>["platform"]): string {
  switch (platform) {
    case "macos":
      return nextWord("cloudMachinePlatformMac")
    case "linux":
      return nextWord("cloudMachinePlatformLinux")
    case "linux_aws":
      return nextWord("cloudMachinePlatformLinuxAWS")
    default:
      return nextWord("cloudMachinePlatformUnknown")
  }
}

/** Each fact has a separate witness; a relay login never implies pairing or permission. */
export function machineAccessFacts(machine: CloudMachine): string[] {
  const online = machine.freshness === "current"
  const paired = machine.pairing === "paired"
  const operation = paired && online && machine.operationAllowed === true
  const reason: NextWord = !paired
    ? machine.pairing === "unknown" ? "cloudAccessPairUnknown" : "cloudAccessPairRequired"
    : !online
      ? machine.freshness === "unknown" ? "cloudAccessOnlineUnknown" : "cloudAccessOffline"
      : machine.operationAllowed === false
        ? "cloudAccessCommandsOff"
        : "cloudAccessCommandsUnknown"
  return [
    nextWord("cloudAccessSignedIn"),
    nextWord(online ? "cloudAccessOnline" : machine.freshness === "stale" ? "cloudAccessOffline" : "cloudAccessOnlineUnknown"),
    nextWord(paired ? "cloudAccessPaired" : machine.pairing === "not_paired" ? "cloudAccessNotPaired" : "cloudAccessPairUnknown"),
    nextWord(paired ? "cloudAccessCanView" : "cloudAccessCannotView"),
    nextWord(operation ? "cloudAccessCanOperate" : "cloudAccessCannotOperate", operation ? undefined : { reason: nextWord(reason) }),
  ]
}

/** The build's own catalog for this browser (`cloud/strings.ts`). */
export async function catalog(config: CloudConfig): Promise<Record<string, string>> {
  return bundledCatalog(config, navigator.languages ?? [navigator.language], document.baseURI)
}
