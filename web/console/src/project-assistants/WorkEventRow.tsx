import type * as W from "@clawdline/contract"
import { ChevronIcon } from "../ui/ChevronIcon.js"
import { useNow } from "../reads/hooks.js"
import { WorkIcon } from "./WorkIcon"
import { hashParts, workCloseAttention, workLinkTone, type WorkEventView, type WorkTone } from "./work-event"
import { workFollowUpLabel } from "./dispatched-work"
import { sessionReportLine } from "./session-report"
import { elapsed } from "./working"
import type { Words } from "./words"
import "./work-event.css"

/** Running rows in the chat stay calm: a static dot marks active work without a spinning loader. */
function RowWorkIcon({ tone }: { tone: WorkTone }) {
  if (tone === "running") {
    return <svg className="pa-work-icon" viewBox="0 0 16 16" width={15} height={15} fill="currentColor" aria-hidden="true" focusable="false">
      <circle cx="8" cy="8" r="3"/>
    </svg>
  }
  return <WorkIcon tone={tone}/>
}

/** A sentence with long commit ids drawn as their first eight characters. */
export function HashText({ text }: { text: string }) {
  return <>{hashParts(text).map((part, i) => "hash" in part
    ? <code key={i} className="pa-work-hash" title={part.hash}>{part.hash.slice(0, 8)}</code>
    : <span key={i}>{part.text}</span>)}</>
}

function Chips({ commit, files, keep, w }: { commit?: string; files: readonly string[]; keep?: string; w: Words }) {
  if (!commit && !files.length && !keep) return null
  return <span className="pa-work-event-chips">
    {commit && <code className="pa-work-chip" title={commit}>{commit.slice(0, 8)}</code>}
    {files.map(name => <span key={name} className="pa-work-chip" title={w.workPanelReportFiles}>
      <svg viewBox="0 0 16 16" width="11" height="11" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" aria-hidden="true" focusable="false"><path d="M4 1.5h5l3 3v10H4z"/></svg>{name}</span>)}
    {keep && <span className="pa-work-chip" title={keep}>{w.workKeepSession}</span>}
  </span>
}

/** One work message: which task, what happened, the worker's own line, and the evidence that exists. */
export function WorkEventRow({ view, at, timeFormat, onOpen, w }: {
  view: WorkEventView; at: string; timeFormat: Intl.DateTimeFormat; onOpen?: () => void; w: Words
}) {
  const time = Date.parse(at)
  const summary = sessionReportLine(view.summary)
  const body = <>
    <span className="pa-work-event-head">
      <RowWorkIcon tone={view.tone}/>
      <strong>{view.title}</strong>
      {view.label && <span className="pa-work-event-label">{view.label}</span>}
      {Number.isFinite(time) && <time dateTime={at}>{timeFormat.format(time)}</time>}
      {onOpen && <ChevronIcon direction="right"/>}
    </span>
    {summary && <span className="pa-work-event-summary"><HashText text={summary}/></span>}
    <Chips commit={view.commit} files={view.files} keep={view.keep} w={w}/>
  </>
  return onOpen
    ? <button type="button" className="pa-work-event" data-tone={view.tone} aria-haspopup="dialog" title={w.workEventOpen} onClick={onOpen}>{body}</button>
    : <div className="pa-work-event" data-tone={view.tone}>{body}</div>
}

/** What a task is doing now: its live state, how long it has run, and any review note. */
export function workTaskLabel(work: W.ProjectAssistantWorkLink, w: Words, now: number) {
  if (work.state === "executing" && work.delivery_unknown) return w.dispatchedStateDeliveryUnknown
  if (work.state === "waiting_for_person") return w.dispatchedStateNeedsYou
  if (work.state === "failed" && work.failure_reason) return w.workEventNotStarted
  return workFollowUpLabel(work, w, now) ?? w[work.state] ?? w.unknown
}

/** The dispatch point of a task in the conversation; the panel holds its evidence and verification. */
export function WorkTaskRow({ work, review, onOpen, w }: {
  work: W.ProjectAssistantWorkLink; review?: string; onOpen?: () => void; w: Words
}) {
  const tone = workLinkTone(work)
  const closeAttention = workCloseAttention(work.close_blocker, w)
  const running = tone === "running" || tone === "queued" || tone === "review"
  const now = useNow(1000, running && !!work.started_at)
  const time = running ? elapsed(work.started_at, now) : ""
  const body = <>
    <span className="pa-work-event-head">
      <RowWorkIcon tone={tone}/>
      <strong>{work.title || w.sessionTask}</strong>
      <span className="pa-work-event-label">{workTaskLabel(work, w, now)}</span>
      {time && <time className="pa-work-elapsed">{time}</time>}
      {onOpen && <ChevronIcon direction="right"/>}
    </span>
    {closeAttention && <span className="pa-work-event-summary" role="status">{closeAttention}</span>}
    {review && <span className="pa-work-event-summary" role="status">{review}</span>}
    {tone === "done" && <Chips commit={work.landing_commit || work.delivery_commit} files={[]} w={w}/>}
  </>
  return onOpen
    ? <button type="button" className="pa-work-event pa-work-task-row" data-tone={tone} data-state={work.state} aria-haspopup="dialog" title={w.workEventOpen} onClick={onOpen}>{body}</button>
    : <div className="pa-work-event pa-work-task-row" data-tone={tone} data-state={work.state}>{body}</div>
}
