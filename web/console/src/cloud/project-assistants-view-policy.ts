import { failure } from "../project-assistants/client.ts"
import type { AssistantGrant } from "./project-assistants.ts"

export function checkCloudViewGrant(live: AssistantGrant, minimum: number) {
  if (live.apiLevel === undefined) {
    if (!live.descriptorPending) throw failure(live.online ? "pa_unsupported" : "pa_offline")
    return
  }
  if (live.apiLevel < minimum) throw failure(live.online ? "pa_unsupported" : "pa_offline")
}

export function checkCloudViewCommands(
  advertised: { commands: string[] | null; incomplete: boolean; fromSnapshot: boolean },
  word: string,
) {
  if (advertised.commands && !advertised.incomplete && !advertised.commands.includes(word)) {
    throw failure(advertised.fromSnapshot ? "pa_unsupported" : "pa_offline")
  }
}

/**
 * Base API 60 Bot chat commands that every daemon answering project-assistants.view
 * (API 61+) necessarily implements. Once a live view() succeeds, these writes do not
 * wait for the separate orch/ snapshot or 5-minute freshness badge unless a live
 * orch/ snapshot explicitly omits them.
 */
export const CLOUD_VIEW_PROVEN_BASE_COMMANDS: ReadonlySet<string> = new Set([
  "project-assistants.answer",
  "project-assistants.send",
  "project-assistants.stop",
  "project-assistants.read",
  "project-assistants.observed",
])

/** Words permitted in `_machineImplements` before live `orch/` arrives unless refused. */
export const BOT_BASE_PENDING_WORDS: ReadonlySet<string> = new Set([
  "project-assistants.list",
  "project-assistants.view",
  ...CLOUD_VIEW_PROVEN_BASE_COMMANDS,
])

export function isCloudViewSuccess(word: string, answer: unknown): boolean {
  return word === "project-assistants.view" && !!answer && typeof answer === "object" &&
    (answer as { contract_version?: unknown; head?: unknown }).contract_version === "project-assistants.v1" &&
    !("error" in answer) && !!(answer as { head?: unknown }).head
}

export function checkCloudCommands(
  advertised: { commands: string[] | null; incomplete: boolean; fromSnapshot: boolean },
  word: string,
  tracksSnapshots: boolean,
  viewProven = false,
) {
  if (viewProven && CLOUD_VIEW_PROVEN_BASE_COMMANDS.has(word)) {
    if (advertised.fromSnapshot && !advertised.commands?.includes(word)) throw failure("pa_unsupported")
    return
  }
  if (advertised.incomplete || !advertised.commands) throw failure("pa_offline")
  if (!advertised.commands.includes(word)) {
    throw failure(advertised.fromSnapshot || !tracksSnapshots ? "pa_unsupported" : "pa_offline")
  }
}

export function cloudViewErrorField(mode: string, error: unknown): string {
  return mode === "cloud-view" && (error as { code?: unknown } | null)?.code === "cloud_read_timeout"
    ? "read_deadline"
    : ""
}
