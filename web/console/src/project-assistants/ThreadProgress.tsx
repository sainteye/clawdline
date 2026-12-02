import type { ProjectAssistantPermissionOffer, ProjectAssistantReadTraceSummary, ProjectAssistantTrace } from "@clawdline/contract"
import { useEffect, useRef, useState, type ReactNode } from "react"
import { richText } from "../legacy/js/view/markdown.js"
import { useNow } from "../reads/hooks.js"
import { BackgroundStop } from "./BackgroundTasks"
import { ThinkingOrb } from "./ThinkingOrb"
import { visibleTrace, workingCategory } from "./Trace"
import { elapsedText, plainStep, progressFacts, threadProgressBounds, type PlainStep } from "./thread-progress"
import type { Words } from "./words"

type Summary = ProjectAssistantReadTraceSummary

/** The live progress of a background thread's running turn, drawn like the
 * Bot chat's working row: one collapsed line naming the current step, which
 * opens to the plan, timing and recent steps. Nothing inside it scrolls; the
 * opened card grows with the timeline. */
export function ThreadProgress({ steps, details, onDetail, stop, onAddMessage, stopStatus, waiting = false, now: fixedNow, w }: {
  steps: readonly Summary[]
  details: Readonly<Record<string, ProjectAssistantTrace | ProjectAssistantPermissionOffer>>
  onDetail: (row: Summary) => Promise<boolean | undefined>
  stop?: ReactNode
  onAddMessage?: () => void
  /** What the stop request has reached, said in place of the current step. */
  stopStatus?: string
  /** The turn waits for the person, as the Bot chat's working row shows it. */
  waiting?: boolean
  /** Fixed clock for rendering outside a browser; omitted, the card ticks every second. */
  now?: number
  w: Words
}) {
  const tick = useNow(1000, fixedNow === undefined)
  // Held in state: the card re-renders every second and an uncontrolled
  // disclosure would not survive it.
  const [open, setOpen] = useState(false)
  const [all, setAll] = useState(false)
  const now = fixedNow ?? tick
  const facts = progressFacts(steps, now, row => workingCategory(row.category))
  const shown = all ? facts.steps : facts.steps.slice(0, threadProgressBounds.recentSteps)
  const wanted = [...new Set([facts.current, facts.intent, ...shown].filter((row): row is Summary => !!row))]
  const requested = useRef(new Map<string, string>())
  const read = useRef(onDetail)
  read.current = onDetail
  const signature = wanted.map(row => row.id + "\u0000" + row.detail_cursor).join("\u0001")
  useEffect(() => {
    for (const row of wanted) {
      if (requested.current.get(row.id) === row.detail_cursor) continue
      requested.current.set(row.id, row.detail_cursor)
      void read.current(row)
    }
  }, [signature])

  const plain = (row?: Summary): PlainStep | undefined => {
    const trace = row && details[row.id]
    return trace && "text" in trace && visibleTrace(trace) ? plainStep(trace, w) : undefined
  }
  const current = plain(facts.current)
  const intent = facts.intent && facts.intent !== facts.current ? plain(facts.intent) : undefined
  const line = stopStatus || (waiting ? w.waiting_permission : current?.text ?? (facts.current ? w.threadStepLoading : w.threadStarting))
  const time = facts.currentStartedAt !== undefined ? elapsedText(now - facts.currentStartedAt, w) : undefined
  const meta = [
    w.threadStepsDone.replace("{n}", String(facts.doneCount)),
    time !== undefined && w.threadCurrentFor.replace("{t}", time),
    facts.lastActivityAt !== undefined ? w.threadLastActivity.replace("{t}", elapsedText(now - facts.lastActivityAt, w)) : facts.steps.length > 0 && w.threadNoTimes,
  ].filter(Boolean)

  return <details className="pa-working-steps pa-flow-disclosure pa-thread-progress" aria-label={w.threadProgress} data-stuck={facts.stuck || undefined}
    open={open} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="pa-turn pa-working" data-waiting={waiting || undefined} title={w.threadProgress}>
      {facts.stuck
        ? <span className="pa-thread-progress-badge">{w.threadStuck}</span>
        : <ThinkingOrb state={waiting ? "listening" : "working"} size={16} color={waiting ? "var(--warning,#F0A030)" : "var(--pa-dim,#999)"}/>}
      <span className="pa-working-text" role="status">{line}</span>
      {time && <span className="pa-working-time" aria-hidden="true">{time}</span>}
      <svg className="pa-working-chevron" viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m4.5 2.5 3.5 3.5-3.5 3.5"/></svg>
    </summary>
    <div className="pa-thread-progress-body">
      {intent && <p className="pa-thread-progress-intent">{intent.text}</p>}
      <p className="pa-thread-progress-meta">{meta.join(" · ")}</p>
      {facts.stuck && <div className="pa-thread-progress-stuck">
        <p>{w.threadStuckDetail.replace("{m}", String(Math.round(threadProgressBounds.stuckSeconds / 60)))}</p>
        <div className="pa-actions">
          {onAddMessage && <button type="button" className="pa-pill" onClick={onAddMessage}>{w.threadAddMessage}</button>}
          {stop}
        </div>
      </div>}
      {shown.length > 0 && <ol className="pa-thread-progress-steps" aria-label={w.threadRecentSteps}>
        {shown.map(row => <ProgressStep key={row.id} id={row.id} step={plain(row)} w={w}/>)}
      </ol>}
      {facts.steps.length > threadProgressBounds.recentSteps &&
        <button type="button" className="pa-thread-progress-all" aria-expanded={all} onClick={() => setAll(value => !value)}>
          {all ? w.threadShowRecent : w.threadShowAll.replace("{n}", String(facts.steps.length))}
        </button>}
    </div>
  </details>
}

function ProgressStep({ id, step, w }: { id: string; step?: PlainStep; w: Words }) {
  // Held in state: the card re-renders every second and an uncontrolled
  // disclosure would not survive it.
  const [open, setOpen] = useState(false)
  if (!step) return <li className="pa-thread-progress-step" data-trace-id={id}><span className="pa-thread-step-line">{w.threadStepLoading}</span></li>
  const state = step.outcome === "running" ? w.threadStepRunning : step.outcome === "failed" ? w.threadStepFailed : w.threadStepDone
  const line = <span className="pa-thread-step-line">
    <span className="pa-thread-step-mark" data-outcome={step.outcome} role="img" aria-label={state}>
      {step.outcome === "running" ? <ThinkingOrb size={12} color="var(--pa-dim)"/> : step.outcome === "failed" ? "✕" : "✓"}
    </span>
    <span className="pa-thread-step-text">{step.text}</span>
  </span>
  if (!step.detail) return <li className="pa-thread-progress-step" data-trace-id={id} data-kind={step.kind}>{line}</li>
  const prose = step.kind === "thought" || step.kind === "message" || step.kind === "plan"
  return <li className="pa-thread-progress-step" data-trace-id={id} data-kind={step.kind}>
    <details className="pa-flow-disclosure" open={open} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>{line}</summary>
      {prose
        ? <div className="pa-thread-step-detail pa-markdown" dangerouslySetInnerHTML={{ __html: richText(step.detail) }}/>
        : <pre className="pa-thread-step-detail">{step.detail}</pre>}
    </details>
  </li>
}

/** The working row at the end of a chat's timeline: on a thread page the
 * progress card, present only while the thread's turn runs; elsewhere the Bot
 * chat's own working row. */
export function ThreadLiveProgress({ thread, chat, live, turn, activeTurn, writable, composer, stop, stopDisabled, ...card }: {
  thread: boolean; live: boolean; turn?: string; activeTurn?: string; writable: boolean
  /** The ordinary Bot chat's working row, shown instead when this is not a thread. */
  chat: ReactNode
  stopStatus?: string; waiting?: boolean
  steps: readonly Summary[]
  details: Readonly<Record<string, ProjectAssistantTrace | ProjectAssistantPermissionOffer>>
  onDetail: (row: Summary) => Promise<boolean | undefined>
  composer: () => HTMLTextAreaElement | null | undefined
  stop: () => void; stopDisabled: boolean; w: Words
}) {
  if (!thread) return chat
  if (!live || !turn) return null
  return <ThreadProgress key={turn} {...card}
    onAddMessage={writable ? () => composer()?.focus() : undefined}
    stop={activeTurn ? <BackgroundStop labeled w={card.w} key={activeTurn} disabled={stopDisabled} action={stop}/> : undefined}/>
}
