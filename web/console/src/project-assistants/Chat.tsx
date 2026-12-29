import {ChatToolEntries} from "./ChatToolEntry"
import {BotEngineLimitStatus} from "./BotEngineLimitStatus"
import { ContextMenu, type CompactBlock } from "./ContextMenu"
import { BackChevron } from "./roster-icons"
import { ContextActionStatusRow, useContextActionStatus } from "./NewSessionStatusRow"
import { ChatModel } from "./ChatModel"
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react"
import "../session/jump.css"
import type * as W from "@clawdline/contract"
import { useStore } from "../reads/hooks"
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
import { compactConversation, resumeInterruptedTurn, useTurnStop } from "./chat-turn-controls"
import { useChatRead } from "./chat-read"
import { preemptChatRefresh } from "./chat-read-recovery"
import { useChatActivity } from "./chat-activity"
import type {OpenWorkDestination} from "./work-destination"
import { useChatStatus } from "./chat-status"
import { useChatAttachments } from "./chat-attachments"
import { useSendJournal, clearHeldAttachmentStorage, clearPendingCleanup, discardHeldSend, hasPendingCleanup, restoreSendDraft, resumeComposerDraft, retryHeldSend, sendFailure, sendMessage, submitCallSend, type SendContext } from "./chat-send"
import { ChatSendStore, ChatSessionStore } from "./chat-session-store"
import { useReadCursor } from "./chat-read-cursor"
import { useChatEarlierHistory } from "./chat-history"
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
import { failureSentence } from "../lib/failure-text.ts"
import {ChatFollow} from "./chat-follow"
import {agentName} from "./fallback-settings"
import { BotAvatar } from "./BotAvatar"
import { DispatchedWorkStrip } from "./DispatchedWorkStrip"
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
import { sendAttachmentKey } from "./send-attachments"
import { BotCallBar, useBotCall, useBotCallStart } from "./BotCall"
import { BotVoicePanel, useBotVoice } from "./BotVoicePanel"
import { answerVoiceCallPermission, observeVoiceCall, voiceBackgroundStopper } from "./chat-voice-permissions"
import { isBotCallSend, type CallInput } from "./bot-call"
import { PermissionCard, permissionMachineLabel, permissionState, samePermission } from "./PermissionCard"
import { DecisionCard, decisionsUnderCapsules, isMemoryProposal, MemoryProposalReceipt, memorySuggestionInChat } from "./DecisionCard"
import { isSecretHandoffSupported, SecretHandoffCard, submitBotSecretHandoff } from "./SecretHandoffCard"
import { decisionFollowUp, type DecisionFollowUp } from "./decision-focus"
import { useChatDecisionFocus } from "./useChatDecisionFocus"
import { useMessageFocus } from "./message-focus"
import { useChatFind } from "./ChatFind"
import { passingOffline, useChatErrorPending, useSettledChatError } from "./chat-offline-notice"
import { Trace } from "./Trace"
import { liveActivity } from "./working"
import {FallbackProgress} from "./FallbackProgress"
import { WorkingTransition } from "./WorkingTransition"
import { ChatJump, followAfterResize, useUnseen } from "./ChatJump"
import { ThreadBrief } from "./ThreadBrief"
import { ThreadLiveProgress } from "./ThreadProgress"
import { botWorkspaceName, readOnlyReason, settingsReadOnlyReason } from "./source-errors"
import { setupFailureGuidance } from "./bot-setup-guidance"
import { SetupGuidanceActions } from "./BotPrerequisites"
import { RestartControls, TurnInterruption } from "./TurnInterruption"
import { RuleList } from "./RuleList"
import { BotManage } from "./BotManage"
import { ProjectMark } from "./ProjectMark"
import { BotMentionText, botMentionCandidates } from "./BotMentionField"
import type { Words } from "./words"
import { ChatSkeleton, useShowAfter } from "./PaLoading"
import { persistedHeldFailure, UnsentActions, unsentDiscardKind } from "./UnsentRetry"
import { BackgroundCapsule, BackgroundHandoff, HeaderThreads, headerThreadsLabel, BackgroundDuration, BackgroundList, BackgroundStop, backgroundTaskLabel, type BackgroundTask } from "./BackgroundTasks"
import { BotBrowser, BotBrowserChip, botBrowserWord } from "./BotBrowser"
import { BotCommandNoticeLog, BotCommands } from "./BotCommands"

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
  onBotChanged:(bot:W.ProjectAssistantBot)=>void;onOpenBot?:(key:W.ProjectAssistantBotKey)=>void;onOpenWork?:OpenWorkDestination;onDeleted?:()=>void;onRead?:()=>void;onNewSession?:()=>void;newSessionCount?:number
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

export interface PermissionSectionOptions {
  hasMore?: boolean
  coherent?: boolean
  eventApprovals?: readonly W.ProjectAssistantPermissionOffer[]
  rosterPending?: number
  now?: number
}

function chatRosterPending(permissionsRead:boolean,summary:W.ProjectAssistantBotSummary,head:W.ProjectAssistantReadViewHead|null) {
  return !permissionsRead&&liveActivity(summary.source)&&summary.version===head?.bot_version?summary.pending_permissions:0
}

function ChatPermissionsRetry({failed,unloaded,onRetry,w}:{failed:boolean;unloaded:boolean;onRetry:()=>void;w:Words}) {
  return failed&&unloaded?<p className="pa-turn" role="status">{w.unavailable} <button type="button" className="pa-pill" onClick={onRetry}>{w.refresh}</button></p>:null
}

export function permissionSections(cards:readonly ChatPermissionCard[],visible:readonly ChatPermissionCard[],pending:number,head:W.ProjectAssistantReadViewHead|null,options:PermissionSectionOptions={}) {
  const {hasMore=false,coherent=true,eventApprovals=[],rosterPending=0,now=Date.now()}=options
  const memory=cards.filter(({summary,offer})=>isMemoryProposal(summary,offer))
  const memoryIDs=new Set(memory.map(({summary})=>summary.id))
  const approvals=visible.filter(({summary})=>!memoryIDs.has(summary.id))
  const isPending=({summary,offer}:ChatPermissionCard)=>currentPermission(summary,head)&&permissionState(summary,now)==="pending"&&permissionState(offer??summary,now)==="pending"
  const pendingMemory=memoryCardsInSection(memory).filter(isPending)
  const memoryHistory=new Map(visible.filter(({summary,offer})=>memoryIDs.has(summary.id)&&(summary.state==="answered"||offer?.state==="answered")).map(card=>[card.summary.id,card]))
  const loadedIDs=new Set(cards.map(({summary})=>summary.id))
  const loadedPendingApprovals=cards.filter(card=>!memoryIDs.has(card.summary.id)&&isPending(card)).length
  const extraEventApprovals=eventApprovals.filter(offer=>!loadedIDs.has(offer.id)&&currentPermission(offer,head)&&permissionState(offer,now)==="pending").length
  const remaining=Math.max(0,pending-pendingMemory.length)
  // Head counts mix memory proposals (priority 0) and approvals (priority 1) before answered
  // history (priority 2). Only extrapolate unseen rows when this page matches the current head
  // frontier, is all pending, and has already reached priority 1 (so all memory rows are loaded).
  const hasMorePending=coherent&&hasMore&&cards.length>0&&cards.every(({summary})=>summary.state==="pending")&&cards.some(card=>!memoryIDs.has(card.summary.id)&&card.summary.state==="pending")
  const pendingApprovals=hasMorePending?remaining:Math.min(remaining,Math.max(loadedPendingApprovals+extraEventApprovals,rosterPending))
  const showApprovalHeading=approvals.length>0||(hasMorePending&&pendingApprovals>loadedPendingApprovals)
  const hasUnloadedPending=pending>cards.filter(({summary})=>summary.state==="pending").length
  return {pendingMemory,memoryHistory,approvals,pendingApprovals,showApprovalHeading,hasUnloadedPending}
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

function ChatErrorLine({agent,error,errorField,pendingCleanup,memoryError,checkingUpdates,retry,release,releaseRiskID,busy,enabled,w}:{
  agent:W.ProjectAssistantAgent;error:string;errorField?:string;pendingCleanup?:boolean;memoryError:ChatLineFailure|null;checkingUpdates:boolean;retry:()=>void
  release:()=>void;releaseRiskID:string;busy:boolean;enabled:boolean;w:Words
}) {
  const effectiveError=error||(pendingCleanup?"pa_capacity_full":"")
  const effectiveField=error?errorField:pendingCleanup?"owned_cleanup":undefined
  const code=effectiveError||memoryError?.code
  const field=effectiveError?effectiveField:memoryError?.field
  const settled=useSettledChatError(code??"",field)
  if(!code||!settled)return null
  const cleanup=effectiveError==="pa_capacity_full"&&field==="owned_cleanup"
  const settlement=effectiveError==="pa_capacity_full"&&field==="steering_settlement"
  const reconnecting=!cleanup&&!settlement&&passingOffline(code,field)
  const setup=field==="read_deadline"||field==="inspect_interrupted_turn"||cleanup||settlement?undefined:setupFailureGuidance({agent,code,field,w})
  const text=field==="read_deadline"?w.readTimedOut:field==="inspect_interrupted_turn"?w.sendInterrupted:setup?.message??(cleanup?w.sendCleanupPending:settlement?w.steerSettlementFull:reconnecting?w.offlineReconnecting:failureSentence({code},{sentence:w.unavailable}))
  return <div className="pa-chat-error" role="alert" data-tone={reconnecting?"reconnecting":undefined}>
    <span className="pa-chat-error-mark" aria-hidden="true"/>
    <span className="pa-chat-error-text">{text}{setup&&<SetupGuidanceActions guidance={setup} w={w}/>}</span>
    <button type="button" className="pa-chat-error-action" onClick={retry} disabled={checkingUpdates} aria-busy={checkingUpdates||undefined}>{memoryError||reconnecting||field==="read_deadline"?w.retry:w.refresh}</button>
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
  const [session]=useState(()=>new ChatSessionStore(view.recoveryRequired.has(draftKey)))
  const {data,head,timeline,turns,activity,snapshotActiveWork,more,error,errorField,reconnecting,recoveryRequired}=useStore(session)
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
  const opening = useRef<{ at: number; trace?: string }>({at:openedAt ?? performance.now()})
  const prepareReadDisplay=useCommittedReadPaint(data,timeline)
  // Each decision answered from this page and the turn its reply started.
  const [decisionTurns,setDecisionTurns]=useState<Record<string,string>>({}),decisionProgress=useRef<Record<string,DecisionFollowUp|undefined>>({})
  // A question this chat already shows is not also pushed while it is on
  // screen. Only the console served by this machine reports it.
  useEffect(()=>hostedConsole()?undefined:watchBotViewing(key.bot_id,scope.conversation_id,browserViewingPage(),localViewingReport),[key.bot_id,scope.conversation_id])
  const lent=useRef<ChatReader|null>(null)
  const collections=useChatCollections(lent,source,recoveryRequired)
  const {permissionsRead,permissionsFrontier,permissionsFailed,permissions,permissionRows,pendingEventApprovals,observedBrowserTraces,traceSummaries,details,permissionMore,traceMore,
    collection,refreshCollections,readTraceDetail,readTracePreview,readPermissionDetails}=collections
  const [permissionTick,setPermissionTick]=useState(0)
  const collapsedPermissions=useRef(new Set<string>())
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
  const recoveryKey=JSON.stringify([draftKey,scope.conversation_id,"recovering"])
  const pausedKey=JSON.stringify([draftKey,scope.conversation_id,"paused"])
  const [sendState]=useState(()=>new ChatSendStore({
    text:legacyAtMount?.text??entryDraft.text,
    quote:legacyAtMount?.quote??entryDraft.quote,
    busy:!!inFlightAtMount,
    sending:(inFlightAtMount??acceptedAtMount)?.text??null,
    receipt:view.heldOutcomes.get(draftKey)?.receipt??null,
    unknown:(uncertain()&&!inFlightAtMount)||view.heldOutcomes.problem(draftKey)==="unreadable",
    recoveringID:view.draft(recoveryKey),
    paused:!!view.draft(pausedKey),
  }))
  const {text,quote,busy,sending,localSend,receipt,unknown,draftDurable,recoveringID,paused,retrying,discardFailed,pendingAttachments}=useStore(sendState)
  const [earlierLoading,setEarlierLoading]=useState(false)
  const [following,setFollowing]=useState(true)
  const [legacyRemoveFailed,setLegacyRemoveFailed]=useState(false)
  const assetKey=(id:string,attempt?:string)=>sendAttachmentKey(draftKey,scope.conversation_id,id,attempt)
  const attachmentsFor=(held:HeldOutcome)=>assetKey(held.intent.command.idempotency_key,held.intent.command.client_attempt_id)
  const repaintJournal=sendState.repaintJournal
  const legacyBlocked=()=>!!view.unverifiedDrafts.active(draftKey,scope)||!!view.unverifiedDrafts.problem(draftKey)
    || (entryUnknown.current&&!view.unverifiedDrafts.continuing(draftKey,scope))
  const scroll=useRef<HTMLDivElement>(null),alive=useRef(true)
  const queue=useQueueState(),steeringScope=JSON.stringify([draftKey,scope.conversation_id,grant])
  // The call is created later in this render; the read loop ends it when the source disconnects.
  const callRef=useRef<ReturnType<typeof useBotCall>["call"]|null>(null)
  const refreshRun=useRef<(manual:boolean)=>Promise<void>>(async()=>{}),refreshQueue=useRef<(manual?:boolean)=>Promise<void>>(async()=>{})
  const follow=useMemo(()=>new ChatFollow(source),[source])
  const timer=useRef<ReturnType<typeof setTimeout>|null>(null),eventControl=useRef<AbortController|null>(null),activeMutations=useRef(new Set<AbortController>())
  const refresh=useCallback((manual=false)=>{preemptChatRefresh(manual,follow,eventControl);return refreshQueue.current(manual)},[follow])
  const pushedRef=useRef(pushed);pushedRef.current=pushed
  const checkForUpdates=async(retryMemory?:()=>Promise<void>)=>{
    setCheckingUpdates(true)
    try{await Promise.all([(!retryMemory||error)&&refresh(true),retryMemory?.()])}finally{setCheckingUpdates(false)}
  }
  const reads=useRef(new Set<AbortController>()),collectionBusy=useRef(new Map<string,AbortController>()),historyCursors=useRef(new Set<string>())
  const restored=useRef(false),followingRef=useRef(true)
  const messages=timeline.flatMap(row=>row.message?[row.message]:[])
  const fence=useCallback((d:W.ProjectAssistantGetResponse):W.ProjectAssistantFence=>({key:d.bot.key,project:d.bot.project,conversation_id:d.conversation.id,binding_id:d.conversation.binding_id,generation:d.conversation.generation}),[])
  const valid=useCallback(()=>alive.current&&current().some(s=>s===source&&s.machineID===key.machine_id&&s.authorizationRevision===grant),[source,current,grant,key.machine_id])
  const clearPendingAttachments=(held:HeldOutcome)=>clearHeldAttachmentStorage(attachmentsFor,sendState,valid,held)
  const setBusy=sendState.setBusy,setReceipt=sendState.setReceipt,setQuote=sendState.setQuote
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
  const fail=useCallback((e:unknown)=>{if(valid())session.setError(errorCode(e),(e as Partial<W.ProjectAssistantErrorResponse>|null)?.error?.field)},[valid,session])
  const changeText=(value:string)=>{view.stage(draftKey,value);sendState.setText(value)}
  const flush=()=>sendState.setDraftDurable(view.flush(draftKey))
  const archiveLegacyDraft=useCallback(()=>{
    const next=view.archiveUnverifiedDraft(draftKey,scope)
    if(next&&!view.heldOutcomes.has(draftKey))sendState.setDraft(next.text,next.quote)
  },[view,draftKey,scope,sendState])
  const {read,readFailed,request}=useChatRead({activeMutations,alive,archiveLegacyDraft,awaiting,callRef,collection,collectionBusy,collections,current,deferTraceCount,draftKey,entryChecked,entryDraft,entryUnknown,eventControl,follow,heldAtMount,historyCursors,identity,lent,observation,opening,prepareReadDisplay,pushed,pushedRef,reads,recoveryKey,refresh,refreshQueue,refreshRun,scope,sendState,session,source,summary,teamCards,timer,uncertain,valid,view})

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
  const markVisible=useReadCursor({thread:!!thread,scroll,currentData:session.dataRef,readerID,valid,recovering:()=>session.recoveryRef.current,reads,summary,scope,source,current,fail,onRead,
    changed:[messages,data]})
  useEffect(()=>{identityButton.current?.focus({preventScroll:true})},[identity])
  const onScroll=()=>{const el=scroll.current;if(!el)return;const end=el.scrollHeight-el.scrollTop-el.clientHeight<=1;followingRef.current=end;setFollowing(end);view.position.set(draftKey,{top:el.scrollTop,following:end});markVisible()}
  const mutate:ChatMutate=(operation,options)=>preflightWrite({reader:lent.current!,currentData:session.dataRef,activeMutations,source,current,fence},operation,options)
  const {editBot,saveSettings,checkSettings,saveModel}=useBotEdits({source,botKey:key,mutate,valid,headRef:session.headRef,
    adoptBot:bot=>session.adoptBot(bot),onBotChanged,onSaved:()=>{setSettingsRevision(n=>n+1);setSettings(false)},w})
  const {exporting,exportError,exportBot}=useBotExport(source,current,key,valid,reads)
  const marker="clawdline.bot-inputs."+draftKey
  const attachments=useChatAttachments({attachmentsFor,changeText,clearPendingAttachments,draftKey,enabled,entryDraft,fail,legacyBlocked,marker,messages,recoveryKey,scope,sendState,session,source,thread,valid,view,w})
  const {attach,attachRefusal,canAttach,canInput,dragHandlers,dropTarget,fileError,files,filesLost,images,missingFiles,missingPictures,readingImages,recovering,recoveryNotice,rememberFiles,setFiles,setFilesLost,setImages,setSkipMissing,skipMissing,uploadControl,uploading}=attachments
  const resumeComposer=()=>resumeComposerDraft(sendCtx())
  const restoreSend=(held:HeldOutcome)=>restoreSendDraft(sendCtx(),held)
  // The host resolves quotes within the conversation and checks memory access
  // when it admits the message, even while this view is catching up.
  const textOnlyDraft=images.length===0&&files.length===0&&handoff.card?.state!=="draft"
  // An agent that cannot steer refuses Send now with pa_unsupported/steering;
  // the message stays queued and the composer still sends.
  const sendAuthorityLost=["pa_revoked","pa_unpaired","pa_scope_denied","pa_unsupported","pa_disabled"].includes(error)&&!(error==="pa_unsupported"&&errorField==="steering")
  const canTryText=textOnlyDraft&&!thread&&!unknown&&!legacyBlocked()&&!sendAuthorityLost
  const send=(additional?:{message?:W.ProjectAssistantMessage;text:string}):Promise<ArtifactSendResult>=>sendMessage(sendCtx(),additional)

  // Built when a send step runs, after this render has declared everything it names.
  const sendCtx=():SendContext=>({assetKey,attachments,attachmentsFor,call,canTryText,changeText,current,draftKey,editingHandoff,enabled,fail,fence,flush,followingRef,handoff,key,leadSetup,legacyBlocked,messages,mutate,observation,pausedKey,pendingRows,read,reads,recoveryKey,refresh,request,scope,scroll,sendAuthorityLost,sendState,session,setFollowing,source,thread,uncertain,valid,view,w})
  const {pendingRows}=useSendJournal({attachmentsFor,clearPendingAttachments,current,draftKey,enabled,messages,reads,scope,sendCtx,sendState,session,source,valid,view})
  const retrySend=(held:HeldOutcome)=>retryHeldSend(sendCtx(),held)
  /** Removes one provisional send from this device's journal. */
  const discardSend=(held:HeldOutcome)=>discardHeldSend(sendCtx(),held)
  const leaveUnreadable=()=>{
    if(view.heldOutcomes.setAside(draftKey)){sendState.setUnknown(false);sendState.repaintJournal()}
  }

  const {stop,stopStatus,releaseUnconfirmed}=useTurnStop({source,botKey:key,currentData:session.dataRef,busy,setBusy,valid,recovering:()=>session.recoveryRef.current,mutate,fence,
    setReceipt,fail,clearError:()=>clearPendingCleanup(pendingRows,sendState,session),refresh})
  const releaseRiskID=`pa-release-risk-${key.bot_id}`

  const queueActions=useQueueActions({queue,source,botKey:key,view,steeringScope,turns,busy,setBusy,valid,recovering:()=>session.recoveryRef.current,
    mutate,fence,refresh,setReceipt,fail})
  const queueEditorOpen=queueActions.editorOpen

  const loadRules=useCallback((signal:AbortSignal)=>source.rules!(key,signal).then(r=>r.rules),[source,key])

  const answer=(offer:W.ProjectAssistantPermissionOffer,option:W.ProjectAssistantPermissionOption|null,text?:string,attempt?:string)=>answerPermission({
    source,botKey:key,reader:lent.current!,collections,mutate,fence,teamCards,timelineRef:session.timelineRef,refresh,
    decided:(offerID,turnID)=>setDecisionTurns(old=>({...old,[offerID]:turnID}))},offer,option,text,attempt)

  const earlier=useChatEarlierHistory({source,reader:lent,data,more,earlierLoading,error,recoveryRequired,draftKey,timeline,scroll,historyCursors,session,followingRef,setFollowing,setEarlierLoading,view,prepareReadDisplay})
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
  // Opening a conversation draws chat-shaped placeholders after 150ms, until its first read answers or an error settles.
  const chatSkeleton=useShowAfter(useChatErrorPending(error,errorField)&&!data)
  const bot=data?.bot??summary.bot, parts=partitionMessages(messages,turns),
    find=useChatFind({source,bot:bot.key,thread:!!thread,scroll,more,earlier,followingRef,setFollowing,w})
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
  const permissionNow=Date.now(),{count:pendingPermissionCount,nextDeadline}=pendingPermissionView(head,permissionCards,permissionNow)
  const {pendingMemory,memoryHistory,approvals,pendingApprovals,showApprovalHeading,hasUnloadedPending}=permissionSections(permissionCards,sectionPermissions,pendingPermissionCount,head,{hasMore:!!permissionMore,coherent:permissionsFrontier===head?.event_frontier,eventApprovals:pendingEventApprovals,rosterPending:chatRosterPending(permissionsRead,summary,head),now:permissionNow})
  useEffect(()=>{
    if(!Number.isFinite(nextDeadline))return
    // setTimeout clamps at a signed 32-bit delay in the browser.
    const delay=Math.min(Math.max(0,nextDeadline-Date.now()),2**31-1)
    const timer=setTimeout(()=>setPermissionTick(tick=>tick+1),delay)
    return()=>clearTimeout(timer)
  },[nextDeadline,permissionTick])
  const {compact,compacting,setCompactRequest,freshSessionNotice,dismissFreshSession}=useContextActionStatus({
    turns,messages,w,newSessionCount,activeTurnID:head?.conversation.active_turn_id,
    onClearContextUsage:session.clearHeadContextUsage,onRefresh:()=>void refresh(true)
  })
  const compactNow=()=>compactConversation({source,botKey:key,mutate,valid,refresh},compacting,setCompactRequest)
  const voiceBackgroundStop=useRef<(task:W.ProjectAssistantBackgroundTaskSummary)=>Promise<BackgroundStopResult>>(async()=>"unavailable")
  const callObservation=()=>observeVoiceCall({data:session.dataRef.current,head:session.headRef.current,epoch:session.epochRef.current,
    blocked:!valid()||session.recoveryRef.current||!!error||source.current?.()===false||document.hidden||!navigator.onLine||!!browserOpener||!!templateOpener
      ||editingHandoff||handoff.mutating()||!!handoff.error||handoff.card?.state==="draft",
    owner:[accountKey,readerID,grant],turns,messages,activity,entryActivity:summary.activity,permissions:permissionCards,
    moreHistory:!!more,frontier:session.callViewFrontierRef.current,handoffReady:handoff.ready})
  const submitCall=(input:CallInput)=>submitCallSend(sendCtx(),input)
  const callView=callObservation()
  const {call,state:callState}=useBotCall({current:callObservation,submit:submitCall})
  callRef.current=call
  const canVoiceCall=!thread&&!leadSetup.blocked&&!!callView?.caughtUp
  const botVoice=useBotVoice({current:callObservation,submit:submitCall,stop,answer:(permission,option,signal)=>answerVoiceCallPermission(permissionCards,answer,permission,option,signal),
    stopBackground:voiceBackgroundStopper(voiceBackgroundStop),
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
  const {workingSteps,afterMessage,afterWork,chatTimeline,confirmed,currentActivity,currentStop,hideProvisionalText,liveSteps,liveTraceTurn,loadMoreTraces,mood,moreTraceTurn,motion,orphanTraceGroups,pendingSend,queuedCount,restartInterruption,restartNotice,restartWaitingCount,sendingAccepted,showDispatched,stopText,unknownCount,visibleTurn}=useChatActivity({activeTurn,activity,collection,data,details,draftKey,following,head,live,messages,parts,pendingApprovals,pendingPermissionCount,readFailed,readTraceDetail,readTracePreview,recoveryRequired,sendBaselineSeq:sendState.sendBaselineSeqRef,sending,stopStatus,summary,thread,timeline,traceMore,traceSummaries,turns,view,w})
  const queuePaused=queuedCount>0&&unknownCount>0&&!restartNotice
  const {backgroundRunning,browserAvailable,canEditLegacy,canReadActions,capsuleTasks,toolEntries,toolWorkspace,afterToolMessage,editLegacyDraft,exchangeRunning,legacyDrafts,legacyLocked,legacyProblem,queueLimited,removeLegacyDraft,serverLabel,servers,taskRows,tasks,visibleInterruptions,waitingTurn}=useChatStatus({activeTurn,bot,browserOpener,busy,call,changeText,chatTimeline,current,data,draftKey,enabled,entryDraft,files,filesLost,flush,handoff,head,images,infoOpen,infoTab,legacyBlocked,live,messages,onOpenWork,queuePaused,queuedCount,quote,reconnecting,recoveryRequired,refresh,repaintJournal,restartInterruption,restartNotice,scope,scroll,setLegacyRemoveFailed,setQuote,source,templateOpener,text,thread,turns,unknown,valid,view,visibleTurn,w})
  const {resolveSelected,routineRefreshKey,setSelectedTask,openTask,closeTask,stopTask,stopping:backgroundStopping,outcomes:backgroundOutcomes,error:backgroundError}=useBackgroundTasks({
    source,current,bot,identity,enabled,valid,recovering:()=>session.recoveryRef.current,refresh:()=>refresh(),taskRows,openDetails:()=>openInfo("details"),detailsOpen:infoOpen,closeDetails:()=>setInfoOpen(false),identityButton,w})
  // The voice call is built before the background hook; it reaches this render's stop through the ref.
  voiceBackgroundStop.current=stopTask
  const renderExchangeWork=(exchangeID:string,sender:W.ProjectAssistantBot|undefined,name:string)=>{
    const task=tasks.find(item=>item.id===exchangeID)
    return task&&<BackgroundHandoff task={task} sender={sender} senderName={name} self={bot} open={openTask} stop={task=>void stopTask(task)} stopping={backgroundStopping} outcomes={backgroundOutcomes} writable={enabled&&!!data&&canWrite(data.source)} w={w}/>
  }

  const selected=resolveSelected(tasks)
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

  const permissionMachine=permissionMachineLabel(source.machineName,key.machine_id,w.thisMachine)
  const permissionContext=[botWorkspaceName(projectName,w),permissionMachine].filter(Boolean).join(" · ")
  const followUpOf=(id:string)=>{const next=decisionFollowUp(decisionTurns[id]??"",turns,decisionProgress.current[id],timeline);decisionProgress.current[id]=next;return next}
  const renderDecision=({summary:row,offer,identity}:(typeof permissionCards)[number])=><DecisionCard key={identity} summary={row} offer={offer} followUp={followUpOf(row.id)} highlight={focusedDecision===row.id} enabled={enabled&&currentPermission(row,head)} onDetail={()=>readPermissionDetails(row.id,row.detail_cursor)} onAnswer={answer} botID={key.bot_id} askerName={bot.name} language={language} requesterName={offer?.decision?.source_bot_id?roster?.find(b=>sameBot(b.key,{machine_id:key.machine_id,bot_id:offer.decision!.source_bot_id!}))?.name:undefined} w={w}/>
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
    {!hideProvisionalText&&<p><BotMentionText text={sending} candidates={mentions}/></p>}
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
        <button ref={identityButton} type="button" className="pa-info-toggle pa-chat-identity" aria-label={`${bot.name} · ${w.botInformation}${serverLabel?" · "+serverLabel:""}${headerThreadsLabel(tasks,w)}`} aria-expanded={infoOpen} onClick={()=>infoOpen?setInfoOpen(false):openInfo("details")}>
          <span className="pa-avatar-status"><BotAvatar appearance={bot.appearance} size={28} mood={mood}/><AgentBadge agent={bot.agent} size={9}/></span>
          <span className="pa-chat-identity-text"><span className="pa-chat-server-heading"><strong>{bot.name}</strong><DevServerTitle observation={servers} w={w}/></span><small className="pa-row-project"><ProjectMark icon={projectIcon} size={12}/><span>{[botWorkspaceName(projectName,w),agentName(bot.agent),machineName].filter(Boolean).join(" · ")}</span><HeaderThreads tasks={tasks} openInfo={openInfo}/></small></span>
          <svg className="pa-chat-identity-chevron" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M6 4l4 4-4 4"/></svg>
        </button>
      </h2>
      <BotBrowserChip source={source} current={current} bot={bot} hidden={recoveryRequired} paused={!!browserOpener} onOpen={setBrowserOpener}/>
      <ChatToolEntries entries={toolEntries} w={w}/>
    </header>}
    {find}
    <BotEngineLimitStatus limit={bot.engine_limit} head={head} thread={!!thread} w={w} language={language}/>
    <ChatErrorLine agent={bot.agent} error={error} errorField={errorField} pendingCleanup={hasPendingCleanup(pendingRows)} memoryError={memoryError} checkingUpdates={checkingUpdates}
      retry={()=>void checkForUpdates(memoryError?memoryPanel.open:undefined)} release={()=>void releaseUnconfirmed()} releaseRiskID={releaseRiskID} busy={busy} enabled={enabled} w={w}/>
    {decisionHandled&&<div className="pa-decision-handled" role="status"><span>{w.decisionHandled}</span>
      <button type="button" className="pa-pill" onClick={dismissDecisionHandled}>{w.decisionHandledDismiss}</button></div>}
    {!thread&&<BotVoicePanel bot={bot} language={language} call={botVoice}/>}
    {!thread&&<BotCallBar call={call} state={callState} name={bot.name} language={language} realtime={realtimeCall}/>}
    <div className="pa-chat-scroll" ref={scroll} onScroll={onScroll} onFocus={markVisible} tabIndex={0} aria-label={w.compose+" "+bot.name}>
      <div className="pa-chat-content">{brief&&<><ThreadBrief text={brief.text} w={w}/>{afterMessage(brief)}</>}{chatSkeleton&&<ChatSkeleton label={w.chatLoading}/>}{data?.source.access==="history_only"&&<p role="status">{w.history_only}</p>}
      {!leadSetup.blocked&&showLeadStarter({thread:!!thread,lead:!!bot.lead,loaded:!!data,writable:enabled&&!unknown&&!legacyLocked,messages:timeline.length,earlier:!!more,sending:sending!==null,queued:parts.queued.length,draft:text})&&<LeadStarter w={w} onChoose={value=>{changeText(value);scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()}}/>}
      {!!more&&<div className="pa-earlier-bar" aria-live="polite"><button type="button" className="pa-pill" disabled={earlierLoading} aria-busy={earlierLoading||undefined} onClick={()=>void earlier()}>{earlierLoading?w.earlierLoading:w.earlier}</button></div>}<ChatRows afterWork={afterWork} renderExchangeWork={renderExchangeWork} onOpenBot={onOpenBot} renderExchangeDecision={renderExchangeDecision} renderExchangeMemory={renderExchangeMemory} mentions={mentions} roster={[bot,...(roster??[])]} artifactComposer={artifactComposer} arrivals={motion.arrivals} onArrivalEnd={motion.finish} afterMessage={message=><>{afterMessage(message)}{afterToolMessage(message)}</>} renderCommandLog={message=><BotCommandNoticeLog hidden={!!thread} source={source} botKey={key} message={message} w={w}/>} renderPermission={renderTeamPermission} renderMemoryCard={memoryReceiptRenderer(memoryHistory,bot.name,readPermissionDetails,w)} dismissActionsKey={infoOpen?infoTab:""} browserTraces={[...Object.values(details).filter((value):value is W.ProjectAssistantTrace=>"text" in value),...Object.values(observedBrowserTraces)]} onOpenBrowser={browserAvailable&&canReadActions?setBrowserOpener:undefined} source={source} botKey={key} attachmentURL={id=>source.attachmentURL?.(key,id)??null} turns={turns} timeline={chatMemoryTimeline(timeline,chatTimeline,memoryHistory,!!more,brief?.id)} onOpenWork={onOpenWork} onQuote={thread?undefined:m=>{setQuote(m.id);view.quotes.set(draftKey,m.id);scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()}} w={w} language={language}/>{!activeTurn&&sendingBubble}
      {pendingRows.map(row=>{
        const intent=row.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
        if(id===recoveringID||admittedReceipt(row.receipt)&&messages.some(m=>m.turn_id===row.receipt?.resource_id&&m.kind==="user"))return null
        const assets=pendingAttachments[attachmentsFor(row)]
        const pictures=intent.images??assets?.images??[]
        const loaded=!!intent.images||assets!==undefined||(row.pictures??0)===0
        const missing=loaded&&(row.pictures??0)>pictures.length
        const restore=row.needsEdit||missing||(row.files?.length??0)>(intent.upload_ids?.length??0)
        return <article key={id} className="pa-message pa-mine pa-unsent">
          <p><BotMentionText text={intent.text||w.heldNoText} candidates={mentions}/></p>
          {!!intent.quote_message_id&&<small>{w.heldQuoted}</small>}
          {!!row.files?.length&&<small>{row.files.join(" · ")}</small>}
          {!!row.pictures&&<small>{w.outgoingPictureCount.replace("{count}",String(row.pictures))}</small>}
          <UnsentActions retrying={view.heldOutcomes.transporting(draftKey,id)} accepted={admittedReceipt(row.receipt)} failure={sendFailure.get(row)??persistedHeldFailure(row)} restore={restore}
            canRestore={!recoveringID&&!paused} canRetry={enabled&&loaded} disabled={busy||(!restore&&!!retrying)}
            onRestore={()=>restoreSend(row)} onRetry={()=>void retrySend(row)}
            discard={unsentDiscardKind(row,{accepted:admittedReceipt(row.receipt),transporting:retrying===id||view.heldOutcomes.transporting(draftKey,id)})}
            discardFailed={discardFailed===id} onDiscard={()=>discardSend(row)} w={w} language={language}/>
        </article>
      })}

      {!thread&&!teamCards&&<TeamApprovals sources={[source]} bots={data?.conversation.active_turn_id?[bot]:[]}/>}
      {(showApprovalHeading||!!permissionMore||permissionsFailed&&hasUnloadedPending)&&<section className="pa-permissions">
        {showApprovalHeading&&<h3>{w.permission}{pendingApprovals>0&&` · ${pendingApprovals}`}</h3>}
        {approvals.map(item=><ChatApprovalRow key={item.identity} item={item} renderDecision={renderDecision} source={source} botKey={key} botName={bot.name} head={head} enabled={enabled} pendingPermissionCount={pendingPermissionCount} collapsedPermissions={collapsedPermissions} activeMutations={activeMutations} readPermissionDetails={readPermissionDetails} onAnswer={answer} onSecretDone={()=>{if(valid())void refresh(true)}} context={permissionContext} machine={permissionMachine} language={language} w={w}/>)}
        <ChatPermissionsRetry failed={permissionsFailed} unloaded={hasUnloadedPending} onRetry={()=>refreshCollections(["permissions"])} w={w}/>{permissionMore&&<button className="pa-pill" onClick={()=>void collection("permissions",permissionMore).catch(readFailed)}>{w.more}</button>}
      </section>}
      {visibleInterruptions.map(turn=>
        <TurnInterruption key={turn.id} turn={turn} agent={bot.agent} w={w}
          onNewSession={onNewSession} canNewSession={canResetSession(source,enabled)}
          onProgress={turn===restartInterruption&&messages.some(message=>message.id===turn.message_id)?()=>viewHandoffHistory(turn.message_id):undefined}/>)}
      <FallbackProgress primary={bot.agent} turn={activeTurn??turns.find(t=>t.attempts?.length)} w={w}/>
      {/* A thread's working row is its progress card, collapsed like the Bot chat's and growing with the timeline when opened. */}
      <ThreadLiveProgress thread={!!thread} live={live} turn={visibleTurn?.id} activeTurn={data?.conversation.active_turn_id} steps={liveSteps} details={details} onDetail={readTraceDetail} w={w}
        stopStatus={stopText} waiting={mood==="needsInput"}
        writable={enabled} composer={()=>scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")}
        stopDisabled={!enabled||!data||!canWrite(data.source)||!!currentStop||busy} stop={()=>void stop()}
        chat={<WorkingTransition showTime turn={visibleTurn} activity={currentActivity} subject={workingSubject(visibleTurn,timeline,w)} stopStatus={stopText} waiting={mood==="needsInput"} live={live} ready={!!data} w={w}
        steps={workingSteps.length?expanded=><Trace inline expanded={expanded} summaries={workingSteps} details={details} more={liveTraceTurn===moreTraceTurn} onMore={loadMoreTraces}
          onDetail={readTraceDetail} w={w}/>:undefined}/>}/>
      {stopText&&!visibleTurn&&<p className="pa-turn" role="status">{stopText}</p>}
      {queueLimited&&!queuePaused&&<p className="pa-turn" role="status">{w.queueLimited}</p>}
      {waitingTurn&&<p className="pa-turn" data-waiting-turn={waitingTurn.id} role="status">{w[waitingTurn.state]}</p>}
      {orphanTraceGroups.map(group=><div key={group.turnID} className="pa-turn-trace" data-trace-turn={group.turnID}>
        <Trace summaries={group.rows} details={details} incomplete={group.more} more={group.more} onMore={loadMoreTraces} onDetail={readTraceDetail}
          onPreview={readTracePreview} w={w}/></div>)}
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
      {!thread&&(data||error)&&<div className="pa-chat-work"><ChatWorkArea tasks={capsuleTasks} appearance={bot.appearance} open={openTask} stop={task=>void stopTask(task)} stopping={backgroundStopping} outcomes={backgroundOutcomes} writable={enabled&&!!data&&canWrite(data.source)} showDispatched={showDispatched} snapshotWork={snapshotActiveWork} timeline={chatTimeline} work={summary.dispatched_work} ownProjectID={summary.bot.project.kind==="personal"?undefined:summary.bot.project.project_id} onOpenWork={onOpenWork} w={w}/><BotCommands source={source} bot={bot} active={!!data?.conversation.active_turn_id} w={w}/>{backgroundError&&<p className="pa-turn" role="status">{w.unavailable} ({backgroundError})</p>}</div>}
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
      <RestartControls w={w} queuedCount={queuedCount} queuePaused={queuePaused}
        resumeTurnID={head?.resume_turn_id} showResume={!thread&&!restartNotice&&!reconnecting&&head?.resume_turn_id===restartInterruption?.id}
        canResume={enabled&&!activeTurn&&!call.active&&!editingHandoff&&!handoff.busy&&!handoff.error&&handoff.card?.state!=="draft"}
        onResume={turnID=>resumeInterruptedTurn({source,botKey:key,mutate,valid,refresh},turnID)}
        onNewSession={onNewSession} canNewSession={canResetSession(source,enabled)}/>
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
      {!thread&&data&&<ChatMetadataRow bot={bot} source={source} enabled={enabled} live={live} head={head} turns={turns} compacting={compacting} onCompact={()=>void compactNow()} onNewSession={onNewSession} saveModel={saveModel} language={language} w={w}/>}
      {leadSetup.show&&leadSetupBot&&<LeadSetup setup={leadSetup} w={w} choose={agent=>editBot({
        expected_version:leadSetupBot.version, name:leadSetupBot.name, appearance:leadSetupBot.appearance, instructions:leadSetupBot.instructions.text, agent,
      },leadSetupBot)}/>}
      <Composer key={draftKey} mentions={mentions} plain={!!thread} call={callStart.canStart?{label:callStart.label,disabled:!callStart.ready,start:callStart.start}:undefined} callActive={call.active||botVoice.active} text={legacyLocked?"":text} onText={changeText} onSend={()=>void send()} onStop={!thread&&data?.conversation.active_turn_id?()=>void stop():undefined} stopDisabled={!enabled||!!currentStop} stopBusy={currentStop==="sending"} disabled={!enabled||unknown||legacyLocked} draftEditable={!thread&&!unknown&&!legacyLocked&&(reconnecting||canTryText)} sendTextDuringRecovery={canTryText} sendBlocked={readingImages>0||leadSetup.blocked||filesLost||(!skipMissing&&(missingPictures>0||missingFiles>0))||editingHandoff||handoff.busy||!!handoff.error} busy={busy} quote={!legacyLocked&&quote?messages.find(m=>m.id===quote)?.text??w.quoteMissing:undefined} onClearQuote={()=>{setQuote("");view.quotes.delete(draftKey)}} w={thread?{...w,compose:w.backgroundCompose.replace("{name}",bot.name)}:w} images={images} onAttach={canAttach||canInput?attach:undefined} attachRefusal={attachRefusal} acceptFiles={canInput} onRemoveImage={id=>setImages(old=>old.filter(picture=>picture.id!==id))}
        onReplaceImage={(id,url)=>setImages(old=>old.map(picture=>picture.id===id?{...picture,url}:picture))} files={files} onRemoveFile={id=>{const next=files.filter(f=>f.id!==id);setFiles(next);rememberFiles(!!next.length)}} uploading={uploading} onCancelUpload={()=>uploadControl.current?.abort()}/>
    </div>
    </div>
    {toolWorkspace}
    {browserOpener&&<BotBrowser source={source} current={current} bot={bot} writable={enabled} reason={enabled?"":recoveryRequired?w.unavailable:data?.source.state==="online"&&data.source.fresh?botBrowserWord("readOnly"):readOnlyReason(data?.source,w as unknown as Record<string,string>)||botBrowserWord("readOnly")} onClose={()=>setBrowserOpener(null)} onStale={async()=>{const fresh=await authorized(source,current,s=>source.get(key,s),new AbortController().signal);if(valid()){session.replaceData(fresh);onBotChanged(fresh.bot)}}}/>}

    {templateOpener&&<BotTemplate opener={templateOpener} source={source} current={current} scope={scope} available={()=>valid()&&!session.recoveryRef.current&&!!session.dataRef.current&&canRead(session.dataRef.current.source)&&sameConversation({key:session.dataRef.current.bot.key,project:session.dataRef.current.bot.project,conversation_id:session.dataRef.current.conversation.id},scope)} w={w} onClose={()=>setTemplateOpener(null)}/>}
    {!thread&&<BotSidePanel onOverlayBack={closeTask} overlay={selected&&threadSummary?<Chat key={selected.id} thread={selected} summary={threadSummary} roster={roster} projectNameOf={projectNameOf} projectIconOf={projectIconOf} source={source} current={current} accountKey={accountKey} readerID={readerID} view={view} w={w} language={language} projectName={botWorkspaceName(projectName,w)} onBack={closeTask} onBotChanged={()=>{}}/>:undefined} inactive={!!browserOpener||!!templateOpener} opener={identityButton} bot={bot} projectName={botWorkspaceName(projectName,w)} open={infoOpen} tab={infoTab} pendingMemories={pendingMemory.length} onTab={openInfo} onClose={()=>{setInfoOpen(false);setSelectedTask("")}} w={w} detailsActions={
      <ChatDetailsActions accountKey={accountKey} readerID={readerID} source={source} bot={bot} enabled={enabled} active={infoOpen&&infoTab==="details"&&!browserOpener&&!templateOpener} observation={servers} handoffCanPrepare={handoff.canPrepare} handoffDisabled={busy||unknown||handoff.busy} prepareHandoff={()=>void prepareHandoff()} onNewSession={onNewSession} closeInfo={()=>setInfoOpen(false)} browserAvailable={browserAvailable} canReadActions={canReadActions} onOpenBrowser={event=>setBrowserOpener(event.currentTarget)} checkingUpdates={checkingUpdates} onRefresh={()=>void checkForUpdates()} language={language} w={w}/>
    } editor={<BotSettings key={settingsRevision} embedded nameInput={profileName} workspace={{project:botWorkspaceName(projectName,w),machine:permissionMachine}} data={<>
          <button type="button" className="pa-settings-link" disabled={!canReadActions} onClick={event=>setTemplateOpener(event.currentTarget)}>{w.templateCreate}</button>
          <button type="button" className="pa-settings-link" disabled={!canReadActions||exporting} aria-busy={exporting||undefined} onClick={()=>void exportBot()}>{w.export}</button>
          {exportError&&<p role="alert">{w.unavailable} ({exportError})</p>}
        </>} teamAvailable={source.canGroups?.()===true} bot={bot} enabled={enabled} manage={source.canManage?.()&&source.setHidden&&source.deleteBot?<BotManage bare w={w} enabled={enabled} hideDisabled={bot.lead} onHide={async()=>{const r=await mutate((_,s)=>source.setHidden!({command:command(key,"visibility"),hidden:true},s));if(valid()){onBotChanged(r.bot);setSettings(false);onBack()}}} onDelete={async()=>{await mutate((_,s)=>source.deleteBot!({command:command(key,"delete")},s));setSettings(false);onDeleted?.()}}/>:undefined} rules={(bot.agent==="claude"||source.canSourceRules?.()===true)&&source.canRules?.()&&source.rules&&source.removeRule?<RuleList bare w={w} enabled={enabled} load={loadRules} remove={async rule=>{await mutate((_,s)=>source.removeRule!({command:command(key,"rule_remove"),rule},s))}}/>:undefined} reason={settingsReadOnlyReason(enabled,source,recoveryRequired,data?.source,w as unknown as Record<string,string>)} w={w} onClose={()=>{setSettingsRevision(n=>n+1);setSettings(false)}} onSave={saveSettings} onCheck={checkSettings}/>} children={{
      details:<><BackgroundList slots={bot.background_threads??3} section="live" tasks={tasks} open={openTask} w={w}/><Routines key={JSON.stringify([accountKey,readerID,source.authorizationRevision,key.machine_id,key.bot_id])} source={source} mentions={mentions} bot={bot} enabled={enabled} w={w} storageKey={JSON.stringify([accountKey,readerID,key.machine_id,key.bot_id])} refreshKey={routineRefreshKey} onOpenRunThread={openTask}/>
        <BackgroundList slots={bot.background_threads??3} section="recent" tasks={tasks} open={openTask} w={w}/>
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


function ChatMetadataRow({bot,source,enabled,live,head,turns,compacting,onCompact,onNewSession,saveModel,language,w}:{
  bot:W.ProjectAssistantBot;source:SourceClient;enabled:boolean;live:boolean;head:W.ProjectAssistantReadViewHead|null;
  turns:W.ProjectAssistantReadTurnSummary[];compacting:boolean;onCompact:()=>void;onNewSession?:()=>void;
  saveModel:Parameters<typeof ChatModel>[0]["save"];language:string;w:Words
}) {
  const working=!!head?.conversation.active_turn_id||!!head?.queued_turn_count||!!head?.unknown_turn_count||turns.some(turn=>turn.state==="queued"||turn.state==="accepted")
  return <div className="pa-chat-metadata">
    <ContextMenu usage={live?head?.context_usage:undefined} w={w} language={language} compacting={compacting}
      compactBlock={compactBlockFor(enabled,bot.agent,working,!!head?.current_fence.binding_id)}
      onCompact={onCompact} onNewSession={canResetSession(source,enabled)?onNewSession:undefined}/>
    <ChatModel bot={bot} source={source} enabled={enabled} activeTurn={!!head?.conversation.active_turn_id}
      reported={live?head?.active_model?.name:undefined} save={saveModel} w={w}/>
  </div>
}

function ChatDetailsActions({accountKey,readerID,source,bot,enabled,active,observation,handoffCanPrepare,handoffDisabled,prepareHandoff,onNewSession,closeInfo,browserAvailable,canReadActions,onOpenBrowser,checkingUpdates,onRefresh,language,w}:{
  accountKey:string;readerID?:string;source:SourceClient;bot:W.ProjectAssistantBot;enabled:boolean;active:boolean;
  observation:Parameters<typeof DevServers>[0]["observation"];handoffCanPrepare:boolean;handoffDisabled:boolean;
  prepareHandoff:()=>void;onNewSession?:()=>void;closeInfo:()=>void;browserAvailable:boolean;canReadActions:boolean;
  onOpenBrowser:(event:{currentTarget:HTMLButtonElement})=>void;checkingUpdates:boolean;onRefresh:()=>void;language:string;w:Words
}) {
  return <><DevServers key={JSON.stringify([accountKey,readerID,source.authorizationRevision,bot.key,bot.project])} source={source} bot={bot} enabled={enabled} active={active} observation={observation} w={w}/><div className="pa-info-actions">
    {handoffCanPrepare&&<button type="button" className="pa-pill" disabled={handoffDisabled} onClick={prepareHandoff}>{handoffWords(language).prepare}</button>}
    {canResetSession(source,enabled)&&onNewSession&&<button type="button" className="pa-pill" onClick={()=>{closeInfo();onNewSession()}}>{w.compactNewSession}</button>}
    {browserAvailable&&<button type="button" className="pa-pill" disabled={!canReadActions} onClick={onOpenBrowser}>{botBrowserWord("open")}</button>}
    <button type="button" className="pa-pill" disabled={checkingUpdates} aria-busy={checkingUpdates||undefined} onClick={onRefresh}>{w.refresh}</button>
  </div></>
}

function canResetSession(source:SourceClient,enabled:boolean):boolean {
  return enabled&&source.canRosterActions?.()===true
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
  return showDispatched
    ?<DispatchedWorkStrip links={[...snapshotWork,...timeline.flatMap(row=>row.work?[row.work]:[])]} work={work} ownProjectID={ownProjectID} background={capsule} onOpen={onOpenWork} w={w}/>
    :capsule
}

function ChatApprovalRow({item,renderDecision,source,botKey,botName,head,enabled,pendingPermissionCount,collapsedPermissions,activeMutations,readPermissionDetails,onAnswer,onSecretDone,context,machine,language,w}:{
  item:{summary:ChatPermissionSummary;offer:W.ProjectAssistantPermissionOffer|undefined;identity:string}
  renderDecision:(item:{summary:ChatPermissionSummary;offer:W.ProjectAssistantPermissionOffer|undefined;identity:string})=>ReactNode
  source:SourceClient;botKey:W.ProjectAssistantBotKey;botName:string;head:W.ProjectAssistantReadViewHead|null
  enabled:boolean;pendingPermissionCount:number;collapsedPermissions:{current:Set<string>};activeMutations:{current:Set<AbortController>}
  readPermissionDetails:(id:string,cursor:string)=>Promise<boolean>
  onAnswer:Parameters<typeof PermissionCard>[0]["onAnswer"]
  onSecretDone:()=>void;context:string;machine:string;language:string;w:Words
}){
  const {summary:row,offer,identity}=item
  if(row.tool_kind==="decision")return renderDecision(item)
  if(row.tool_kind==="secret_handoff"){
    return <SecretHandoffCard summary={row} offer={offer} enabled={enabled&&currentPermission(row,head)} supported={isSecretHandoffSupported(source)} onDetail={()=>readPermissionDetails(row.id,row.detail_cursor)} onSubmit={(o,action,value)=>submitBotSecretHandoff({source,botKey,activeMutations,offer:o,action,value,onDone:onSecretDone})} botName={botName} w={w}/>
  }
  return <PermissionCard startExpanded={row.state==="pending"&&row.tool_kind!=="team_create"&&row.tool_kind!=="team_update"&&!collapsedPermissions.current.has(identity)} onExpandedChange={open=>{if(open)collapsedPermissions.current.delete(identity);else collapsedPermissions.current.add(identity)}} summary={row} offer={offer} enabled={enabled&&pendingPermissionCount>0&&currentPermission(row,head)} onDetail={()=>readPermissionDetails(row.id,row.detail_cursor)} onAnswer={onAnswer} context={context} machine={machine} language={language} w={w}/>
}
