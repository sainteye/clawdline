import type * as W from "@clawdline/contract"
import { errorCode } from "./client"
import type { ChatPermissionSummary } from "./chat-items"
import { canWrite, currentPermission } from "./view-state"
import { liveBackgroundTask } from "./BackgroundTasks"
import { permissionState } from "./PermissionCard"
import { isMemoryProposal } from "./DecisionCard"
import type { BackgroundStopResult } from "./chat-background-tasks"
import type { BotVoiceAnswerResult, BotVoiceObservation, BotVoicePermission } from "./bot-voice-tools"

export interface VoicePermissionCard {
  summary: ChatPermissionSummary
  offer?: W.ProjectAssistantPermissionOffer
}

/** The chat's pending approvals as a voice call reads them, oldest first. */
export function voiceCallPermissions(cards:readonly VoicePermissionCard[],head:W.ProjectAssistantReadViewHead):BotVoicePermission[] {
  return cards.filter(({summary,offer})=>!isMemoryProposal(summary,offer)&&currentPermission(summary,head)&&permissionState(offer??summary)==="pending")
    .sort((a,b)=>a.summary.anchor_message_seq-b.summary.anchor_message_seq)
    .map(({summary,offer})=>({id:summary.id,request:offer?.decision?.question||offer?.action?.title||summary.title||"",
      options:offer?.options.map(option=>({id:option.id,label:option.label}))}))
}

/** Presses one option a voice call named on a card the chat still shows. */
export async function answerVoiceCallPermission(
  cards:readonly VoicePermissionCard[],
  answer:(offer:W.ProjectAssistantPermissionOffer,option:W.ProjectAssistantPermissionOption)=>Promise<unknown>,
  permission:string,option:string,signal:AbortSignal,
):Promise<BotVoiceAnswerResult> {
  const offer=cards.find(card=>card.summary.id===permission)?.offer
  const choice=offer?.options.find(item=>item.id===option)
  if(!offer||!choice||signal.aborted)return "unavailable"
  try{await answer(offer,choice);return "answered"}
  catch(e){const code=errorCode(e);return code==="pa_outcome_unknown"?"outcome_unknown":`failed:${code||"unknown"}`}
}

/** The voice call is built before the background hook; it reaches the latest render's stop through this ref. */
export function voiceBackgroundStopper(latest:{readonly current:(task:W.ProjectAssistantBackgroundTaskSummary)=>Promise<BackgroundStopResult>}) {
  return (task:W.ProjectAssistantBackgroundTaskSummary,signal:AbortSignal):Promise<BackgroundStopResult>=>
    signal.aborted?Promise.resolve("unavailable"):latest.current(task)
}

export interface VoiceCallState {
  data: {source:W.ProjectAssistantSourceStatus}|null
  head: W.ProjectAssistantReadViewHead|null
  epoch: string
  /** The chat cannot act now: stale, recovering, offline, hidden, or another surface owns it. */
  blocked: boolean
  owner: readonly unknown[]
  turns: BotVoiceObservation["turns"]
  messages: BotVoiceObservation["messages"]
  activity: Readonly<Record<string,string>>
  entryActivity: string
  permissions: readonly VoicePermissionCard[]
  moreHistory: boolean
  frontier: number
  handoffReady: boolean
}

/** What a voice call sees of the chat, or null while the chat cannot act for it. */
export function observeVoiceCall(s:VoiceCallState):BotVoiceObservation|null {
  const {data:d,head:h}=s
  if(!d||!h||!s.epoch||s.blocked||!canWrite(d.source))return null
  return {
    owner:JSON.stringify([...s.owner,s.epoch]),
    sourceEpoch:s.epoch,
    fence:h.current_fence,activeTurn:h.conversation.active_turn_id,turns:s.turns,
    messages:s.messages,
    activity:h.conversation.active_turn_id?(s.activity[h.conversation.active_turn_id]||s.entryActivity):"",
    background:(h.background_tasks??[]).filter(liveBackgroundTask),
    permissions:voiceCallPermissions(s.permissions,h),
    moreHistory:s.moreHistory,
    frontier:s.frontier,caughtUp:s.handoffReady&&h.event_frontier<=s.frontier,
  }
}
