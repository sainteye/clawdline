// Where Cloud transport tells the browser's connection-health producer what happened
// (docs/admin-connection-health-contract.md §11). The transport imports only this file; the
// producer (`web/console/src/health-viewer/`) installs itself here when the page turned it on.
//
// Nothing installed is the default, and then every call below is a no-op. An installed observer
// that throws is caught here: observing a connection must never become a second failure of it.

import type {
  ViewerClass,
  ViewerError,
  ViewerEvent,
  ViewerObservation,
  ViewerOutcome,
  ViewerStage,
} from "../health-viewer/record.ts"

export interface ViewerHealthObserver {
  record(observation: ViewerObservation): void
  correlation(): string | undefined
  monotonic(): number | null
}

export interface ViewerHealthObservationFields {
  class?: ViewerClass
  outcome?: ViewerOutcome
  error?: ViewerError
  count?: number
  elapsedMs?: number
}

export interface ViewerHealthSpan {
  complete(outcome?: ViewerOutcome): void
  fail(error?: ViewerError, outcome?: ViewerOutcome): void
  mark(other: ViewerStage, event: ViewerEvent, fields?: ViewerHealthObservationFields): void
  elapsed(): number | undefined
}

let observer: ViewerHealthObserver | null = null

/** Install `next` (`{ record, correlation, monotonic }`); answers the function that removes it. */
export function installViewerHealthObserver(next: ViewerHealthObserver | null | undefined): () => void {
  observer = next || null
  return () => {
    if (observer === next) observer = null
  }
}

function record(observation: ViewerObservation): void {
  const o = observer
  if (!o) return
  try { o.record(observation) } catch { /* the observer's failure stays its own */ }
}

function correlation(): string | undefined {
  const o = observer
  if (!o) return undefined
  try { return o.correlation() } catch { return undefined }
}

function monotonic(): number | null {
  const o = observer
  try { return o ? o.monotonic() : null } catch { return null }
}

const NOOP_SPAN: ViewerHealthSpan = Object.freeze({
  complete() {},
  fail() {},
  mark() {},
  elapsed() { return undefined },
})

/**
 * Start one stage attempt: records `viewer_stage_started` and answers its span. `complete(outcome)`
 * and `fail(error, outcome)` settle it once; later calls do nothing. `mark(stage, event, fields)`
 * records another stage under the same correlation (a read's response and its decrypt-apply).
 */
export function viewerHealthBegin(stage: ViewerStage, cls?: ViewerClass): ViewerHealthSpan {
  if (!observer) return NOOP_SPAN
  const trace = correlation()
  const started = monotonic()
  let settled = false
  function elapsed(): number | undefined {
    const at = monotonic()
    return started === null || at === null ? undefined : Math.max(0, at - started)
  }
  const startedObs: ViewerObservation = { event: "viewer_stage_started", stage, correlation: trace }
  if (cls) startedObs.class = cls
  record(startedObs)
  return {
    complete(outcome?: ViewerOutcome) {
      if (settled) return
      settled = true
      const obs: ViewerObservation = {
        event: "viewer_stage_completed",
        stage,
        correlation: trace,
        elapsedMs: elapsed(),
        outcome: outcome || "ok",
      }
      if (cls) obs.class = cls
      record(obs)
    },
    fail(error?: ViewerError, outcome?: ViewerOutcome) {
      if (settled) return
      settled = true
      const obs: ViewerObservation = {
        event: "viewer_stage_failed",
        stage,
        correlation: trace,
        elapsedMs: elapsed(),
        error: error || "unclassified",
        outcome: outcome || (error === "timeout" ? "timeout" : "error"),
      }
      if (cls) obs.class = cls
      record(obs)
    },
    mark(other: ViewerStage, event: ViewerEvent, fields?: ViewerHealthObservationFields) {
      const obs: ViewerObservation = {
        event,
        stage: other,
        correlation: trace,
        elapsedMs: elapsed(),
        ...(cls ? { class: cls } : {}),
        ...(fields || {}),
      }
      if (event === "viewer_stage_failed" && !obs.error) obs.error = "unclassified"
      record(obs)
    },
    elapsed,
  }
}

/** One failed stage with no start of its own (a gap, an envelope that would not open). */
export function viewerHealthFailed(
  stage: ViewerStage,
  error?: ViewerError,
  fields?: ViewerHealthObservationFields,
): void {
  if (!observer) return
  record({
    event: "viewer_stage_failed",
    stage,
    correlation: correlation(),
    error: error || "unclassified",
    outcome: "error",
    ...(fields || {}),
  })
}

const AUTH_REFUSED = new Set([
  "sign_in", "unauthorized", "no_session", "forbidden", "token_expired",
  "token_superseded", "wrong_account", "wrong_device",
])
const NETWORK = new Set(["socket_error", "network", "network_error", "fetch_failed", "websocket_unavailable"])
const CLOSED = new Set(["offline", "cloud_reconnecting", "carrier_closed", "relay_closed"])
const RATE = new Set(["rate_limited", "over_capacity", "device_limit_reached"])
const DECRYPT = new Set([
  "bad_payload", "unknown_key", "bad_signature", "decrypt_failed", "unknown_sender",
  "missing_device_key", "pairing_required",
])

/**
 * The fixed error word for a thrown transport failure. `where` is "connect" (opening the relay
 * socket: an `offline` there is a network that did not answer) or "read" (a read whose socket
 * went away: the carrier closed). Anything not named here is `unclassified`, never a guess.
 */
export function classifyViewerError(error: unknown, where?: "connect" | "read" | string): ViewerError {
  const err = error && typeof error === "object" ? error as { code?: unknown; status?: unknown } : null
  const code = err && typeof err.code === "string" ? err.code : ""
  const status = err && typeof err.status === "number" && Number.isInteger(err.status) ? err.status : null
  if (code === "revoked") return "auth_revoked"
  if (AUTH_REFUSED.has(code)) return "auth_refused"
  if (code === "replay") return "replay_rejected"
  if (/timeout|deadline/.test(code)) return "timeout"
  if (NETWORK.has(code)) return "network_unreachable"
  if (CLOSED.has(code)) return where === "connect" && code === "offline" ? "network_unreachable" : "carrier_closed"
  if (DECRYPT.has(code)) return "decrypt_failed"
  if (RATE.has(code)) return "http_4xx"
  if (status !== null && status >= 500) return "http_5xx"
  if (status !== null && status >= 400) return "http_4xx"
  return "unclassified"
}
