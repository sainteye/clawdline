import { useCallback, useEffect, useRef } from "react"
import {BACKOFF} from "../session/transcript-follow"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import type { BotReadObservation } from "./read-observation"
import { useChatCollections } from "./chat-collections"
import type { ChatReader } from "./chat-reader"
import { chatInitialPageRows } from "./chat-reader"
import { applyActivity, eventPageEffects } from "./chat-events"
import { authorized, errorCode, failure } from "./client"
import { chatReadFailureState } from "./chat-read-recovery"
import { canWrite, sameConversation, sameFence, type HeldOutcome, type ViewState } from "./view-state"
import { placeTurn } from "./chat-items"
import { admittedReceipt, ChatObservation } from "./chat-observation"
import {serialSnapshotRefresh} from "./snapshot-roster"
import {chatEventDelay,chatPushSignal} from "./chat-push"
import {ChatFollow} from "./chat-follow"
import { readView, mergeTimeline, eventTimeline } from "./read-views"
import { useBotCall } from "./BotCall"
import { isBotCallSend } from "./bot-call"
import type { Dispatch, RefObject, SetStateAction } from "react"
import type { ChatCollection } from "./chat-collections"

export function transientChatRead(error:unknown) {
  const code=errorCode(error)
  return code==="pa_offline"||code==="pa_cursor_expired"||code==="pa_stale_generation"
}

export function chatReadFlags(source:SourceClient,mode:W.ProjectAssistantReadViewMode,deferTraceCount:boolean):Partial<W.ProjectAssistantReadViewRequest> {
  if(!deferTraceCount||mode==="traces")return {}
  const timeline=(mode==="snapshot"||mode==="history")&&source.canExchangeExcerpts?.()===true
  return timeline?{defer_trace_count:true,exchange_excerpts:true}:{defer_trace_count:true}
}

export interface ChatReadInputs {
  activeMutations: RefObject<Set<AbortController>>
  alive: RefObject<boolean>
  archiveLegacyDraft: () => void
  awaiting: RefObject<W.ProjectAssistantSendRequest | null>
  callRef: RefObject<ReturnType<typeof useBotCall>["call"] | null>
  callViewFrontier: RefObject<number>
  collection: (mode: ChatCollection, cursor?: string) => Promise<true | undefined>
  collectionBusy: RefObject<Map<string, AbortController>>
  collections: ReturnType<typeof useChatCollections>
  current: () => readonly SourceClient[]
  currentData: RefObject<W.ProjectAssistantGetResponse | null>
  deferTraceCount: boolean
  draftKey: string
  entryChecked: RefObject<boolean>
  entryDraft: { text: string; quote: string; }
  entryUnknown: RefObject<boolean>
  epoch: RefObject<string>
  error: string
  eventControl: RefObject<AbortController | null>
  fail: (e: unknown) => void
  follow: ChatFollow
  headRef: RefObject<W.ProjectAssistantReadViewHead | null>
  heldAtMount: HeldOutcome | undefined
  historyCursors: RefObject<Set<string>>
  identity: string
  lastSeq: RefObject<number>
  lent: RefObject<ChatReader | null>
  observation: ChatObservation
  opening: RefObject<{ at: number; trace?: string | undefined; }>
  prepareReadDisplay: (trace?: BotReadObservation | undefined) => void
  pushed: boolean
  pushedRef: RefObject<boolean>
  reads: RefObject<Set<AbortController>>
  recovery: RefObject<boolean>
  recoveryKey: string
  refresh: (manual?: boolean) => Promise<void>
  refreshQueue: RefObject<(manual?: boolean | undefined) => Promise<void>>
  refreshRun: RefObject<(manual: boolean) => Promise<void>>
  repaintJournal: () => void
  requestReceiptCheck: Dispatch<SetStateAction<number>>
  retryDelay: RefObject<number>
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  setActivity: Dispatch<SetStateAction<Record<string, string>>>
  setBusy: Dispatch<SetStateAction<boolean>>
  setData: Dispatch<SetStateAction<W.ProjectAssistantGetResponse | null>>
  setError: Dispatch<SetStateAction<string>>
  setHead: Dispatch<SetStateAction<W.ProjectAssistantReadViewHead | null>>
  setMore: Dispatch<SetStateAction<string>>
  setQuote: Dispatch<SetStateAction<string>>
  setReceipt: Dispatch<SetStateAction<W.ProjectAssistantReceipt | null>>
  setReconnecting: Dispatch<SetStateAction<boolean>>
  setRecoveryRequired: Dispatch<SetStateAction<boolean>>
  setSending: Dispatch<SetStateAction<string | null>>
  setSnapshotActiveWork: Dispatch<SetStateAction<W.ProjectAssistantWorkLink[]>>
  setText: Dispatch<SetStateAction<string>>
  setTimeline: Dispatch<SetStateAction<W.ProjectAssistantReadViewItem[]>>
  setTurns: Dispatch<SetStateAction<W.ProjectAssistantReadTurnSummary[]>>
  setUnknown: Dispatch<SetStateAction<boolean>>
  source: SourceClient
  summary: W.ProjectAssistantBotSummary
  teamCards: boolean
  timelineRef: RefObject<W.ProjectAssistantReadViewItem[]>
  timer: RefObject<ReturnType<typeof setTimeout> | null>
  uncertain: () => boolean
  valid: () => boolean
  view: ViewState
}

export type ReadEnv = ChatReadInputs & {
  lock: ()=>void
  scheduleRead: (delay:number,full?:boolean)=>void
  readFailed: (error:unknown)=>void
  request: (mode:W.ProjectAssistantReadViewMode,cursor?:string,page_size?:number)=>W.ProjectAssistantReadViewRequest
  read: (q:W.ProjectAssistantReadViewRequest,signal:AbortSignal,trace?:BotReadObservation,wait?:boolean)=>Promise<W.ProjectAssistantReadViewResponse>
  adoptHead: (page:W.ProjectAssistantReadViewResponse)=>void
  recoverSnapshot: (signal:AbortSignal)=>Promise<W.ProjectAssistantReadViewResponse|undefined>
}

async function recoverChatSnapshot(env:ReadEnv,signal:AbortSignal):Promise<W.ProjectAssistantReadViewResponse|undefined> {
  const {activeMutations,archiveLegacyDraft,callViewFrontier,collectionBusy,collections,currentData,draftKey,entryChecked,entryDraft,entryUnknown,epoch,headRef,heldAtMount,historyCursors,lastSeq,observation,opening,prepareReadDisplay,reads,recovery,scope,setData,setError,setHead,setMore,setRecoveryRequired,setSnapshotActiveWork,setTimeline,setTurns,source,timelineRef,valid,view,request,read}=env
  const trace=!currentData.current ? source.beginReadObservation?.("snapshot",opening.current.at,opening.current.trace) : undefined
  if(trace)opening.current.trace??=trace.id
  let page: W.ProjectAssistantReadViewResponse
  try {
    page=await read(request("snapshot","",chatInitialPageRows),signal,trace)
  } catch(error) {
    trace?.finish(signal.aborted?"abandoned":"refused",errorCode(error))
    throw error
  }
  if(!valid()||signal.aborted){trace?.finish("abandoned");return}
  if(!entryChecked.current){
    entryChecked.current=true
    const hasJournal=view.heldOutcomes.aside(draftKey).some(held=>sameConversation(held.intent.fence,scope))
    entryUnknown.current=!!entryDraft.text&&page.head.unknown_turn_count>0&&!heldAtMount&&!hasJournal&&view.heldOutcomes.problem(draftKey)!=="unreadable"&&!view.unverifiedDrafts.continuing(draftKey,scope)
    if(entryUnknown.current)view.unverifiedDrafts.capture(draftKey,scope,entryDraft.text,entryDraft.quote)
    if(!heldAtMount&&canWrite(page.source)&&view.heldOutcomes.problem(draftKey)!=="unreadable"&&
      view.unverifiedDrafts.active(draftKey,scope))archiveLegacyDraft()
  }
  const snapshot=page.snapshot!,fresh:W.ProjectAssistantGetResponse={contract_version:page.contract_version,bot:snapshot.bot,conversation:page.head.conversation,source:page.source}
  activeMutations.current.forEach(control=>control.abort())
  for(const control of reads.current)control.abort()
  reads.current.clear();collectionBusy.current.clear()
  collections.restartCursors();historyCursors.current=new Set()
  collections.clear()
  setTurns([...snapshot.pending_turns,...snapshot.last_turn?[snapshot.last_turn]:[]])
  setSnapshotActiveWork(snapshot.active_work_links??[])
  const queued=snapshot.queued_messages.map(message=>({id:message.id,kind:"message" as const,anchor_message_seq:message.seq,observed_event_seq:page.head.event_frontier,message}))
  const rows=mergeTimeline([page.items,queued]);observation.apply(page)
  prepareReadDisplay(trace);timelineRef.current=rows;setTimeline(rows)
  epoch.current=page.source_epoch;lastSeq.current=page.head.event_frontier;callViewFrontier.current=page.head.event_frontier
  headRef.current=page.head;setHead(page.head);currentData.current=fresh;setData(fresh)
  setMore(page.next_cursor);setError("")
  // No receipts in a bounded snapshot means an unknown local intent remains unknown.
  view.recoveryRequired.delete(draftKey);recovery.current=false;setRecoveryRequired(false)
  return page
}

async function runChatRefresh(env:ReadEnv,manual:boolean) {
  const {activeMutations,callRef,callViewFrontier,collections,currentData,deferTraceCount,epoch,error,eventControl,follow,headRef,lastSeq,observation,pushedRef,recovery,refresh,retryDelay,setActivity,setError,setReconnecting,setTimeline,setTurns,source,timelineRef,timer,valid,lock,scheduleRead,readFailed,request,read,adoptHead,recoverSnapshot}=env
  if(!valid())return
  if(source.current?.()===false&&callRef.current?.active)callRef.current.end("disconnected")
  if(document.visibilityState==="hidden"&&!manual&&!observation.active||recovery.current&&!manual)return
  if(timer.current){clearTimeout(timer.current);timer.current=null}
  // Consume a final catch-up demand once. An older snapshot must not turn
  // it into an immediate loop; the existing cadence still owns later reads.
  if(manual)observation.finalSnapshot=false
  const control=new AbortController(),rebuilding=recovery.current||!currentData.current
  let snapshotValidated=false,nextReadDelay=chatEventDelay(pushedRef.current,observation.active)
  eventControl.current=control
  const waiting=follow.take(control,rebuilding||manual||!!error)
  const refreshCollections=collections.refreshCollections
  const readSnapshot=async()=>{
    await recoverSnapshot(control.signal)
    if(!valid()||control.signal.aborted)return
    snapshotValidated=true
    refreshCollections(["permissions","traces"])
  }
  const readRecovered=()=>{
    if(!valid()||control.signal.aborted)return
    retryDelay.current=BACKOFF.firstMs
    setReconnecting(false)
    if(recovery.current||!currentData.current||!canWrite(currentData.current.source))return
    if(observation.finalSnapshot&&(document.visibilityState!=="hidden"||observation.active))void refresh(true)
    else scheduleRead(nextReadDelay)
  }
  try {
    if(recovery.current||!currentData.current||manual||!!error)await readSnapshot()
    else {
      const before=headRef.current!,capturedEpoch=epoch.current
      const page=await read(request("events","",256),control.signal,undefined,waiting)
      if(!valid()||control.signal.aborted||capturedEpoch!==epoch.current||recovery.current)return
      if(!sameFence(before.current_fence,page.head.current_fence)) {
        lock()
        await readSnapshot()
      }else{
        adoptHead(page);observation.apply(page)
        const rows=eventTimeline(timelineRef.current,page.items);timelineRef.current=rows;setTimeline(rows)
        const effects=eventPageEffects(page,before,deferTraceCount)
        if(effects.turns.length)setTurns(old=>effects.turns.reduce((turns,next)=>placeTurn(turns,next),old))
        if(effects.activity.length)setActivity(old=>applyActivity(old,effects.activity))
        effects.browserTraces.forEach(collections.observeBrowserTrace)
        effects.permissions.forEach(collections.settlePermission)
        if(effects.abortWrites)activeMutations.current.forEach(control=>control.abort())
        // Another bounded page is already available. The idle cadence
        // resumes once observation reaches the end of the backlog.
        if(page.has_more)nextReadDelay=0
        lastSeq.current=page.next_seq;callViewFrontier.current=page.has_more?page.next_seq:page.head.event_frontier;setError("")
        refreshCollections(effects.collections)
      }
    }
    if(eventControl.current===control)eventControl.current=null
    readRecovered()
  }catch(error){
    if(control.signal.aborted||!valid())return
    if(follow.failed(control)){scheduleRead(0);return}
    const code=errorCode(error)
    if((code==="pa_cursor_expired"||code==="pa_stale_generation"||code==="pa_invalid")&&(!rebuilding||snapshotValidated)){
      lock()
      try{await readSnapshot();if(eventControl.current===control)eventControl.current=null;readRecovered()}
      catch(snapshotError){if(!control.signal.aborted)readFailed(snapshotError)}
    }else readFailed(error)
  }finally{if(eventControl.current===control)eventControl.current=null;follow.release(control)}
}

function chatLifetime(env:ReadEnv):()=>void {
  const {activeMutations,alive,draftKey,eventControl,observation,reads,recoveryKey,refresh,refreshQueue,refreshRun,repaintJournal,requestReceiptCheck,setQuote,setText,setUnknown,timer,view}=env
  alive.current=true;const control=new AbortController()
  refreshQueue.current=serialSnapshotRefresh(manual=>refreshRun.current(manual),control.signal)
  const pending=view.heldOutcomes.get(draftKey)
  if(pending?.receipt)observation.accept(pending.receipt)
  if(pending?.intent.command.operation==="send"&&!admittedReceipt(pending.receipt)&&!isBotCallSend(pending.intent.command.idempotency_key)
    &&!view.heldOutcomes.transporting(draftKey,pending.intent.command.idempotency_key)){
    const intent=pending.intent as W.ProjectAssistantSendRequest
    view.heldOutcomes.setAside(draftKey)
    if(!view.draft(recoveryKey)&&view.draft(draftKey)===intent.text){
      view.stage(draftKey,"");view.flush(draftKey);setText("")
      if(view.quotes.get(draftKey)===intent.quote_message_id){view.quotes.delete(draftKey);setQuote("")}
    }
    setUnknown(false);repaintJournal()
  }
  // Initial entry uses only the new consistent bounded snapshot.
  // Keep the recovery latch until the bounded snapshot validates.
  void refresh(true)
  // pagehide may run while visibilityState is still visible. Leaving must
  // pause IO rather than start a refresh that the unloading page cannot read.
  const pause=()=>{observation.stop();eventControl.current?.abort();if(timer.current){clearTimeout(timer.current);timer.current=null}for(const read of reads.current)read.abort();view.flush(draftKey)}
  const visibility=()=>{if(document.visibilityState==="hidden"){if(!observation.active)pause()}else {requestReceiptCheck(n=>n+1);void refresh(true)}}
  const show=(event:PageTransitionEvent)=>{if(event.persisted)visibility()}
  document.addEventListener("visibilitychange",visibility);window.addEventListener("pagehide",pause);window.addEventListener("pageshow",show);window.addEventListener("online",visibility)
  return()=>{alive.current=false;observation.stop();control.abort();eventControl.current?.abort();activeMutations.current.forEach(control=>control.abort());for(const read of reads.current)read.abort();if(timer.current)clearTimeout(timer.current);view.flush(draftKey);document.removeEventListener("visibilitychange",visibility);window.removeEventListener("pagehide",pause);window.removeEventListener("pageshow",show);window.removeEventListener("online",visibility)}
}

function settleLeftSends(env:ReadEnv&{refreshRef:RefObject<(manual?:boolean)=>Promise<void>>}):()=>void {
  const {alive,awaiting,draftKey,observation,repaintJournal,setBusy,setQuote,setReceipt,setSending,setText,setUnknown,uncertain,valid,view}=env
  const {refreshRef}=env
  const landed=(id:string,answer:W.ProjectAssistantReceipt|null)=>{
    const was=awaiting.current
    if(!alive.current||!was||was.command.idempotency_key!==id)return
    awaiting.current=null
    const held=view.heldOutcomes.get(draftKey)
    setText(view.draft(draftKey));setQuote(view.quotes.get(draftKey)??"")
    setReceipt(held?.receipt??answer);setUnknown(uncertain())
    setBusy(false);setSending(admittedReceipt(answer)?was.text:null);if(answer)observation.accept(answer);repaintJournal()
    if(valid())void refreshRef.current(true)
  }
  const stop=view.heldOutcomes.subscribe(draftKey,n=>{if(alive.current)repaintJournal();landed(n.idempotency_key,n.receipt)})
  // It may have landed between this Chat's first render and this subscription.
  const was=awaiting.current
  const settled=view.heldOutcomes.find(draftKey,was?.command.idempotency_key??"")
  if(was&&!view.heldOutcomes.transporting(draftKey,was.command.idempotency_key))landed(was.command.idempotency_key,settled?.receipt??null)
  return stop
}

export function useChatRead(c:ChatReadInputs) {
  const {activeMutations,archiveLegacyDraft,collection,collectionBusy,collections,current,currentData,deferTraceCount,draftKey,entryDraft,epoch,fail,follow,headRef,heldAtMount,identity,lastSeq,lent,observation,prepareReadDisplay,pushed,reads,recovery,refresh,refreshQueue,refreshRun,retryDelay,scope,setData,setError,setHead,setReconnecting,setRecoveryRequired,setTurns,source,summary,teamCards,timer,valid,view}=c
  const lock=useCallback(()=>{
    view.recoveryRequired.add(draftKey);recovery.current=true;setRecoveryRequired(true)
    activeMutations.current.forEach(control=>control.abort());setTurns([]);collections.clear()
    for(const control of reads.current)control.abort()
    if(timer.current){clearTimeout(timer.current);timer.current=null}
  },[view,draftKey,collections.clear])
  const scheduleRead=useCallback((delay:number,full=false)=>{
    if(timer.current!==null||!valid()||document.visibilityState==="hidden"&&!observation.active)return
    timer.current=follow.schedule(delay,full,()=>{timer.current=null;void refreshQueue.current(full)})
  },[valid,observation,follow])
  const readFailed=useCallback((error:unknown)=>{
    if(!valid())return
    const next=chatReadFailureState(error)
    if(next.lock)lock()
    setReconnecting(next.reconnecting)
    if(next.surfaceError)fail(error)
    else setError("")
    if(!next.retry)return
    const delay=retryDelay.current
    retryDelay.current=Math.min(delay*2,BACKOFF.maxMs)
    scheduleRead(delay,true)
  },[valid,lock,fail,scheduleRead])
  const request=useCallback((mode:W.ProjectAssistantReadViewMode,cursor="",page_size=100):W.ProjectAssistantReadViewRequest=>({
    key:scope.key,conversation_id:scope.conversation_id,mode,source_epoch:mode==="snapshot"?"":epoch.current,cursor,after_seq:mode==="events"?lastSeq.current:0,page_size,
    ...(teamCards?{team_cards:true}:{}),...chatReadFlags(source,mode,deferTraceCount)
  }),[scope,teamCards,deferTraceCount,source])
  const read=useCallback(async(q:W.ProjectAssistantReadViewRequest,signal:AbortSignal,trace?:BotReadObservation,wait=false)=>{
    const answer=await authorized(source,current,s=>typeof source.view==="function"?source.view(q,s,trace,wait):Promise.reject(failure("pa_unsupported")),signal)
    const page=readView(answer,q,scope)
    trace?.mark("validated")
    return page
  },[source,current,scope])
  const adoptHead=useCallback((page:W.ProjectAssistantReadViewResponse)=>{
    const before=headRef.current
    if(before&&(page.head.event_frontier<before.event_frontier||page.head.bot_version<before.bot_version))return
    const sameTurn=before&&sameFence(page.head.current_fence,before.current_fence)&&page.head.conversation.active_turn_id===before.conversation.active_turn_id
    const nextHead=page.mode==="snapshot"||page.mode==="events"?page.head:{...page.head,background_tasks:before?.background_tasks,
      context_usage:sameTurn?before.context_usage:undefined,active_model:sameTurn?before.active_model:undefined}
    headRef.current=nextHead;setHead(nextHead)
    const d=currentData.current
    if(d){const next={...d,bot:page.snapshot?.bot??d.bot,conversation:page.head.conversation,source:page.source};currentData.current=next;setData(next)}
  },[])
  // env is built at each call, so every step reads this render's values.
  const env=():ReadEnv=>({...c,lock,scheduleRead,readFailed,request,read,adoptHead,recoverSnapshot})
  const recoverSnapshot=useCallback((signal:AbortSignal)=>recoverChatSnapshot(env(),signal),[read,request,valid,view,draftKey,scope,entryDraft,heldAtMount,archiveLegacyDraft,source,prepareReadDisplay])
  lent.current={headRef,epoch,lastSeq,recovery,reads,collectionBusy,valid,read,request,adoptHead,readFailed}
  refreshRun.current=manual=>runChatRefresh(env(),manual)
  // effect-exception(stream): The chat's lifetime: serial refresh queue, held-outcome recovery, and visibility and pagehide listeners; Chat.tsx is kept minimal until its split.
  useEffect(()=>chatLifetime(env()),[identity,source,current,refresh,valid,fail,draftKey,view,recoverSnapshot,collection,lock])
  // A changed roster row for this Bot runs the existing single-flight cursor read.
  const pushSignal=chatPushSignal(summary)
  const lastPushSignal=useRef(pushSignal),lastPushed=useRef(pushed)
  useEffect(()=>{
    // Losing the stream replaces the slow fallback timer with a catch-up read,
    // after which the ordinary cadence resumes.
    const lost=lastPushed.current&&!pushed
    lastPushed.current=pushed
    if(lastPushSignal.current===pushSignal&&!lost)return
    lastPushSignal.current=pushSignal
    if(!pushed&&!lost||!currentData.current||recovery.current||document.visibilityState==="hidden")return
    if(timer.current){clearTimeout(timer.current);timer.current=null}
    void refresh(false)
  },[pushSignal,pushed,refresh])
  // A send made by a Chat that was left settles in the host journal.
  const refreshRef=useRef(refresh);refreshRef.current=refresh
  useEffect(()=>settleLeftSends({...env(),refreshRef}),[view,draftKey,valid])
  return {read,readFailed,request}
}
