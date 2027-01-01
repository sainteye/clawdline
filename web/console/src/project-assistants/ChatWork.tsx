import type * as W from "@clawdline/contract"
import { Fragment, useState } from "react"
import type React from "react"
import { BotAvatar } from "./BotAvatar"
import { WorkEventRow } from "./WorkEventRow"
import { WorkPanel, type WorkPanelEvent } from "./WorkPanel"
import { workEventOf } from "./work-event"
import { workReviewHeldSummary, workReviewNotice, type ChatItem } from "./chat-items"
import type { SourceClient } from "./client"
import type { Words } from "./words"

type MessageItem = Extract<ChatItem, { kind: "message" }>

/**
 * The chat's work messages and dispatch points, gathered by task: each
 * message becomes one event row, and any row opens the task's panel.
 */
export function useChatWork({ timeline, messages, chat, reviews, source, language, timeFormat, onOpenWork, arrivals, onArrivalEnd, afterMessage, w }: {
  timeline: readonly W.ProjectAssistantReadViewItem[]; messages: readonly W.ProjectAssistantMessage[]; chat: readonly ChatItem[]
  reviews: ReadonlyMap<string, { text?: string; details?: string }>; source?: SourceClient; language: string; timeFormat: Intl.DateTimeFormat
  onOpenWork?: (work: W.ProjectAssistantWorkLink, view?: "session") => void
  arrivals?: ReadonlySet<string>; onArrivalEnd?: (id: string) => void; afterMessage?: (message: W.ProjectAssistantMessage) => React.ReactNode; w: Words
}) {
  const links = new Map<string, W.ProjectAssistantWorkLink>()
  for (const row of timeline) if (row.work) links.set(row.work.task_id, row.work)
  const events: WorkPanelEvent[] = messages.flatMap(message => {
    const view = workEventOf(message, links, w)
    return view ? [{ message, view }] : []
  })
  const views = new Map(events.map(event => [event.message.id, event.view]))
  const [panel, setPanel] = useState<string | null>(null)
  const dispatches = new Map(chat.flatMap(item => item.kind === "work" && item.dispatch ? [[item.work.task_id, item.dispatch] as const] : []))
  const row = (item: MessageItem) => {
    const view = views.get(item.id)
    if (!view) return undefined
    return <Fragment key={JSON.stringify([item.kind, item.id])}>
      <div className="pa-work-event-anchor" data-task-id={view.taskID || undefined} data-message-id={item.id} data-message-seq={item.message.seq}
        data-arrival={arrivals?.has(item.id) || undefined} onAnimationEnd={e => { if (e.animationName === "pa-bubble-enter") onArrivalEnd?.(item.id) }}>
        <WorkEventRow view={view} at={item.message.at} timeFormat={timeFormat} onOpen={() => setPanel(view.panel)} w={w}/>
      </div>{afterMessage?.(item.message)}</Fragment>
  }
  const work = panel ? links.get(panel) : undefined
  const shown = panel ? events.filter(event => event.view.panel === panel) : []
  const dialog = panel && (work || shown.length > 0)
    ? <WorkPanel key={panel} title={work?.title || shown.at(-1)?.view.title || w.sessionTask} work={work} events={shown}
      review={work ? reviews.get(work.task_id) : undefined} dispatch={dispatches.get(panel)} source={source} language={language} timeFormat={timeFormat}
      onOpenWork={onOpenWork} onClose={() => setPanel(null)} w={w}/>
    : null
  return { row, open: setPanel, dialog }
}

/** A supplement another Bot added to a request reads as that Bot speaking. */
export function supplementOf(message: W.ProjectAssistantMessage) {
  return message.notice?.key === "exchange_supplement" && message.notice.requester ? message.notice : undefined
}

export function SupplementSpeaker({ message, w }: { message: W.ProjectAssistantMessage; w: Words }) {
  const notice = supplementOf(message)
  if (!notice) return null
  return <span className="pa-supplement-speaker">{notice.requester_appearance && <BotAvatar appearance={notice.requester_appearance} size={18}/>}
    <span>{w.exchangeSupplementFrom.replace("{name}", () => notice.requester ?? "")}</span></span>
}

/** The latest review state of each task the Bot is following up, from the review notices and their turns. */
export function workReviews(messages: readonly W.ProjectAssistantMessage[], turns: readonly W.ProjectAssistantReadTurnSummary[], w: Words) {
  const states=new Map(turns.map(turn=>[turn.id,turn.state]))
  const reviews=new Map<string,{text?:string;details?:string}>()
  for(const message of messages){
    const notice=workReviewNotice(message)
    if(!notice)continue
    const state=states.get(message.turn_id)
    if(notice.key==="work_review_held")reviews.set(notice.task,workReviewHeldSummary(message,w,true))
    else if(notice.key==="work_review_waiting")reviews.set(notice.task,{text:w.workReviewQueued})
    else if(state==="queued"||state==="accepted"||state==="running"||state==="waiting_permission"){
      const text=notice.key==="restart_continuation"?w.workReviewResuming:state==="queued"||state==="accepted"?w.workReviewQueued:w.workReviewRunning
      reviews.set(notice.task,{text,details:notice.key==="work_review"?message.text:reviews.get(notice.task)?.details})
    }else if(state==="unknown"||state==="failed"||state==="cancelled")reviews.set(notice.task,{text:w.workReviewHeld})
    else reviews.set(notice.task,{details:notice.key==="work_review"?message.text:reviews.get(notice.task)?.details})
  }
  return reviews
}
