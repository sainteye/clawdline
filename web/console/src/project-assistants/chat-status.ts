import type {OpenWorkDestination} from "./work-destination"
import {useDiscoveryInbox} from "./DiscoveryInbox"
import {combineChatTools,extraChatTools} from "./chat-tools"
import {botToolEnabled} from "./bot-tools"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { sameBot, type ViewState } from "./view-state"
import { type BotInfoTab } from "./BotSidePanel"
import { serverTitle } from "./DevServers"
import {useDevServerObservation} from "./useDevServerObservation"
import { toast } from "../overlays/toast"
import type { ArtifactSendResult } from "./ArtifactWorkspace"
import { exchangeEntries, type ExchangeScope } from "./exchanges"
import { useHandoffCard } from "./useHandoffCard"
import type { MarkupPicture } from "../session/ImageMarkup.js"
import { useBotCall } from "./BotCall"
import { useTurnReviewDismissal } from "./TurnInterruption"
import { canMarkConversationRead } from "./conversation-read"
import type { Words } from "./words"
import { liveBackgroundTask, type BackgroundTask } from "./BackgroundTasks"
import { botBrowserSupported } from "./bot-browser-entry"
import type { Dispatch, RefObject, SetStateAction } from "react"
import type { DraftInput } from "./inputs"
function backgroundWorkPlacement(tasks: BackgroundTask[], timeline: readonly W.ProjectAssistantReadViewItem[], scope?: ExchangeScope) {
  const backgroundRunning=tasks.some(liveBackgroundTask)
  const running=tasks.filter(task=>task.state==="active"||task.state==="waiting_permission")
  // Incoming requests can run in a hidden worker, leaving the parent turn idle.
  if(!scope||!running.length)return {backgroundRunning,capsuleTasks:tasks,exchangeRunning:false}
  const entries=exchangeEntries(timeline.flatMap(row=>row.message?[row.message]:[]),scope)
  const incomingIDs=new Set(entries.filter(({exchange})=>!sameBot(exchange.source.key,scope.key)).map(({exchange})=>exchange.id))
  const inlineIDs=new Set(running.filter(task=>incomingIDs.has(task.id)).map(task=>task.id))
  return {backgroundRunning,capsuleTasks:tasks.filter(task=>!inlineIDs.has(task.id)),exchangeRunning:inlineIDs.size>0}
}

export interface ChatStatusInputs {
  activeTurn: W.ProjectAssistantReadTurnSummary | undefined
  bot: W.ProjectAssistantBot
  browserOpener: HTMLButtonElement | null
  busy: boolean
  call: ReturnType<typeof useBotCall>["call"]
  changeText: (value: string) => void
  chatTimeline: W.ProjectAssistantReadViewItem[]
  current:()=>readonly SourceClient[]
  data: W.ProjectAssistantGetResponse | null
  draftKey: string
  editingHandoff: boolean
  enabled: boolean
  entryDraft: { text: string; quote: string; }
  files: DraftInput[]
  filesLost: boolean
  flush: () => void
  handoff: ReturnType<typeof useHandoffCard>
  head: W.ProjectAssistantReadViewHead | null
  images: MarkupPicture[]
  infoOpen: boolean
  infoTab: BotInfoTab
  legacyBlocked: () => boolean
  live: boolean
  messages: W.ProjectAssistantMessage[]
  onOpenWork?: OpenWorkDestination
  queuedCount: number
  quote: string
  reconnecting: boolean
  recoveryRequired: boolean
  refresh: (manual?: boolean) => Promise<void>
  repaintJournal: () => void
  restartInterruption: W.ProjectAssistantReadTurnSummary | undefined
  restartNotice: W.ProjectAssistantMessage | undefined
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  scroll: RefObject<HTMLDivElement | null>
  send: (additional?: { message?: W.ProjectAssistantMessage | undefined; text: string; } | undefined) => Promise<ArtifactSendResult>
  setLegacyRemoveFailed: Dispatch<SetStateAction<boolean>>
  setQuote: Dispatch<SetStateAction<string>>
  source: SourceClient
  templateOpener: HTMLButtonElement | null
  text: string
  thread: W.ProjectAssistantBackgroundTaskSummary | undefined
  turns: W.ProjectAssistantReadTurnSummary[]
  unknown: boolean
  valid: () => boolean
  view: ViewState
  visibleTurn: W.ProjectAssistantReadTurnSummary | undefined
  w: Words
}

export function useChatStatus(c:ChatStatusInputs) {
  const {activeTurn,bot,browserOpener,busy,call,changeText,chatTimeline,data,draftKey,editingHandoff,enabled,entryDraft,files,filesLost,flush,handoff,head,images,infoOpen,infoTab,legacyBlocked,live,messages,queuedCount,quote,reconnecting,recoveryRequired,refresh,repaintJournal,restartInterruption,restartNotice,scope,scroll,send,setLegacyRemoveFailed,setQuote,source,templateOpener,text,thread,turns,unknown,valid,view,visibleTurn,w}=c
  const requestTurnReview=async()=>{
    const result=await send({text:w.turnReviewPrompt})
    if(valid()&&result.state==="accepted")toast(w.turnReviewAccepted)
    if(valid()&&result.state==="refused"&&["pa_stale_version","pa_stale_generation"].includes(result.code??""))void refresh(true)
    return result.state
  }
  const {showTurnReview,clearTurnReview}=useTurnReviewDismissal({draftKey,head,turns,restartInterruption,visible:!thread&&!restartNotice&&!reconnecting})
  const canRequestTurnReview=enabled&&!unknown&&!busy&&!legacyBlocked()&&!call.active&&!activeTurn
    &&!editingHandoff&&!handoff.busy&&!handoff.error&&handoff.card?.state!=="draft"
  const taskRows=head?.background_tasks
  const tasks=thread||recoveryRequired?[]:taskRows??[]
  const {backgroundRunning,capsuleTasks,exchangeRunning}=backgroundWorkPlacement(tasks,chatTimeline,head?.current_fence)
  const exchangeReplyTurns=new Set(messages.flatMap(message=>message.exchange&&message.turn_id===message.exchange.reply_turn_id?[message.turn_id]:[]))
  // A snapshot includes the last finished turn alongside the active one.
  const visibleInterruptions=turns.filter(turn=>!["queued","accepted","running","waiting_permission"].includes(turn.state)
    &&(turn.state!=="succeeded"||!activeTurn&&!exchangeRunning)
    &&turn.failure_field!=="restart_resumed"&&!(restartNotice&&turn.id===restartInterruption?.id)
    &&!(turn.state==="cancelled"&&(!turn.failure_code&&!turn.started_at||exchangeReplyTurns.has(turn.id))))
  const queueLimited=queuedCount>turns.filter(turn=>turn.state==="queued"||turn.state==="accepted").length
  const waitingTurn=!visibleTurn&&live?turns.find(turn=>(turn.state==="accepted"||turn.state==="queued")&&messages.at(-1)?.id===turn.message_id):undefined
  const browserAvailable=!thread&&botBrowserSupported(source)
  const canReadActions=!!data&&!recoveryRequired&&source.current?.()!==false&&canMarkConversationRead(data.source)
  // Closed details read only when the conversation actually moves; the open panel follows every chat read.
  const servers=useDevServerObservation({source,bot,enabled,active:!thread&&canReadActions&&!browserOpener&&!templateOpener,pulse:infoOpen&&infoTab==="details"?head:head?.event_frontier})
  // A disabled tool reads nothing and shows nothing; its data stays on the source.
  const discovery=useDiscoveryInbox({source,current:c.current,key:bot.key,enabled:!thread&&canReadActions&&botToolEnabled(bot,"discovery"),writable:enabled,
    sequence:head?.bot_version??0,messages,openWork:c.onOpenWork,takeoverOff:bot.work_review==="off"})
  // Registered once at module load, so the hooks run in the same order every render.
  const extraTools=extraChatTools.map(useTool=>useTool(bot,!thread&&canReadActions))
  const {toolEntries,toolWorkspace,afterToolMessage}=combineChatTools([discovery,...extraTools])
  const serverLabel=serverTitle(servers.state,w)
  const legacyLocked=legacyBlocked()
  const legacyProblem=view.unverifiedDrafts.problem(draftKey)
  const legacyRows=view.unverifiedDrafts.history(draftKey,scope)
  const legacyDrafts=legacyLocked&&!legacyRows.length&&entryDraft.text?[entryDraft]:legacyRows
  const canEditLegacy=enabled&&!busy&&!unknown&&!legacyLocked&&!call.active&&!text&&!quote&&!images.length&&!files.length&&!filesLost
  const editLegacyDraft=(draft:{text:string;quote:string})=>{
    if(!canEditLegacy||!valid())return
    changeText(draft.text)
    if(draft.quote){setQuote(draft.quote);view.quotes.set(draftKey,draft.quote)}
    flush()
    scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()
  }
  const removeLegacyDraft=()=>{
    if(!valid())return
    setLegacyRemoveFailed(!view.unverifiedDrafts.dismiss(draftKey,scope))
    repaintJournal()
  }
  return {toolEntries,toolWorkspace,afterToolMessage,backgroundRunning,browserAvailable,canEditLegacy,canReadActions,canRequestTurnReview,capsuleTasks,clearTurnReview,editLegacyDraft,exchangeRunning,legacyDrafts,legacyLocked,legacyProblem,queueLimited,removeLegacyDraft,requestTurnReview,serverLabel,servers,showTurnReview,taskRows,tasks,visibleInterruptions,waitingTurn}
}
