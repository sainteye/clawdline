import { useEffect, useState, type ReactNode } from "react"
import { useRead } from "../reads/hooks.js"
import type { TranscriptEntry, TranscriptEntryDetail } from "@clawdline/contract"
import { RefusalError } from "@clawdline/core"
import { ActionSpinner } from "../ui/ActionProgress.js"
import { failureSentence } from "../refusals/refusal-text.js"
import { nextWord } from "../next-strings.js"

export async function readStoredEntry(sessionID: string, reference: string, signal: AbortSignal, patch = false): Promise<TranscriptEntry> {
  const view = `${typeof DecompressionStream === "function" ? "entry-v1z" : "entry-v1"}:${reference}`
  const response = await fetch(`/v1/transcript?session=${encodeURIComponent(sessionID)}&view=${encodeURIComponent(view)}`, { signal, cache: "no-store" })
  const body = await response.json()
  if (!response.ok) throw new RefusalError(response.status, body, "/v1/transcript")
  const changes = body.entry?.fileChanges
  const invalidChanges = changes !== undefined && (!Array.isArray(changes) || changes.some((change: Record<string, unknown>) =>
    !change || typeof change.path !== "string" || typeof change.kind !== "string" ||
    change.unifiedDiff !== undefined && typeof change.unifiedDiff !== "string" ||
    change.content !== undefined && typeof change.content !== "string"))
  if (body.reference !== reference || body.entry?.role !== "tool" || typeof body.entry.text !== "string" || body.entry.detail || invalidChanges || patch && !changes?.length) {
    throw Object.assign(new Error("tool_result_unavailable"), { code: "bad_payload" })
  }
  return body.entry
}

/** The body is read while the fold is open, or for good once it has been read. */
function entryKey(sessionID: string | undefined, asked: boolean): string | null {
  return sessionID && asked ? "entry" : null
}

/** The parent keys this component by execution-bound reference, never by preview text. */
export function LazyEntryBody({ sessionID, detail, open, preview = null, children }: {
  sessionID?: string; detail: TranscriptEntryDetail; open: boolean; preview?: ReactNode
  children: (entry: TranscriptEntry) => ReactNode
}) {
  // A successfully read body is kept across close and never read again: once
  // it is in, the key stays asked whether or not the fold is open.
  const [kept, setKept] = useState(false)
  const body = useRead(entryKey(sessionID, open || kept), (signal) => readStoredEntry(sessionID!, detail.reference, signal, detail.lineCount > 0))
  const entry = body.status === "ready" ? body.data ?? null : null
  useEffect(() => {
    if (entry && !kept) setKept(true)
  }, [entry, kept])
  if (!open) return preview
  if (entry) return children(entry)
  const busy = body.status === "loading" || body.reading
  return <>{preview}
    {busy && <p className="tool-result-loading" role="status"><ActionSpinner />{nextWord("toolResultLoading")}</p>}
    {!busy && body.status === "failed" && <p className="tool-result-note" role="alert">{failureSentence(body.error, { sentence: nextWord("toolResultFailed") })} <button type="button" onClick={() => void body.refresh()}>{nextWord("toolResultRetry")}</button></p>}
  </>
}
