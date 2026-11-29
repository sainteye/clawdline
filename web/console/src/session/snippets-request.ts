/**
 * What the voice copilot may ask of the Snippet / Playbook sheet beyond
 * opening it: a tab, and a Playbook to start. The sheet starts it through
 * its own Start (`startPlaybook` in `Snippets.tsx`), so the project-file check,
 * the one-running-per-Session refusal and the to-do are the sheet's, never a
 * second copy of them. Nothing is imported here, so `node --test` loads it.
 */
export interface SnippetsRequest {
  tab?: "snippet" | "playbook"
  /** A Playbook's id to select. */
  playbook?: string
  /** Start that Playbook once the sheet has read it. */
  start?: boolean
  /** Told once what became of the request (`SnippetsOutcome`). */
  answer?: (outcome: SnippetsOutcome) => void
}

/** What the sheet made of a request: opened, started, or why it did not start. */
export type SnippetsOutcome =
  | "opened"
  | "started"
  | "playbook_not_found"
  | "already_running"
  | "source_unavailable"
  | "source_changed"
  | "source_scope_conflict"
  | "not_ready"
  | "start_unknown"

/** Says a request is waiting (`leaveSnippetsRequest`); the event carries nothing. */
export const SNIPPETS_REQUEST_WAITING = "clawdline:snippets-request-waiting"

interface Waiting { sessionID: string; request: SnippetsRequest; superseded: () => void }

/**
 * The one request waiting for its Session's sheet. The copilot opens the
 * Session and leaves the request here before that Session's detail has
 * mounted, so it is keyed by Session: a sheet still showing the previous
 * Session cannot take it, and a sheet that mounts later takes it on mount.
 */
let waiting: Waiting | null = null

/**
 * Leave `request` for the sheet of `sessionID`. A request still waiting is
 * replaced and `superseded` is called for it. Returns a function that takes
 * this request back if no sheet has taken it, and says whether it did.
 */
export function leaveSnippetsRequest(sessionID: string, request: SnippetsRequest, superseded: () => void): () => boolean {
  const previous = waiting
  const mine: Waiting = { sessionID, request, superseded }
  waiting = mine
  previous?.superseded()
  return () => {
    if (waiting !== mine) return false
    waiting = null
    return true
  }
}

/** The request waiting for `sessionID`'s sheet, removed so it is answered once; null when none is. */
export function takeSnippetsRequest(sessionID: string): SnippetsRequest | null {
  if (!waiting || waiting.sessionID !== sessionID) return null
  const { request } = waiting
  waiting = null
  return request
}
