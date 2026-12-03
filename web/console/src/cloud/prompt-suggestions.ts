import type { CloudReadClient, CloudRow } from "./relay-reader.js"

/** Suggestion text is read from the authorized, current row for this execution. */
export function withPromptSuggestion(client: CloudReadClient, row: CloudRow, machine: string,
  target: { machineID: string; sessionID: string; executionGeneration: string } | null | undefined, now: number, maxAge: number): CloudRow {
  const native = row.assistant === "claude"
  if (row.state !== "idle" && !(native && row.state === "working")) return row
  const id = typeof row.session === "string" ? row.session : row.id
  if (target && (target.machineID !== machine || target.sessionID !== id || target.executionGeneration !== row.execution_generation)) return row
  const key = machine + "\u0000" + id
  const rich = (client.detailSnapshots?.get(key) ??
    (client as { sessionSnapshots?: ReadonlyMap<string, unknown> }).sessionSnapshots?.get(key)) as
    | { machine?: unknown; session?: unknown; execution_generation?: unknown; state?: unknown;
      prompt_suggestion?: { source?: unknown }; activity?: { at?: unknown }; source?: { freshness?: unknown; observed_at?: unknown } } | undefined
  if (!rich || rich.machine !== machine || rich.session !== id || rich.execution_generation !== row.execution_generation ||
    (rich.state !== row.state && !(row.state === "working" && rich.state === "idle")) || rich.source?.freshness !== "current" ||
    !Number.isFinite(rich.source.observed_at) || Math.abs(now - Number(rich.source.observed_at) * 1000) > maxAge) return row
  const activity = row.activity as { at?: unknown } | undefined
  const suggestion = rich.prompt_suggestion
  if (suggestion?.source !== (native ? "claude-terminal" : "generated") ||
    !native && activity?.at !== rich.activity?.at) return row
  return { ...row, prompt_suggestion: suggestion }
}
