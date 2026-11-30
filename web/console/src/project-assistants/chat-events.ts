import type * as W from "@clawdline/contract"
import { canWrite, sameFence } from "./view-state"
import { turnSummary } from "./read-views"
import { activityOf } from "./working"
import { visibleTrace } from "./Trace"
import { browserToolTrace } from "./bot-browser-entry"
import type { ChatCollection } from "./chat-collections"

/** One change to the activity line shown under a running turn. */
export type ActivityChange = { turn: string; text: string }

/** What a page of events changes beside the timeline itself. */
export interface EventPageEffects {
  /** Turn summaries to place, in event order. */
  turns: W.ProjectAssistantReadTurnSummary[]
  /** Activity lines to set; "" clears a turn's line once its reply arrives. */
  activity: ActivityChange[]
  browserTraces: W.ProjectAssistantTrace[]
  permissions: W.ProjectAssistantPermissionOffer[]
  /** The feature was disabled or the source stopped being writable: writes in flight stop. */
  abortWrites: boolean
  /** The collections whose summaries this page may have changed. */
  collections: ChatCollection[]
}

/**
 * Reads a page of events answered under the same fence as `before`. A queued
 * turn is placed whatever its fence; everything else counts only for the
 * current fence.
 */
export function eventPageEffects(page:W.ProjectAssistantReadViewResponse,before:W.ProjectAssistantReadViewHead,deferTraceCount:boolean):EventPageEffects {
  const effects:EventPageEffects={turns:[],activity:[],browserTraces:[],permissions:[],abortWrites:false,collections:[]}
  for(const row of page.items){const event=row.event!
    if(event.turn&&(event.turn.state==="queued"||sameFence(event.turn.fence,page.head.current_fence)))effects.turns.push(turnSummary(event.turn))
    if(!sameFence(event.fence,page.head.current_fence))continue
    if(event.message?.kind==="assistant"&&event.message.turn_id)effects.activity.push({turn:event.message.turn_id,text:""})
    if(event.trace){
      if(browserToolTrace(event.trace))effects.browserTraces.push(event.trace)
      const now=visibleTrace(event.trace)?activityOf(event.trace):""
      if(now)effects.activity.push({turn:event.trace.turn_id,text:now})
    }
    if(event.permission)effects.permissions.push(event.permission)
    if(event.kind==="feature_disabled"||event.source&&!canWrite(event.source))effects.abortWrites=true
  }
  if(before.pending_permission_count!==page.head.pending_permission_count||page.items.some(row=>row.event?.permission))effects.collections.push("permissions")
  const traceChanged=page.items.some(row=>row.event?.trace)
  if(traceChanged||!deferTraceCount&&before.trace_category_count!==page.head.trace_category_count)effects.collections.push("traces")
  return effects
}

/** Applies activity changes in order; clearing a turn without a line keeps the same object. */
export function applyActivity(old:Record<string,string>,changes:readonly ActivityChange[]) {
  let next=old
  for(const {turn,text} of changes){
    if(text)next={...next,[turn]:text}
    else if(next[turn])next={...next,[turn]:""}
  }
  return next
}
