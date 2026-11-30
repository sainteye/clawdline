import { messageSender, type MessageSenderView } from "./message-source.js"
import { useBrowserActivity } from "./BrowserActivity.js"
import { playbookCardText } from "./playbook-run.js"
import { LazyEntryBody } from "./LazyEntryBody.js"
import { catalogWord } from "../catalog.js"
import { assistantLabel, assistantProtocolOwned, assistantTurnIncomplete, assistantTurnFailureCode, assistantTurnFailureWord } from "./antigravity-ui.js"
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type MouseEvent,
  type ClipboardEvent,
  type ReactElement,
} from "react"
import type {
  SessionAgent,
  SessionRow,
  TranscriptActivity,
  TranscriptAction,
  TranscriptEntry,
  TranscriptFileChange,
  TranscriptPage,
  TranscriptPlanStep,
} from "@clawdline/contract"
import { client, readWithConnectionRetry } from "../client.js"
import { RefusalError } from "@clawdline/core"
import { usePoll } from "../useFleet.js"
import type { ReadReason } from "../poll.js"
import {
  appendedReadFrom,
  BACKOFF,
  BLIND_MS,
  FOLLOW_FAST_MS,
  FOLLOW_WINDOW_MS,
  followingNow,
  joinAppended,
  olderTranscriptPage,
  readOlderRecovering,
  nativeHistoryChanged,
  readableTranscriptHistory,
  SAFETY_MS,
  TRAIL_MS,
  transcriptPace,
} from "./transcript-follow.js"
import { sharedTranscripts } from "./transcript-share.js"
import * as L from "../legacy/bridge.js"
import { ArtifactTiles, artifactTilesHTML, artifactsKey, type PictureSource } from "../legacy/images-bridge.js"
import { byteWords, nextWord } from "../next-strings.js"
import type { PendingSend } from "./pending.js"
import { pendingFailureCanRetry, pendingFailureSentence } from "./pending-copy.js"
import { outcomeOf, sitsUnsubmitted, waitsOnQuestion } from "./outcome.js"
import { INTERRUPTED } from "./persist.js"
import { enter, look, pendingSends, resend, sendQueued, steerQueued } from "./send.js"
import { turnPendingSpinners } from "./spinners.js"
import { elapsedWords } from "./working-clock.js"
import "./pending.css"
import "./working-line.css"
import { conversationNotStarted } from "./readiness.js"
import { availableTranscript, TRANSCRIPT_SLOW_MS, transcriptShow } from "./transcript-trouble.js"
import { agentReportIdentity } from "./agent-report.js"
import "./agent-report.css"
import "./lightbox-steps.css"
import "./transcript-error.css"
import "./activity.css"
import { atNewest, jumpOffered } from "./jump.js"
import { joinTranscript, pendingHistoryPages } from "./history.js"
import { FlingGuard, HistoryFill, firstFillCover, heldReadingTop, historyAdvanced, holdReadingPlace } from "./history-fill.js"
import { recordSendDiagnostic } from "../cloud/install.js"
import "./jump.css"
import "./history.css"
import "./notice-leftovers.css"
import "./coordination-notice.css"
import { VideoCards } from "./VideoCards.js"
import { ToolOutput, ToolResult, foldsToolOutput } from "./ToolResult.js"
import { AsyncQuestion } from "./AsyncQuestion.js"
import { NativeToolRun, nativeRunLength } from "./NativeToolActivity.js"
import { useNow, useRead } from "../reads/hooks.js"
import { ToolRow, ToolRunToggle } from "./ToolPresentation.js"
import { transcriptSkillCards, useSessionSkills } from "./SkillUse.js"

/*
 * The transcript pane, drawn as `view/transcript.js` draws it.
 *
 * Every element, class and attribute below is the original's — `.entry`,
 * `.who > .speaker + time`, `.body`, `.entry.toolrow`, `.entry.folded > .pill`,
 * `.entry.ask`, `.entry.patch`, `.entry.plan`, `.entry.activity`,
 * `.entry.clawdline-notice` — because `legacy/transcript.css` styles those
 * names and no others. The functions keep the original's names (`worthDrawing`,
 * `runHTML`, `askOf`, `patchHTML`…) so each can be read beside the one it
 * replicates, and the wire is the original's too: `entries` with `role`,
 * `text`, `tool`, `at`, `fileChanges`, `plan`, `activity`, `notice`, `source`.
 * A provider hand-back adds `role: agent`; its `source` joins the same agent
 * id the work tree shows, rather than being drawn as the person.
 *
 * Pictures are the original's too: an assistant turn or a Clawdline message
 * with `artifacts` carries `artifactTilesHTML`'s static tiles, numbered into one
 * queue in the order they are drawn, and `legacy/images-bridge.ts` connects them
 * after the draw with the original's own `transcript-images.js`.
 *
 * The composer's pending turns are the original's `.entry.pending`, at the
 * newest end, one per message this page sent and has not read back yet
 * (`pending.ts`, which says where they differ from the original's).
 */

/** Same as the original's `limit=200`, so both panes are reading the same stretch. */
const LIMIT = 200
/**
 * A provider subagent's page is read by its own entry in the row's `agents`:
 * its `at` is when that agent's record last grew, so it is read when that or
 * its state moves and on the safety pace otherwise (`transcript-follow.ts`).
 * An agent the row does not list, or lists with no time, is read on the old
 * pace.
 */
const AGENT_POLL_MS = BLIND_MS

/** The mark an `AskUserQuestion` call's text starts with. */
const ASK_MARK = "\u0001ask\u0001"

interface Question {
  header: string
  text: string
  multi: boolean
  options: { label: string; note: string }[]
}

/** One entry as the wire has it, with its questions read once. */
type Entry = TranscriptEntry & { ask?: Question[] | null }

type Block =
  | { kind: "native"; rows: Entry[] }
  | { kind: "entry"; rows: Entry[] }
  | { kind: "run"; rows: Entry[]; live: boolean }
  | { kind: "explored"; rows: Entry[] }
  | { kind: "ask"; rows: Entry[] }

type Toggle = (key: string, defaultOpen?: boolean) => void

interface EarlierPages {
  base: TranscriptPage
  // Newest older page first; rendering reverses this order.
  pages: TranscriptPage[]
}

interface TranscriptProps extends MessageSenderView {
  id: string
  activityScope: string
  row?: SessionRow
  agentId?: string
  onAgent?: (id: string) => void
  onOpenTerminal?: () => void
}

export function Transcript(props: TranscriptProps) {
  return <TranscriptFrame key={`${props.id}:${props.agentId ?? ""}`} {...props} />
}

function TranscriptFrame(props: TranscriptProps) {
  const [filling, setFilling] = useState(true)
  const [cover] = useState(firstFillCover)
  const onFilling = useCallback((next: boolean) => setFilling(cover(next)), [cover])
  return <div className="tx-history-wrap" aria-busy={filling}>
    {filling && <div className="tx-history-loading"><Skeleton /></div>}
    <div className="tx-history-body" style={{ visibility: filling ? "hidden" : undefined }} aria-hidden={filling || undefined}>
      <TranscriptOf {...props} onFilling={onFilling} />
    </div>
  </div>
}

function transcriptOnScreen(): boolean {
  const scroll = document.getElementById("tx-scroll")
  return !!scroll?.getClientRects().length && getComputedStyle(scroll).visibility === "visible"
}

function useTranscriptPollRead(readPage: (why: ReadReason, signal: AbortSignal) => Promise<TranscriptPage>) {
  const readControl = useRef<AbortController | null>(null)
  useEffect(() => () => readControl.current?.abort(), [readPage])
  return useCallback((why: ReadReason) => {
    const control = new AbortController()
    readControl.current = control
    return readWithConnectionRetry((signal) => readPage(why, signal), transcriptOnScreen, { signal: control.signal })
      .finally(() => { if (readControl.current === control) readControl.current = null })
  }, [readPage])
}

async function readAppendedTranscript(id: string, was: TranscriptPage, from: number, signal: AbortSignal): Promise<TranscriptPage | null> {
  try {
    const page = availableTranscript(await client.transcriptAfter(id, LIMIT, from, was.signature, signal))
    signal.throwIfAborted()
    return joinAppended(was, page)
  } catch (err) {
    // A cursor the daemon refuses falls back to the whole page.
    if (signal.aborted || !(err instanceof RefusalError)) throw err
    return null
  }
}

function TranscriptOf({ id, row, agentId, onAgent, onFilling, activityScope, onOpenTerminal, ...senderView }: TranscriptProps & { onFilling: (filling: boolean) => void }) {
  // The page last read, and whether the pane is on its fast pace: the read
  // asks only for what was appended to it unless this is the safety read of
  // the whole page (`transcript-follow.ts`).
  const heldPage = useRef<TranscriptPage | null>(null)
  const readEpoch = useRef(0)
  const [restartedPage, setRestartedPage] = useState<TranscriptPage | null>(null)
  const fast = useRef(false)
  const readPage = useCallback(
    async (why: ReadReason, signal: AbortSignal): Promise<TranscriptPage> => {
      if (agentId) return availableTranscript(await client.agentTranscript(id, agentId, LIMIT, undefined, signal))
      const epoch = readEpoch.current
      const was = heldPage.current
      const from = appendedReadFrom(was, why, fast.current)
      if (was && from !== null) {
        const joined = await readAppendedTranscript(id, was, from, signal)
        signal.throwIfAborted()
        if (epoch !== readEpoch.current) {
          if (heldPage.current) return heldPage.current
          throw Object.assign(new Error(nextWord("transcriptEarlierFailed")), { code: "read_aborted" })
        }
        if (joined) { setRestartedPage(null); return (heldPage.current = joined) }
      }
      const page = availableTranscript(await client.transcript(id, LIMIT, undefined, undefined, signal))
      signal.throwIfAborted()
      if (epoch !== readEpoch.current) {
        if (heldPage.current) return heldPage.current
        throw Object.assign(new Error(nextWord("transcriptEarlierFailed")), { code: "read_aborted" })
      }
      if (nativeHistoryChanged(was, page)) {
        readEpoch.current++
        const scroll = document.getElementById("tx-scroll")
        if (scroll) olderAnchor.current = { top: scroll.scrollTop, height: scroll.scrollHeight }
        setEarlier(null)
      }
      heldPage.current = page
      setRestartedPage(null)
      return page
    },
    [id, agentId],
  )
  const read = useTranscriptPollRead(readPage)
  const pendingVersion = useSyncExternalStore(pendingSends.subscribe, pendingSends.getVersion)
  const cards = agentId ? [] : pendingSends.of(id)
  const session = useSession(id, row)
  // The role's Skill use, as cards at their receipts' times (SkillUse.tsx).
  const skillState = useSessionSkills(agentId ? null : session)
  const browserCards = useBrowserActivity(agentId ? undefined : session?.sessionId, activityScope)
  const nativeSendAt = useRef(0)
  const cardSendAt = cards.reduce((at, card) => (card.state !== "failed" && card.sentAt > at ? card.sentAt : at), 0)
  // A native echo removes the delivery card before the reply exists. Keep the
  // same bounded follow window for that reply instead of waiting for a tty tick.
  if (assistantProtocolOwned(session ?? null)) nativeSendAt.current = Math.max(nativeSendAt.current, cardSendAt)
  const newestSendAt = Math.max(cardSendAt, nativeSendAt.current)
  const following = cards.some((card) => card.state !== "failed") ||
    nativeSendAt.current > 0 && Date.now() - nativeSendAt.current < FOLLOW_WINDOW_MS
  // The fast pace ends FOLLOW_WINDOW_MS after the newest send; this draw is
  // what moves the pace back when it does.
  const [, setPaceClock] = useState(0)
  useEffect(() => {
    if (!following) return
    // Each change of pace — the first stretch ending, then the window — is a
    // draw of its own.
    const timers = [FOLLOW_FAST_MS, FOLLOW_WINDOW_MS]
      .map((end) => newestSendAt + end - Date.now())
      .filter((left) => left > 0)
      .map((left) => setTimeout(() => setPaceClock((n) => n + 1), left + 50))
    return () => timers.forEach(clearTimeout)
  }, [following, newestSendAt])
  const agentRow = agentId ? session?.agents?.find((agent) => agent.id === agentId) : undefined
  const agentTimed = !!agentRow && agentRow.at > 0
  const pace = agentId ? (agentTimed ? SAFETY_MS : AGENT_POLL_MS)
    : transcriptPace({ following, newestSendAt, now: Date.now(), rowTimed: typeof session?.activity?.at === "number", working: session?.state === "working" })
  fast.current = !agentId && followingNow({ following, newestSendAt, now: Date.now(), working: session?.state === "working" })
  const poll = usePoll<TranscriptPage>(read, pace, agentId ? {} : { backoff: BACKOFF })
  const { error } = poll
  const data = restartedPage ?? poll.data
  const initialReadAt = useRef(Date.now())
  const [retrying, setRetrying] = useState(false)
  const [, slowReadClock] = useState(0)
  const waitingSince = poll.failingSince === null
    ? poll.pending ? initialReadAt.current : null
    : data ? poll.failingSince : Math.min(initialReadAt.current, poll.failingSince)
  useEffect(() => {
    if (waitingSince === null) return
    const left = TRANSCRIPT_SLOW_MS - (Date.now() - waitingSince)
    if (left <= 0) return
    const timer = setTimeout(() => slowReadClock(n => n + 1), left)
    return () => clearTimeout(timer)
  }, [waitingSince])
  useEffect(() => { if (!poll.reading) setRetrying(false) }, [poll.reading])
  const retryRead = () => { setRetrying(true); poll.retry() }
  // The row says the record grew, or the session changed what it is doing:
  // read what was appended now, and once more a little after the last such
  // change, because the row's time is in whole seconds.
  const rowMoved = agentId
    ? agentRow && agentTimed ? `${agentRow.at}:${agentRow.state}` : ""
    : `${session?.activity?.at ?? ""}:${session?.activity?.reply_at ?? ""}:${session?.state ?? ""}`
  const rowSeen = useRef(rowMoved)
  const { poke } = poll
  useEffect(() => {
    if (rowMoved === rowSeen.current) return
    rowSeen.current = rowMoved
    poke()
    const trail = setTimeout(poke, TRAIL_MS)
    return () => clearTimeout(trail)
  }, [rowMoved, poke])
  // The "my messages" sheet reads these same entries instead of its own poll.
  useEffect(() => {
    if (agentId || !data) return
    sharedTranscripts.publish(id, data)
  }, [agentId, id, data])
  useEffect(() => () => sharedTranscripts.forget(id), [id])
  // A read nobody answered waits out its quiet stretch before it is news
  // (`transcript-trouble.ts`); until then the skeleton, or the entries already
  // read, stay as they are.
  // Count elapsed failure time only when another read actually fails. A timer
  // redraw or the next request starting cannot turn a still-pending recovery
  // into an error just before that request succeeds.
  const failingForMs = useMemo(() => poll.failingSince === null ? 0 : Date.now() - poll.failingSince,
    [poll.failures, poll.failingSince])
  const show = transcriptShow({
    hasData: !!data,
    failureKind: poll.failureKind,
    failures: poll.failures,
    failingForMs,
    failure: poll.failure,
    waitingForMs: waitingSince === null ? 0 : Date.now() - waitingSince,
    retrying,
  })
  // Each read settles the cards it confirms before it is painted, so the turn
  // and the card standing for it are never on screen together.
  useLayoutEffect(() => {
    if (data && !agentId) pendingSends.reconcile(id, data.entries, Date.now())
  }, [data, id, agentId])
  useLayoutEffect(() => {
    if (!agentId && session?.assistant === "codex" && session.state === "waiting") {
      pendingSends.settleModelPicker(id, session.menu?.question ?? "")
    }
  }, [agentId, id, pendingVersion, session?.assistant, session?.state, session?.menu?.question])
  // The cards' spinners turn on the page's one clock, drawn once now so they
  // have their size before the clock's next tick.
  useLayoutEffect(turnPendingSpinners)
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const [earlier, setEarlier] = useState<EarlierPages | null>(null)
  const [olderLoading, setOlderLoading] = useState(false)
  const [olderError, setOlderError] = useState<string | null>(null)
  // One background reread at a time, only for retained unfinished tool pages.
  // Their exact upper cursor preserves the held window while the tail moves.
  const olderRefreshBusy = useRef(false)
  const olderRefreshFailed = useRef("")
  // effect-exception(edited-state): Unfinished older history pages are reread and merged into the held paged window while keeping the reading place.
  useEffect(() => {
    if (agentId || !data || !earlier || olderRefreshBusy.current || olderRefreshFailed.current === data.signature) return
    const pending = pendingHistoryPages(earlier, data)
    if (!pending.length) return
    olderRefreshBusy.current = true
    const epoch = readEpoch.current
    void (async () => {
      const fresh = new Map<number, TranscriptPage>()
      try {
        for (const page of pending) {
          const updated = await client.transcript(id, LIMIT, page.readBefore, page.signature)
          if (!alive.current || epoch !== readEpoch.current) return
          if (!readableTranscriptHistory(updated) || nativeHistoryChanged(page, updated)) return
          fresh.set(page.readBefore!, { ...updated, entries: joinTranscript(page.entries, updated.entries), nextBefore: page.nextBefore, readBefore: page.readBefore })
        }
      } catch {
        // The normal next revision can try again; a failed read never loops.
        olderRefreshFailed.current = data.signature
      } finally {
        olderRefreshBusy.current = false
      }
      if (!alive.current || epoch !== readEpoch.current || !fresh.size) return
      const scroll = document.getElementById("tx-scroll")
      if (scroll) olderAnchor.current = { top: scroll.scrollTop, height: scroll.scrollHeight }
      setEarlier((was) => was ? {
        base: fresh.get(was.base.readBefore ?? 0) ?? was.base,
        pages: was.pages.map((page) => fresh.get(page.readBefore ?? 0) ?? page),
      } : was)
    })()
  }, [agentId, data, earlier, id])
  const olderBusy = useRef(false)
  const historyFill = useRef(new HistoryFill())
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => { alive.current = false }
  }, [])
  const olderAnchor = useRef<{ top: number; height: number } | null>(null)
  // Whether the reader's last gesture on the conversation was a finger, so the
  // place they were reading survives an iOS fling (`holdReadingPlace`).
  const touching = useRef(false)
  // The rest of a wheel fling that was running when an older page landed.
  const fling = useRef(new FlingGuard())
  // The list row's spinner and live line, repeated under the conversation's
  // newest end, where the reader's eye already is. Only the session's own
  // transcript: a provider subagent's page is not what the row's state is about.
  const working = !agentId && !!session && L.workState(session).state === "working"
  const heavyWork = !agentId ? session?.heavy_work : null
  const entries = useMemo<Entry[]>(() => {
    if (!data) return []
    if (!earlier) return data.entries.map((e) => ({ ...e }))
    const retained = [...earlier.pages].reverse().flatMap((page) => page.entries).concat(earlier.base.entries)
    return joinTranscript(retained, data.entries).map((e) => ({ ...e }))
  }, [data, earlier])
  const hasReadableEntries = !!data && readableTranscriptHistory(data) && entries.length > 0
  useLayoutEffect(() => {
    // The latest page can be read while earlier pages fill the viewport.
    if (hasReadableEntries) onFilling(false)
  }, [hasReadableEntries, onFilling])
  // `S.newestFirst` and `S.assistantIcons`, read on every draw as the original
  // reads them, and a draw of their own when either changes.
  const newestFirst = useSyncExternalStore(L.subscribeSettings, L.settingsNewestFirst)
  const icons = useSyncExternalStore(L.subscribeSettings, L.settingsAssistantIcons)
  const olderHeld = olderTranscriptPage(data, earlier)
  const olderCursor = olderHeld?.nextBefore
  const loadOlder = useCallback(async (automatic = false) => {
    if (!olderCursor || olderBusy.current || !data || !olderHeld) return
    olderBusy.current = true
    historyFill.current.begin(automatic)
    onFilling(true)
    setOlderLoading(true)
    setOlderError(null)
    const scroll = document.getElementById("tx-scroll")
    let base = earlier?.base ?? data
    let epoch = readEpoch.current
    let requestedCursor = olderCursor
    try {
      const page = agentId
        ? await client.agentTranscript(id, agentId, LIMIT, olderCursor)
        : await readOlderRecovering(olderHeld,
          (before, revision) => {
            requestedCursor = before
            return client.transcript(id, LIMIT, before, revision)
          },
          async () => availableTranscript(await client.transcript(id, LIMIT)),
          (newest) => {
            if (!alive.current) return
            readEpoch.current++
            epoch = readEpoch.current
            heldPage.current = newest
            setEarlier(null)
            if (scroll) olderAnchor.current = { top: scroll.scrollTop, height: scroll.scrollHeight }
            if (newest) { base = newest; setRestartedPage(newest) }
          })
      if (!alive.current || epoch !== readEpoch.current) return
      if (!page) return
      if (!historyAdvanced(requestedCursor, page.nextBefore)) {
        setOlderError(nextWord("transcriptEarlierStalled"))
        return
      }
      if (!readableTranscriptHistory(page)) throw new Error(page.note || "Earlier conversation could not be read")
      if (scroll) olderAnchor.current = { top: scroll.scrollTop, height: scroll.scrollHeight }
      setEarlier((was) => ({ base: was?.base ?? base, pages: [...(was?.pages ?? []), page] }))
    } catch (error) {
      if (!alive.current || epoch !== readEpoch.current) return
      setOlderError(L.failureSentence(error, nextWord("transcriptEarlierFailed")))
    } finally {
      olderBusy.current = false
      if (alive.current) setOlderLoading(false)
    }
  }, [agentId, data, earlier, id, olderCursor, olderHeld, onFilling])
  // Empty raw-record windows and compact tool groups may leave no scrollbar.
  // Fill after layout without requiring a scroll gesture. The per-opening
  // budget survives polling and resizes; only the person can restart it.
  // effect-exception(other): DOM measurement that loads older history when the window has no scrollbar.
  useEffect(() => {
    const scroll = document.getElementById("tx-scroll")
    const box = document.getElementById("tx")
    if (!scroll || !box || !data || !readableTranscriptHistory(data)) {
      onFilling(show === "loading")
      return
    }
    let frame = 0
    const fill = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        if (olderBusy.current) return
        const body = box.querySelector(".tx-history-body")
        const style = getComputedStyle(scroll)
        const viewportHeight = scroll.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom)
        if (historyFill.current.needed({
          cursor: olderCursor, contentHeight: body?.getBoundingClientRect().height ?? 0, viewportHeight,
          loading: false, failed: !!olderError || show === "failure",
        })) {
          onFilling(true)
          void loadOlder(true)
        } else onFilling(false)
      })
    }
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(fill)
    observer?.observe(scroll)
    observer?.observe(box)
    fill()
    return () => { observer?.disconnect(); cancelAnimationFrame(frame) }
  }, [data, earlier, olderCursor, olderError, olderLoading, show, loadOlder, onFilling])
  useLayoutEffect(() => {
    const anchor = olderAnchor.current
    if (!anchor) return
    olderAnchor.current = null
    const scroll = document.getElementById("tx-scroll")
    if (!scroll) return
    holdReadingPlace(scroll, heldReadingTop(anchor, scroll.scrollHeight, newestFirst), touching.current)
    fling.current.held(performance.now())
  }, [earlier, restartedPage, newestFirst])
  const hasData = !!data
  useEffect(() => {
    const scroll = document.getElementById("tx-scroll")
    if (!scroll) return
    const finger = () => { touching.current = true }
    const pointer = (event: PointerEvent) => { touching.current = event.pointerType === "touch" }
    const wheel = (event: WheelEvent) => {
      touching.current = false
      const towardOlder = order.current ? event.deltaY > 0 : event.deltaY < 0
      if (fling.current.swallow(performance.now(), towardOlder)) event.preventDefault()
    }
    scroll.addEventListener("touchstart", finger, { passive: true })
    scroll.addEventListener("pointerdown", pointer, { passive: true })
    scroll.addEventListener("wheel", wheel, { passive: false })
    return () => {
      scroll.removeEventListener("touchstart", finger)
      scroll.removeEventListener("pointerdown", pointer)
      scroll.removeEventListener("wheel", wheel)
    }
  }, [hasData])
  // effect-exception(other): Scroll listeners that load older history as the reader approaches the top.
  useEffect(() => {
    const scroll = document.getElementById("tx-scroll")
    if (!scroll || !olderCursor) return
    let touched = false
    const gesture = () => { touched = true }
    const approach = () => {
      if (!touched || olderBusy.current || olderError) return
      const distance = newestFirst
        ? scroll.scrollHeight - scroll.clientHeight - scroll.scrollTop
        : scroll.scrollTop
      if (distance < scroll.clientHeight * 0.75) {
        touched = false
        void loadOlder()
      }
    }
    scroll.addEventListener("wheel", gesture, { passive: true })
    scroll.addEventListener("touchstart", gesture, { passive: true })
    scroll.addEventListener("pointerdown", gesture, { passive: true })
    scroll.addEventListener("keydown", gesture)
    scroll.addEventListener("scroll", approach, { passive: true })
    return () => {
      scroll.removeEventListener("wheel", gesture)
      scroll.removeEventListener("touchstart", gesture)
      scroll.removeEventListener("pointerdown", gesture)
      scroll.removeEventListener("keydown", gesture)
      scroll.removeEventListener("scroll", approach)
    }
  }, [loadOlder, newestFirst, olderCursor, olderError])

  // `artifactRenderQueue`: every picture this draw shows, in the order it is
  // drawn, rebuilt on every draw. The tiles are connected after the draw.
  const tiles = useRef<ArtifactTiles | null>(null)
  tiles.current ??= new ArtifactTiles()
  const queue = useRef<NonNullable<TranscriptEntry["artifacts"]>>([])
  queue.current = []
  useEffect(() => {
    tiles.current?.settle(document.getElementById("tx"), queue.current, id)
  })
  useEffect(() => () => tiles.current?.release(), [])

  // `settleTranscript`: a read whose signature is new is drawn, and if the
  // reader was at the bottom before it was drawn they are put back there. A
  // reader who scrolled up stays where they are. A fresh session starts empty,
  // which is the bottom, so it opens at the bottom — its newest entry, or its
  // oldest when it reads newest first, as there.
  //
  // "Where they are" is the number: the original replaces every node, which
  // leaves the browser's scroll anchoring nothing to hold, so a turn arriving
  // above the reader pushes what they were reading down. React keeps the
  // nodes and the browser would hold them still, so the number is put back.
  // A card arriving, changing or going is a new draw too: a reader at the
  // bottom when they pressed Send stays there to watch it.
  const pendingSignature = cards.map((card) => card.token + ":" + card.state).join(",")
  const drawnSignature =
    !data ? undefined : data.signature ? data.signature + "|" + pendingSignature + (working ? "|working" : "") : null
  const shownSignature = useRef<string | null | undefined>(undefined)
  const stick = useRef(false)
  const held = useRef(0)
  // The way back to the newest end (`jump.ts`). `fresh` is something drawn
  // there while the reader was away from it; `chasing` is a jump still on its
  // way, so a draw landing during the smooth scroll goes on to the end instead
  // of holding the reader wherever the scroll had got to.
  const [jump, setJump] = useState({ shown: false, fresh: false })
  const fresh = useRef(false)
  const chasing = useRef(false)
  const order = useRef(newestFirst)
  order.current = newestFirst
  const measure = useCallback(() => {
    const el = document.getElementById("tx-scroll")
    if (!el) return
    if (atNewest(el, order.current)) {
      fresh.current = false
      chasing.current = false
    }
    const shown = jumpOffered(el, order.current, fresh.current)
    const isFresh = fresh.current
    setJump((was) => (was.shown === shown && was.fresh === isFresh ? was : { shown, fresh: isFresh }))
  }, [])
  if (drawnSignature !== undefined && (drawnSignature === null || drawnSignature !== shownSignature.current)) {
    stick.current = atBottom()
    held.current = scrollTop()
  }
  useLayoutEffect(() => {
    if (drawnSignature === undefined) return
    if (drawnSignature !== null && drawnSignature === shownSignature.current) return
    const arriving = drawnSignature !== null && shownSignature.current !== undefined
    shownSignature.current = drawnSignature
    if (chasing.current) toNewest(newestFirst)
    else if (stick.current) toBottom()
    else toScrollTop(held.current)
    const el = document.getElementById("tx-scroll")
    if (arriving && el && !atNewest(el, newestFirst)) fresh.current = true
    measure()
  }, [data, drawnSignature])

  // Chrome activity arrives on its own feed and can extend the transcript
  // without changing its signature. Keep the newest end pinned if the
  // reader was there before inserting the cards.
  const shownBrowserCards = useRef(browserCards)
  const browserCardsChanged = shownBrowserCards.current !== browserCards &&
    (shownBrowserCards.current.length > 0 || browserCards.length > 0)
  const browserScroll = data && browserCardsChanged ? document.getElementById("tx-scroll") : null
  const previousHeight = browserScroll && atNewest(browserScroll, newestFirst) ? browserScroll.scrollHeight : null
  useLayoutEffect(() => {
    shownBrowserCards.current = browserCards
    if (browserScroll && previousHeight !== null && previousHeight !== browserScroll.scrollHeight) {
      toNewest(newestFirst)
      measure()
    }
  }, [browserCards, browserScroll, measure, newestFirst, previousHeight])

  // The button follows the reader's scrolling, and the conversation growing
  // or a fold opening under them; a hand on the wheel or the glass stops a
  // jump still on its way.
  useEffect(() => {
    const el = document.getElementById("tx-scroll")
    const box = document.getElementById("tx")
    if (!el) return
    let frame = 0
    const onScroll = () => {
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        measure()
      })
    }
    const stop = () => {
      chasing.current = false
    }
    el.addEventListener("scroll", onScroll, { passive: true })
    el.addEventListener("wheel", stop, { passive: true })
    el.addEventListener("touchstart", stop, { passive: true })
    el.addEventListener("keydown", stop)
    const resized = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(onScroll)
    resized?.observe(el)
    if (box) resized?.observe(box)
    measure()
    return () => {
      if (frame) cancelAnimationFrame(frame)
      el.removeEventListener("scroll", onScroll)
      el.removeEventListener("wheel", stop)
      el.removeEventListener("touchstart", stop)
      el.removeEventListener("keydown", stop)
      resized?.disconnect()
    }
  }, [measure])
  useEffect(measure, [measure, newestFirst])
  const jumpToNewest = () => {
    const el = document.getElementById("tx-scroll")
    if (!el) return
    chasing.current = true
    const end = newestFirst ? 0 : el.scrollHeight - el.clientHeight
    const still = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches
    if (still) return toNewest(newestFirst)
    // Many screens away, the glide would take a second of scrolling past
    // things nobody asked to see: arrive a screen short and glide the rest,
    // which still says which way the page went.
    if (Math.abs(end - el.scrollTop) > el.clientHeight * 1.5) {
      el.scrollTop = newestFirst ? end + el.clientHeight : end - el.clientHeight
    }
    el.scrollTo({ top: end, behavior: "smooth" })
  }

  // `toggleOrder`: the transcript is drawn the other way round and goes back to
  // its top — whoever turned it over, the settings row or `r`.
  const drawnOrder = useRef(newestFirst)
  useLayoutEffect(() => {
    if (drawnOrder.current === newestFirst) return
    drawnOrder.current = newestFirst
    toScrollTop(0)
  }, [newestFirst])

  // `liveSweepPhase`: the box carries the page-wide clock, so a newly live row
  // starts its sweep where one sweep across the page would be now.
  useLayoutEffect(() => {
    const box = document.getElementById("tx")
    if (!box || !entries.length) return
    const now = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now()
    box.style.setProperty("--live-sweep-delay", -Math.round(now % LIVE_SWEEP_MS) + "ms")
  })

  const T = L.strings
  const olderControl = olderCursor ? (
    <div className="tx-older" key="tx-older" aria-live="polite">
      <button type="button" className="go" disabled={olderLoading} onClick={() => void loadOlder()}>
        {nextWord(olderLoading ? "transcriptLoadingEarlier" : olderError ? "transcriptRetryEarlier" : "transcriptLoadEarlier")}
      </button>
      {olderError && <span role="alert">{olderError}</span>}
    </div>
  ) : null
  // Newest end: the bottom, or the top when the transcript reads newest first.
  // A queued card waits for the turn to end idle. A turn that ended any other
  // way never sends it, so the card says so and offers sending it by hand.
  const queueHeld = session?.state === "unknown"
  const queueWho = assistantLabel(session?.assistant)
  const sessionWorking = session?.state === "working" || session?.state === "waiting"
  const cardsDrawn = (newestFirst ? [...cards].reverse() : cards).map(card => pendingHTML(card, queueWho, queueHeld, sessionWorking, onOpenTerminal))
  const live = working ? <WorkingLine key="working" line={session?.line ?? ""} /> : null
  const heavy = heavyWork ? <HeavyWorkLine key="heavy" reason={heavyWork.reason} startedAt={heavyWork.started_at} /> : null
  // The working line is newer than any card: the turn it stands for is the
  // one answering them.
  const pending = newestFirst ? [heavy, live, ...cardsDrawn] : [...cardsDrawn, live, heavy]
  if (show === "loading") return cardsDrawn.length || live || heavy ? <>{pending}</> : null
  // The daemon's note is diagnostic English. It is useful evidence in the
  // disclosure below, but never the main sentence in a translated interface.
  // `no_record` is not a failure at all: the provider has not created its
  // first conversation record yet.
  const technical = show !== "failure" ? "" : poll.failureKind ? String(error) : data?.note || ""
  const notStarted = conversationNotStarted(session)
  if (notStarted && !entries.length) {
    return (
      <>
        <div className="tx-note">{nextWord("sessionNotStarted")}</div>
        {technicalDetails(technical)}
        {pending}
      </>
    )
  }
  const recovering = show === "recovering" ? <div className="tx-note tx-recovering" role="status">{nextWord("transcriptSlowRead")}</div> : null
  const failed = show === "failure" ? readFailed(poll.reading, retryRead) : null
  if (failed && !entries.length) {
    return (
      <>
        {failed}
        {technicalDetails(technical)}
        {pending}
      </>
    )
  }
  const notice = failed ? (
    <>
      {failed}
      {technicalDetails(technical)}
    </>
  ) : recovering
  if (!entries.length && !browserCards.length) {
    // A window that ran out before reaching a single entry is not a
    // conversation with nothing in it.
    return (
      <>
        {notice}
        {olderControl ?? (!earlier && cutNote(data))}
        {!recovering && !olderCursor && <div className="tx-note">{agentId ? T.agentEmpty : T.noOutput}</div>}
        {pending}
      </>
    )
  }

  const who: Record<string, string> = {
    user: T.webWhoYou,
    assistant: session?.assistant === "antigravity" ? assistantLabel(session.assistant) : L.assistantDisplayName(session?.assistant),
    error: session?.assistant === "antigravity" ? assistantLabel(session.assistant) : L.assistantDisplayName(session?.assistant),
    agent: T.webAgents,
    peer: "Claude ↔",
    message: "Clawdline ↔",
    notice: "Clawdline",
    tool: T.webWhoTool,
  }
  // `toggleFold`: a fold that is open by default is remembered only when closed.
  const toggle: Toggle = (key, defaultOpen = false) =>
    setExpanded((was) => {
      const open = defaultOpen ? was[key] !== false : !!was[key]
      const next = { ...was }
      if (!defaultOpen && open) delete next[key]
      else next[key] = !open
      return next
    })
  const view: View = {
    sessionID: agentId ? undefined : id,
    who,
    expanded,
    toggle,
    assistant: session?.assistant,
    agents: session?.agents ?? [],
    onAgent,
    ...senderView,
    icons,
    slots: new Map(),
  }
  const task = session ? L.taskOfChild(session.id) : null
  const skillCards = agentId ? [] : transcriptSkillCards(skillState, !!task && !L.taskLive(task))
  const drawn = drawTranscriptEntries(entries, session?.state === "working", newestFirst, view, queue.current, [...skillCards, ...browserCards].sort((a, b) => a.at - b.at))
  // The oldest end offers another page when the daemon names a cursor. Older
  // daemons still show the diagnostic cut note rather than a dead control.
  const cut = olderControl ?? (!earlier && cutNote(data))
  const jumpDrawn = <JumpToLatest key="jump" {...jump} newestFirst={newestFirst} onJump={jumpToNewest} />
  return (
    <>
      {newestFirst && jumpDrawn}
      {notice}
      {newestFirst && pending}
      {cut && !newestFirst && cut}
      {drawn.flat()}
      {cut && newestFirst && cut}
      {!newestFirst && pending}
      {!newestFirst && jumpDrawn}
    </>
  )
}

/** The original conversation renderer, shared by local and pinned Cloud reads. */
function drawTranscriptEntries(entries: readonly TranscriptEntry[], working: boolean, newestFirst: boolean,
  view: View, pictures?: NonNullable<TranscriptEntry["artifacts"]>, inserts: readonly { at: number; node: ReactElement }[] = []): ReactElement[] {
  const blocks = blocksOf(entries.map((entry) => ({ ...entry })).filter(worthDrawing), working, view.assistant)
  // Both local and pinned Cloud readers resolve the same artifact slots through
  // their respective picture source after the shared entry markup is drawn.
  if (pictures) {
    for (const block of newestFirst ? [...blocks].reverse() : blocks) {
      const entry = block.rows[0]
      if (block.kind !== "entry" || !showsPictures(view.who, entry)) continue
      view.slots.set(entry, pictures.length)
      pictures.push(...(entry.artifacts ?? []))
    }
  }
  let at = 0
  // Inserted cards (a role's Skill use) go before the first block timed after
  // them; a block with no time of its own is as late as the one before it.
  let insertAt = 0
  let blockTime = Number.NEGATIVE_INFINITY
  const drawn = blocks.map((block) => {
    const start = at
    at += block.rows.length
    blockTime = Math.max(blockTime, block.rows[0]?.at ?? blockTime)
    const before: ReactElement[] = []
    while (insertAt < inserts.length && inserts[insertAt].at < blockTime) before.push(inserts[insertAt++].node)
    const own = drawBlock(block, start)
    return newestFirst ? [...own, ...before.reverse()] : [...before, ...own]
  })
  const after = inserts.slice(insertAt).map((insert) => insert.node)
  if (after.length) drawn.push(newestFirst ? after.reverse() : after)
  if (newestFirst) drawn.reverse()
  return drawn.flat()

  function drawBlock(block: Block, start: number): ReactElement[] {
    if (block.kind === "native") return [<NativeToolRun key={"native:"+(block.rows[0].id || block.rows[0].activity?.toolCallID || start)} entries={block.rows} assistant={view.assistant} sessionID={view.sessionID} toolLabel={view.who.tool} countLabel={count => L.fillString(L.strings.webSteps, { n: count })}/>]
    if (block.kind === "run") return runHTML(view, block.rows, block.live, start)
    if (block.kind === "explored") return exploredRunHTML(view, block.rows, start)
    if (block.kind === "ask") return [askHTML(view, block.rows[0], start)]
    return [entryHTML(view, block.rows[0], start)]
  }
}

/** Render a pinned machine's transcript with the same blocks as the local Session. */
export function TranscriptEntries({ entries, assistant, working = false, pictureSource, sessionID }: {
  entries: readonly TranscriptEntry[]
  assistant?: string
  working?: boolean
  pictureSource?: PictureSource
  sessionID?: string
}) {
  const tiles = useRef<ArtifactTiles | null>(null)
  const box = useRef<HTMLDivElement | null>(null)
  const latestPictureSource = useRef(pictureSource)
  latestPictureSource.current = pictureSource
  const queue = useRef<NonNullable<TranscriptEntry["artifacts"]>>([])
  tiles.current ??= new ArtifactTiles((artifact, session, size) => latestPictureSource.current
    ? latestPictureSource.current(artifact, session, size)
    : Promise.reject(Object.assign(new Error("No image reader"), { code: "read_failed" })))
  queue.current = []
  useLayoutEffect(() => { tiles.current?.settle(box.current, queue.current, sessionID) })
  useEffect(() => () => tiles.current?.release(), [])
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})
  const newestFirst = useSyncExternalStore(L.subscribeSettings, L.settingsNewestFirst)
  const icons = useSyncExternalStore(L.subscribeSettings, L.settingsAssistantIcons)
  const T = L.strings
  const toggle: Toggle = (key, defaultOpen = false) => setExpanded((was) => {
    const open = defaultOpen ? was[key] !== false : !!was[key]
    const next = { ...was }
    if (!defaultOpen && open) delete next[key]
    else next[key] = !open
    return next
  })
  const view: View = {
    sessionID,
    who: { user: T.webWhoYou, assistant: assistant === "antigravity" ? assistantLabel(assistant) : L.assistantDisplayName(assistant), error: assistant === "antigravity" ? assistantLabel(assistant) : L.assistantDisplayName(assistant),
      agent: T.webAgents, peer: "Claude ↔", message: "Clawdline ↔", notice: "Clawdline", tool: T.webWhoTool },
    expanded, toggle, assistant, agents: [], onAgent: undefined, icons, slots: new Map(),
  }
  return <div className="tx cloud-all-transcript" ref={box}>
    {drawTranscriptEntries(entries, working, newestFirst, view, queue.current)}
  </div>
}

/**
 * The way back to the conversation's newest end, offered once the reader is a
 * screen or more away from it, or sooner when something new has been drawn
 * there (`jump.ts`). It floats on the reading column's newest edge; hidden, it
 * stays in the page so it can fade, but out of reach of the pointer, the tab
 * key and a screen reader.
 */
function JumpToLatest({
  shown,
  fresh,
  newestFirst,
  onJump,
}: {
  shown: boolean
  fresh: boolean
  newestFirst: boolean
  onJump: () => void
}) {
  const said = nextWord(fresh ? "transcriptJumpNew" : "transcriptJumpLatest")
  return (
    <div
      className="tx-jump"
      data-end={newestFirst ? "top" : "bottom"}
      data-shown={shown ? "on" : "off"}
      data-fresh={fresh ? "on" : "off"}
    >
      <button
        type="button"
        className="tx-jump-go"
        tabIndex={shown ? 0 : -1}
        aria-hidden={shown ? undefined : true}
        title={said}
        onClick={onJump}
      >
        {fresh ? <span className="dot" aria-hidden="true" /> : null}
        <svg viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6"
          strokeLinecap="round" strokeLinejoin="round">
          {newestFirst ? <path d="M8 13V3M3.5 7.5 8 3l4.5 4.5" /> : <path d="M8 3v10M3.5 8.5 8 13l4.5-4.5" />}
        </svg>
        <span>{said}</span>
      </button>
    </div>
  )
}

/**
 * The row's working state, drawn where the conversation ends: the same pixel
 * spinner on the page's one clock (`turnPendingSpinners` registers it) and the
 * same live line the list row carries, so a reader inside the session does not
 * have to look back at the list to know a turn is still going. The line falls
 * back to the state's own word when the provider has said nothing yet.
 */
function WorkingLine({ line }: { line: string }) {
  return (
    <div className="tx-working" role="status">
      <canvas className="spin"></canvas>
      <span className="line">{line || L.strings.webStateWorking}</span>
    </div>
  )
}

/** The callback can still be running after the provider's turn becomes idle. */
function HeavyWorkLine({ reason, startedAt }: { reason: string; startedAt?: number }) {
  const now = useNow(1000, !!startedAt) / 1000
  const elapsed = startedAt ? elapsedWords(now - startedAt) : ""
  return (
    <div className="tx-working tx-heavy" role="status">
      <span aria-hidden="true">🏗️</span>
      <canvas className="spin" aria-hidden="true"></canvas>
      {elapsed && <span className="elapsed">{elapsed}</span>}
      <span className="line" title={reason}>{[nextWord("sessionCallbackActive"), reason].filter(Boolean).join(" · ")}</span>
    </div>
  )
}

/**
 * `webTranscriptFailed`, and beside it the way to ask again now rather than at
 * the next poll. An explicit retry replaces this row with the neutral
 * recovery status while its request is out.
 */
function readFailed(reading: boolean, retry: () => void): ReactElement {
  return (
    <div className="tx-note err tx-failed" role="alert">
      <span>{L.strings.webTranscriptFailed}</span>
      <button type="button" className="go" disabled={reading} onClick={retry}>
        {nextWord(reading ? "transcriptRetrying" : "transcriptRetry")}
      </button>
    </div>
  )
}

/** Internal producer text stays available without becoming the screen's claim. */
function technicalDetails(detail: string): ReactElement | null {
  if (!detail) return null
  return (
    <details className="tx-note">
      <summary>{nextWord("transcriptTechnicalDetails")}</summary>
      <code>{detail}</code>
    </details>
  )
}

/**
 * `.entry.pending`, as `view/transcript.js` draws a turn the Mac has not
 * written yet: the words, the pictures counted, and one line saying where the
 * send has got to. A send that failed says so on that line, in the catalog's
 * words, beside "try again" and a close button, and keeps its words. A send
 * that may have gone — nothing answered, or the answer was lost — says it does
 * not know, beside "look" (F3).
 */
function pendingHTML(
  card: PendingSend, assistant: string, queueHeld: boolean, sessionWorking: boolean, onOpenTerminal?: () => void,
): ReactElement {
  const T = L.strings
  const esc = L.escapeHTML
  const n = card.pictures.length
  let body = L.richTextHTML(playbookCardText(card.text, card.todoID))
  if (n) {
    body +=
      '<div class="pending-images">' +
      esc(L.fillString(n === 1 ? T.webAttachedImage : T.webAttachedImages, { n })) +
      "</div>"
  }
  const close = esc(T.webClose)
  const dismiss =
    '<button type="button" class="dismiss" data-pending-dismiss="' +
    esc(card.token) +
    '" aria-label="' +
    close +
    '" title="' +
    close +
    '">×</button>'
  // A card put back from this browser's store without its pictures (F4). The
  // words are here to read; sending them again is not offered, because the
  // pictures cannot go with them and the same words under a new request would
  // be the message twice.
  const partial = card.partial ? '<span class="pending-partial">' + esc(nextWord("sendKeptWords")) + "</span>" : ""
  const steerButton = (sessionWorking && !card.partial)
    ? (card.steering
        ? '<span class="pending-steering"><canvas class="spin"></canvas>' + esc(nextWord("sendSteering")) + "</span>"
        : '<button type="button" class="go" data-pending-steer="' + esc(card.token) + '">' +
          esc(nextWord("sendSteerNow")) + "</button>")
    : ""
  const terminalButton = onOpenTerminal
    ? '<button type="button" class="go" data-pending-terminal>' + esc(catalogWord("nativeTerminal", "viewCurrentScreen")) + "</button>"
    : ""
  if (card.state === "queued" && queueHeld) {
    const now = card.partial ? "" : '<button type="button" class="go" data-pending-send-queued="' + esc(card.token) + '">' +
      esc(nextWord("sendQueuedNow")) + "</button>"
    body += '<div class="pending-state" role="alert"><span>' + esc(nextWord("sendQueuedHeld", { assistant })) + '</span>' +
      partial + now + dismiss + '</div>'
  } else if (card.state === "queued") {
    body += '<div class="pending-state" role="status"><span>' + esc(nextWord("sendQueuedHere", { assistant })) + '</span>' + partial + steerButton + dismiss + '</div>'
  } else if (card.state === "failed") {
    body +=
      '<div class="pending-state" role="alert"><span>' +
      // A dialog on the session's screen refused the words before a byte was
      // typed: the card names the question as what to deal with, and "try
      // again" sends the same words once it is answered.
      esc(
        waitsOnQuestion(card.failure)
          ? nextWord("sendAsking", { code: card.failure })
          : pendingFailureSentence(card.failure),
      ) +
      "</span>" +
      (card.partial
        ? partial
        : pendingFailureCanRetry(card.failure)
          ? '<button type="button" class="go" data-pending-retry="' + esc(card.token) + '">' + esc(T.webPlanRetry) + "</button>"
          : "") +
      (import.meta.env.VITE_HOSTED_CONSOLE
        ? '<button type="button" class="go" data-pending-diagnose="' + esc(card.token) + '">' +
          esc(nextWord("sendDiagnose")) + "</button>"
        : "") +
      (waitsOnQuestion(card.failure) ? terminalButton : "") +
      dismiss +
      "</div>"
  } else if (card.state === "unknown" && sitsUnsubmitted(card.failure) && card.checking) {
    body +=
      '<div class="pending-state" role="status"><canvas class="spin"></canvas><span>' +
      esc(nextWord("sendEntering")) +
      "</span></div>"
  } else if (card.state === "unknown" && sitsUnsubmitted(card.failure)) {
    // The machine typed the words and held Enter back: they are in the
    // session's input line. Offer the guarded Enter and access to the
    // terminal so the person can see what is holding up the send.
    body +=
      '<div class="pending-state" role="alert"><span>' +
      esc(nextWord("sendUnsubmitted", { code: card.failure })) +
      (card.enterRefused ? " " + esc(enterRefusalSentence(card.enterRefused)) : "") +
      "</span>" +
      '<button type="button" class="go" data-pending-enter="' +
      esc(card.token) +
      '" title="' +
      esc(nextWord("sendEnterTip")) +
      '">' +
      esc(nextWord("sendEnter")) +
      "</button>" +
      terminalButton +
      dismiss +
      "</div>"
  } else if (card.state === "unknown" && card.checking) {
    body +=
      '<div class="pending-state" role="status"><canvas class="spin"></canvas><span>' +
      esc(nextWord("sendLooking")) +
      "</span></div>"
  } else if (card.state === "unknown") {
    // F3: the words may be on the Mac. The card says it does not know and
    // offers a look, not "try again"; only a look that read the transcript
    // and found no turn offers sending. A confirmed send_failed has a filed
    // failure, so another send needs a fresh request and a duplicate warning.
    //
    // A card the page was still sending when it was reloaded says that
    // (`sendInterrupted`): the request went with the page, so nothing answered
    // and nothing here knows. Looking is the same press as for any other
    // unknown card.
    const said = card.absent
      ? card.failure === "send_failed" ? "sendAbsentMayDuplicate" : "sendAbsent"
      : card.failure === INTERRUPTED
        ? "sendInterrupted"
        : card.failure === "input_moved"
          ? "sendEnterMoved"
          : "sendUnknown"
    body +=
      '<div class="pending-state" role="alert"><span>' +
      esc(nextWord(said, { code: card.failure })) +
      "</span>" +
      partial +
      (card.absent && !card.partial
        ? '<button type="button" class="go" data-pending-retry="' +
          esc(card.token) +
          '" title="' +
          esc(nextWord(card.failure === "send_failed" ? "sendAgainMayDuplicateTip" : "sendAgainTip")) +
          '">' +
          esc(nextWord(card.failure === "send_failed" ? "sendAgainMayDuplicate" : "sendAgain")) +
          "</button>"
        : '<button type="button" class="go" data-pending-look="' +
          esc(card.token) +
          '" title="' +
          esc(nextWord("sendLookTip")) +
          '">' +
          esc(nextWord("sendLook")) +
          "</button>") +
      (card.failure === "input_moved" ? terminalButton : "") +
      dismiss +
      "</div>"
  } else {
    body +=
      '<div class="pending-state" role="status"><canvas class="spin"></canvas><span>' +
      esc(card.state === "accepted" ? T.webPromptAccepted : T.webSending) +
      "</span>" + (card.state === "accepted" ? steerButton : "") + "</div>"
  }
  return <PendingTurnFrame state={card.state} sentAt={card.sentAt} bodyHTML={body} onClick={event => pendingAction(event, onOpenTerminal)}
    key={"pending:" + card.token} />
}

/** The same user-turn frame for local pending sends and pinned Cloud receipts. */
export function PendingTurnFrame({ state, sentAt, bodyHTML, onClick }: {
  state: string; sentAt: number; bodyHTML: string; onClick?: (event: MouseEvent<HTMLElement>) => void
}) {
  const at = Math.floor(sentAt / 1000)
  return <div className="entry pending" data-role="user" data-send={state}>
    <div className="who"><span className="speaker">{L.strings.webWhoYou}</span><time data-at={at}>{L.clock(at)}</time></div>
    <div className="body" onClick={onClick} dangerouslySetInnerHTML={{ __html: bodyHTML }} />
  </div>
}

/** Why the last Enter on an unsubmitted card did not go, or may not have. */
function enterRefusalSentence(code: string): string {
  if (code === "input_behind_question") return nextWord("sendEnterBehindQuestion")
  // refusal-ok: every other code is named in the sentence it ends in, and the card offers the same Enter either way.
  return outcomeOf({ status: 409, code }) === "not_done"
    ? nextWord("sendEnterRefused", { code })
    : nextWord("sendEnterUnknown", { code })
}

/** Handle a pending card’s buttons and code-copy controls. */
function pendingAction(ev: MouseEvent<HTMLElement>, onOpenTerminal?: () => void) {
  const target = ev.target as Element
  if (target.closest?.("[data-pending-terminal]")) {
    onOpenTerminal?.()
    return
  }
  const diagnose = target.closest?.("[data-pending-diagnose]")
  if (diagnose) {
    const card = pendingSends.card(diagnose.getAttribute("data-pending-diagnose") ?? "")
    if (card?.state === "failed") {
      if (!(diagnose instanceof HTMLButtonElement) || diagnose.disabled) return
      diagnose.disabled = true
      diagnose.textContent = nextWord("sendDiagnosticSending")
      void recordSendDiagnostic(card.failure).then(() => {
        diagnose.textContent = nextWord("sendDiagnosticQueued")
      }, (error: unknown) => {
        diagnose.textContent = nextWord("sendDiagnosticUnavailable")
        diagnose.title = L.failureSentence(error, nextWord("sendDiagnosticUnavailable"))
        diagnose.disabled = false
      })
    }
    return
  }
  const entered = target.closest?.("[data-pending-enter]")
  if (entered) {
    void enter(entered.getAttribute("data-pending-enter") ?? "")
    return
  }
  const steer = target.closest?.("[data-pending-steer]")
  if (steer) {
    const token = steer.getAttribute("data-pending-steer") ?? ""
    void steerQueued(token).catch(() => {})
    return
  }
  const queued = target.closest?.("[data-pending-send-queued]")
  if (queued) {
    void sendQueued(queued.getAttribute("data-pending-send-queued") ?? "")
    return
  }
  const retry = target.closest?.("[data-pending-retry]")
  if (retry) {
    void resend(retry.getAttribute("data-pending-retry") ?? "")
    return
  }
  const looked = target.closest?.("[data-pending-look]")
  if (looked) {
    void look(looked.getAttribute("data-pending-look") ?? "")
    return
  }
  const close = target.closest?.("[data-pending-dismiss]")
  if (close) {
    pendingSends.dismiss(close.getAttribute("data-pending-dismiss") ?? "")
    return
  }
  copyFrom(ev)
}

/**
 * What the page says about the conversation before its first entry: that the
 * read window ran out before the page was full (`unread`, this daemon's own),
 * or that older entries did not fit in one page's bytes (`truncation`, the
 * Swift app's key, which its page never drew). Null when the page begins where
 * the conversation does.
 */
function cutNote(page: TranscriptPage | null | undefined): ReactElement | null {
  if (!page) return null
  const said: string[] = []
  if (page.unread && page.unread.bytes > 0) {
    said.push(nextWord("olderNotRead", { window: byteWords(page.unread.windowBytes), bytes: byteWords(page.unread.bytes) }))
  }
  if (page.truncation && page.truncation.entriesOmittedCount > 0) {
    said.push(nextWord("olderLeftOut", {
      count: page.truncation.entriesOmittedCount,
      budget: byteWords(page.truncation.budgetBytes),
    }))
  }
  if (!said.length) return null
  return (
    <div key="tx-cut" className="tx-note" data-cut={page.unread ? "unread" : "truncation"} role="note">
      {said.join(" ")}
    </div>
  )
}

interface View extends MessageSenderView {
  sessionID?: string
  who: Record<string, string>
  expanded: Record<string, boolean>
  toggle: Toggle
  assistant: string | undefined
  agents: SessionAgent[]
  onAgent: ((id: string) => void) | undefined
  /** `S.assistantIcons` as this draw read it. */
  icons: boolean
  /** Where each entry's pictures start in this draw's queue. */
  slots: Map<Entry, number>
}

/** Whether `entryHTML` draws this entry's pictures: an assistant turn or a Clawdline message that has some. */
function showsPictures(who: Record<string, string>, e: Entry): boolean {
  if (!e.artifacts?.length || fileChangesOf(e) || planOf(e) || activityOf(e) || e.role === "notice") return false
  const role = who[e.role] ? e.role : "assistant"
  return role === "message" || role === "assistant"
}

/** This entry's tiles, or nothing. */
function tilesHTML(v: View, e: Entry): string {
  const first = v.slots.get(e)
  return first === undefined ? "" : artifactTilesHTML(e.artifacts, first)
}

/** `worthDrawing`: prose always, a named call always, other tool output only with a letter or digit in it. */
function worthDrawing(e: Entry): boolean {
  if (e.role !== "tool") return true
  if (e.tool) return true
  const text = String(e.text ?? "").trim()
  return text.length > 0 && /[\p{L}\p{N}]/u.test(text)
}

/**
 * One message, one question, one structured card, or one whole run of tool
 * calls per block; the last run is live while the session works.
 */
function blocksOf(entries: Entry[], working: boolean, assistant?: string): Block[] {
  const blocks: Block[] = []
  let liveAt = -1
  let i = 0
  const plainTool = (e: Entry) =>
    e.role === "tool" && !askOf(e) && !fileChangesOf(e) && !planOf(e) && !activityOf(e)
  while (i < entries.length) {
    if (entries[i].role !== "tool") {
      blocks.push({ kind: "entry", rows: [entries[i]] })
      i += 1
      continue
    }
    if ((assistant === "antigravity" || assistant === "grok") && activityOf(entries[i])) {
      const length = nativeRunLength(entries, i)
      blocks.push({kind:"native",rows:entries.slice(i,i+length)})
      i+=length
      continue
    }
    // Adjacent Explored items read as one compact run.
    if (activityOf(entries[i])?.kind === "explored") {
      const rows: Entry[] = []
      while (i < entries.length && entries[i].role === "tool" && activityOf(entries[i])?.kind === "explored") {
        rows.push(entries[i++])
      }
      blocks.push({ kind: "explored", rows })
      continue
    }
    // A patch, a plan or a called tool is output worth reading, not machinery.
    if (fileChangesOf(entries[i]) || planOf(entries[i]) || activityOf(entries[i])) {
      blocks.push({ kind: "entry", rows: [entries[i++]] })
      continue
    }
    // A question breaks the run around it: it is addressed to the reader.
    if (askOf(entries[i])) {
      blocks.push({ kind: "ask", rows: [entries[i++]] })
      continue
    }
    const rows: Entry[] = []
    while (i < entries.length && plainTool(entries[i])) rows.push(entries[i++])
    liveAt = blocks.length
    blocks.push({ kind: "run", rows, live: false })
  }
  const last = blocks[blocks.length - 1]
  if (last && last.kind === "run" && liveAt === blocks.length - 1 && working) last.live = true
  return blocks
}

/* --------------------------------------------------------------------------
   Tool calls
   ------------------------------------------------------------------------ */

/** `toolRowHTML`: one call or result as a line that opens when pressed. */
function toolRowHTML(v: View, e: Entry, live: boolean, n: number) {
  const key = "e" + foldKey([e])
  const open = !!v.expanded[key]
  return (
    <ToolRow label={v.who.tool} name={e.tool} subject={firstLine(e.text)} open={open} onToggle={() => v.toggle(key)} foldKey={key} live={live}
      key={e.detail ? "tool:" + (v.sessionID ?? "") + e.detail.reference : key + ":" + n}>
        {e.detail ? <LazyEntryBody key={(v.sessionID ?? "") + e.detail.reference} sessionID={v.sessionID} detail={e.detail} open={open}>
          {(full) => <div className="toolbody" onClick={copyFrom} dangerouslySetInnerHTML={{ __html: L.richTextHTML(full.text) }} />}
        </LazyEntryBody> : open ? (
          <div className="toolbody" onClick={copyFrom} dangerouslySetInnerHTML={{ __html: L.richTextHTML(e.text) }} />
        ) : null}
    </ToolRow>
  )
}

/** `runHTML`: two or more calls fold behind one pill. */
function runHTML(v: View, rows: Entry[], live: boolean, at: number) {
  const names = rows.filter((e) => e.tool).map((e) => e.tool as string)
  const key = foldKey(rows)
  const last = rows.length - 1
  const each = (lit: boolean) => rows.map((e, n) => toolRowHTML(v, e, lit && n === last, at + n))
  if (names.length < 2) return each(live)
  const open = !!v.expanded[key]
  return [foldHTML(v, key, names, open, live && !open, at), ...(open ? each(live) : [])]
}

/** `foldHTML`: the line a folded run leaves behind, and the handle that opens it. */
function foldHTML(v: View, key: string, names: string[], open: boolean, live: boolean, at: number) {
  return (
    <ToolRunToggle key={key + ":" + at} label={v.who.tool} count={L.fillString(L.strings.webSteps, { n: names.length })}
      description={foldedRunDescription(names)} open={open} onToggle={() => v.toggle(key)} foldKey={key} live={live} />
  )
}

/** The live sweep's period in `transcript.css`. */
const LIVE_SWEEP_MS = 2200

/** `atBottom`: within 40px of the end counts, so a reader need not land on the last pixel. */
function atBottom(): boolean {
  const el = document.getElementById("tx-scroll")
  if (!el) return false
  return el.scrollTop + el.clientHeight >= el.scrollHeight - 40
}

/** `toBottom`. */
function toBottom(): void {
  const el = document.getElementById("tx-scroll")
  if (el) el.scrollTop = el.scrollHeight
}

/** The newest end: the bottom, or the top when the transcript reads newest first. */
function toNewest(newestFirst: boolean): void {
  if (newestFirst) toScrollTop(0)
  else toBottom()
}

function scrollTop(): number {
  return document.getElementById("tx-scroll")?.scrollTop ?? 0
}

function toScrollTop(top: number): void {
  const el = document.getElementById("tx-scroll")
  if (el) el.scrollTop = top
}

/**
 * `toggleOrder` (`input/keys.js`), for `r`: the transcript turns over and goes
 * back to its top. The settings row does the same through its own setter; the
 * transcript follows the value, not the press.
 */
export function toggleOrder(): void {
  L.setSettingsNewestFirst(!L.settingsNewestFirst())
  toScrollTop(0)
}

function firstLine(text: string): string {
  const line = String(text ?? "").split("\n")[0].replace(/\s+/g, " ").trim()
  return line || "…"
}

/** `foldedRunDescription`: the provider once, shell commands counted, other names as they are. The original's English. */
function foldedRunDescription(names: string[]): string {
  const unique = (values: string[]) => values.filter((v, i) => values.indexOf(v) === i)
  let providers: string[] = []
  let shellCount = 0
  let others: string[] = []
  for (const name of names) {
    const match = /^mcp__(.+?)__/.exec(name)
    if (match) providers.push(match[1])
    else if (name === "Bash") shellCount += 1
    else others.push(name)
  }
  const parts: string[] = []
  providers = unique(providers)
  others = unique(others)
  if (providers.length) parts.push("Called " + providers.join(" · "))
  if (shellCount) parts.push("ran " + shellCount + " shell command" + (shellCount === 1 ? "" : "s"))
  if (others.length) parts.push(others.join(" · "))
  return parts.join(", ")
}

/**
 * `foldKey`: FNV-1a over name and text — and a patch's or an activity's
 * payload — so an opened run stays open across redraws.
 */
function foldKey(run: Entry[]): string {
  let hash = 0x811c9dc5
  for (const e of run) {
    let text = (e.tool || "") + "\u0001" + (e.text || "")
    if (Array.isArray(e.fileChanges)) text += "\u0001" + JSON.stringify(e.fileChanges)
    if (e.detail) text += "\u0001" + e.detail.reference
    if (e.activity && typeof e.activity === "object") text += "\u0001" + JSON.stringify(e.activity)
    for (let i = 0; i < text.length; i++) hash = Math.imul(hash ^ text.charCodeAt(i), 0x01000193)
  }
  return (hash >>> 0).toString(36)
}

/* --------------------------------------------------------------------------
   A question Claude stopped to ask
   ------------------------------------------------------------------------ */

/** `askOf`: the questions in a marked call, `[]` when the mark does not parse, null otherwise. */
function askOf(e: Entry): Question[] | null {
  if (!e || e.role !== "tool" || !e.tool) return null
  if (e.ask === undefined) e.ask = parseAsk(e.text)
  return e.ask
}

function parseAsk(text: string): Question[] | null {
  const s = String(text ?? "")
  if (s.slice(0, ASK_MARK.length) !== ASK_MARK) return null
  let rows: unknown = null
  try {
    rows = JSON.parse(s.slice(ASK_MARK.length))
  } catch {
    rows = null
  }
  if (!Array.isArray(rows) || !rows.length) return []
  return rows.map((raw) => {
    const row = (raw || {}) as Record<string, unknown>
    const list = Array.isArray(row.o) ? row.o : []
    const options = []
    for (const item of list) {
      const o = (item || {}) as Record<string, unknown>
      if (typeof o.l !== "string" || !o.l) continue
      options.push({ label: o.l, note: typeof o.d === "string" ? o.d : "" })
    }
    return {
      header: typeof row.h === "string" ? row.h : "",
      text: typeof row.q === "string" ? row.q : "",
      multi: row.m === true,
      options,
    }
  })
}

/** `askHTML`: a question, drawn in full and never folded. */
function askHTML(v: View, e: Entry, at: number) {
  if (e.tool === "request_user_input_async" && v.sessionID) return (
    <div className="entry ask" data-role="ask" key={"ask:" + at}>
      {whoHTML(v, "assistant", e.at)}
      <AsyncQuestion key={e.text + String(e.at)} sessionID={v.sessionID} questions={askOf(e) ?? []} />
    </div>
  )
  const T = L.strings
  const esc = L.escapeHTML
  const body = (askOf(e) || [])
    .map((q) => {
      let head = ""
      if (q.header) head += '<div class="askhead">' + esc(q.header) + "</div>"
      if (q.multi) head += '<div class="askany">' + esc(T.webAskAny) + "</div>"
      const asked = q.text ? '<div class="askq">' + L.inlineMdHTML(q.text) + "</div>" : ""
      const options = q.options
        .map(
          (o, n) =>
            '<li class="askopt"><span class="n">' +
            (n + 1) +
            "</span>" +
            '<span class="what"><b>' +
            L.inlineMdHTML(o.label) +
            "</b>" +
            (o.note ? '<span class="note">' + L.inlineMdHTML(o.note) + "</span>" : "") +
            "</span></li>",
        )
        .join("")
      return head + asked + (options ? '<ol class="askopts">' + options + "</ol>" : "")
    })
    .join("")
  const answerHint = e.tool === "request_user_input_async"
    ? '<div class="askany">' + esc(catalogWord("next", "codexAsyncAnswerHint")) + "</div>"
    : ""
  return (
    <div className="entry ask" data-role="ask" key={"ask:" + at}>
      {whoHTML(v, "assistant", e.at)}
      <div
        className="body"
        dangerouslySetInnerHTML={{
          __html: '<div class="askbox"><div class="asktag">' + esc(T.webAskLabel) + "</div>" + body + answerHint + "</div>",
        }}
      />
    </div>
  )
}

/* --------------------------------------------------------------------------
   Messages
   ------------------------------------------------------------------------ */

/** `whoHTML`: the speaker, with the assistant's mark when this browser opted into it. */
function whoHTML(v: View, role: string, at: number | undefined) {
  const mark = role === "assistant" && v.icons ? L.assistantLogoHTML(v.assistant) : ""
  return (
    <div className="who">
      <span className="speaker" dangerouslySetInnerHTML={{ __html: mark + L.escapeHTML(v.who[role]) }} />
      {at ? <time data-at={at}>{L.clock(at)}</time> : null}
    </div>
  )
}

/** `entryHTML`: everything that is not a run of calls or a question. */
function entryHTML(v: View, e: Entry, at: number): ReactElement {
  if (fileChangesOf(e)) return patchHTML(v, e, at)
  if (planOf(e)) return planHTML(v, e, at)
  const activity = activityOf(e)
  if (activity) {
    return activity.kind === "explored" ? <>{exploredRunHTML(v, [e], at)}</> : activityCardHTML(v, e, at)
  }
  if (e.role === "notice") return noticeHTML(v, e, at)
  const role = v.who[e.role] ? e.role : "assistant"
  const esc = L.escapeHTML
  if (role === "message") {
    const assistant = String(e.sourceAssistant || "")
    const meta = assistant
      ? L.assistantLogoHTML(assistant) + "<span>" + esc(assistant === "antigravity" ? assistantLabel(assistant) : L.assistantDisplayName(assistant)) + "</span>"
      : ""
    const sender = messageSender(e, v)
    const label = esc(sender.label)
    const card =
      '<div class="message-card"><div class="message-source"><span>' +
      (sender.open ? '<button type="button">' + label + "</button>" : label) +
      "</span>" +
      meta +
      "</div><div>" +
      L.richTextHTML(e.text) +
      "</div>" +
      tilesHTML(v, e) +
      "</div>"
    return (
      <div className="entry" data-role="message" key={"m:" + at}>
        {whoHTML(v, "message", e.at)}
        <div
          className="body"
          key={artifactsKey(e.artifacts)}
          onClick={(event) => {
            if (sender.open && event.target === event.currentTarget.querySelector(":scope > .message-card > .message-source > span:first-child > button")) {
              sender.open()
              return
            }
            copyFrom(event)
          }}
          dangerouslySetInnerHTML={{ __html: card }}
        />
      </div>
    )
  }
  if (role === "agent") {
    const identity = agentReportIdentity(e.source, v.agents, v.assistant, document.documentElement.lang || "")
    const source = identity.known ? (
      <>
        <button
          type="button"
          title={identity.id}
          onClick={(event) => {
            event.stopPropagation()
            if (identity.id) v.onAgent?.(identity.id)
          }}
        >
          {identity.label}
        </button>
        <span className="agent-report-id">{identity.id}</span>
      </>
    ) : <span className="agent-report-unknown">{identity.detail}</span>
    return (
      <div className="entry" data-role="agent" key={"m:" + at}>
        {whoHTML(v, "agent", e.at)}
        <div className="body agent-report-card" onClick={copyFrom}>
          <div className="agent-report-source">{source}</div>
          <div dangerouslySetInnerHTML={{ __html: L.richTextHTML(e.text) }} />
        </div>
      </div>
    )
  }
  if (role === "peer") {
    const mode = e.sourceMode ? ' title="' + esc(String(e.sourceMode)) + '"' : ""
    const card =
      '<div class="peer-card"><div class="peer-source"' +
      mode +
      ">" +
      esc(String(e.source || "session")) +
      "</div><div>" +
      L.richTextHTML(e.text) +
      "</div></div>"
    return (
      <div className="entry" data-role="peer" key={"m:" + at}>
        {whoHTML(v, "peer", e.at)}
        <div className="body" onClick={copyFrom} dangerouslySetInnerHTML={{ __html: card }} />
      </div>
    )
  }
  const record = role === "user" ? L.parseWorkflowRecord(e.text, role) : null
  let body = (e.tool ? '<span class="toolname">' + esc(e.tool) + "</span>" : "") +
    L.richTextHTML(record ? (record as { text: string }).text : e.text)
  if (role === "error" && assistantTurnIncomplete(v.assistant, e.text)) {
    const failureWord = assistantTurnFailureWord(v.assistant, e.text)
    body = '<p class="turn-error-copy">' + esc(failureWord ? nextWord(failureWord) : catalogWord(v.assistant === "grok" ? "grok" : "antigravity", "turnIncomplete")) + '</p><p class="turn-error-copy">' +
      esc(catalogWord("antigravity", "inspectBeforeSending")) + "</p><code>" + esc(assistantTurnFailureCode(v.assistant, e.text)) + "</code>"
  }
  if (record) {
    // The label is the original's own literal; the catalog has no key for it.
    body += L.workflowRecordHTML(record, {
      escape: esc,
      label: catalogWord("literal", "0fcf854c8ac2"),
    })
  }
  // An assistant turn carries pictures when it wrote an image marker into its
  // own reply; the tiles are the same field-free markup the message card uses.
  if (role === "assistant") body += tilesHTML(v, e)
  return (
    <div className="entry" data-role={role} key={"m:" + at}>
      {whoHTML(v, role, e.at)}
      <div
        className="body"
        key={role === "assistant" ? artifactsKey(e.artifacts) : undefined}
        onClick={copyFrom}
        onCopy={copyWithListNumbers}
        dangerouslySetInnerHTML={{ __html: body }}
      />
      {role === "assistant" && <VideoCards markup={body} />}
    </div>
  )
}

/**
 * `noticeHTML`: a Clawdline notice as a card. Every field is text, and none
 * goes through the Markdown renderer. A notice this page cannot place is drawn
 * as its words.
 */
function noticeHTML(v: View, e: Entry, at: number): ReactElement {
  const n = e.notice
  if (!n || typeof n.kind !== "string" || ((n.kind === "task_finished" || n.kind === "workspace_overlap") && !n.task)) {
    return entryHTML(v, { ...e, role: "assistant", notice: undefined }, at)
  }
  const T = L.strings
  const esc = L.escapeHTML
  const fill = L.fillString
  const task = n.task || { id: "", title: "" }
  const identity = task.title || task.id || T.webNoticeTask
  let title = T.webNoticeFinished
  let tone = "neutral"
  let detail = ""
  const pathList = (paths: string[] | undefined) =>
    '<ul class="notice-overlaps">' +
    (paths || []).map((p) => '<li><code class="notice-path">' + esc(String(p)) + "</code></li>").join("") +
    "</ul>"

  if (n.kind === "pause" || n.kind === "wake") {
    const pausing = n.kind === "pause"
    title = nextWord(pausing ? "noticePause" : "noticeWake")
    detail = '<div class="notice-meta">' + esc(nextWord(pausing ? "noticePauseSay" : "noticeWakeSay")) + "</div>"
    if (n.reason && n.wake_condition) {
      detail += '<div class="notice-task">' + esc(n.reason) + '</div><div class="notice-meta">' +
        esc(nextWord("noticeWakeCondition", { condition: n.wake_condition })) + "</div>"
    }
    detail += '<details class="notice-coordination-details"><summary>' + esc(nextWord("transcriptTechnicalDetails")) + "</summary>"
    // Older notices have no typed reason or condition. Keep the original
    // instructions under details instead of parsing their English prose.
    if (!n.reason || !n.wake_condition) detail += '<div class="notice-coordination-body">' + esc(e.text) + "</div>"
    if (n.requester_session_id) detail += '<div class="notice-meta">' + esc(nextWord("noticeRequester", { session: n.requester_session_id })) + "</div>"
    if (n.request_id) detail += '<code class="notice-path">' + esc(n.request_id) + "</code>"
    detail += "</details>"
  } else if (n.kind === "task_finished" || n.kind === "task_stalled") {
    const states: Record<string, [string, string]> = {
      success: [T.webNoticeCompleted, "success"],
      failure: [T.webNoticeFailed, "failure"],
      timeout: [T.webNoticeTimedOut, "timeout"],
      cancelled: [T.webNoticeCancelled, "neutral"],
      spawn_failed: [T.webNoticeCouldNotStart, "failure"],
    }
    const state = (n.state && states[n.state]) || [T.webNoticeFinished, "neutral"]
    title = state[0]
    tone = state[1]
    detail = '<div class="notice-task">' + esc(identity) + "</div>"
    if (n.result_path) detail += '<code class="notice-path">' + esc(n.result_path) + "</code>"
    // The decoder requires `outstanding` on this kind, so an absent one is 0.
    const outstanding = n.outstanding ?? 0
    if (n.audience === "parent" && Number.isSafeInteger(outstanding)) {
      const siblings =
        outstanding === 0
          ? T.webNoticeNoSiblings
          : fill(outstanding === 1 ? T.webNoticeOneSibling : T.webNoticeManySiblings, { n: outstanding })
      detail += '<div class="notice-meta">' + esc(siblings) + "</div>"
    }
    // Present only when the delivery said it left something undone. The
    // count is in the typed notice; the items are what the daemon read from
    // the task's result when it served this page (`leftover_items`). With
    // them the line opens into the list; without them it stays one line.
    const leftovers = n.leftovers ?? 0
    if (Number.isSafeInteger(leftovers) && leftovers > 0) {
      const left = nextWord(leftovers === 1 ? "noticeOneLeftover" : "noticeManyLeftovers", { n: leftovers })
      const items = (Array.isArray(n.leftover_items) ? n.leftover_items : []).filter(
        (item) => item && typeof item.title === "string" && item.title,
      )
      if (items.length > 0) {
        detail +=
          '<details class="notice-leftovers"><summary>' +
          esc(left) +
          "</summary><ul>" +
          items
            .map(
              (item) =>
                '<li><div class="notice-leftover-title">' +
                esc(item.title) +
                "</div>" +
                (typeof item.why === "string" && item.why
                  ? '<div class="notice-leftover-why">' + esc(item.why) + "</div>"
                  : "") +
                "</li>",
            )
            .join("") +
          "</ul></details>"
      } else {
        detail += '<div class="notice-leftovers-count">' + esc(left) + "</div>"
      }
    }
    if (n.claims_released === true && n.child_may_still_write === true) {
      detail += '<div class="notice-warning">' + esc(T.webNoticeClaimsReleased) + "</div>"
    }
  } else if (n.kind === "task_reminder") {
    // The short line typed instead of a completion notice that already reached
    // this session: the same event, said again, so it is drawn as a reminder
    // and not as a second completion.
    title = nextWord("noticeReminder")
    detail =
      '<div class="notice-task">' +
      esc(task.id || T.webNoticeTask) +
      '</div><div class="notice-meta">' +
      esc(nextWord("noticeReminderSay")) +
      "</div>"
  } else if (n.kind === "workspace_overlap") {
    title = T.webNoticeWorkspaceOverlap
    tone = "overlap"
    detail = '<div class="notice-task">' + esc(identity) + "</div>"
    detail +=
      '<ul class="notice-overlaps">' +
      (n.overlaps || [])
        .map((row) => {
          const other = row.task || { id: "", title: "" }
          const name = other.title || other.id || T.webNoticeTask
          return (
            "<li><span>" +
            esc(name) +
            "</span>" +
            (row.path ? '<code class="notice-path">' + esc(row.path) + "</code>" : "") +
            "</li>"
          )
        })
        .join("") +
      "</ul>"
  } else if (n.kind === "file_wait_request") {
    title = T.webNoticeFileWaitRequested
    tone = "overlap"
    detail = '<code class="notice-path">' + esc(String(n.repository || "")) + "</code>" + pathList(n.paths)
    if (n.reason) detail += '<div class="notice-meta">' + esc(n.reason) + "</div>"
    if (n.release_condition) detail += '<div class="notice-warning">' + esc(n.release_condition) + "</div>"
  } else if (n.kind === "file_wait_release") {
    title = T.webNoticeFileWaitReleased
    tone = "success"
    detail = '<code class="notice-path">' + esc(String(n.repository || "")) + "</code>" + pathList(n.paths)
    if (n.commit) detail += '<code class="notice-path">' + esc(n.commit) + "</code>"
    if (n.note) detail += '<div class="notice-meta">' + esc(n.note) + "</div>"
    detail += '<div class="notice-warning">' + esc(T.webNoticeRecheckGit) + "</div>"
  } else if (n.kind === "handoff_receipt") {
    const pickedUp = n.state === "picked_up"
    title = pickedUp ? T.webNoticeHandoffPickedUp : T.webNoticeHandoffNeedsDelivery
    tone = pickedUp ? "success" : "failure"
    detail = '<div class="notice-task">' + esc(String(n.title || n.handoff_id || T.webNoticeTask)) + "</div>"
    if (n.assistant) detail += '<div class="notice-meta">' + esc(n.assistant) + "</div>"
    if (n.project_dir) detail += '<code class="notice-path">' + esc(n.project_dir) + "</code>"
  } else {
    return entryHTML(v, { ...e, role: "assistant", notice: undefined }, at)
  }
  return (
    <div className="entry clawdline-notice" data-role="notice" data-tone={tone} key={"n:" + at}>
      {whoHTML(v, "notice", e.at)}
      <div
        className="body"
        dangerouslySetInnerHTML={{
          __html: '<div class="notice-card"><div class="notice-title">' + esc(title) + "</div>" + detail + "</div>",
        }}
      />
    </div>
  )
}

/* --------------------------------------------------------------------------
   Structured tool output
   ------------------------------------------------------------------------ */

function fileChangesOf(e: Entry): TranscriptFileChange[] | null {
  if (!e || e.role !== "tool" || !Array.isArray(e.fileChanges)) return null
  const changes = e.fileChanges.filter((c) => c && typeof c.path === "string" && c.path.length > 0)
  return changes.length ? changes : null
}

const PLAN_STATUSES: Record<string, true> = { pending: true, inProgress: true, completed: true }

function planOf(e: Entry): TranscriptPlanStep[] | null {
  if (!e || e.role !== "tool" || !Array.isArray(e.plan)) return null
  const steps = e.plan.filter(
    (s) => s && typeof s.step === "string" && s.step.length > 0 && Object.prototype.hasOwnProperty.call(PLAN_STATUSES, s.status),
  )
  return steps.length ? steps : null
}

function activityOf(e: Entry): TranscriptActivity | null {
  if (!e || e.role !== "tool" || !e.activity || typeof e.activity !== "object") return null
  const kind = e.activity.kind
  if (kind !== "called" && kind !== "explored") return null
  if (kind === "explored" && !Array.isArray(e.activity.actions)) return null
  return e.activity
}

const planWords = {
  en: { updatedPlan: "Updated Plan" },
  "zh-Hant": { updatedPlan: "更新後的計畫" },
} as const satisfies Record<"en" | "zh-Hant", Record<"updatedPlan", string>>

/** `planHTML`. */
function planHTML(v: View, e: Entry, at: number) {
  const esc = L.escapeHTML
  const steps = planOf(e) || []
  const card =
    '<section class="plan-card"><header>' + esc(catalogWord("transcript", "updatedPlan")) + '</header><ol>' +
    steps
      .map((step) => {
        const mark = step.status === "completed" ? "✓" : step.status === "inProgress" ? "●" : "○"
        return (
          '<li data-status="' + esc(step.status) + '"><span class="plan-mark">' + mark + "</span><span>" + esc(step.step) + "</span></li>"
        )
      })
      .join("") +
    "</ol></section>"
  return (
    <div className="entry plan" data-role="plan" key={"plan:" + at}>
      <div className="who">{v.who.tool}</div>
      <div className="body" dangerouslySetInnerHTML={{ __html: card }} />
    </div>
  )
}

/** `durationText`. A negative duration is this wire's "the record did not say". */
function durationText(ms: number | undefined): string {
  if (typeof ms !== "number" || ms < 0 || !isFinite(ms)) return ""
  if (ms < 1000) return ms + "ms"
  const seconds = ms / 1000
  return (seconds < 10 ? String(Math.round(seconds * 100) / 100) : String(Math.round(seconds * 10) / 10)) + "s"
}

function activityActionHTML(action: TranscriptAction): string {
  if (!action || typeof action !== "object") return ""
  const esc = L.escapeHTML
  const label = action.kind === "search" ? "Search" : action.kind === "read" ? "Read" : ""
  if (!label) return ""
  const subject =
    action.kind === "search"
      ? String(action.query || action.command || "")
      : String(action.name || action.path || action.command || "")
  const where = action.path && action.path !== subject ? '<span class="activity-path">' + esc(action.path) + "</span>" : ""
  return (
    '<li><span class="activity-verb">' +
    label +
    '</span><span class="activity-detail"><span class="activity-subject">' +
    esc(subject) +
    "</span>" +
    where +
    "</span></li>"
  )
}

/** Only identical, adjacent rows collapse. */
function activityActionsHTML(actions: TranscriptAction[]): string {
  const rows: string[] = []
  let previous: string | null = null
  for (const action of actions) {
    const row = activityActionHTML(action)
    if (!row || row === previous) continue
    rows.push(row)
    previous = row
  }
  return rows.join("")
}

/** `activityCardHTML`. */
function activityCardHTML(v: View, e: Entry, at: number) {
  const activity = activityOf(e) || ({} as Partial<TranscriptActivity>)
  const kind = activity.kind === "explored" ? "explored" : "called"
  const title = kind === "called" ? String(activity.title || e.text || e.tool || "") : ""
  const statusKeys: Record<string, string> = { completed: "toolCompleted", inProgress: "toolRunning", in_progress: "toolRunning", pending: "toolPending", failed: "toolFailed", cancelled: "toolCancelled", unreported: "toolUnreported" }
  const status = activity.status && statusKeys[activity.status] ? catalogWord("antigravity", statusKeys[activity.status]) : activity.status
  const meta = [status, durationText(activity.durationMs)].filter((value) => !!value)
  const actions = kind === "explored" ? activityActionsHTML(activity.actions || []) : ""
  return (
    <div className="entry activity" data-role={kind} key={activity.toolResult ? "act:" + (v.sessionID ?? "") + ":" + activity.toolResult.reference : "act:" + at}>
      <div className="who">{v.who.tool}</div>
      <div className="body"><section className={"activity-card" + (activity.toolResult ? " activity-readable" : "")}>
        <header><span className="activity-kind">{catalogWord("antigravity", kind === "called" ? "toolCalled" : "toolExplored")}</span>
          {title && <span className="activity-title">{title}</span>}
          <span className="activity-meta">{meta.join(" · ")}</span></header>
        {actions && <ul dangerouslySetInnerHTML={{ __html: actions }} />}
        {kind === "called" && (activity.toolResult || activity.result) && <ToolOutput fold={foldsToolOutput(activity.status)}>
          {activity.toolResult
            ? <ToolResult key={(v.sessionID || "") + activity.toolResult.reference} sessionID={v.sessionID} result={activity.toolResult} />
            : <pre className="activity-result">{activity.result}</pre>}
        </ToolOutput>}
      </section></div>
    </div>
  )
}

/** `exploredRunHTML`: read and search commands behind one pill, each a card when opened. */
function exploredRunHTML(v: View, run: Entry[], at: number) {
  const names: string[] = []
  for (const e of run) {
    const count = activityOf(e)?.actions?.length ?? 0
    for (let i = 0; i < count; i++) names.push(e.tool || "shell")
  }
  if (!names.length) for (const e of run) names.push(e.tool || "shell")
  const key = "activity-" + foldKey(run)
  const open = !!v.expanded[key]
  return [foldHTML(v, key, names, open, false, at), ...(open ? run.map((e, n) => activityCardHTML(v, e, at + n)) : [])]
}

function patchPath(path: string | undefined): string {
  return String(path || "").replace(/^\/Users\/[^/]+/, "~")
}

interface DiffLine {
  kind: string
  old: number | ""
  new: number | ""
  text: string
}

/** `unifiedDiffLines`: numbered lines, with only real additions and deletions coloured. */
function unifiedDiffLines(text: string): DiffLine[] {
  const source = String(text || "").split("\n")
  if (source.length && source[source.length - 1] === "") source.pop()
  const out: DiffLine[] = []
  let oldLine: number | null = null
  let newLine: number | null = null
  for (const line of source) {
    const hunk = line.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/)
    if (hunk) {
      oldLine = Number(hunk[1])
      newLine = Number(hunk[2])
      out.push({ kind: "hunk", old: "", new: "", text: line })
    } else if (
      line.indexOf("--- ") === 0 ||
      line.indexOf("+++ ") === 0 ||
      line.indexOf("diff ") === 0 ||
      line.indexOf("index ") === 0 ||
      line.indexOf("\\ No newline") === 0
    ) {
      out.push({ kind: "meta", old: "", new: "", text: line })
    } else if (line.charAt(0) === "-" && oldLine !== null) {
      out.push({ kind: "del", old: oldLine++, new: "", text: line.slice(1) })
    } else if (line.charAt(0) === "+" && newLine !== null) {
      out.push({ kind: "add", old: "", new: newLine++, text: line.slice(1) })
    } else if (oldLine !== null && newLine !== null) {
      out.push({ kind: "context", old: oldLine++, new: newLine++, text: line.charAt(0) === " " ? line.slice(1) : line })
    } else {
      out.push({ kind: "meta", old: "", new: "", text: line })
    }
  }
  return out
}

/** `contentLines`: an added or deleted file, every line on the side that exists. */
function contentLines(text: string | undefined, kind: string): DiffLine[] {
  const source = String(text == null ? "" : text).split("\n")
  if (source.length && source[source.length - 1] === "") source.pop()
  const side = kind === "delete" ? "del" : "add"
  return source.map((line, i) => ({
    kind: side,
    old: side === "del" ? i + 1 : "",
    new: side === "add" ? i + 1 : "",
    text: line,
  }))
}

function linesOfChange(change: TranscriptFileChange): DiffLine[] {
  if (typeof change.unifiedDiff === "string") return unifiedDiffLines(change.unifiedDiff)
  if (typeof change.content === "string") return contentLines(change.content, change.kind)
  return []
}

function diffLineHTML(line: DiffLine): string {
  const esc = L.escapeHTML
  return (
    '<div class="diff-line ' +
    esc(line.kind) +
    '"><span class="old">' +
    esc(line.old) +
    '</span><span class="new">' +
    esc(line.new) +
    "</span><code>" +
    esc(line.text) +
    "</code></div>"
  )
}

/** Enough rows to show an edit's shape without it taking the whole phone screen. */
const PATCH_DETAIL_LINE_LIMIT = 18

function fileChangeHTML(change: TranscriptFileChange, lines: DiffLine[], showLines: boolean): string {
  const esc = L.escapeHTML
  const additions = change.stats?.additions ?? lines.filter((l) => l.kind === "add").length
  const deletions = change.stats?.deletions ?? lines.filter((l) => l.kind === "del").length
  const moved = change.movePath ? '<span class="diff-move">→ ' + esc(patchPath(change.movePath)) + "</span>" : ""
  const stats =
    (additions ? '<span class="add">+' + additions + "</span>" : "") +
    (deletions ? '<span class="del">−' + deletions + "</span>" : "")
  return (
    '<section class="diff-file" data-kind="' +
    esc(change.kind || "change") +
    '"><header><span class="diff-path">' +
    esc(patchPath(change.path)) +
    "</span>" +
    moved +
    '<span class="diff-kind">' +
    esc(change.kind || "change") +
    '</span><span class="diff-stats">' +
    stats +
    "</span></header>" +
    (showLines && lines.length
      ? '<div class="diff-scroll"><div class="diff-lines">' + lines.map(diffLineHTML).join("") + "</div></div>"
      : "") +
    "</section>"
  )
}

/** `patchHTML`: an edit, open by default when it is short. */
function patchHTML(v: View, e: Entry, at: number) {
  const views = (fileChangesOf(e) || []).map((change) => ({ change, lines: linesOfChange(change) }))
  const key = "p" + foldKey([e])
  const lineCount = e.detail?.lineCount ?? views.reduce((total, x) => total + x.lines.length, 0)
  const defaultOpen = !e.detail && lineCount <= PATCH_DETAIL_LINE_LIMIT
  const open = defaultOpen ? v.expanded[key] !== false : !!v.expanded[key]
  return (
    <div className="entry patch" data-role="patch" data-detail={open ? "open" : "collapsed"} key={e.detail ? "patch:" + (v.sessionID ?? "") + e.detail.reference : "p:" + at}>
      <div className="who">{v.who.tool}</div>
      <div className="body">
        <button
          type="button"
          className="patch-title"
          data-fold={key}
          data-default-open={defaultOpen ? "1" : "0"}
          aria-expanded={open ? "true" : "false"}
          onClick={() => v.toggle(key, defaultOpen)}
        >
          <span className="caret">{open ? "⏷" : "⏵"}</span>
          <span className="toolname">{e.tool}</span>
          <span className="subject">{e.text || ""}</span>
        </button>
        {e.detail ? <LazyEntryBody key={(v.sessionID ?? "") + e.detail.reference} sessionID={v.sessionID} detail={e.detail} open={open}
          preview={<div className="patch-body" dangerouslySetInnerHTML={{ __html: views.map((x) => fileChangeHTML(x.change, [], false)).join("") }} />}>
          {(full) => <div className="patch-body" dangerouslySetInnerHTML={{ __html: (full.fileChanges ?? []).map((change) => fileChangeHTML(change, linesOfChange(change), true)).join("") }} />}
        </LazyEntryBody> : <div
          className="patch-body"
          dangerouslySetInnerHTML={{ __html: views.map((x) => fileChangeHTML(x.change, x.lines, open)).join("") }}
        />}
      </div>
    </div>
  )
}

/** The transcript's one delegated click: the copy button inside a rendered code block. */
function copyFrom(ev: MouseEvent<HTMLElement>) {
  const copy = (ev.target as Element).closest?.("button.codecopy")
  if (copy) L.copyCode(copy.getAttribute("data-code-copy") ?? "")
}

/** Browser list markers are painted outside the selected text. Put them in plain-text copies. */
function copyWithListNumbers(ev: ClipboardEvent<HTMLElement>) {
  const selection = window.getSelection()
  if (!selection || selection.isCollapsed || !ev.clipboardData || !selection.rangeCount) return
  const range = selection.getRangeAt(0)
  const body = ev.currentTarget
  if (!body.contains(range.commonAncestorContainer)) return
  const items = Array.from(body.querySelectorAll("ol > li, ul > li")).filter((item) => range.intersectsNode(item))
  if (!items.length) return

  const fragment = range.cloneContents()
  const copiedItems = Array.from(fragment.querySelectorAll("li"))
  if (copiedItems.length !== items.length) return
  copiedItems.forEach((copy, index) => {
    const item = items[index]
    const list = item.parentElement
    if (!list) return
    const siblings = Array.from(list.children).filter((child) => child.tagName === "LI")
    const number = (list instanceof HTMLOListElement ? list.start + siblings.indexOf(item) : 0)
    copy.insertBefore(document.createTextNode(number ? `${number}. ` : "• "), copy.firstChild)
  })
  const holder = document.createElement("div")
  holder.style.cssText = "position:fixed;left:-100000px;top:0;white-space:normal"
  holder.append(fragment)
  document.body.append(holder)
  const plain = holder.innerText
  holder.remove()
  ev.clipboardData.setData("text/plain", plain)
  ev.preventDefault()
}

/**
 * The open session's row: the published list first, and the daemon once if a
 * filter has hidden it. The speaker's name and mark come from its assistant,
 * and the live sweep from its state.
 */
function useSession(id: string, row?: SessionRow): SessionRow | undefined {
  const shown = row ?? L.orderedRows().find((r) => r.id === id)
  // Read the list only while the row is missing from the live one.
  const fetched = useRead(shown ? null : id, () => client.sessions().then((snap) => snap.sessions.find((r) => r.id === id))).data
  return shown ?? fetched
}

/** `txSkeleton`. */
function Skeleton() {
  const shapes = [[88, 54], [96, 78, 43], [71], [92, 61, 34]]
  return (
    <div className="skel" role="status" aria-label={L.strings.webReading}>
      {shapes.map((widths, i) => (
        <div className="entry skel-entry" key={i}>
          <div className="who">
            <span className="bar" />
          </div>
          <div className="body">
            {widths.map((w, j) => (
              <span className="bar" style={{ width: w + "%" }} key={j} />
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}
