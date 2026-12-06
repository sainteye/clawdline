import { failure } from "../project-assistants/client.ts"
import type { AssistantGrant } from "./project-assistants.ts"

export function checkCloudViewGrant(live: AssistantGrant, minimum: number) {
  if (live.apiLevel === undefined) {
    if (!live.descriptorPending) throw failure(live.online ? "pa_unsupported" : "pa_offline")
    return
  }
  if (live.apiLevel < minimum) throw failure(live.online ? "pa_unsupported" : "pa_offline")
}

/**
 * Pictures and files are assumed while the machine has not yet said its level
 * (the person, 2026-12-03): every current machine takes them, and hiding the +
 * until the descriptor arrived left the phone without one. Only a machine that
 * reported an older level is refused by the page; the machine still checks each send.
 */
export function attachmentsAssumed(grant: Pick<AssistantGrant, "apiLevel" | "descriptorPending">) {
  return grant.apiLevel === undefined && grant.descriptorPending === true
}

/** Named reads that may cross Cloud before live orch/ arrives unless refused by a snapshot. */
const PENDING_DIRECT_READ_WORDS: ReadonlySet<string> = new Set([
  "project-assistants.list",
  "project-assistants.projects",
  "project-assistants.output",
  "project-assistants.library-usage",
])

export function isPendingDirectReadWord(word: string): boolean {
  return PENDING_DIRECT_READ_WORDS.has(word)
}

export function assumedPendingLevel(
  grant: Pick<AssistantGrant, "apiLevel" | "descriptorPending">,
  minimum: number,
  write: boolean,
  levels: { pictures: number; inputs: number; outputs: number; libraryUsage: number },
): number | undefined {
  if (!attachmentsAssumed(grant)) return undefined
  if (minimum === levels.pictures || minimum === levels.inputs || minimum === levels.outputs || (!write && minimum === levels.libraryUsage)) {
    return minimum
  }
  return undefined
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
  "project-assistants.projects",
  "project-assistants.view",
  // Attachments and shared library reads are assumed until the machine says otherwise; its signed refusal still decides.
  "project-assistants.send-pictures",
  "project-assistants.upload",
  "project-assistants.input",
  "project-assistants.output",
  "project-assistants.library-usage",
  ...CLOUD_VIEW_PROVEN_BASE_COMMANDS,
])

export const BOT_COMPRESSED_READ_WORDS: ReadonlySet<string> = new Set([
  "project-assistants.view", "project-assistants.view-follow", "project-assistants.list",
  "project-assistants.projects", "project-assistants.group-history", "project-assistants.groups",
  "project-assistants.history", "project-assistants.events", "project-assistants.export",
  "project-assistants.output", "project-assistants.input", "project-assistants.artifact-view", "project-assistants.artifact-asset",
  "project-assistants.memory-view", "project-assistants.charters", "project-assistants.charter",
  "project-assistants.charter-proposals", "project-assistants.charter-conflicts",
  "project-assistants.routines", "project-assistants.routine-runs",
  "project-assistants.dev-server-logs", "project-assistants.command-output",
])

export const BOT_DIRECT_READ_WORDS: ReadonlySet<string> = new Set([
  "project-assistants.discovery", "project-assistants.view", "project-assistants.list",
  "project-assistants.projects", "project-assistants.group-history", "project-assistants.groups",
  "project-assistants.history", "project-assistants.events", "project-assistants.attachment",
  "project-assistants.output", "project-assistants.input", "project-assistants.output-thumb",
  "project-assistants.artifact-view", "project-assistants.artifact-asset",
  "project-assistants.handoff-card", "project-assistants.dev-servers",
  "project-assistants.dev-server-logs", "project-assistants.commands",
  "project-assistants.command-output", "project-assistants.memory-view",
  "project-assistants.get", "project-assistants.status",
])

const BOT_CATALOG_FAST_READ_WORDS: ReadonlySet<string> = new Set(["project-assistants.projects"])
const BOT_OUTPUT_FAST_READ_WORDS: ReadonlySet<string> = new Set([
  "project-assistants.output",
  "project-assistants.input",
  "project-assistants.output-thumb",
  "project-assistants.artifact-view",
  "project-assistants.artifact-asset",
])

export function botFastReadLackKey(base: "bot-direct-reads-v1" | "bot-read-compression-v1", word: string): string {
  return (BOT_CATALOG_FAST_READ_WORDS.has(word) || BOT_OUTPUT_FAST_READ_WORDS.has(word)) ? `${base}:${word}` : base
}

export function botFastReadLacked(lacks: ReadonlySet<string> | undefined, base: "bot-direct-reads-v1" | "bot-read-compression-v1", word: string): boolean {
  return !!lacks && (lacks.has(base) || lacks.has(botFastReadLackKey(base, word)))
}

export function botFastReadCapability(
  base: "bot_direct_reads_v1" | "bot_read_compression_v1",
  word: string,
  machine: Record<string, unknown> | undefined,
): boolean {
  if (machine?.[base] !== true) return false
  if (BOT_CATALOG_FAST_READ_WORDS.has(word)) return machine?.bot_catalog_fast_reads_v1 === true
  if (BOT_OUTPUT_FAST_READ_WORDS.has(word)) return machine?.bot_output_fast_reads_v1 === true
  return true
}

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
