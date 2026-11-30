import type { ProjectAssistantPermissionOffer, ProjectAssistantReadTraceSummary, ProjectAssistantTrace } from "@clawdline/contract"
import { useEffect, useRef, useState, type ReactNode } from "react"
import { richText } from "../legacy/js/view/markdown.js"
import { BackgroundStop } from "./BackgroundTasks"
import { ThinkingOrb } from "./ThinkingOrb"
import { visibleTrace, workingCategory } from "./Trace"
import { elapsedText, plainStep, progressFacts, threadProgressBounds, type PlainStep } from "./thread-progress"
import type { Words } from "./words"

type Summary = ProjectAssistantReadTraceSummary

/** The live progress of a background thread's running turn: what it is doing
 * now, how long that has taken, and whether it has gone quiet for too long. */
export function ThreadProgress({ steps, details, onDetail, stop, onAddMessage, now: fixedNow, w }: {
  steps: readonly Summary[]
  details: Readonly<Record<string, ProjectAssistantTrace | ProjectAssistantPermissionOffer>>
  onDetail: (row: Summary) => Promise<boolean | undefined>
  stop?: ReactNode
  onAddMessage?: () => void
  /** Fixed clock for rendering outside a browser; omitted, the card ticks every second. */
  now?: number
  w: Words
}) {
  const [tick, setTick] = useState(() => Date.now())
  const [all, setAll] = useState(false)
  // effect-exception(other): A wall clock drives the elapsed and stuck labels.
  useEffect(() => {
    if (fixedNow !== undefined) return
    const timer = setInterval(() => setTick(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [fixedNow])
  const now = fixedNow ?? tick
  const facts = progressFacts(steps, now, row => workingCategory(row.category))
  const shown = all ? facts.steps : facts.steps.slice(0, threadProgressBounds.recentSteps)
  const wanted = [...new Set([facts.current, facts.intent, ...shown].filter((row): row is Summary => !!row))]
  const requested = useRef(new Map<string, string>())
  const read = useRef(onDetail)
  read.current = onDetail
  const signature = wanted.map(row => row.id + "\u0000" + row.detail_cursor).join("\u0001")
  // effect-exception(other): Asks the parent's reader for each shown step whose snapshot changed.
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
  const meta = [
    w.threadStepsDone.replace("{n}", String(facts.doneCount)),
    facts.currentStartedAt !== undefined && w.threadCurrentFor.replace("{t}", elapsedText(now - facts.currentStartedAt, w)),
    facts.lastActivityAt !== undefined ? w.threadLastActivity.replace("{t}", elapsedText(now - facts.lastActivityAt, w)) : facts.steps.length > 0 && w.threadNoTimes,
  ].filter(Boolean)

  return <section className="pa-thread-progress" aria-label={w.threadProgress} data-stuck={facts.stuck || undefined}>
    <header className="pa-thread-progress-now">
      <span className="pa-thread-progress-label">
        {facts.stuck
          ? <span className="pa-thread-progress-badge" role="status">{w.threadStuck}</span>
          : <ThinkingOrb size={14} state="working" color="var(--pa-accent, currentColor)"/>}
        <small>{w.threadNow}</small>
      </span>
      <strong>{current?.text ?? (facts.current ? w.threadStepLoading : w.threadStarting)}</strong>
      {intent && <span className="pa-thread-progress-intent">{intent.text}</span>}
    </header>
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
  </section>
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

/** The thread page's slot for the card: present only while a thread's turn runs. */
export function ThreadLiveProgress({ thread, live, turn, activeTurn, writable, composer, stop, stopDisabled, ...card }: {
  thread: boolean; live: boolean; turn?: string; activeTurn?: string; writable: boolean
  steps: readonly Summary[]
  details: Readonly<Record<string, ProjectAssistantTrace | ProjectAssistantPermissionOffer>>
  onDetail: (row: Summary) => Promise<boolean | undefined>
  composer: () => HTMLTextAreaElement | null | undefined
  stop: () => void; stopDisabled: boolean; w: Words
}) {
  if (!thread || !live || !turn) return null
  return <ThreadProgress key={turn} {...card}
    onAddMessage={writable ? () => composer()?.focus() : undefined}
    stop={activeTurn ? <BackgroundStop labeled w={card.w} key={activeTurn} disabled={stopDisabled} action={stop}/> : undefined}/>
}
