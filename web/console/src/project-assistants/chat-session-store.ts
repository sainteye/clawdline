import type { RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { Store } from "../reads/hooks"
import { BACKOFF } from "../session/transcript-follow.ts"
import { nextChatHead } from "./chat-head.ts"
import { placeTurn } from "./chat-items.ts"
import type { SendAttachments } from "./send-attachments"

/** One change to the activity line shown under a running turn. */
export type ActivityChange = { turn: string; text: string }

/** Applies activity changes in order; clearing a turn without a line keeps the same object. */
export function applyActivity(old: Record<string, string>, changes: readonly ActivityChange[]) {
  let next = old
  for (const { turn, text } of changes) {
    if (text) next = { ...next, [turn]: text }
    else if (next[turn]) next = { ...next, [turn]: "" }
  }
  return next
}

export interface ChatSessionSnapshot {
  data: W.ProjectAssistantGetResponse | null
  head: W.ProjectAssistantReadViewHead | null
  timeline: W.ProjectAssistantReadViewItem[]
  turns: W.ProjectAssistantReadTurnSummary[]
  activity: Record<string, string>
  snapshotActiveWork: W.ProjectAssistantWorkLink[]
  more: string
  error: string
  errorField: string | undefined
  reconnecting: boolean
  recoveryRequired: boolean
}

export interface ChatEventPageDelta {
  turns: readonly W.ProjectAssistantReadTurnSummary[]
  activity: readonly ActivityChange[]
}

export interface ChatReadFailureDirective {
  lock: boolean
  reconnecting: boolean
  surfaceError: boolean
  retry: boolean
}

/**
 * Single source of truth for one Bot chat's read/view state and cursors.
 *
 * Replaces the duplicated `useState` + `useRef` pairs (`data`/`currentData`,
 * `head`/`headRef`, `timeline`/`timelineRef`, `recoveryRequired`/`recovery`)
 * that `Chat.tsx` previously passed as 16 raw setters into `useChatRead`.
 */
export class ChatSessionStore implements Store<ChatSessionSnapshot> {
  private state: ChatSessionSnapshot
  private readonly listeners = new Set<() => void>()

  // Synchronous cursor & backoff fields read/written by the refresh loop.
  readonly epochRef: RefObject<string> = { current: "" }
  readonly lastSeqRef: RefObject<number> = { current: 0 }
  readonly callViewFrontierRef: RefObject<number> = { current: 0 }
  readonly retryDelayRef: RefObject<number> = { current: BACKOFF.firstMs }

  // Live refs kept in lockstep with `state` for async readers and legacy hooks.
  readonly dataRef: RefObject<W.ProjectAssistantGetResponse | null>
  readonly headRef: RefObject<W.ProjectAssistantReadViewHead | null>
  readonly timelineRef: RefObject<W.ProjectAssistantReadViewItem[]>
  readonly recoveryRef: RefObject<boolean>

  constructor(initialRecoveryRequired: boolean) {
    this.state = {
      data: null,
      head: null,
      timeline: [],
      turns: [],
      activity: {},
      snapshotActiveWork: [],
      more: "",
      error: "",
      errorField: undefined,
      reconnecting: false,
      recoveryRequired: initialRecoveryRequired,
    }
    this.dataRef = { current: null }
    this.headRef = { current: null }
    this.timelineRef = { current: [] }
    this.recoveryRef = { current: initialRecoveryRequired }
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  get(): ChatSessionSnapshot {
    return this.state
  }

  private commit(next: ChatSessionSnapshot): void {
    this.state = next
    this.dataRef.current = next.data
    this.headRef.current = next.head
    this.timelineRef.current = next.timeline
    this.recoveryRef.current = next.recoveryRequired
    for (const listener of this.listeners) listener()
  }

  /** Atomically apply a validated full snapshot read and clear recovery lock. */
  applySnapshot(
    page: W.ProjectAssistantReadViewResponse,
    fresh: W.ProjectAssistantGetResponse,
    rows: W.ProjectAssistantReadViewItem[],
  ): void {
    const snapshot = page.snapshot!
    this.epochRef.current = page.source_epoch
    this.lastSeqRef.current = page.head.event_frontier
    this.callViewFrontierRef.current = page.head.event_frontier
    this.commit({
      ...this.state,
      data: fresh,
      head: page.head,
      timeline: rows,
      turns: [...snapshot.pending_turns, ...(snapshot.last_turn ? [snapshot.last_turn] : [])],
      snapshotActiveWork: snapshot.active_work_links ?? [],
      more: page.next_cursor,
      error: "",
      recoveryRequired: false,
    })
  }

  /** Monotonically advance `head` and mirror bot/conversation/source onto `data`. */
  adoptHead(page: W.ProjectAssistantReadViewResponse): boolean {
    const before = this.state.head
    if (before && (page.head.event_frontier < before.event_frontier || page.head.bot_version < before.bot_version)) {
      return false
    }
    const nextHead = nextChatHead(before, page)
    const nextData = this.state.data
      ? {
          ...this.state.data,
          bot: page.snapshot?.bot ?? this.state.data.bot,
          conversation: page.head.conversation,
          source: page.source,
        }
      : null
    this.commit({ ...this.state, head: nextHead, data: nextData })
    return true
  }

  /** Atomically apply one incremental event page after fence verification. */
  applyEventPage(
    page: W.ProjectAssistantReadViewResponse,
    rows: W.ProjectAssistantReadViewItem[],
    effects: ChatEventPageDelta,
  ): void {
    const before = this.state.head
    const advanceHead = !before ||
      (page.head.event_frontier >= before.event_frontier && page.head.bot_version >= before.bot_version)
    const nextHead = advanceHead ? nextChatHead(before, page) : before
    const nextData = advanceHead && this.state.data
      ? {
          ...this.state.data,
          bot: page.snapshot?.bot ?? this.state.data.bot,
          conversation: page.head.conversation,
          source: page.source,
        }
      : this.state.data
    const nextTurns = effects.turns.length
      ? effects.turns.reduce((turns, next) => placeTurn(turns, next), this.state.turns)
      : this.state.turns
    const nextActivity = effects.activity.length
      ? applyActivity(this.state.activity, [...effects.activity])
      : this.state.activity
    this.lastSeqRef.current = page.next_seq
    this.callViewFrontierRef.current = page.has_more ? page.next_seq : page.head.event_frontier
    this.commit({
      ...this.state,
      data: nextData,
      head: nextHead,
      timeline: rows,
      turns: nextTurns,
      activity: nextActivity,
      error: "",
    })
  }

  /** Enter recovery lock: block writes until a full snapshot validates. */
  lockForRecovery(): void {
    this.commit({
      ...this.state,
      recoveryRequired: true,
      turns: [],
    })
  }

  /** Reset backoff and clear reconnecting banner after a healthy read. */
  markRecovered(): void {
    this.retryDelayRef.current = BACKOFF.firstMs
    if (!this.state.reconnecting) return
    this.commit({ ...this.state, reconnecting: false })
  }

  /**
   * Apply a classified read failure and advance exponential backoff when retryable.
   * Returns the delay (ms) to schedule if retryable, else null.
   */
  applyReadFailure(directive: ChatReadFailureDirective, errorCode?: string, errorField?: string): number | null {
    const next: ChatSessionSnapshot = {
      ...this.state,
      reconnecting: directive.reconnecting,
      ...(directive.lock ? { recoveryRequired: true, turns: [] } : {}),
      ...(directive.surfaceError
        ? { error: errorCode ?? "", errorField }
        : { error: "" }),
    }
    this.commit(next)
    if (!directive.retry) return null
    const delay = this.retryDelayRef.current
    this.retryDelayRef.current = Math.min(delay * 2, BACKOFF.maxMs)
    return delay
  }

  setError(code: string, field?: string): void {
    if (this.state.error === code && this.state.errorField === field) return
    this.commit({ ...this.state, error: code, errorField: field })
  }

  clearErrorCodeOnly(): void {
    if (this.state.error === "") return
    this.commit({ ...this.state, error: "" })
  }

  clearErrorAndField(): void {
    if (this.state.error === "" && this.state.errorField === undefined) return
    this.commit({ ...this.state, error: "", errorField: undefined })
  }

  adoptBot(bot: W.ProjectAssistantBot): void {
    if (!this.state.data) return
    this.commit({ ...this.state, data: { ...this.state.data, bot } })
  }

  replaceData(fresh: W.ProjectAssistantGetResponse): void {
    this.commit({ ...this.state, data: fresh })
  }

  clearHeadContextUsage(): void {
    const before = this.state.head
    if (!before?.context_usage) return
    this.commit({ ...this.state, head: { ...before, context_usage: undefined } })
  }

  prependTimeline(rows: W.ProjectAssistantReadViewItem[], nextMore?: string): void {
    this.commit({
      ...this.state,
      timeline: rows,
      ...(nextMore !== undefined ? { more: nextMore } : {}),
    })
  }

  setMore(more: string): void {
    if (this.state.more === more) return
    this.commit({ ...this.state, more })
  }
}

export interface ChatSendSnapshot {
  text: string
  quote: string
  busy: boolean
  sending: string | null
  localSend: string
  receipt: W.ProjectAssistantReceipt | null
  unknown: boolean
  draftDurable: boolean
  recoveringID: string
  paused: boolean
  retrying: string
  discardFailed: string
  pendingAttachments: Record<string, SendAttachments | null>
  journalRevision: number
  receiptCheckRevision: number
}

export interface ChatSendInitial {
  text: string
  quote: string
  busy: boolean
  sending: string | null
  receipt: W.ProjectAssistantReceipt | null
  unknown: boolean
  recoveringID: string
  paused: boolean
}

/**
 * Single source of truth for one Bot chat's composer draft, send flight,
 * receipt journal, and retry state.
 */
export class ChatSendStore implements Store<ChatSendSnapshot> {
  private state: ChatSendSnapshot
  private readonly listeners = new Set<() => void>()

  readonly retryInFlightRef: RefObject<boolean> = { current: false }
  readonly sendInFlightRef: RefObject<boolean> = { current: false }
  readonly sendBaselineSeqRef: RefObject<number> = { current: 0 }

  constructor(initial: ChatSendInitial) {
    this.state = {
      text: initial.text,
      quote: initial.quote,
      busy: initial.busy,
      sending: initial.sending,
      localSend: "",
      receipt: initial.receipt,
      unknown: initial.unknown,
      draftDurable: true,
      recoveringID: initial.recoveringID,
      paused: initial.paused,
      retrying: "",
      discardFailed: "",
      pendingAttachments: {},
      journalRevision: 0,
      receiptCheckRevision: 0,
    }
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  get(): ChatSendSnapshot {
    return this.state
  }

  private commit(patch: Partial<ChatSendSnapshot>): void {
    this.state = { ...this.state, ...patch }
    for (const listener of this.listeners) listener()
  }

  setText(text: string): void {
    if (this.state.text === text) return
    this.commit({ text })
  }

  setQuote(quote: string): void {
    if (this.state.quote === quote) return
    this.commit({ quote })
  }

  setDraft(text: string, quote: string): void {
    if (this.state.text === text && this.state.quote === quote) return
    this.commit({ text, quote })
  }

  setBusy(busy: boolean): void {
    if (this.state.busy === busy) return
    this.commit({ busy })
  }

  setSending(sending: string | null): void {
    if (this.state.sending === sending) return
    this.commit({ sending })
  }

  setReceipt(receipt: W.ProjectAssistantReceipt | null): void {
    this.commit({ receipt })
  }

  setUnknown(unknown: boolean): void {
    if (this.state.unknown === unknown) return
    this.commit({ unknown })
  }

  setDraftDurable(draftDurable: boolean): void {
    if (this.state.draftDurable === draftDurable) return
    this.commit({ draftDurable })
  }

  setRecoveringID(recoveringID: string): void {
    if (this.state.recoveringID === recoveringID) return
    this.commit({ recoveringID })
  }

  setPaused(paused: boolean): void {
    if (this.state.paused === paused) return
    this.commit({ paused })
  }

  setRetrying(retrying: string): void {
    if (this.state.retrying === retrying) return
    this.commit({ retrying })
  }

  setDiscardFailed(discardFailed: string): void {
    if (this.state.discardFailed === discardFailed) return
    this.commit({ discardFailed })
  }

  beginSend(id: string, submitted: string, baselineSeq: number): void {
    this.sendBaselineSeqRef.current = baselineSeq
    this.sendInFlightRef.current = true
    this.commit({ busy: true, sending: submitted, localSend: id, receipt: null })
  }

  finishSend(receipt: W.ProjectAssistantReceipt | null, unknown: boolean, accepted: boolean): void {
    this.commit({
      receipt,
      unknown,
      busy: false,
      ...(accepted ? {} : { sending: null }),
      journalRevision: this.state.journalRevision + 1,
    })
  }

  settleLeftSend(
    text: string,
    quote: string,
    receipt: W.ProjectAssistantReceipt | null,
    unknown: boolean,
    sending: string | null,
  ): void {
    this.commit({
      text,
      quote,
      receipt,
      unknown,
      busy: false,
      sending,
      journalRevision: this.state.journalRevision + 1,
    })
  }

  setPendingAttachment(key: string, value: SendAttachments | null): void {
    this.commit({ pendingAttachments: { ...this.state.pendingAttachments, [key]: value } })
  }

  deletePendingAttachment(key: string): void {
    if (!(key in this.state.pendingAttachments)) return
    const next = { ...this.state.pendingAttachments }
    delete next[key]
    this.commit({ pendingAttachments: next })
  }

  readonly updateBusy = (value: boolean | ((prev: boolean) => boolean)): void => {
    this.setBusy(typeof value === "function" ? value(this.state.busy) : value)
  }

  readonly updateReceipt = (
    value: W.ProjectAssistantReceipt | null | ((prev: W.ProjectAssistantReceipt | null) => W.ProjectAssistantReceipt | null),
  ): void => {
    this.setReceipt(typeof value === "function" ? value(this.state.receipt) : value)
  }

  readonly updateQuote = (value: string | ((prev: string) => string)): void => {
    this.setQuote(typeof value === "function" ? value(this.state.quote) : value)
  }

  repaintJournal(): void {
    this.commit({ journalRevision: this.state.journalRevision + 1 })
  }

  requestReceiptCheck(): void {
    this.commit({ receiptCheckRevision: this.state.receiptCheckRevision + 1 })
  }
}
