import { ContextMenu, type CompactBlock } from "./ContextMenu"
import { BackChevron } from "./roster-icons"
import { ContextActionStatusRow, useContextActionStatus } from "./NewSessionStatusRow"
import { ChatModel } from "./ChatModel"
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react"
import "../session/jump.css"
import {BACKOFF} from "../session/transcript-follow"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { useCommittedReadPaint } from "./chat-read-paint"
import { ChatDropTarget } from "./chat-file-drop"
import { useBackgroundTasks, type BackgroundStopResult } from "./chat-background-tasks"
import { type ChatMutate } from "./chat-outcome"
import { ChatQueue, useQueueActions, useQueueState } from "./chat-queue"
import { useBotEdits, useBotExport } from "./chat-bot-edits"
import { useChatMemory, type ChatLineFailure } from "./chat-memory"
import { useChatCollections } from "./chat-collections"
import type { ChatReader } from "./chat-reader"
import { answerPermission } from "./chat-permission-answer"
import { compactConversation, useTurnStop } from "./chat-turn-controls"
import { useChatRead } from "./chat-read"
import { useChatActivity } from "./chat-activity"
import { useChatStatus } from "./chat-status"
import { useChatAttachments } from "./chat-attachments"
import { useSendJournal, clearHeldAttachments, discardHeldSend, pauseComposerDraft, restoreSendDraft, resumeComposerDraft, retryHeldSend, sendFailure, sendMessage, TURN_REVIEW_PREFIX, submitCallSend, type SendContext } from "./chat-send"
import { useReadCursor } from "./chat-read-cursor"
import { readEarlier } from "./chat-history"
import { preflightWrite } from "./chat-preflight"
export { withPermissionRecovery } from "./chat-permission-answer"
import { authorized, command, errorCode, failure } from "./client"
import { botIdentity, canRead, canWrite, currentPermission, draftIdentity, permissionDeadline, sameBot, sameConversation, type HeldOutcome, type ViewState } from "./view-state"
import { decisionReplyOf } from "./decision-reply"
import { answeredMemoryRows, memoryCardsInSection, partitionMessages, workingSubject } from "./chat-items"
import type { ChatPermissionSummary } from "./chat-items"
import { admittedReceipt, ChatObservation } from "./chat-observation"
import {browserViewingPage, localViewingReport, watchBotViewing} from "./bot-viewing"
import {hostedConsole} from "../pages/terminal/api"
import {failureSentence} from "../legacy/js/core/failure-text.js"
import {ChatFollow} from "./chat-follow"
import {agentName} from "./fallback-settings"
import { BotAvatar } from "./BotAvatar"
import { DispatchedWorkStrip } from "./DispatchedWorkStrip"
import { BotRequestDetail, BotRequestLine } from "./BotRequestCard"
import { ChatHeldCards } from "./HeldCards"
import { AgentBadge } from "./AgentMark"
import "./chat-presentation.css"
import { LeadStarter } from "./LeadStarter"
import { showLeadStarter } from "./lead-starter"
import { LeadSetup, useLeadSetup } from "./LeadSetup"
import {BotSidePanel,type BotInfoTab} from "./BotSidePanel"
import { DevServers, DevServerTitle } from "./DevServers"
import { BotSettings } from "./BotSettings"
import { BotTemplate } from "./BotTemplate"
import { TeamApprovals } from "./Groups"
import { Routines } from "./Routines"
import { MemoryPanel } from "./MemoryPanel"
import {OutputLibrary} from "./OutputLibrary"
import type {ArtifactComposerAccess,ArtifactSendResult} from "./ArtifactWorkspace"
import { ChatRows } from "./ChatRows"
import { HandoffCard } from "./HandoffCard"
import { handoffWords } from "./handoff-card-words"
import { useHandoffCard } from "./useHandoffCard"
import { Composer } from "./Composer"
import { sendAttachmentKey, type SendAttachments } from "./send-attachments"
import type { MarkupPicture } from "../session/ImageMarkup.js"
import { BotCallBar, useBotCall, useBotCallStart } from "./BotCall"
import { BotVoicePanel, useBotVoice } from "./BotVoicePanel"
import type { BotVoiceAnswerResult, BotVoiceObservation } from "./bot-voice-tools"
import { isBotCallSend, type CallInput } from "./bot-call"
import { PermissionCard, permissionMachineLabel, permissionState, samePermission } from "./PermissionCard"
import { DecisionCard, decisionsUnderCapsules, isMemoryProposal, MemoryProposalReceipt, memorySuggestionInChat } from "./DecisionCard"
import { decisionFollowUp, type DecisionFollowUp } from "./decision-focus"
import { useChatDecisionFocus } from "./useChatDecisionFocus"
import { useMessageFocus } from "./message-focus"
import { Trace } from "./Trace"
import { liveActivity } from "./working"
import {FallbackProgress} from "./FallbackProgress"
import { WorkingTransition } from "./WorkingTransition"
import { ChatJump, followAfterResize, useUnseen } from "./ChatJump"
import { ThreadBrief } from "./ThreadBrief"
import { botWorkspaceName, providerSetupFailure, readOnlyReason, settingsReadOnlyReason } from "./source-errors"
import { TurnInterruption, TurnReviewNotice } from "./TurnInterruption"
import { RuleList } from "./RuleList"
import { BotManage } from "./BotManage"
import { ProjectMark } from "./ProjectMark"
import { botMentionCandidates } from "./BotMentionField"
import type { Words } from "./words"
import { ChatSkeleton, useShowAfter } from "./PaLoading"
import { UnsentActions, unsentDiscardKind } from "./UnsentRetry"
import { BackgroundCapsule, BackgroundHandoff, BackgroundDuration, BackgroundList, BackgroundStop, backgroundTaskLabel, liveBackgroundTask, type BackgroundTask } from "./BackgroundTasks"
import { BotBrowser, BotBrowserChip, botBrowserWord } from "./BotBrowser"

export {EventRefreshMs,PushedEventFallbackMs} from "./chat-push"






// These facts belong to the page's journal rows. A full reload restores a row
// for receipt lookup or manual retry, without borrowing the old page's grant.

type PermissionViewCard={summary:W.ProjectAssistantReadPermissionSummary;offer?:W.ProjectAssistantPermissionOffer}


export function pendingPermissionView(head:W.ProjectAssistantReadViewHead|null,cards:readonly PermissionViewCard[],now:number) {
  if(!head||head.pending_permission_count===0)return {count:0,nextDeadline:Infinity}
  // The collection can be paged. Keep counting requests we have yet to read.
  const loadedPending=cards.filter(({summary})=>summary.state==="pending").length
  let count=Math.max(0,head.pending_permission_count-loadedPending),nextDeadline=Infinity
  for(const {summary,offer} of cards){
    if(!currentPermission(summary,head)||permissionState(summary,now)!=="pending")continue
    const value=offer&&samePermission(summary,offer)?offer:summary
    if(permissionState(value,now)!=="pending")continue
    count++
    nextDeadline=Math.min(nextDeadline,permissionDeadline(value),permissionDeadline(summary))
  }
  return {count:Math.min(count,head.pending_permission_count),nextDeadline}
}

export interface ChatProps {
  summary: W.ProjectAssistantBotSummary; source:SourceClient; current:()=>readonly SourceClient[];
  accountKey:string;readerID?:string;projectName?:string;projectIcon?:W.Icon;machineName?:string;view:ViewState;w:Words;language:string;onBack:()=>void;
  openedAt?:number;showBack?:boolean;backLabel?:string;voiceShortcut?:number;thread?:BackgroundTask;editProfileRequest?:number;roster?:readonly W.ProjectAssistantBot[];projectNameOf?:(bot:W.ProjectAssistantBot)=>string|undefined;projectIconOf?:(bot:W.ProjectAssistantBot)=>W.Icon|undefined;pushed?:boolean;
  onBotChanged:(bot:W.ProjectAssistantBot)=>void;onOpenBot?:(key:W.ProjectAssistantBotKey)=>void;onOpenWork?:(work:W.ProjectAssistantWorkLink, view?:"session")=>void;onDeleted?:()=>void;onRead?:()=>void;onNewSession?:()=>void;newSessionCount?:number
  /** The decision a push notification opened this chat at, and the call that consumes it. */
  focusDecision?:string;onDecisionFocused?:()=>void
  /** The message a push about it opened this chat at, and the call that consumes it. */
  focusMessage?:string;onMessageFocused?:()=>void
}

// Chat rows show a short summary of each exchange; the panel reads its full text.

type ChatPermissionCard = {
  summary:ChatPermissionSummary
  offer:W.ProjectAssistantPermissionOffer|undefined
  identity:string
}

function permissionSections(cards:ChatPermissionCard[],visible:ChatPermissionCard[],pending:number,head:W.ProjectAssistantReadViewHead|null) {
  const memory=cards.filter(({summary,offer})=>isMemoryProposal(summary,offer))
  const memoryIDs=new Set(memory.map(({summary})=>summary.id))
  const approvals=visible.filter(({summary})=>!memoryIDs.has(summary.id))
  const pendingMemory=memoryCardsInSection(memory).filter(({summary,offer})=>currentPermission(summary,head)&&permissionState(summary)==="pending"&&permissionState(offer??summary)==="pending")
  const memoryHistory=new Map(visible.filter(({summary,offer})=>memoryIDs.has(summary.id)&&(summary.state==="answered"||offer?.state==="answered")).map(card=>[card.summary.id,card]))
  return {pendingMemory,memoryHistory,approvals,pendingApprovals:Math.max(0,pending-pendingMemory.length)}
}


function chatMemoryTimeline(history:readonly W.ProjectAssistantReadViewItem[],timeline:readonly W.ProjectAssistantReadViewItem[],memory:ReadonlyMap<string,ChatPermissionCard>,hasEarlier:boolean,briefID?:string) {
  return [...(briefID?timeline.filter(row=>row.message?.id!==briefID):timeline),...answeredMemoryRows([...memory.values()],history,hasEarlier)]
}

function memoryReceiptRenderer(memory:ReadonlyMap<string,ChatPermissionCard>,name:string,readDetail:(id:string,cursor:string)=>Promise<boolean>,w:Words) {
  return (id:string)=>{
    const card=memory.get(id)
    return card&&<MemoryProposalReceipt key={card.identity} summary={card.summary} offer={card.offer} name={name} onDetail={()=>readDetail(id,card.summary.detail_cursor)} w={w}/>
  }
}

function ChatErrorLine({error,errorField,memoryError,checkingUpdates,retry,release,releaseRiskID,busy,enabled,w}:{
  error:string;errorField?:string;memoryError:ChatLineFailure|null;checkingUpdates:boolean;retry:()=>void
  release:()=>void;releaseRiskID:string;busy:boolean;enabled:boolean;w:Words
}) {
  const code=error||memoryError?.code
  if(!code)return null
  const field=error?errorField:memoryError?.field
  const cleanup=error==="pa_capacity_full"&&field==="owned_cleanup"
  const settlement=error==="pa_capacity_full"&&field==="steering_settlement"
  return <div className="pa-chat-error" role="alert">
    <span>{field==="read_deadline"?w.readTimedOut:field==="inspect_interrupted_turn"?w.sendInterrupted:providerSetupFailure(field,w)??(cleanup?w.sendCleanupPending:settlement?w.steerSettlementFull:code==="cli_not_installed"?w.setup_cli_not_installed:code==="provider_version_unsupported"?w.setup_version_unsupported:failureSentence({code},{sentence:w.unavailable}))}</span>
    <button type="button" className="pa-pill" onClick={retry} disabled={checkingUpdates} aria-busy={checkingUpdates||undefined}>{memoryError||field==="read_deadline"?w.retry:w.refresh}</button>
    {cleanup&&<button type="button" className="pa-pill" title={w.releaseUnconfirmedRisk} aria-describedby={releaseRiskID} onClick={release} disabled={busy||!enabled} aria-busy={busy||undefined}>{w.releaseUnconfirmed}</button>}
    {cleanup&&<small id={releaseRiskID} className="pa-chat-error-risk">{w.releaseUnconfirmedRisk}</small>}
  </div>
}


/** The memory panel's dream undo, where the source can undo a dream. */
function dreamUndo(source:SourceClient,key:W.ProjectAssistantBotKey,mutate:(run:(fence:unknown,signal:AbortSignal)=>Promise<unknown>)=>Promise<unknown>,reopen:()=>Promise<unknown>){
  return source.undoDream?async(id:string)=>{
    await mutate((_,signal)=>source.undoDream!({command:command(key,"memory_save"),dream_id:id},signal))
    await reopen()
  }:undefined
}

export function Chat({summary,source,current,accountKey,readerID,view,w,language,onBack,onBotChanged,onOpenBot,onOpenWork,onDeleted,onRead,onNewSession,newSessionCount,projectName,projectIcon,machineName,openedAt,showBack=false,backLabel,thread,editProfileRequest,roster,projectNameOf,projectIconOf,voiceShortcut,focusDecision,onDecisionFocused,focusMessage,onMessageFocused,pushed=false}:ChatProps) {
  const teamCards=source.canTeamCards?.()===true
  const deferTraceCount=source.canDeferTraceCount?.()===true
  const key=summary.bot.key,identity=botIdentity(key),draftKey=draftIdentity(accountKey,key)
  const grant=useRef(source.authorizationRevision).current
  const scope=useRef({key:{...key},project:{...summary.bot.project},conversation_id:summary.bot.conversation_id}).current
  const [recoveryRequired,setRecoveryRequired]=useState(()=>view.recoveryRequired.has(draftKey)),recovery=useRef(recoveryRequired)
  const [infoTab,setInfoTab]=useState<BotInfoTab>("details"),[infoOpen,setInfoOpen]=useState(false),[settingsRevision,setSettingsRevision]=useState(0)
  const memoryProposals=useRef<HTMLElement>(null)
  const setSettings=(open:boolean)=>{if(open)setInfoTab("settings");setInfoOpen(open)}
  const openInfo=(tab:BotInfoTab)=>{setInfoTab(tab);setInfoOpen(true);if(tab==="details")servers.refresh();if(tab==="memory"&&!memoryShown.current)void memoryPanel.open()}
  const profileName=useRef<HTMLInputElement>(null),focusedProfile=useRef(0)
  useLayoutEffect(()=>{
    if(editProfileRequest){setInfoTab("settings");setInfoOpen(true)}
  },[editProfileRequest])
  const identityButton=useRef<HTMLButtonElement>(null)
  const focusedThread=useRef("")
  const [templateOpener,setTemplateOpener]=useState<HTMLButtonElement|null>(null)
  const [browserOpener,setBrowserOpener]=useState<HTMLButtonElement|null>(null)
  const [checkingUpdates,setCheckingUpdates]=useState(false)
  const browserFocus=useRef<HTMLButtonElement|null>(null)
  useLayoutEffect(()=>{
    if(browserOpener){browserFocus.current=browserOpener;return}
    const opener=browserFocus.current
    if(!opener)return
    browserFocus.current=null
    if(opener.getClientRects().length&&!opener.disabled)opener.focus({preventScroll:true})
    else {
      const selectedTab=identityButton.current?.closest(".pa-chat-layout")?.querySelector<HTMLElement>('.pa-info-panel:not([hidden]) [aria-selected="true"]')
      const fallback=selectedTab??identityButton.current
      fallback?.focus({preventScroll:true})
    }
  },[browserOpener])
  const [data,setData]=useState<W.ProjectAssistantGetResponse|null>(null)
  const [timeline,setTimeline]=useState<W.ProjectAssistantReadViewItem[]>([]),timelineRef=useRef(timeline)
  const [snapshotActiveWork,setSnapshotActiveWork]=useState<W.ProjectAssistantWorkLink[]>([])
  const opening = useRef<{ at: number; trace?: string }>({at:openedAt ?? performance.now()})
  const prepareReadDisplay=useCommittedReadPaint(data,timeline)
  // Each decision answered from this page and the turn its reply started.
  const [decisionTurns,setDecisionTurns]=useState<Record<string,string>>({}),decisionProgress=useRef<Record<string,DecisionFollowUp|undefined>>({})
  // A question this chat already shows is not also pushed while it is on
  // screen. Only the console served by this machine reports it.
  useEffect(()=>hostedConsole()?undefined:watchBotViewing(key.bot_id,scope.conversation_id,browserViewingPage(),localViewingReport),[key.bot_id,scope.conversation_id])
  const lent=useRef<ChatReader|null>(null)
  const collections=useChatCollections(lent,source,recoveryRequired)
  const {permissionsRead,permissions,permissionRows,observedBrowserTraces,traceSummaries,details,permissionMore,traceMore,
    collection,readTraceDetail,readTracePreview,readPermissionDetails}=collections
  const [turns,setTurns]=useState<W.ProjectAssistantReadTurnSummary[]>([]),[activity,setActivity]=useState<Record<string,string>>({})
  const [permissionTick,setPermissionTick]=useState(0)
  const collapsedPermissions=useRef(new Set<string>())
  const [head,setHead]=useState<W.ProjectAssistantReadViewHead|null>(null),headRef=useRef(head)
  // The journal identifies the previous send independently of the entry draft.
  const heldAtMount=useRef(view.heldOutcomes.get(draftKey)).current,heldSendAtMount=heldAtMount?.intent.command.operation==="send"?heldAtMount.intent as W.ProjectAssistantSendRequest:null
  // A send this page still has a request open for, from a Chat that was left: shown as sending until its own answer lands.
  const awaiting=useRef(heldSendAtMount&&view.heldOutcomes.transporting(draftKey,heldSendAtMount.command.idempotency_key)?heldSendAtMount:null),inFlightAtMount=awaiting.current
  // Capture the entry draft before any asynchronous source read or composer edit.
  const entryDraft=useRef({text:view.draft(draftKey),quote:view.quotes.get(draftKey)??""}).current
  const entryChecked=useRef(false),entryUnknown=useRef(false)
  const legacyAtMount=useRef(view.unverifiedDrafts.active(draftKey,scope)).current
  const acceptedAtMount=admittedReceipt(heldAtMount?.receipt)?heldSendAtMount:null
  const observation=useRef(new ChatObservation(heldAtMount?.receipt)).current
  const uncertain=()=>{const held=view.heldOutcomes.get(draftKey);return !!held&&!(held.intent.command.operation==="send"&&admittedReceipt(held.receipt))}
  const [text,setText]=useState(()=>legacyAtMount?.text??entryDraft.text),[quote,setQuote]=useState(legacyAtMount?.quote??entryDraft.quote)
  const [reconnecting,setReconnecting]=useState(false),retryDelay=useRef(BACKOFF.firstMs)
  const [error,setError]=useState(""),[errorField,setErrorField]=useState<string>(),[receipt,setReceipt]=useState<W.ProjectAssistantReceipt|null>(()=>view.heldOutcomes.get(draftKey)?.receipt??null),[busy,setBusy]=useState(!!inFlightAtMount),[sending,setSending]=useState<string|null>((inFlightAtMount??acceptedAtMount)?.text??null)
  const [localSend,setLocalSend]=useState("")
  const [unknown,setUnknown]=useState(()=>(uncertain()&&!inFlightAtMount)||view.heldOutcomes.problem(draftKey)==="unreadable"),[earlierLoading,setEarlierLoading]=useState(false)
  const [more,setMore]=useState(""),[following,setFollowing]=useState(true),[draftDurable,setDraftDurable]=useState(true)
  const [legacyRemoveFailed,setLegacyRemoveFailed]=useState(false)
  const [journalRevision,setJournalRevision]=useState(0)
  const recoveryKey=JSON.stringify([draftKey,scope.conversation_id,"recovering"])
  const pausedKey=JSON.stringify([draftKey,scope.conversation_id,"paused"])
  const [recoveringID,setRecoveringID]=useState(()=>view.draft(recoveryKey))
  const [paused,setPaused]=useState(()=>!!view.draft(pausedKey))
  const [pendingAttachments,setPendingAttachments]=useState<Record<string,SendAttachments|null>>({})
  const [retrying,setRetrying]=useState("")
  const [discardFailed,setDiscardFailed]=useState("")
  const [receiptCheckRevision,requestReceiptCheck]=useState(0)
  const retryInFlight=useRef(false)
  const assetKey=(id:string,attempt?:string)=>sendAttachmentKey(draftKey,scope.conversation_id,id,attempt)
  const attachmentsFor=(held:HeldOutcome)=>assetKey(held.intent.command.idempotency_key,held.intent.command.client_attempt_id)
  const clearPendingAttachments=(held:HeldOutcome)=>clearHeldAttachments(sendCtx(),held)
  const repaintJournal=()=>setJournalRevision(n=>n+1)
  const legacyBlocked=()=>!!view.unverifiedDrafts.active(draftKey,scope)||!!view.unverifiedDrafts.problem(draftKey)
    || (entryUnknown.current&&!view.unverifiedDrafts.continuing(draftKey,scope))
  const scroll=useRef<HTMLDivElement>(null),alive=useRef(true),currentData=useRef(data),lastSeq=useRef(0),epoch=useRef("")
  const callViewFrontier=useRef(0)
  const queue=useQueueState(),steeringScope=JSON.stringify([draftKey,scope.conversation_id,grant])
  // The call is created later in this render; the read loop ends it when the source disconnects.
  const callRef=useRef<ReturnType<typeof useBotCall>["call"]|null>(null)
  const refreshRun=useRef<(manual:boolean)=>Promise<void>>(async()=>{}),refreshQueue=useRef<(manual?:boolean)=>Promise<void>>(async()=>{})
  const follow=useMemo(()=>new ChatFollow(source),[source])
  const refresh=useCallback((manual=false)=>{follow.interrupt();return refreshQueue.current(manual)},[follow])
  const pushedRef=useRef(pushed);pushedRef.current=pushed
  const checkForUpdates=async(retryMemory?:()=>Promise<void>)=>{
    setCheckingUpdates(true)
    try{await Promise.all([(!retryMemory||error)&&refresh(true),retryMemory?.()])}finally{setCheckingUpdates(false)}
  }
  const timer=useRef<ReturnType<typeof setTimeout>|null>(null),eventControl=useRef<AbortController|null>(null),activeMutations=useRef(new Set<AbortController>())
  const reads=useRef(new Set<AbortController>()),collectionBusy=useRef(new Map<string,AbortController>()),historyCursors=useRef(new Set<string>())
  const restored=useRef(false),followingRef=useRef(true),sendBaselineSeq=useRef(0)
  const messages=timeline.flatMap(row=>row.message?[row.message]:[])
  currentData.current=data;timelineRef.current=timeline;headRef.current=head
  const fence=useCallback((d:W.ProjectAssistantGetResponse):W.ProjectAssistantFence=>({key:d.bot.key,project:d.bot.project,conversation_id:d.conversation.id,binding_id:d.conversation.binding_id,generation:d.conversation.generation}),[])
  const valid=useCallback(()=>alive.current&&current().some(s=>s===source&&s.machineID===key.machine_id&&s.authorizationRevision===grant),[source,current,grant,key.machine_id])
  const enabled=!recoveryRequired&&!!data&&canWrite(data.source)
  useLayoutEffect(()=>{
    const field=profileName.current
    if(!editProfileRequest||focusedProfile.current===editProfileRequest||!infoOpen||infoTab!=="settings"||!enabled||!field)return
    focusedProfile.current=editProfileRequest
    field.scrollIntoView({block:"center"})
    field.focus({preventScroll:true})
  },[editProfileRequest,infoOpen,infoTab,enabled])
  const leadSetupBot=data?.bot
  const leadSetupEligible=enabled&&!thread&&!!leadSetupBot?.lead&&key.bot_id==="default-lead"&&!leadSetupBot.login_profile
    &&(leadSetupBot.agent==="claude"||leadSetupBot.agent==="codex")&&data?.conversation.last_message_seq===0
  const leadSetup=useLeadSetup(source,leadSetupEligible,leadSetupBot?.agent)
  const handoff=useHandoffCard(source,current,head?.current_fence,enabled&&!thread,
    JSON.stringify([head?.current_fence,head?.memory_revision,head?.conversation.active_turn_id,head?.conversation.active_turn_id?"":head?.bot_version]))
  const [editingHandoff,setEditingHandoff]=useState(false)
  useEffect(()=>{if(!handoff.available)setEditingHandoff(false)},[handoff.available])
  const fail=useCallback((e:unknown)=>{if(valid()){setErrorField((e as Partial<W.ProjectAssistantErrorResponse>|null)?.error?.field);setError(errorCode(e))}},[valid])
  const changeText=(value:string)=>{view.stage(draftKey,value);setText(value)}
  const flush=()=>setDraftDurable(view.flush(draftKey))
  const archiveLegacyDraft=useCallback(()=>{
    const next=view.archiveUnverifiedDraft(draftKey,scope)
    if(next&&!view.heldOutcomes.has(draftKey)){setText(next.text);setQuote(next.quote)}
  },[view,draftKey,scope])
  const {read,readFailed,request}=useChatRead({activeMutations,alive,archiveLegacyDraft,awaiting,callRef,callViewFrontier,collection,collectionBusy,collections,current,currentData,deferTraceCount,draftKey,entryChecked,entryDraft,entryUnknown,epoch,error,eventControl,fail,follow,headRef,heldAtMount,historyCursors,identity,lastSeq,lent,observation,opening,prepareReadDisplay,pushed,pushedRef,reads,recovery,recoveryKey,refresh,refreshQueue,refreshRun,repaintJournal,requestReceiptCheck,retryDelay,scope,setActivity,setBusy,setData,setError,setHead,setMore,setQuote,setReceipt,setReconnecting,setRecoveryRequired,setSending,setSnapshotActiveWork,setText,setTimeline,setTurns,setUnknown,source,summary,teamCards,timelineRef,timer,uncertain,valid,view})

  useLayoutEffect(()=>{
    const el=scroll.current;if(!el||!data)return
    if(!restored.current){const saved=view.position.get(draftKey);el.scrollTop=saved?.following===false?saved.top:el.scrollHeight;followingRef.current=saved?.following??true;setFollowing(followingRef.current);restored.current=true}
    else if(followingRef.current)el.scrollTop=el.scrollHeight
  },[messages,timeline,turns,queue.editor,data,draftKey,view])
  // The end of the conversation also grows without a new message: background work starting or
  // ending, the dispatched-work list opening. A reader at the newest end stays there; one who
  // scrolled up keeps their place, because content added below the viewport does not move it.
  useEffect(()=>{
    const el=scroll.current,content=el?.firstElementChild
    if(!el||!content||typeof ResizeObserver==="undefined")return
    const observer=new ResizeObserver(()=>{if(restored.current)followAfterResize(el,followingRef,setFollowing)})
    observer.observe(content)
    return()=>observer.disconnect()
  },[!!data])
  const markVisible=useReadCursor({thread:!!thread,scroll,currentData,readerID,valid,recovering:()=>recovery.current,reads,summary,scope,source,current,fail,onRead,
    changed:[messages,data]})
  useEffect(()=>{identityButton.current?.focus({preventScroll:true})},[identity])
  const onScroll=()=>{const el=scroll.current;if(!el)return;const end=el.scrollHeight-el.scrollTop-el.clientHeight<=1;followingRef.current=end;setFollowing(end);view.position.set(draftKey,{top:el.scrollTop,following:end});markVisible()}
  const mutate:ChatMutate=(operation,options)=>preflightWrite({reader:lent.current!,currentData,activeMutations,source,current,fence},operation,options)
  const [images,setImages]=useState<MarkupPicture[]>([])
  const {editBot,saveSettings,checkSettings,saveModel}=useBotEdits({source,botKey:key,mutate,valid,headRef,
    adoptBot:bot=>setData(old=>old?{...old,bot}:old),onBotChanged,onSaved:()=>{setSettingsRevision(n=>n+1);setSettings(false)},w})
  const {exporting,exportError,exportBot}=useBotExport(source,current,key,valid,reads)
  const marker="clawdline.bot-inputs."+draftKey
  const {attach,canAttach,canInput,composerState,dragHandlers,dropTarget,fileError,files,filesLost,imageReads,missingFiles,missingPictures,pausedAssets,readingImages,recovering,recoveryNotice,rememberFiles,setFileError,setFiles,setFilesLost,setRecovery,setRecoveryNotice,setSkipMissing,setUploading,skipMissing,uploadControl,uploading}=useChatAttachments({attachmentsFor,busy,clearPendingAttachments,data,draftKey,enabled,entryDraft,error,fail,images,legacyBlocked,marker,messages,quote,receipt,reconnecting,recoveringID,recoveryKey,repaintJournal,scope,setDraftDurable,setImages,setQuote,setRecoveringID,setSending,setUnknown,source,text,thread,timeline,unknown,valid,view,w})
  const pauseComposer=()=>pauseComposerDraft(sendCtx())
  const resumeComposer=()=>resumeComposerDraft(sendCtx())
  const restoreSend=(held:HeldOutcome)=>restoreSendDraft(sendCtx(),held)
  // The host resolves quotes within the conversation and checks memory access
  // when it admits the message, even while this view is catching up.
  const textOnlyDraft=images.length===0&&files.length===0&&handoff.card?.state!=="draft"
  // An agent that cannot steer refuses Send now with pa_unsupported/steering;
  // the message stays queued and the composer still sends.
  const sendAuthorityLost=["pa_revoked","pa_unpaired","pa_scope_denied","pa_unsupported","pa_disabled"].includes(error)&&!(error==="pa_unsupported"&&errorField==="steering")
  const canTryText=textOnlyDraft&&!thread&&!unknown&&!legacyBlocked()&&!sendAuthorityLost
  const sendInFlight=useRef(false)
  const send=(additional?:{message?:W.ProjectAssistantMessage;text:string}):Promise<ArtifactSendResult>=>sendMessage(sendCtx(),additional)

  // Built when a send step runs, after this render has declared everything it names.
  const sendCtx=():SendContext=>({assetKey,attachmentsFor,busy,call,canTryText,changeText,clearPendingAttachments,composerState,current,currentData,draftKey,editingHandoff,enabled,fail,fence,files,filesLost,flush,followingRef,handoff,headRef,imageReads,images,key,leadSetup,legacyBlocked,messages,missingFiles,missingPictures,mutate,observation,pauseComposer,paused,pausedAssets,pausedKey,pendingAttachments,pendingRows,quote,read,reads,recovering,recoveringID,recoveryKey,refresh,rememberFiles,repaintJournal,request,retryInFlight,retrySend,retrying,scope,scroll,sendAuthorityLost,sendBaselineSeq,sendInFlight,setBusy,setDiscardFailed,setDraftDurable,setError,setFileError,setFiles,setFilesLost,setFollowing,setImages,setLocalSend,setPaused,setPendingAttachments,setQuote,setReceipt,setRecovery,setRecoveryNotice,setRetrying,setSending,setSkipMissing,setText,setUnknown,setUploading,skipMissing,source,text,thread,uncertain,unknown,uploadControl,valid,view,w})
  const {pendingRows}=useSendJournal({attachmentsFor,busy,clearPendingAttachments,current,draftKey,enabled,head,journalRevision,messages,pendingAttachments,reads,receiptCheckRevision,repaintJournal,retrying,scope,sendCtx,setPendingAttachments,source,timeline,valid,view})
  const retrySend=(held:HeldOutcome)=>retryHeldSend(sendCtx(),held)
  /** Removes one provisional send from this device's journal. */
  const discardSend=(held:HeldOutcome)=>discardHeldSend(sendCtx(),held)
  const leaveUnreadable=()=>{
    if(view.heldOutcomes.setAside(draftKey)){setUnknown(false);repaintJournal()}
  }

  const {stop,stopStatus,releaseUnconfirmed}=useTurnStop({source,botKey:key,currentData,busy,setBusy,valid,recovering:()=>recovery.current,mutate,fence,
    setReceipt,fail,clearError:()=>{setError("");setErrorField(undefined)},refresh})
  const releaseRiskID=`pa-release-risk-${key.bot_id}`

  const queueActions=useQueueActions({queue,source,botKey:key,view,steeringScope,turns,busy,setBusy,valid,recovering:()=>recovery.current,
    mutate,fence,refresh,setReceipt,fail})
  const queueEditorOpen=queueActions.editorOpen

  const loadRules=useCallback((signal:AbortSignal)=>source.rules!(key,signal).then(r=>r.rules),[source,key])

  const answer=(offer:W.ProjectAssistantPermissionOffer,option:W.ProjectAssistantPermissionOption|null,text?:string,attempt?:string)=>answerPermission({
    source,botKey:key,reader:lent.current!,collections,mutate,fence,teamCards,timelineRef,refresh,
    decided:(offerID,turnID)=>setDecisionTurns(old=>({...old,[offerID]:turnID}))},offer,option,text,attempt)

  const earlier=()=>readEarlier({source,reader:lent.current!,data,cursor:more,scroll,historyCursors,timelineRef,setTimeline,setMore,setEarlierLoading,prepareReadDisplay})
  const viewHandoffHistory=(bookmark?:string)=>{
    const timeline=scroll.current
    if(!timeline)return
    followingRef.current=false;setFollowing(false)
    const message=(bookmark?timeline.querySelector<HTMLElement>(`[data-message-id="${CSS.escape(bookmark)}"]`):null)
      ??timeline.querySelector<HTMLElement>("[data-message-id]")
    if(message){message.scrollIntoView({block:"center"});message.focus({preventScroll:true})}
    else timeline.focus()
  }
  const prepareHandoff=async()=>{
    await handoff.update("prepare")
    if(!valid())return
    setInfoOpen(false)
    requestAnimationFrame(()=>{
      const card=scroll.current?.querySelector<HTMLElement>(".pa-handoff-card")
      card?.scrollIntoView({block:"start"});card?.focus({preventScroll:true})
    })
  }
  const {projectMemoryPages,readMemory,botMemoryPage,memory,memoryLoading,memoryTimedOut,memoryShown,memoryPanel,memoryError,
    saveMemory,forgetMemory,memorySave,memoryForget,memoryNoteDraft,setMemoryNoteDraft}=useChatMemory({source,current,botKey:key,scope,valid,mutate,
    revision:head?.memory_revision,onForgotten:()=>void handoff.refresh(),refresh})
  // Opening a conversation draws chat-shaped placeholders after 150ms, until its first read answers.
  const chatSkeleton=useShowAfter(!data&&!error)
  const bot=data?.bot??summary.bot, parts=partitionMessages(messages,turns)
  const mentions=botMentionCandidates(bot,roster,b=>b.project.kind==="personal"?w.personalWorkspace:projectNameOf?.(b)||w.unnamedProject,projectIconOf)
  const activeTurn=turns.find(turn=>turn.id===data?.conversation.active_turn_id&&(turn.state==="running"||turn.state==="waiting_permission"))
  const live=!recoveryRequired&&!error&&source.current?.()!==false&&liveActivity(summary.source)&&liveActivity(data?.source??summary.source)
  const permissionCards=permissions.map(summary=>{
    const value=details[summary.id]??timeline.find(row=>row.permission?.id===summary.id)?.permission
    const identity=JSON.stringify([summary.fence,summary.turn_id,summary.id])
    // A detail read before the chat's fence moved (a restart or fallback) is
    // not this summary's; the card reads it again instead of answering it.
    return {summary,identity,offer:value&&"fence" in value&&samePermission(summary,value)?value:undefined}
  })
  const inlinePermissionIds=new Set(timeline.flatMap(row=>row.permission?[row.permission.id]:[]))
  const exchangeDecisions=decisionsUnderCapsules(permissionCards,messages,inlinePermissionIds)
  const exchangeDecisionIds=new Set([...exchangeDecisions.values()].map(card=>card.summary.id))
  const sectionPermissions=permissionCards.filter(({summary})=>!inlinePermissionIds.has(summary.id)&&!exchangeDecisionIds.has(summary.id))
  const {focusedDecision,decisionHandled,dismissDecisionHandled}=useChatDecisionFocus({
    focusDecision,onDecisionFocused,entryActivity:thread?"":summary.activity,cards:permissionCards,head,ready:permissionsRead&&!!data,
    exchangeDecisionIds,scroll,memoryProposals,followingRef,setFollowing,openMemory:thread?undefined:()=>openInfo("memory"),
  })
  useMessageFocus(focusMessage,!!data,scroll,followingRef,setFollowing,onMessageFocused)
  const inlineReview=timeline.find(({permission})=>permission&&currentPermission(permission,head)&&permissionState(permission)==="pending")?.permission
  const {count:pendingPermissionCount,nextDeadline}=pendingPermissionView(head,permissionCards,Date.now())
  const {pendingMemory,memoryHistory,approvals,pendingApprovals}=permissionSections(permissionCards,sectionPermissions,pendingPermissionCount,head)
  useEffect(()=>{
    if(!Number.isFinite(nextDeadline))return
    // setTimeout clamps at a signed 32-bit delay in the browser.
    const delay=Math.min(Math.max(0,nextDeadline-Date.now()),2**31-1)
    const timer=setTimeout(()=>setPermissionTick(tick=>tick+1),delay)
    return()=>clearTimeout(timer)
  },[nextDeadline,permissionTick])
  const clearHeadContextUsage=()=>{
    setHead(before=>{
      if(!before?.context_usage)return before
      const next={...before,context_usage:undefined}
      headRef.current=next
      return next
    })
  }
  const {compact,compacting,setCompactRequest,freshSessionNotice,dismissFreshSession}=useContextActionStatus({
    turns,messages,w,newSessionCount,activeTurnID:head?.conversation.active_turn_id,
    onClearContextUsage:clearHeadContextUsage,onRefresh:()=>void refresh(true)
  })
  const compactNow=()=>compactConversation({source,botKey:key,mutate,valid,refresh},compacting,setCompactRequest)
  const voiceBackgroundStop=useRef<(task:W.ProjectAssistantBackgroundTaskSummary)=>Promise<BackgroundStopResult>>(async()=>"unavailable")
  const callObservation=():BotVoiceObservation|null=>{
    const d=currentData.current,h=headRef.current
    if(!d||!h||!epoch.current||!valid()||recovery.current||error||source.current?.()===false
      ||!canWrite(d.source)||document.hidden||!navigator.onLine||browserOpener||templateOpener
      ||editingHandoff||handoff.mutating()||handoff.error||handoff.card?.state==="draft")return null
    return {
      owner:JSON.stringify([accountKey,readerID,grant,epoch.current]),
      sourceEpoch:epoch.current,
      fence:h.current_fence,activeTurn:h.conversation.active_turn_id,turns,
      messages,
      activity:h.conversation.active_turn_id?(activity[h.conversation.active_turn_id]||summary.activity):"",
      background:(h.background_tasks??[]).filter(liveBackgroundTask),
      permissions:permissionCards.filter(({summary,offer})=>!isMemoryProposal(summary,offer)&&currentPermission(summary,h)&&permissionState(offer??summary)==="pending")
        .sort((a,b)=>a.summary.anchor_message_seq-b.summary.anchor_message_seq).map(({summary,offer})=>({id:summary.id,request:offer?.decision?.question||offer?.action?.title||summary.title||"",
          options:offer?.options.map(option=>({id:option.id,label:option.label}))})),
      moreHistory:!!more,
      frontier:callViewFrontier.current,caughtUp:handoff.ready&&h.event_frontier<=callViewFrontier.current,
    }
  }
  const submitCall=(input:CallInput)=>submitCallSend(sendCtx(),input)
  const callView=callObservation()
  const {call,state:callState}=useBotCall({current:callObservation,submit:submitCall})
  callRef.current=call
  const canVoiceCall=!thread&&!leadSetup.blocked&&!!callView?.caughtUp
  const answerCall=async(permission:string,option:string,signal:AbortSignal):Promise<BotVoiceAnswerResult>=>{
    const offer=permissionCards.find(card=>card.summary.id===permission)?.offer
    const choice=offer?.options.find(item=>item.id===option)
    if(!offer||!choice||signal.aborted)return "unavailable"
    try{await answer(offer,choice);return "answered"}
    catch(e){const code=errorCode(e);return code==="pa_outcome_unknown"?"outcome_unknown":`failed:${code||"unknown"}`}
  }
  const botVoice=useBotVoice({current:callObservation,submit:submitCall,stop,answer:answerCall,
    stopBackground:(task,signal)=>signal.aborted?Promise.resolve("unavailable"):voiceBackgroundStop.current(task),
    memory:signal=>readMemory(signal,undefined,botMemoryPage)},!thread&&canWrite(data?.source??summary.source))
  const greeting=bot.lead&&(data?.source??summary.source).lead_call_supported===true
  const artifactDraftKey=(id:string)=>JSON.stringify(["artifact",draftKey,id])
  const artifactComposer:ArtifactComposerAccess|undefined=thread?undefined:{
    blocked:sendAuthorityLost||busy||unknown||call.active||legacyBlocked()||handoff.card?.state==="draft"||editingHandoff||handoff.busy||!!handoff.error,
    read:id=>view.draft(artifactDraftKey(id)),
    write:(id,value)=>{const key=artifactDraftKey(id);view.stage(key,value);view.flush(key)},
    send:(message,text)=>send({message,text}),
    progress:turn=>messages.some(message=>message.turn_id===turn&&message.kind==="assistant")?"replied":
      turns.some(item=>item.id===turn&&["failed","cancelled","unknown"].includes(item.state))?"failed":null
  }
  const canCall=!thread&&!leadSetup.blocked&&!!callView?.caughtUp&&!busy&&!unknown&&!legacyBlocked()
    &&!view.heldOutcomes.has(draftKey)&&!parts.queued.length&&!head?.unknown_turn_count
  // The composer's call button shows once the call path is known and stays while a
  // send is in flight (disabled), so it never blinks out and back. While the key
  // check is still reading (configured === null) the trailing button stays send.
  const realtimeCall=botVoice.configured===true?botVoice:undefined
  const callStart=useBotCallStart({call,name:bot.name,language,greeting,shortcut:voiceShortcut,realtime:realtimeCall,
    available:!thread&&!leadSetup.blocked&&botVoice.configured!==null,
    ready:realtimeCall?canVoiceCall:canCall})
  const {afterMessage,botDirectoryState,chatTimeline,confirmed,currentActivity,currentStop,hideProvisionalText,liveSteps,liveTraceTurn,loadMoreTraces,mood,moreOrphanTraces,moreTraceTurn,motion,openRequest,orphanTraces,pendingSend,queuedCount,requestBots,requestCards,requestIO,requestReading,requests,restartInterruption,restartNotice,restartWaitingCount,sendingAccepted,setOpenRequest,showDispatched,stopText,unknownCount,visibleTurn}=useChatActivity({activeTurn,activity,bot,collection,data,details,draftKey,following,head,live,messages,parts,pendingApprovals,pendingPermissionCount,readFailed,readTraceDetail,readTracePreview,recoveryRequired,roster,sendBaselineSeq,sending,source,stopStatus,summary,thread,timeline,traceMore,traceSummaries,turns,view,w})
  const queuePaused=queuedCount>0&&unknownCount>0&&!restartNotice
  const {backgroundRunning,browserAvailable,canEditLegacy,canReadActions,canRequestTurnReview,capsuleTasks,clearTurnReview,editLegacyDraft,exchangeRunning,legacyDrafts,legacyLocked,legacyProblem,queueLimited,removeLegacyDraft,requestTurnReview,serverLabel,servers,showTurnReview,taskRows,tasks,visibleInterruptions,waitingTurn}=useChatStatus({activeTurn,bot,browserOpener,busy,call,changeText,chatTimeline,data,draftKey,editingHandoff,enabled,entryDraft,files,filesLost,flush,handoff,head,images,infoOpen,infoTab,legacyBlocked,live,messages,queuedCount,quote,reconnecting,recoveryRequired,refresh,repaintJournal,restartInterruption,restartNotice,scope,scroll,send,setLegacyRemoveFailed,setQuote,source,templateOpener,text,thread,turns,unknown,valid,view,visibleTurn,w})
  const {selectedTask,setSelectedTask,openTask,closeTask,stopTask,stopping:backgroundStopping,outcomes:backgroundOutcomes,error:backgroundError}=useBackgroundTasks({
    source,current,bot,identity,enabled,valid,recovering:()=>recovery.current,refresh:()=>refresh(),taskRows,openDetails:()=>openInfo("details"),detailsOpen:infoOpen,closeDetails:()=>setInfoOpen(false),identityButton,w})
  // The voice call is built before the background hook; it reaches this render's stop through the ref.
  voiceBackgroundStop.current=stopTask
  const renderExchangeWork=(exchangeID:string,sender:W.ProjectAssistantBot|undefined,name:string)=>{
    const task=tasks.find(item=>item.id===exchangeID)
    return task&&<BackgroundHandoff task={task} sender={sender} senderName={name} self={bot} open={openTask} stop={task=>void stopTask(task)} stopping={backgroundStopping} outcomes={backgroundOutcomes} writable={enabled&&!!data&&canWrite(data.source)} w={w}/>
  }

  const selected=infoOpen?tasks.find(task=>task.id===selectedTask&&task.worker):undefined
  useLayoutEffect(()=>{
    if(!thread||!data||focusedThread.current===thread.id)return
    focusedThread.current=thread.id
    const composer=scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")
    const alreadyInside=scroll.current?.parentElement?.contains(document.activeElement)
    if(alreadyInside)return
    const editable=enabled&&canWrite(data.source)&&window.matchMedia("(pointer:fine)").matches
    if(editable&&composer&&!composer.disabled)composer.focus({preventScroll:true})
    else identityButton.current?.focus({preventScroll:true})
  },[thread,data,enabled])
  const brief=thread?messages.find(message=>message.seq===1):undefined
  const threadSummary:W.ProjectAssistantBotSummary|undefined=selected?.worker?{
    ...summary,bot:{...bot,key:selected.worker,conversation_id:selected.id},latest_message:"",unread_count:0,
  }:undefined
  const heldOutcome=unknown?view.heldOutcomes.get(draftKey):null
  const heldSend=heldOutcome?.intent.command.operation==="send"?heldOutcome:null
  const reviewPending=[heldSend,...pendingRows].some(row=>row?.intent.command.idempotency_key.startsWith(TURN_REVIEW_PREFIX)&&!admittedReceipt(row.receipt))

  const permissionMachine=permissionMachineLabel(source.machineName,key.machine_id,w.thisMachine)
  const permissionContext=[botWorkspaceName(projectName,w),permissionMachine].filter(Boolean).join(" · ")
  const followUpOf=(id:string)=>{const next=decisionFollowUp(decisionTurns[id]??"",turns,decisionProgress.current[id]);decisionProgress.current[id]=next;return next}
  const renderDecision=({summary:row,offer,identity}:(typeof permissionCards)[number])=><DecisionCard key={identity} summary={row} offer={offer} followUp={followUpOf(row.id)} highlight={focusedDecision===row.id} enabled={enabled&&currentPermission(row,head)} onDetail={()=>readPermissionDetails(row.id,row.detail_cursor)} onAnswer={answer} botID={key.bot_id} askerName={bot.name} requesterName={offer?.decision?.source_bot_id?roster?.find(b=>sameBot(b.key,{machine_id:key.machine_id,bot_id:offer.decision!.source_bot_id!}))?.name:undefined} w={w}/>
  const renderExchangeDecision=(exchangeID:string)=>{const card=exchangeDecisions.get(exchangeID);return card?renderDecision(card):null}
  const latestPersonTurn=messages.filter(message=>message.kind==="user"&&!decisionReplyOf(message)).at(-1)?.turn_id
  const proposedExchanges=new Set(pendingMemory.flatMap(({summary,offer})=>{
    const id=summary.memory_exchange_id||offer?.decision?.memory_exchange_id
    return id?[id]:[]
  }))
  const renderExchangeMemory=(exchange:W.ProjectAssistantExchange)=>!thread&&memorySuggestionInChat(exchange,latestPersonTurn,proposedExchanges)
    ?<button type="button" className="pa-pill pa-memory-suggestion" onClick={()=>openInfo("memory")}>{w.memoryCardSuggestion.replace("{name}",bot.name)}</button>:null
  const renderTeamPermission=(card:W.ProjectAssistantPermissionOffer)=>{
    const detail=details[card.id]
    const offer=detail&&"fence" in detail&&samePermission(detail,card)&&detail.state!=="pending"?detail:card
    return <PermissionCard offer={offer} enabled={enabled&&currentPermission(offer,head)&&permissionRows.current.some(row=>row.id===offer.id)} onAnswer={answer} context={permissionContext} machine={permissionMachine} w={w}/>
  }
  const jump={shown:!following&&!queueEditorOpen,working:backgroundRunning,unseen:useUnseen(following,messages),scroll,followingRef,setFollowing,w}
  // While a turn runs, a new message waits behind it: it is sent, and then queued, at the end of the conversation.
  const sendingBubble=sending!==null&&!confirmed&&<article key={localSend||pendingSend?.intent.command.idempotency_key} data-local-entrance={!!localSend||undefined} className="pa-message pa-mine pa-sending" aria-live="polite">
    {!hideProvisionalText&&<p>{sending}</p>}
    {sendingAccepted&&pendingSend
      ? <UnsentActions accepted discard={unsentDiscardKind(pendingSend,{accepted:true,transporting:view.heldOutcomes.transporting(draftKey,pendingSend.intent.command.idempotency_key)})}
          discardFailed={discardFailed===pendingSend.intent.command.idempotency_key} onDiscard={()=>discardSend(pendingSend)} w={w} language={language}/>
      : <small><span className="pa-send-spinner" aria-hidden="true"/>{w.sending}</small>}
  </article>
  return <section className={`pa-chat-layout pa-chat-surface${infoOpen?" pa-info-open":""}`} aria-label={thread?.title??bot.name}><div className="pa-chat" inert={!!browserOpener} data-reconnecting={reconnecting||undefined}
    {...dragHandlers} data-file-drag={dropTarget?(dropTarget.refusal?"refused":"ready"):undefined}>
    {dropTarget&&<ChatDropTarget refusal={dropTarget.refusal} canInput={canInput} w={w}/>}
    {thread?<header className="pa-chat-header pa-thread-header">
      <button ref={identityButton} type="button" className="pa-circle" onClick={onBack} aria-label={w.backgroundBack}><BackChevron/></button>
      <div className="pa-thread-heading"><h2>{thread.title}</h2><small><span className="pa-thread-state" data-state={thread.state}>{backgroundTaskLabel(thread,w)}</span>
        <BackgroundDuration task={thread}/>
      </small></div>
      {data?.conversation.active_turn_id&&<BackgroundStop labeled w={w} key={data.conversation.active_turn_id} disabled={!enabled||!canWrite(data.source)||!!currentStop||busy} action={()=>void stop()}/>}
    </header>:<header className="pa-chat-header">
      <button className="pa-circle pa-chat-back" data-show-back={showBack||undefined} onClick={()=>{flush();onBack()}} aria-label={backLabel??w.back} title={backLabel??w.back}><BackChevron/></button>
      <h2 className="pa-chat-heading">
        <button ref={identityButton} type="button" className="pa-info-toggle pa-chat-identity" aria-label={`${bot.name} · ${w.botInformation}${serverLabel?" · "+serverLabel:""}`} aria-expanded={infoOpen} onClick={()=>infoOpen?setInfoOpen(false):openInfo("details")}>
          <span className="pa-avatar-status"><BotAvatar appearance={bot.appearance} size={28} mood={mood}/><AgentBadge agent={bot.agent} size={9}/></span>
          <span className="pa-chat-identity-text"><span className="pa-chat-server-heading"><strong>{bot.name}</strong><DevServerTitle observation={servers} w={w}/></span><small className="pa-row-project"><ProjectMark icon={projectIcon} size={12}/><span>{[projectName||w.unnamedProject,agentName(bot.agent),machineName].filter(Boolean).join(" · ")}</span></small></span>
          <svg className="pa-chat-identity-chevron" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M6 4l4 4-4 4"/></svg>
        </button>
      </h2>
      <BotBrowserChip source={source} current={current} bot={bot} hidden={recoveryRequired} paused={!!browserOpener} onOpen={setBrowserOpener}/>
    </header>}
    {!reconnecting&&<ChatErrorLine error={error} errorField={errorField} memoryError={memoryError} checkingUpdates={checkingUpdates}
      retry={()=>void checkForUpdates(memoryError?memoryPanel.open:undefined)} release={()=>void releaseUnconfirmed()} releaseRiskID={releaseRiskID} busy={busy} enabled={enabled} w={w}/>}
    {decisionHandled&&<div className="pa-decision-handled" role="status"><span>{w.decisionHandled}</span>
      <button type="button" className="pa-pill" onClick={dismissDecisionHandled}>{w.decisionHandledDismiss}</button></div>}
    {!thread&&requestCards&&<ChatHeldCards source={source} enabled={enabled} cards={requestCards} bot={key.bot_id} botName={bot.name} bots={requestBots} botDirectoryState={botDirectoryState} w={w}
      onCompose={changeText} onOpen={(card,mode)=>setOpenRequest({...card,mode})}/>}
    {!thread&&<BotVoicePanel bot={bot} language={language} call={botVoice}/>}
    {!thread&&<BotCallBar call={call} state={callState} name={bot.name} language={language} realtime={realtimeCall}/>}
    <div className="pa-chat-scroll" ref={scroll} onScroll={onScroll} onFocus={markVisible} tabIndex={0} aria-label={w.compose+" "+bot.name}>
      <div className="pa-chat-content">{brief&&<ThreadBrief text={brief.text} w={w}/>}{chatSkeleton&&<ChatSkeleton label={w.chatLoading}/>}{data?.source.access==="history_only"&&<p role="status">{w.history_only}</p>}
      {!leadSetup.blocked&&showLeadStarter({thread:!!thread,lead:!!bot.lead,loaded:!!data,writable:enabled&&!unknown&&!legacyLocked,messages:timeline.length,earlier:!!more,sending:sending!==null,queued:parts.queued.length,draft:text})&&<LeadStarter w={w} onChoose={value=>{changeText(value);scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()}}/>}
      {!!more&&<button className="pa-pill" disabled={earlierLoading} aria-busy={earlierLoading||undefined} onClick={()=>void earlier()}>{earlierLoading?w.earlierLoading:w.earlier}</button>}<ChatRows renderExchangeWork={renderExchangeWork} requestAbove={work=>{const card=requests.above.get(work.id);return card&&<BotRequestLine card={card} w={w} onOpen={setOpenRequest}/>}} onOpenBot={onOpenBot} renderExchangeDecision={renderExchangeDecision} renderExchangeMemory={renderExchangeMemory} mentions={mentions} roster={[bot,...(roster??[])]} artifactComposer={artifactComposer} arrivals={motion.arrivals} onArrivalEnd={motion.finish} afterMessage={afterMessage} renderPermission={renderTeamPermission} renderMemoryCard={memoryReceiptRenderer(memoryHistory,bot.name,readPermissionDetails,w)} dismissActionsKey={infoOpen?infoTab:""} browserTraces={[...Object.values(details).filter((value):value is W.ProjectAssistantTrace=>"text" in value),...Object.values(observedBrowserTraces)]} onOpenBrowser={browserAvailable&&canReadActions?setBrowserOpener:undefined} source={source} botKey={key} attachmentURL={id=>source.attachmentURL?.(key,id)??null} turns={turns} timeline={chatMemoryTimeline(timeline,chatTimeline,memoryHistory,!!more,brief?.id)} onOpenWork={onOpenWork} onQuote={thread?undefined:m=>{setQuote(m.id);view.quotes.set(draftKey,m.id);scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()}} w={w} language={language}/>{!activeTurn&&sendingBubble}
      {pendingRows.map(row=>{
        const intent=row.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
        if(id===recoveringID||admittedReceipt(row.receipt)&&messages.some(m=>m.turn_id===row.receipt?.resource_id&&m.kind==="user"))return null
        const assets=pendingAttachments[attachmentsFor(row)]
        const pictures=intent.images??assets?.images??[]
        const loaded=!!intent.images||assets!==undefined||(row.pictures??0)===0
        const missing=loaded&&(row.pictures??0)>pictures.length
        const restore=row.needsEdit||missing||(row.files?.length??0)>(intent.upload_ids?.length??0)
        return <article key={id} className="pa-message pa-mine pa-unsent">
          <p>{intent.text||w.heldNoText}</p>
          {!!intent.quote_message_id&&<small>{w.heldQuoted}</small>}
          {!!row.files?.length&&<small>{row.files.join(" · ")}</small>}
          {!!row.pictures&&<small>{w.outgoingPictureCount.replace("{count}",String(row.pictures))}</small>}
          <UnsentActions retrying={view.heldOutcomes.transporting(draftKey,id)} accepted={admittedReceipt(row.receipt)} failure={sendFailure.get(row)} restore={restore}
            canRestore={!recoveringID&&!paused} canRetry={enabled&&loaded} disabled={busy||(!restore&&!!retrying)}
            onRestore={()=>restoreSend(row)} onRetry={()=>void retrySend(row)}
            discard={unsentDiscardKind(row,{accepted:admittedReceipt(row.receipt),transporting:retrying===id||view.heldOutcomes.transporting(draftKey,id)})}
            discardFailed={discardFailed===id} onDiscard={()=>discardSend(row)} w={w} language={language}/>
        </article>
      })}

      {!thread&&!teamCards&&<TeamApprovals sources={[source]} bots={data?.conversation.active_turn_id?[bot]:[]}/>}
      {(approvals.length>0||pendingPermissionCount>permissionCards.length||!!permissionMore)&&<section className="pa-permissions">
        {(approvals.length>0||pendingPermissionCount>permissionCards.length)&&<h3>{w.permission}{pendingApprovals>0&&` · ${pendingApprovals}`}</h3>}
        {approvals.map(({summary:row,offer,identity})=>row.tool_kind==="decision"?renderDecision({summary:row,offer,identity}):<PermissionCard key={identity} startExpanded={row.state==="pending"&&row.tool_kind!=="team_create"&&row.tool_kind!=="team_update"&&!collapsedPermissions.current.has(identity)} onExpandedChange={open=>{if(open)collapsedPermissions.current.delete(identity);else collapsedPermissions.current.add(identity)}} summary={row} offer={offer} enabled={enabled&&pendingPermissionCount>0&&currentPermission(row,head)} onDetail={()=>readPermissionDetails(row.id,row.detail_cursor)} onAnswer={answer} context={permissionContext} machine={permissionMachine} w={w}/>)}
        {permissionMore&&<button className="pa-pill" onClick={()=>void collection("permissions",permissionMore).catch(readFailed)}>{w.more}</button>}
      </section>}
      {visibleInterruptions.map(turn=>
        <TurnInterruption key={turn.id} turn={turn} w={w}
          onProgress={turn===restartInterruption&&messages.some(message=>message.id===turn.message_id)?()=>viewHandoffHistory(turn.message_id):undefined}/>)}
      <FallbackProgress primary={bot.agent} turn={activeTurn??turns.find(t=>t.attempts?.length)} w={w}/>
      <WorkingTransition showTime={!thread} turn={visibleTurn} activity={currentActivity} subject={workingSubject(visibleTurn,timeline,w)} stopStatus={stopText} waiting={mood==="needsInput"} live={live} ready={!!data} w={w}
        steps={liveSteps.length?expanded=><Trace inline expanded={expanded} summaries={liveSteps} details={details} more={liveTraceTurn===moreTraceTurn} onMore={loadMoreTraces}
          onDetail={readTraceDetail} w={w}/>:undefined}/>
      {stopText&&!visibleTurn&&<p className="pa-turn" role="status">{stopText}</p>}
      {queueLimited&&!queuePaused&&<p className="pa-turn" role="status">{w.queueLimited}</p>}
      {waitingTurn&&<p className="pa-turn" data-waiting-turn={waitingTurn.id} role="status">{w[waitingTurn.state]}</p>}
      {orphanTraces.length>0&&
        <Trace summaries={orphanTraces} details={details} incomplete={moreOrphanTraces} more={moreOrphanTraces} onMore={loadMoreTraces} onDetail={readTraceDetail}
          onPreview={readTracePreview} w={w}/>}
      {!!activeTurn&&sendingBubble}
      <ChatQueue queued={parts.queued} turns={turns} queue={queue} actions={queueActions} thread={!!thread} source={source} view={view} steeringScope={steeringScope}
        enabled={enabled} busy={busy} mentions={mentions} activeTurn={activeTurn} paused={queuePaused} language={language} w={w}/>
      {handoff.available&&<HandoffCard card={handoff.card} language={language} enabled={enabled&&!busy&&!unknown} busy={handoff.busy} error={handoff.error}
        onEdit={(ref,text)=>handoff.update("edit",ref,text)} onKeep={ref=>void handoff.update("keep",ref)}
        onHistory={viewHandoffHistory} onRefresh={()=>void handoff.refresh()} onEditing={setEditingHandoff}/>}
      {legacyDrafts.map((draft,i)=><article className="pa-message pa-mine pa-unverified-draft" key={i}>
        <div className="pa-message-bubble">
          {draft.quote&&<blockquote>{messages.find(message=>message.id===draft.quote)?.text??w.quoteMissing}</blockquote>}
          <p>{draft.text}</p>
        </div>
        <div className="pa-unverified-action">
          <small>{w.unverifiedDraft}</small>
          {"continued" in draft&&draft.continued===true&&<>
            <button type="button" disabled={!canEditLegacy} onClick={()=>editLegacyDraft(draft)}>{w.unverifiedEdit}</button>
            <button type="button" onClick={removeLegacyDraft}>{w.unverifiedRemove}</button>
          </>}
        </div>
        {legacyRemoveFailed&&<p role="alert" className="pa-turn">{w.unverifiedRemoveFailed}</p>}
      </article>)}
      {(legacyProblem||legacyLocked&&enabled)&&<div className="pa-unverified-save">
        {legacyProblem&&<p className="pa-turn" role="alert">{w.unverifiedUnsaved}</p>}
        {enabled&&legacyProblem!=="unreadable"&&view.unverifiedDrafts.active(draftKey,scope)&&
          <button type="button" className="pa-pill" disabled={busy} onClick={()=>{archiveLegacyDraft();repaintJournal()}}>{w.unverifiedSave}</button>}
      </div>}
      {/* Background and dispatched work are the latest facts of the conversation: they scroll at its end instead of sitting over the composer. */}
      {!thread&&(data||error)&&<div className="pa-chat-work"><ChatWorkArea tasks={capsuleTasks} appearance={bot.appearance} open={openTask} stop={task=>void stopTask(task)} stopping={backgroundStopping} outcomes={backgroundOutcomes} writable={enabled&&!!data&&canWrite(data.source)} showDispatched={showDispatched} snapshotWork={snapshotActiveWork} timeline={chatTimeline} work={summary.dispatched_work} ownProjectID={summary.bot.project.kind==="personal"?undefined:summary.bot.project.project_id} onOpenWork={onOpenWork} w={w}/>{openRequest&&<BotRequestDetail key={openRequest.id+openRequest.mode} initialMode={openRequest.mode} read={requestIO?.read} write={requestIO?.write} card={openRequest} bots={requestBots} botDirectoryState={botDirectoryState} links={requests.links.get(openRequest.id)} w={w} language={language} onClose={()=>{setOpenRequest(undefined);requestReading.refresh()}} onChanged={requestReading.refresh} onOpenChat={openRequest.baton.bot===key.bot_id?()=>setOpenRequest(undefined):onOpenBot&&(card=>{const holder=roster?.find(item=>item.key.machine_id===key.machine_id&&item.key.bot_id===card.baton.bot);setOpenRequest(undefined);if(holder)onOpenBot(holder.key)})} onOpenWork={onOpenWork}/>}{backgroundError&&<p className="pa-turn" role="status">{w.unavailable} ({backgroundError})</p>}</div>}
      </div>
    </div>
      <ChatJump {...jump}/>
      {inlineReview&&!following&&<button type="button" className="pa-pill pa-team-jump" onClick={()=>{
        const card=Array.from(scroll.current?.querySelectorAll<HTMLElement>("[data-permission-id]")??[]).find(node=>node.dataset.permissionId===inlineReview.id)
        card?.focus({preventScroll:true});card?.scrollIntoView({block:"nearest"})
      }}>{w.teamReviewJump}</button>}
    <div className="pa-chat-footer">
      {!heldSend&&receipt&&(receipt.state==="failed"||receipt.state==="unknown"&&!unknown)&&<p role="status">{w[receipt.state]}</p>}
      {restartNotice&&!restartNotice.notice?.cause&&<p className="pa-turn pa-restart-state" role="status">
        {w.restartRestoring}{restartWaitingCount>0&&` · ${w.restartQueueKept.replace("{count}",String(restartWaitingCount))}`}
      </p>}
      {showTurnReview&&<TurnReviewNotice w={w} restarted={!!restartInterruption&&unknownCount===1} queued={queuedCount}
        enabled={enabled} canRequest={canRequestTurnReview} pending={reviewPending} onReview={requestTurnReview} onClear={clearTurnReview}/>}
      {!heldSend&&unknown&&<p role="status">{w.unknown}</p>}
      {heldSend&&isBotCallSend(heldSend.intent.command.idempotency_key)&&<p role="status">{w.unknown} <button type="button" onClick={leaveUnreadable}>{w.writeNewMessage}</button></p>}
      {view.heldOutcomes.problem(draftKey)==="unreadable"&&<p role="alert">{w.heldUnreadable} <button type="button" onClick={leaveUnreadable}>{w.writeNewMessage}</button></p>}
      {view.heldOutcomes.problem(draftKey)==="unsaved"&&(unknown||pendingRows.length>0)&&<p role="alert">{w.heldUnsaved}</p>}
      {view.heldOutcomes.unreadable(draftKey)&&<p role="status">{w.heldEarlierUnreadable} <button type="button" onClick={()=>{view.heldOutcomes.dismissUnreadable(draftKey);repaintJournal()}}>{w.dismissHeldNote}</button></p>}
      {recoveryNotice&&<p role="status">{recoveryNotice}</p>}
      {recovering&&!skipMissing&&(missingPictures>0||missingFiles>0)&&<p role="status">
        {missingPictures>0&&w.restoreMissingPictures.replace("{count}",String(missingPictures))} {missingFiles>0&&w.restoreMissingFiles.replace("{count}",String(missingFiles))}
        {" "}<button type="button" onClick={()=>setSkipMissing(true)}>{w.skipMissingAttachments}</button>
      </p>}
      {paused&&<button type="button" className="pa-pill" disabled={busy} onClick={()=>void resumeComposer()}>{w.resumePreviousDraft}</button>}
      {!draftDurable&&<p role="status">{w.draftUnavailable}</p>}
      {filesLost&&<p role="alert">{w.filesLost} <button type="button" onClick={()=>{rememberFiles(false);setFilesLost(false)}}>{w.discardFiles}</button></p>}
      {fileError&&<p role="alert">{fileError}</p>}
      {queue.editError&&<p role="alert">{w.queueEditFailed} ({queue.editError})</p>}
      {!thread&&<ContextActionStatusRow compact={compact} freshSessionNotice={freshSessionNotice} w={w}
        onRetryCompact={()=>void compactNow()} onDismissCompact={()=>setCompactRequest(null)} onDismissFreshSession={dismissFreshSession}/>}
      {!thread&&data&&<div className="pa-chat-metadata">
        {live&&head?.context_usage&&<ContextMenu usage={head.context_usage} w={w} language={language} compacting={compacting}
          compactBlock={compactBlockFor(enabled,bot.agent,!!head.conversation.active_turn_id||!!head.queued_turn_count||!!head.unknown_turn_count||turns.some(turn=>turn.state==="queued"||turn.state==="accepted"),!!head.current_fence.binding_id)}
          onCompact={()=>void compactNow()} onNewSession={onNewSession}/>}
        <ChatModel bot={bot} source={source} enabled={enabled} activeTurn={!!head?.conversation.active_turn_id}
          reported={live?head?.active_model?.name:undefined} save={saveModel} w={w}/>
      </div>}
      {leadSetup.show&&leadSetupBot&&<LeadSetup setup={leadSetup} w={w} choose={agent=>editBot({
        expected_version:leadSetupBot.version, name:leadSetupBot.name, appearance:leadSetupBot.appearance, instructions:leadSetupBot.instructions.text, agent,
      },leadSetupBot)}/>}
      <Composer key={draftKey} mentions={mentions} plain={!!thread} call={callStart.canStart?{label:callStart.label,disabled:!callStart.ready,start:callStart.start}:undefined} callActive={call.active||botVoice.active} text={legacyLocked?"":text} onText={changeText} onSend={()=>void send()} onStop={!thread&&data?.conversation.active_turn_id?()=>void stop():undefined} stopDisabled={!enabled||!!currentStop} stopBusy={currentStop==="sending"} disabled={!enabled||unknown||legacyLocked} draftEditable={!thread&&!unknown&&!legacyLocked&&(reconnecting||canTryText)} sendTextDuringRecovery={canTryText} sendBlocked={readingImages>0||leadSetup.blocked||filesLost||(!skipMissing&&(missingPictures>0||missingFiles>0))||editingHandoff||handoff.busy||!!handoff.error} busy={busy} quote={!legacyLocked&&quote?messages.find(m=>m.id===quote)?.text??w.quoteMissing:undefined} onClearQuote={()=>{setQuote("");view.quotes.delete(draftKey)}} w={thread?{...w,compose:w.backgroundCompose.replace("{name}",bot.name)}:w} images={images} onAttach={canAttach||canInput?attach:undefined} acceptFiles={canInput} onRemoveImage={id=>setImages(old=>old.filter(picture=>picture.id!==id))}
        onReplaceImage={(id,url)=>setImages(old=>old.map(picture=>picture.id===id?{...picture,url}:picture))} files={files} onRemoveFile={id=>{const next=files.filter(f=>f.id!==id);setFiles(next);rememberFiles(!!next.length)}} uploading={uploading} onCancelUpload={()=>uploadControl.current?.abort()}/>
    </div>
    </div>
    {browserOpener&&<BotBrowser source={source} current={current} bot={bot} writable={enabled} reason={enabled?"":recoveryRequired?w.unavailable:data?.source.state==="online"&&data.source.fresh?botBrowserWord("readOnly"):readOnlyReason(data?.source,w as unknown as Record<string,string>)||botBrowserWord("readOnly")} onClose={()=>setBrowserOpener(null)} onStale={async()=>{const fresh=await authorized(source,current,s=>source.get(key,s),new AbortController().signal);if(valid()){setData(fresh);onBotChanged(fresh.bot)}}}/>}

    {templateOpener&&<BotTemplate opener={templateOpener} source={source} current={current} scope={scope} available={()=>valid()&&!recovery.current&&!!currentData.current&&canRead(currentData.current.source)&&sameConversation({key:currentData.current.bot.key,project:currentData.current.bot.project,conversation_id:currentData.current.conversation.id},scope)} w={w} onClose={()=>setTemplateOpener(null)}/>}
    {!thread&&<BotSidePanel onOverlayBack={closeTask} overlay={selected&&threadSummary?<Chat key={selected.id} thread={selected} summary={threadSummary} roster={roster} projectNameOf={projectNameOf} projectIconOf={projectIconOf} source={source} current={current} accountKey={accountKey} readerID={readerID} view={view} w={w} language={language} projectName={botWorkspaceName(projectName,w)} onBack={closeTask} onBotChanged={()=>{}}/>:undefined} inactive={!!browserOpener||!!templateOpener} opener={identityButton} bot={bot} open={infoOpen} tab={infoTab} pendingMemories={pendingMemory.length} onTab={openInfo} onClose={()=>{setInfoOpen(false);setSelectedTask("")}} w={w} detailsActions={
        <><DevServers key={JSON.stringify([accountKey,readerID,source.authorizationRevision,bot.key,bot.project])} source={source} bot={bot} enabled={enabled} active={infoOpen&&infoTab==="details"&&!browserOpener&&!templateOpener} observation={servers} w={w}/><div className="pa-info-actions">
          {handoff.canPrepare&&<button type="button" className="pa-pill" disabled={busy||unknown||handoff.busy} onClick={()=>void prepareHandoff()}>{handoffWords(language).prepare}</button>}
          {browserAvailable&&<button type="button" className="pa-pill" disabled={!canReadActions} onClick={event=>setBrowserOpener(event.currentTarget)}>{botBrowserWord("open")}</button>}
          <button type="button" className="pa-pill" disabled={checkingUpdates} aria-busy={checkingUpdates||undefined} onClick={()=>void checkForUpdates()}>{w.refresh}</button>
        </div></>
      } editor={<BotSettings key={settingsRevision} embedded nameInput={profileName} workspace={{project:botWorkspaceName(projectName,w),machine:permissionMachine}} data={<>
          <button type="button" className="pa-settings-link" disabled={!canReadActions} onClick={event=>setTemplateOpener(event.currentTarget)}>{w.templateCreate}</button>
          <button type="button" className="pa-settings-link" disabled={!canReadActions||exporting} aria-busy={exporting||undefined} onClick={()=>void exportBot()}>{w.export}</button>
          {exportError&&<p role="alert">{w.unavailable} ({exportError})</p>}
        </>} teamAvailable={source.canGroups?.()===true} bot={bot} enabled={enabled} manage={source.canManage?.()&&source.setHidden&&source.deleteBot?<BotManage bare w={w} enabled={enabled} hideDisabled={bot.lead} onHide={async()=>{const r=await mutate((_,s)=>source.setHidden!({command:command(key,"visibility"),hidden:true},s));if(valid()){onBotChanged(r.bot);setSettings(false);onBack()}}} onDelete={async()=>{await mutate((_,s)=>source.deleteBot!({command:command(key,"delete")},s));setSettings(false);onDeleted?.()}}/>:undefined} rules={(bot.agent==="claude"||source.canSourceRules?.()===true)&&source.canRules?.()&&source.rules&&source.removeRule?<RuleList bare w={w} enabled={enabled} load={loadRules} remove={async rule=>{await mutate((_,s)=>source.removeRule!({command:command(key,"rule_remove"),rule},s))}}/>:undefined} reason={settingsReadOnlyReason(enabled,source,recoveryRequired,data?.source,w as unknown as Record<string,string>)} w={w} onClose={()=>{setSettingsRevision(n=>n+1);setSettings(false)}} onSave={saveSettings} onCheck={checkSettings}/>} children={{
      details:<><BackgroundList slots={bot.background_threads??3} section="live" tasks={tasks} workspace={botWorkspaceName(projectName,w)} open={openTask} w={w}/><Routines key={JSON.stringify([accountKey,readerID,source.authorizationRevision,key.machine_id,key.bot_id])} source={source} mentions={mentions} bot={bot} enabled={enabled} w={w} storageKey={JSON.stringify([accountKey,readerID,key.machine_id,key.bot_id])}/>
        <BackgroundList slots={bot.background_threads??3} section="recent" tasks={tasks} workspace={botWorkspaceName(projectName,w)} open={openTask} w={w}/>
      </>,
      library:<OutputLibrary embedded artifactComposer={artifactComposer} source={source} bot={bot} messages={messages} w={w} onClose={()=>setInfoOpen(false)}/>,
      memory:<>{infoOpen&&infoTab==="memory"&&pendingMemory.length>0&&<section ref={memoryProposals} className="pa-memory-proposals" aria-label={w.memoryCardTitle}>
        <h3>{w.memoryCardTitle}</h3>
        {pendingMemory.map(renderDecision)}
      </section>}<div aria-busy={memoryLoading||undefined}>{!memory&&!memoryLoading?<p role="status">{memoryTimedOut?w.readTimedOut:w.unavailable} <button type="button" onClick={()=>void memoryPanel.open()}>{w.retry}</button></p>:<MemoryPanel embedded value={memory} readDetail={(detail,page)=>readMemory(new AbortController().signal,detail,page??botMemoryPage)} readProjectPage={projectMemoryPages?async(epoch,page,signal)=>{
        const value=await readMemory(signal,{source_epoch:epoch,layer:"project",entry_id:"",revision:""},page)
        const layer=value.view.layers.find(layer=>layer.layer==="project")
        if(!layer)throw failure("pa_invalid")
        return layer
      }:undefined} pendingText={memorySave.current?.entry.kind==="note"?undefined:memorySave.current?.entry.text} pendingNote={memorySave.current?.entry.kind==="note"?{entry_id:memorySave.current.entry.id,title:memorySave.current.entry.title??"",summary:memorySave.current.entry.summary??"",text:memorySave.current.entry.text,expected_revision:memorySave.current.expected_revision}:undefined} noteDraft={memoryNoteDraft} onNoteDraft={setMemoryNoteDraft} onSaveNote={source.canTopicMemory?.()?saveMemory:undefined} pendingSources={memoryForget.current?.source_ids} enabled={enabled} onSave={saveMemory} working={!!activeTurn||queuedCount>0||exchangeRunning||turns.some(turn=>["queued","accepted","running","waiting_permission"].includes(turn.state))} onForget={forgetMemory} onUndoDream={dreamUndo(source,key,mutate,memoryPanel.open)} onRefresh={memoryPanel.refresh} onClose={()=>setInfoOpen(false)} w={w}/>}</div></>,
      settings:null
    }}/>}
  </section>
}


function compactBlockFor(enabled:boolean,agent:string,working:boolean,session:boolean):CompactBlock{
  if(!enabled)return "readOnly"
  if(agent!=="claude"&&agent!=="codex")return "agent"
  if(working)return "working"
  return session?null:"noSession"
}


function ChatWorkArea({tasks,appearance,open,stop,stopping,outcomes,writable,showDispatched,snapshotWork,timeline,work,ownProjectID,onOpenWork,w}:Parameters<typeof BackgroundCapsule>[0]&{
  showDispatched:boolean;snapshotWork:readonly W.ProjectAssistantWorkLink[];timeline:readonly W.ProjectAssistantReadViewItem[];work?:W.ProjectAssistantDispatchedWork;ownProjectID?:string
  onOpenWork?:(link:W.ProjectAssistantWorkLink,view?:"session")=>void
}){
  const capsule=<BackgroundCapsule tasks={tasks} appearance={appearance} open={open} stop={stop} stopping={stopping} outcomes={outcomes} writable={writable} w={w}/>
  // Open cards with no work in this chat are listed by the held cards line at the top.
  return showDispatched
    ?<DispatchedWorkStrip links={[...snapshotWork,...timeline.flatMap(row=>row.work?[row.work]:[])]} work={work} ownProjectID={ownProjectID} background={capsule} onOpen={onOpenWork} w={w}/>
    :capsule
}
