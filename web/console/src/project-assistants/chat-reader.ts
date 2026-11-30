import type * as W from "@clawdline/contract"
import type { BotReadObservation } from "./read-observation"

/** A ref that a module reads and writes; React's useRef satisfies it. */
export type Cell<T> = { current: T }

/**
 * What the chat's read engine lends to the parts of the chat that read on
 * their own: the fence and epoch every answer is checked against, the reads
 * that leaving or a rebuild aborts, and the single-flight map per read kind.
 * Chat assigns it each render; a module reads it when it reads.
 */
export interface ChatReader {
  headRef: Cell<W.ProjectAssistantReadViewHead | null>
  epoch: Cell<string>
  lastSeq: Cell<number>
  /** A rebuild is required; reads and writes wait for the next snapshot. */
  recovery: Cell<boolean>
  reads: Cell<Set<AbortController>>
  /** The read in flight for each collection, detail reference or "history". */
  collectionBusy: Cell<Map<string, AbortController>>
  valid: () => boolean
  read: (q: W.ProjectAssistantReadViewRequest, signal: AbortSignal, trace?: BotReadObservation, wait?: boolean) => Promise<W.ProjectAssistantReadViewResponse>
  request: (mode: W.ProjectAssistantReadViewMode, cursor?: string, pageSize?: number) => W.ProjectAssistantReadViewRequest
  adoptHead: (page: W.ProjectAssistantReadViewResponse) => void
  readFailed: (error: unknown) => void
}

/** Rows in the chat's first snapshot, and in each history page a remote browser reads. */
export const chatInitialPageRows = 20

/** A preflight before a write reads only the head and fence; its rows are discarded. */
export const chatPreflightPageRows = 1
