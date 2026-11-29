import { publish, request } from "../bus/bus.ts"
import { COPILOT_DEVSTACK, COPILOT_FLEET, COPILOT_MACHINES, COPILOT_OPEN, COPILOT_TITLE } from "../bus/channels.ts"
import type { CopilotFleetRow } from "./copilot-tools.js"
import { askSnippetsSheet, type SnippetsOutcome } from "../session/snippets-request.ts"

/** What the copilot asks a page to open. App answers locally; CloudGate on Cloud. */
export interface CopilotOpenRequest {
  sessionID: string
  /** The Session's machine, from every machine's list; the reading machine when absent. */
  machineID?: string
  conversationID?: string
}

/**
 * How long the copilot waits for the page to answer a question it took. A
 * question nobody takes is answered at once (`request`'s `no_listener`).
 */
export const COPILOT_OPEN_WAIT_MS = 8000

/** Asks this page to open the Session; true once it is open on screen. */
export async function openOnThisPage(sessionID: string, machineID?: string, conversationID?: string): Promise<boolean> {
  const result = await request(COPILOT_OPEN, { sessionID, ...(machineID ? { machineID } : {}), ...(conversationID ? { conversationID } : {}) }, { timeoutMs: COPILOT_OPEN_WAIT_MS })
  return result.status === "answered" && result.value
}

/** What a page receives when the copilot saved a Session's title. */
export interface CopilotTitleDetail { sessionID: string; machineID?: string; title: string }
/**
 * Tells this page a title was saved, so the list and the open Session show
 * it at once. On 2026-11-13 a voice smart rename changed nothing on screen
 * until the next refresh, while the Session info button updated both.
 */
export function titleSavedOnThisPage(sessionID: string, machineID: string | undefined, title: string): void {
  publish(COPILOT_TITLE, { sessionID, ...(machineID ? { machineID } : {}), title })
}

export interface CopilotMachine { id: string; name: string; online: boolean; current: boolean }

/** The machines this page can start a Session on; none answered means the console's own machine only. */
export async function machinesOnThisPage(): Promise<CopilotMachine[]> {
  const result = await request(COPILOT_MACHINES, undefined, { timeoutMs: COPILOT_OPEN_WAIT_MS })
  return result.status === "answered" ? result.value : []
}

/**
 * Opens the Session on this page, then its Snippet / Playbook sheet on `tab`,
 * starting `playbook` there when asked (`session/snippets-request.ts`).
 * Resolves with the sheet's outcome, or why it was never reached.
 */
export async function openSnippetsOnThisPage(sessionID: string, request: { tab: "snippet" | "playbook"; playbook?: string; start?: boolean }, machineID?: string): Promise<SnippetsOutcome | "not_opened" | "timeout"> {
  if (!(await openOnThisPage(sessionID, machineID))) return "not_opened"
  const result = await askSnippetsSheet(sessionID, request, COPILOT_OPEN_WAIT_MS)
  return result.status === "answered" ? result.value : "timeout"
}

/**
 * Every machine's Session rows, when this page shows all machines (CloudGate
 * answers `COPILOT_FLEET` only there); null on a page that shows one.
 */
export async function fleetOnThisPage(): Promise<CopilotFleetRow[] | {error:string} | null> {
  const result = await request(COPILOT_FLEET, undefined, { timeoutMs: COPILOT_OPEN_WAIT_MS })
  return result.status === "answered" ? result.value : null
}

/**
 * Opens one Project's Dev Stack links in a modal over the page the person is
 * on (`DevStackModal`, held at the page's root), without leaving that page.
 */
export async function openDevStackOnThisPage(place: { id: string; label: string }): Promise<boolean> {
  const result = await request(COPILOT_DEVSTACK, { place }, { timeoutMs: COPILOT_OPEN_WAIT_MS })
  return result.status === "answered" && result.value
}
