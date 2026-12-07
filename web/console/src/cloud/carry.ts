// Generated from internal/domain/cloudvocab/vocabulary.json and checked against
// cloudops.Implemented by the Go vocabulary test. RelayReader.drift compares
// the bundle with the connected machine, which may run a different version.

import { CARRIED, DEFERRED, NO_MACHINE_ROUTE } from "./carry-generated.ts"
import type { CloudWord } from "./carry-generated.js"

export { CARRIED, DEFERRED, NO_MACHINE_ROUTE }
export type CarriedWord = keyof typeof CARRIED
export type { CloudWord }

/** The overview carries exactly one period and one opaque project, never arbitrary query fields. */
export function usageOverviewQuery(params: URLSearchParams): { days: "7" | "28"; project?: string } | null {
  const seen = new Set<string>()
  for (const [key] of params) {
    if ((key !== "days" && key !== "project") || seen.has(key)) return null
    seen.add(key)
  }
  const days = params.get("days") ?? "7"
  const project = params.get("project") ?? ""
  if (days !== "7" && days !== "28") return null
  if (/[\u0000-\u001f\u007f]/u.test(project)) return null
  return { days, ...(project ? { project } : {}) }
}

/** carry.test.ts keeps deferred words already requested by a screen visible. */
export const DEFERRED_ASKED: readonly (keyof typeof DEFERRED)[] = []

/** Responses assembled from retained descriptors, connection state or the local catalog. */
export const ANSWERED_HERE: readonly string[] = [
  "/v1/sessions",
  "/v1/orchestrator/tasks",
  "/v1/health",
  "/v1/strings",
]

/** Local HTTP routes with their own refusal text. Hosted terminals use separate encrypted channels. */
export const MACHINE_ONLY: readonly { readonly route: RegExp; readonly sentence: string }[] = [
  {
    route: /^\/v1\/terminals(\/|$)/,
    sentence: "Terminal HTTP routes are local to this machine or a paired device. Hosted terminals use separate encrypted Cloud channels.",
  },
  {
    route: /^\/v1\/machine\/storage\/breakdown$/,
    sentence: "Storage breakdown is read directly on this machine or a paired device.",
  },
]

/** The sentence for a route only the machine itself or a paired device may use, or "". */
export function machineOnly(path: string): string {
  const bare = path.split("?")[0]
  for (const { route, sentence } of MACHINE_ONLY) {
    if (route.test(bare)) return sentence
  }
  return ""
}

export interface CarryTable {
  readonly carried: readonly string[]
  detail(method: string, path: string, word?: string): string
}

/** This build's table, as the seam takes it. */
export const CARRY_TABLE: CarryTable = { carried: Object.keys(CARRIED), detail: notCarriedDetail }

/** Every word in the three lists, sorted — what the machine's vocabulary must be. */
export function words(): CloudWord[] {
  return [...Object.keys(CARRIED), ...Object.keys(DEFERRED), ...Object.keys(NO_MACHINE_ROUTE)].sort() as CloudWord[]
}

/** Resolve a named refusal without duplicating the carried routing table. */
export function decodedRelayPath(path: string): string[] | null {
  const [, version, ...parts] = path.split("/")
  if (version !== "v1") return null
  try { return parts.map((part) => decodeURIComponent(part)) }
  catch { return null }
}

export function uncarriedWordOf(method: string, path: string): string {
  const segments = decodedRelayPath(path)
  if (!segments) return ""
  const [head, a, b] = segments
  if (head === "diagnostics" && a === "report") return "diagnostics.report"
  if (head === "sessions" && a && b === "skills") return "skills"
  return ""
}

/** The sentence for a word this console will not ask for, or "" for one it carries. */
export function uncarried(word: string): string {
  const deferred = (DEFERRED as Record<string, string>)[word]
  if (deferred) return deferred
  return (NO_MACHINE_ROUTE as Record<string, string>)[word] ?? ""
}

export function notCarriedDetail(method: string, path: string, word?: string): string {
  const only = machineOnly(path)
  if (only) return only
  const sentence = uncarried(word || uncarriedWordOf(method, path))
  if (sentence) return sentence
  return `${method} ${path} is not carried over Clawdline Cloud: do it on the machine itself.`
}
