// The overlays' part of the bridge: what the info sheet, the confirmation
// sheet and the toast need from the copied modules. Kept as its own file
// because the overlays arrived as a separate piece of work; bridge.ts
// re-exports all of it, and nothing outside legacy/ imports this file or the
// copied modules directly.
import { S } from "./js/core/state.js"
import { T } from "./js/core/i18n.js"
import { currentCloseability, currentCloseabilityBadge, currentCloseabilityLines, currentCloseabilityPlainReasons } from "./current-closeability.js"
export { failureSentence } from "../refusals/refusal-text.js"
import { confirmSpin, drawSpinner, setConfirmSpin as setConfirmSpinOriginal, spinPhase } from "./js/core/pixels.js"
import {
  closeabilityMoverText as closeabilityMoverTextOriginal,
  lostIfClosed as lostIfClosedOriginal,
  owedBadgeHTML as owedBadgeHTMLOriginal,
  suggestedReplyButtonHTML as suggestedReplyButtonHTMLOriginal,
} from "./js/view/derive.js"
import type { SessionRow, TaskRow } from "@clawdline/contract"
import { findSessionById, type SessionIdentityRow } from "../session/session-identity.ts"
import {
  projectSessionWorkState as projectSessionWorkStateTS,
  selfReportedPeerWaitCopy as selfReportedPeerWaitCopyTS,
  sessionStatusGlyphHTML as sessionStatusGlyphHTMLTS,
  sessionWorkStateHTML as sessionWorkStateHTMLTS,
} from "./session-derive.ts"

/** A session as the copied modules hold it: the wire row, loosely. */
export type LegacySession = Record<string, unknown> & { id: string }

export interface Closeable {
  state: string
  failedClosed: boolean
  reasons: { kind: string; code: string }[]
  block: unknown
}

/** Look up the published row for an id, or null when none or ambiguous. */
export const byId = (id: string | null | undefined): LegacySession | null =>
  findSessionById(id, (S as unknown as { sessions?: readonly SessionIdentityRow[] }).sessions) as LegacySession | null
export const closeabilityOf = currentCloseability as (s: unknown) => Closeable
export const workStateOf = (s: unknown): { state: string } =>
  projectSessionWorkStateTS(
    s as SessionRow | null | undefined,
    (S as unknown as { tasks?: readonly TaskRow[] }).tasks,
    (S as unknown as { sessions?: readonly SessionRow[] }).sessions,
  )
export const closeabilityLines = currentCloseabilityLines
/** Who clears what is standing in the way, in the reader's language, or "". */
export function closeabilityMover(s: unknown): string {
  const projected = currentCloseability(s) as Closeable & { block: { mover?: unknown } | null }
  if (projected.state === "safe") return ""
  return (closeabilityMoverTextOriginal as (mover: unknown) => string)(projected.block && projected.block.mover)
}
export const closeabilityPlainReasons = currentCloseabilityPlainReasons
export const closeabilityBadgeHTML = currentCloseabilityBadge
export const lostIfClosed = lostIfClosedOriginal as (id: string) => string[]
export const owedBadgeHTML = owedBadgeHTMLOriginal as (s: unknown) => string
export const selfReportedPeerWaitCopy = (s: unknown): string =>
  selfReportedPeerWaitCopyTS(s as SessionRow | null | undefined, T)
export const statusGlyphHTML = (icon: string, copy: string): string =>
  sessionStatusGlyphHTMLTS(icon, copy)
export const workStateBadgeHTML = (s: unknown): string =>
  sessionWorkStateHTMLTS(
    s as SessionRow | null | undefined,
    (S as unknown as { tasks?: readonly TaskRow[] }).tasks,
    (S as unknown as { sessions?: readonly SessionRow[] }).sessions,
    T,
  )
export const suggestedReplyButtonHTML = suggestedReplyButtonHTMLOriginal as (s: unknown, options: Record<string, unknown>) => string

/**
 * `setConfirmSpin` and the first draw `ActionConfirm.sync` gives it: the
 * confirmation's spinner joins the one clock every other spinner is on.
 */
export function setConfirmSpin(canvas: HTMLCanvasElement | null): void {
  setConfirmSpinOriginal(canvas)
  if (canvas) drawSpinner(confirmSpin, spinPhase)
}

/** The fields of the copied state object the overlays read. */
export const legacyState = S as unknown as {
  openId: string | null
  selectedId: string | null
  agent: unknown
  replyComposerIdentity?: unknown
}
