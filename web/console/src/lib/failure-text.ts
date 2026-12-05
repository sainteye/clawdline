import { T, fill } from "../legacy/js/core/i18n.js"
import { isFailureCode, refText } from "../legacy/js/net/cloud-failure.js"

export interface FailureLike {
  code?: unknown
  ref?: unknown
  layer?: unknown
  retryable?: unknown
  reason?: unknown
  detail?: Record<string, unknown> | null
  acknowledge?: () => void
}

export interface FailureOptions {
  sentence?: string
  fallback?: string
}

export interface FailureDescription {
  text: string
  code: string
  ref: unknown
  refText: string
  tag: string
  layer: string | null
  retryable: boolean
  known: boolean
}

/** Code -> string-table name. A code listed here is a sentence a person can act on. */
const SENTENCES: Record<string, string> = {
  provider_history_unavailable: "webFailGeminiHistory",
  provider_resume_failed: "webFailGeminiResume",
  machine_offline: "webFailMachineOffline",
  cloud_reconnecting: "webFailReconnecting",
  token_superseded: "webFailReconnecting",
  cloud_starting: "webFailReconnecting",
  going_away: "webFailReconnecting",
  unauthorized: "webFailSignedOut",
  revoked: "webFailSignedOut",
  forbidden: "webFailForbidden",
  missing_capability: "webFailForbidden",
  capability_denied: "webFailForbidden",
  rate_limited: "webFailRateLimited",
  over_capacity: "webFailRateLimited",
  too_large: "webFailTooLarge",
  report_too_large: "webFailTooLarge",
  command_too_large: "webFailTooLarge",
  cloud_read_timeout: "webFailNoAnswer",
  cloud_sessions_incomplete: "webFailNoAnswer",
  command_answer_undeliverable: "webFailReplyLost",
  read_answer_undeliverable: "webFailReplyLost",
  refusal_undeliverable: "webFailReplyLost",
  peer_rejected: "webFailReplyLost",
  receipt_expired: "webFailReplyLost",
  ready_expired: "webFailReplyLost",
  reply_not_received: "webFailReplyLost",
  delivery_unconfirmed: "webFailNoAnswer",
  cloud_feature_unavailable: "webFailMismatch",
  key_id_mismatch: "webFailKeyMismatch",
  key_id_drift: "webFailKeyMismatch",
  replay: "webFailOtherTab",
  unknown_sender: "webFailUnknownSender",
  cloud_ingress_busy: "webFailMacBusy",
  cloud_read_busy: "webFailMacBusy",
  reading_busy: "webFailMacBusy",
  busy: "webFailMacBusy",
  cloud_commands_disabled: "webFailMacWritesOff",
  command_writes_disabled: "webFailMacWritesOff",
  cloud_read_only: "webFailReadOnly",
  cloud_read_needs_send_prompt: "webFailReadOnly",
  command_roster_unreadable: "webFailRoster",
  cloud_machine_unavailable: "webFailNoMac",
  cloud_read_unavailable: "webFailNoMac",
  cloud_machine_ambiguous: "webFailWhichMac",
  cloud_session_ambiguous: "webFailWhichMac",
  cloud_schedule_ambiguous: "webFailWhichMac",
  cloud_voice_host_ambiguous: "webFailVoiceHostAmbiguous",
  cloud_voice_host_unavailable: "webFailVoiceHostUnavailable",
  cloud_machine_unsupported: "webFailMachineUnsupported",
  malformed_read: "webFailMismatch",
  malformed_command: "webFailMismatch",
  unknown_command: "webFailMismatch",
  unserializable_read: "webFailMismatch",
  bad_payload: "webFailMismatch",
  bad_frame: "webFailMismatch",
  unreadable_envelope: "webFailDecrypt",
  unknown_key: "webFailDecrypt",
  extractable_key: "webFailDecrypt",
  decrypt_failed: "webFailDecrypt",
  bad_signature: "webFailDecrypt",
  not_found: "webFailNotFound",
  offline: "webOffline",
  socket_error: "webOffline",
}

const strings = T as Record<string, string>

function detailedSentence(code: string, error: FailureLike | null | undefined): string {
  const detail = (error && error.detail) || {}
  if (code === "command_clock_uncertain") {
    const ms = Number(detail.clears_in_ms)
    return Number.isFinite(ms) && ms > 0
      ? fill(strings.webFailClockIn, { n: Math.max(1, Math.ceil(ms / 1000)) })
      : strings.webFailClock
  }
  if (code === "no_whisper") {
    return (detail.reason || (error && error.reason)) === "no_model"
      ? strings.webVoiceNoModel
      : strings.webVoiceNoBinary
  }
  return ""
}

/**
 * Everything a screen needs to say one failure.
 * Words are decided by the code and whitelisted detail fields, never raw server `message`.
 */
export function describeFailure(error: unknown, options?: string | FailureOptions): FailureDescription {
  const opts: FailureOptions = typeof options === "string" ? { fallback: options } : (options || {})
  const err = (error && typeof error === "object" ? error : null) as FailureLike | null
  const code = err && isFailureCode(err.code) ? (err.code as string) : "unexpected_error"
  let sentence = opts.sentence || detailedSentence(code, err)
  const name = SENTENCES[code]
  if (!sentence && name && typeof strings[name] === "string") sentence = strings[name]
  const known = !!sentence
  if (!sentence) sentence = opts.fallback || strings.webFailUnknown
  const ref = (err && err.ref) || null
  const named = refText(ref as never)
  if (err && typeof err.acknowledge === "function") {
    try { err.acknowledge() } catch { /* a trail cannot stop a sentence */ }
  }
  return {
    text: sentence,
    code,
    ref,
    refText: named,
    tag: named ? `${code} · ${named}` : code,
    layer: (err && typeof err.layer === "string") ? err.layer : null,
    retryable: !!(err && err.retryable),
    known,
  }
}

/**
 * The sentence and its tag as one line of plain text, for places that can only hold text.
 * The second argument is the fallback sentence, or `{ sentence, fallback }`.
 */
export function failureSentence(error: unknown, options?: string | FailureOptions): string {
  const said = describeFailure(error, options)
  return fill(strings.webFailWithTag, { text: said.text, tag: said.tag })
}

/**
 * The one line a list read over several machines says when some machine could have answered and
 * did not (`CloudClient.places()`'s `unanswered`), naming those machines; "" for a complete answer.
 */
export function unansweredSentence(answer: { unanswered?: Array<{ label?: unknown; machine?: unknown } | null> } | null | undefined): string {
  const rows = answer && Array.isArray(answer.unanswered) ? answer.unanswered : []
  const names = rows
    .map((row) => row && (row.label || row.machine))
    .filter((name, index, all): name is string => typeof name === "string" && !!name && all.indexOf(name) === index)
  if (!names.length) return ""
  const lang = (typeof document !== "undefined" && document && document.documentElement && document.documentElement.lang) || undefined
  let joined: string
  try { joined = new Intl.ListFormat(lang, { style: "long", type: "conjunction" }).format(names) }
  catch { joined = names.join(", ") }
  return fill(strings.webMachinesUnanswered, { machines: joined })
}

type FailureOpenTarget = { ref: unknown; code: string | null; layer: unknown }
const opener: ((target: FailureOpenTarget) => void) | null = null

/** A press that opens the status sheet at this failure's `ref`, or null where there is none. */
export function failureOpener(error: unknown): (() => void) | null {
  if (!opener) return null
  const err = (error && typeof error === "object" ? error : null) as FailureLike | null
  const ref = (err && err.ref) || null
  const code = err && isFailureCode(err.code) ? (err.code as string) : null
  const open = opener
  return () => { open({ ref, code, layer: err && err.layer }) }
}

/**
 * Make a line that already holds a failure's text open the status sheet when pressed — or,
 * given no error, stop doing so, because the same line says the next success too.
 */
export function bindFailureLine(element: HTMLElement | null | undefined, error?: unknown): void {
  if (!element) return
  const open = error ? failureOpener(error) : null
  try {
    element.onclick = open
    if (element.classList && typeof element.classList.toggle === "function") {
      element.classList.toggle("failure-open", !!open)
    }
    if (typeof element.setAttribute === "function" && typeof element.removeAttribute === "function") {
      if (open) element.setAttribute("title", strings.webFailTap)
      else element.removeAttribute("title")
    }
  } catch { /* the words are already on the line */ }
}
