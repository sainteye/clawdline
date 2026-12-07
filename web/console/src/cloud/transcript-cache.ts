import type { TranscriptPage } from "@clawdline/contract"
import {
  AbandonedRead,
  TRANSCRIPT_EXPECT_MS,
  TRANSCRIPT_EXPECT_REREAD_MS,
  TRANSCRIPT_LINE_REREAD_MS,
  TRANSCRIPT_MAX_REUSE_MS,
  abandonable,
} from "./relay-read-helpers.ts"

export interface TranscriptFlight {
  control: AbortController
  promise: Promise<TranscriptPage>
  callers: number
}

export interface HeldTranscript {
  answer: TranscriptPage | null
  at: number
  rowKey: string
  line: string
  inflight: TranscriptFlight | null
  /** Ask the machine on the next read, whatever the row says: something was done to this session. */
  stale: boolean
  /** Until when a write's effect is awaited (`TRANSCRIPT_EXPECT_MS`), and the signature it is awaited against. */
  expectUntil: number
  expectFrom: string | null
}

export interface TranscriptReadRequest {
  session: string
  rowKey: string
  line: string
  fresh: boolean
  signal?: AbortSignal | null
  fetch: (held: TranscriptPage | null, signal: AbortSignal) => Promise<TranscriptPage>
}

export interface TranscriptReadResult {
  page: TranscriptPage
  reused: boolean
}

function waitForTranscript(flight: TranscriptFlight, signal?: AbortSignal | null): Promise<TranscriptPage> {
  flight.callers++
  return abandonable(flight.promise, signal, "transcript", () => {
    if (--flight.callers === 0) flight.control.abort()
  })
}

/**
 * Coalesces concurrent Cloud transcript reads and reuses recent answers while
 * the Session's inventory row has not moved, honoring post-write expectation
 * windows (`wrote`), `fresh` callers that cannot reuse an earlier in-flight
 * read, and reference-counted caller aborts.
 */
export class TranscriptReadCache {
  private readonly transcripts = new Map<string, HeldTranscript>()
  private readonly now: () => number

  constructor(now: () => number = () => Date.now()) {
    this.now = now
  }

  /**
   * Marks `session` stale after a write; unless the write was refused, opens
   * the short expectation window until the returned transcript signature moves.
   */
  wrote(session: string, outcome: "done" | "unknown" | "refused"): void {
    const held = this.transcripts.get(session) ?? this.hold(session)
    held.stale = true
    if (outcome === "refused") return
    held.expectUntil = this.now() + TRANSCRIPT_EXPECT_MS
    held.expectFrom = held.answer?.signature ?? null
  }

  async read(req: TranscriptReadRequest): Promise<TranscriptReadResult> {
    const { session, rowKey, line, fresh, signal } = req
    const now = this.now()
    let held = this.transcripts.get(session)
    const before = held?.inflight
    if (held && before?.control.signal.aborted) held.stale = true

    // A read already on its way is shared — unless the caller must see an
    // answer asked after it asked (`fresh`), which that one may predate.
    if (before && !before.control.signal.aborted) {
      if (!fresh) return { page: await waitForTranscript(before, signal), reused: true }
      await abandonable(before.promise.catch(() => undefined), signal, "transcript")
      held = this.transcripts.get(session)
      // One asked after this caller asked may be shared: it cannot predate it.
      const newer = held?.inflight
      if (newer && newer !== before && !newer.control.signal.aborted) {
        return { page: await waitForTranscript(newer, signal), reused: true }
      }
    }

    const reused = this.reusableAnswer(held, rowKey, line, fresh, now)
    if (reused) return { page: reused, reused: true }

    if (signal?.aborted) throw new AbandonedRead("transcript")
    const entry: HeldTranscript = held ?? this.hold(session)
    const control = new AbortController()
    const promise = req.fetch(entry.answer, control.signal).then((page) => {
      if (control.signal.aborted) throw new AbandonedRead("transcript")
      entry.answer = page
      entry.at = this.now()
      entry.rowKey = rowKey
      entry.line = line
      entry.stale = false
      if (entry.expectUntil && page.signature !== entry.expectFrom) entry.expectUntil = 0
      return page
    }).finally(() => {
      if (entry.inflight?.promise !== promise) return
      entry.inflight = null
      if (control.signal.aborted) entry.stale = true
    })
    const flight: TranscriptFlight = { control, promise, callers: 0 }
    entry.inflight = flight
    return { page: await waitForTranscript(flight, signal), reused: false }
  }

  private reusableAnswer(
    held: HeldTranscript | undefined,
    rowKey: string,
    line: string,
    fresh: boolean,
    now: number,
  ): TranscriptPage | null {
    if (!held?.answer || fresh || held.stale) return null
    const expecting = held.expectUntil > now && (held.answer.signature ?? null) === held.expectFrom
    if (expecting) {
      if (rowKey === held.rowKey && now - held.at < TRANSCRIPT_EXPECT_REREAD_MS) {
        return held.answer
      }
      return null
    }
    const age = now - held.at
    const moved = rowKey !== held.rowKey
    const lineMoved = line !== held.line
    // A native user echo is delivery, not the completed model reply. Native
    // pages have no terminal line whose movement invalidates this cache.
    const native = held.answer.evidence === "structured" && held.answer.signature?.startsWith("acp:")
    if (native) {
      return !moved && age < TRANSCRIPT_EXPECT_REREAD_MS ? held.answer : null
    }
    if (!moved && age < TRANSCRIPT_MAX_REUSE_MS && !(lineMoved && age >= TRANSCRIPT_LINE_REREAD_MS)) {
      return held.answer
    }
    return null
  }

  private hold(session: string): HeldTranscript {
    const entry: HeldTranscript = {
      answer: null,
      at: 0,
      rowKey: "",
      line: "",
      inflight: null,
      stale: false,
      expectUntil: 0,
      expectFrom: null,
    }
    this.transcripts.set(session, entry)
    return entry
  }
}
