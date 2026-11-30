import { useMemo, useState } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { type ViewState } from "./view-state"
import { isSendingAdmitted } from "./chat-items"
import { admittedReceipt, admittedRow } from "./chat-observation"
import {useMessageArrivals} from "./message-arrivals"
import { useBotRequests } from "./BotRequestCard"
import { placeBotRequests, readsBotRequests } from "./bot-request"
import { useBotRequestIO } from "./HeldCards"
import { useBotDirectory } from "./open-bot"
import { useDispatchedWorkShown } from "./dispatched-work-preference"
import { Trace,traceLabel,workingCategory } from "./Trace"
import { chatMood, rosterMood } from "./working"
import type { Words } from "./words"
import type { RefObject } from "react"
import type { ChatCollection, ChatDetail } from "./chat-collections"
import type { StopStatus } from "./chat-turn-controls"
import type { ChatProps } from "./Chat"
function useChatBotRequests(source:SourceClient,bot:W.ProjectAssistantBot,roster:ChatProps["roster"],enabled:boolean) {
  const {machine_id:machineID,bot_id:botID}=bot.key
  const {bots:directoryBots,state:botDirectoryState}=useBotDirectory(machineID)
  const requestBots=useMemo(()=>{
    const ownRoster=roster?.filter(item=>item.key.machine_id===machineID)??[]
    const byID=new Map([...directoryBots,...ownRoster,bot].map(item=>[item.key.bot_id,item]))
    return [...byID.values()]
  },[directoryBots,roster,bot,machineID])
  const requestIO=useBotRequestIO(source)
  const requestReading=useBotRequests({enabled:enabled&&!!requestIO&&readsBotRequests(source),bot:botID,read:requestIO?.list})
  const requestCards=requestReading.reading.state==="ready"?requestReading.reading.cards:undefined
  return {requestIO,requestReading,requestCards,requestBots,botDirectoryState}
}

export interface ChatActivityInputs {
  activeTurn: W.ProjectAssistantReadTurnSummary | undefined
  activity: Record<string, string>
  bot: W.ProjectAssistantBot
  collection: (mode: ChatCollection, cursor?: string) => Promise<true | undefined>
  data: W.ProjectAssistantGetResponse | null
  details: Record<string, ChatDetail>
  draftKey: string
  following: boolean
  head: W.ProjectAssistantReadViewHead | null
  live: boolean
  messages: W.ProjectAssistantMessage[]
  parts: { queued: W.ProjectAssistantMessage[]; chat: W.ProjectAssistantMessage[]; }
  pendingApprovals: number
  pendingPermissionCount: number
  readFailed: (error: unknown) => void
  readTraceDetail: (row: W.ProjectAssistantReadTraceSummary) => Promise<boolean | undefined>
  readTracePreview: (row: W.ProjectAssistantReadTraceSummary, signal: AbortSignal) => Promise<boolean | undefined>
  recoveryRequired: boolean
  roster: readonly W.ProjectAssistantBot[] | undefined
  sendBaselineSeq: RefObject<number>
  sending: string | null
  source: SourceClient
  stopStatus: StopStatus | null
  summary: W.ProjectAssistantBotSummary
  thread: W.ProjectAssistantBackgroundTaskSummary | undefined
  timeline: W.ProjectAssistantReadViewItem[]
  traceMore: string
  traceSummaries: W.ProjectAssistantReadTraceSummary[]
  turns: W.ProjectAssistantReadTurnSummary[]
  view: ViewState
  w: Words
}

export function useChatActivity(c:ChatActivityInputs) {
  const {activeTurn,activity,bot,collection,data,details,draftKey,following,head,live,messages,parts,pendingApprovals,pendingPermissionCount,readFailed,readTraceDetail,readTracePreview,recoveryRequired,roster,sendBaselineSeq,sending,source,stopStatus,summary,thread,timeline,traceMore,traceSummaries,turns,view,w}=c
  const visibleTurn=activeTurn?.state==="waiting_permission"&&pendingPermissionCount===0?undefined:activeTurn
  const showDispatched=useDispatchedWorkShown()
  // Bot request cards (docs/bot-request-cards.md §9): read for this Bot from the local daemon only.
  // Cards are read from the Bot's own machine: this daemon, or that machine over Cloud.
  const {requestIO,requestReading,requestCards,requestBots,botDirectoryState}=useChatBotRequests(source,bot,roster,!thread)
  const [openRequest,setOpenRequest]=useState<W.BotRequestView&{mode?:"view"|"handoff"|"complete"}>()
  const ownMood=live?(data?chatMood(data.source,visibleTurn,pendingApprovals,thread||recoveryRequired?[]:head?.background_tasks):rosterMood(summary)):"idle"
  const mood=ownMood==="idle"&&live&&showDispatched&&rosterMood(summary,true)==="waitingOnWork"?"waitingOnWork":ownMood
  const queuedIDs=new Set(parts.queued.map(message=>message.id)),chatTimeline=timeline.filter(row=>!row.message||!queuedIDs.has(row.message.id))
  const liveTraceTurn=live?visibleTurn?.id:undefined
  const requests=useMemo(()=>placeBotRequests(requestCards??[],chatTimeline.flatMap(row=>row.work?[row.work]:[])),[requestCards,timeline,parts.queued])
  const pendingSend=view.heldOutcomes.get(draftKey)
  const sendingAccepted=pendingSend?.intent.command.operation==="send"&&admittedReceipt(pendingSend.receipt)
  const confirmed=sendingAccepted?admittedRow(pendingSend!.intent as W.ProjectAssistantSendRequest,pendingSend!.receipt,messages):undefined
  // A matching body before the receipt is ambiguous. Keep the sending status
  // visible without drawing two copies of the text or treating it as admitted.
  const hideProvisionalText=isSendingAdmitted(sending,messages,sendBaselineSeq.current)
  const motion=useMessageArrivals({items:messages,ready:!!data&&!recoveryRequired,following,seq:m=>m.seq,id:m=>m.id,
    skip:m=>queuedIDs.has(m.id)||m.id===confirmed?.id||m.kind==="notice"})
  const traceGroups=new Map<string,W.ProjectAssistantReadTraceSummary[]>()
  for(const row of traceSummaries){
    const rows=traceGroups.get(row.turn_id)??[]
    rows.push(row);traceGroups.set(row.turn_id,rows)
  }
  // A thread's brief is drawn as its own card, not as a message, so a trace anchored there would vanish.
  const briefID=thread?messages.find(message=>message.seq===1)?.id:undefined
  const turnAnchors=new Map<string,string>()
  for(const message of messages){
    if(!queuedIDs.has(message.id)&&message.id!==briefID&&(message.kind==="user"||message.kind==="assistant"&&!turnAnchors.has(message.turn_id)))turnAnchors.set(message.turn_id,message.id)
  }
  const liveSteps=liveTraceTurn?traceGroups.get(liveTraceTurn)??[]:[]
  // A thread page shows its live steps in the progress card instead of under the working line.
  const workingSteps=thread?[]:liveSteps
  const latestStep=liveSteps.find(row=>workingCategory(row.category))
  // On a thread page the progress card already names the current step.
  const currentActivity=liveTraceTurn&&!thread?activity[liveTraceTurn]||(latestStep?traceLabel(latestStep.category,w):""):""
  const currentStop=stopStatus&&stopStatus.turn===data?.conversation.active_turn_id?stopStatus.state:undefined
  const stopText=currentStop==="sending"?w.stopSending:currentStop==="acknowledged"?w.stopAcknowledged:currentStop==="unknown"?w.stopUnconfirmed:undefined
  const moreTraceTurn=traceMore?traceSummaries.at(-1)?.turn_id:undefined
  const moreOrphanTraces=!!moreTraceTurn&&moreTraceTurn!==liveTraceTurn&&!turnAnchors.has(moreTraceTurn)
  const loadMoreTraces=()=>void collection("traces",traceMore).catch(readFailed)
  const afterMessage=(message:W.ProjectAssistantMessage)=>{
    const rows=traceGroups.get(message.turn_id)
    if(!rows?.length||message.turn_id===liveTraceTurn||turnAnchors.get(message.turn_id)!==message.id)return
    const more=message.turn_id===moreTraceTurn
    return <div className="pa-turn-trace" data-trace-turn={message.turn_id}>
      <Trace summaries={rows} incomplete={more} details={details} more={more} onMore={loadMoreTraces}
        onDetail={readTraceDetail} onPreview={readTracePreview} w={w}/></div>
  }
  const orphanTraces=traceSummaries.filter(row=>row.turn_id!==liveTraceTurn&&!turnAnchors.has(row.turn_id))
  const queuedCount=head?.queued_turn_count??0
  const unknownCount=head?.unknown_turn_count??0
  const restartMessages=new Map(messages.filter(message=>message.notice?.key==="restart_continuation").map(message=>[message.turn_id,message]))
  const restartTurn=turns.find(turn=>restartMessages.has(turn.id)&&["queued","accepted","running","waiting_permission"].includes(turn.state))
  const restartNotice=restartTurn?restartMessages.get(restartTurn.id):undefined
  const restartInterruption=turns.find(turn=>turn.state==="unknown"&&(turn.failure_field==="restart"||turn.failure_field==="restart_confirmed"))
  const userTurns=new Set(messages.filter(message=>message.kind==="user").map(message=>message.turn_id))
  const restartWaitingCount=turns.filter(turn=>["queued","accepted"].includes(turn.state)&&userTurns.has(turn.id)).length
  return {workingSteps,afterMessage,botDirectoryState,chatTimeline,confirmed,currentActivity,currentStop,hideProvisionalText,liveSteps,liveTraceTurn,loadMoreTraces,mood,moreOrphanTraces,moreTraceTurn,motion,openRequest,orphanTraces,pendingSend,queuedCount,requestBots,requestCards,requestIO,requestReading,requests,restartInterruption,restartNotice,restartWaitingCount,sendingAccepted,setOpenRequest,showDispatched,stopText,unknownCount,visibleTurn}
}
