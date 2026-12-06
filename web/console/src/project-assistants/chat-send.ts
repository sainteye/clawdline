import "../session/jump.css"
import type * as W from "@clawdline/contract"
import { useStore } from "../reads/hooks"
import type { SourceClient } from "./client"
import { type ChatMutate } from "./chat-outcome"
import type { ChatReader } from "./chat-reader"
import { chatPreflightPageRows } from "./chat-reader"
export { withPermissionRecovery } from "./chat-permission-answer"
import { authorized, command, errorCode, errorField, failure, provablyNotSent, sendBlockedByInterruptedTurn, uncertainAfterSend } from "./client"
import { sameConversation, sameFence, type HeldOutcome, type ViewState } from "./view-state"
import { admittedReceipt, sendAcknowledgement, ChatObservation } from "./chat-observation"
import "./chat-presentation.css"
import { useLeadSetup } from "./LeadSetup"
import type { ArtifactSendResult } from "./ArtifactWorkspace"
import { useHandoffCard } from "./useHandoffCard"
import { uploadInputs, type DraftInput } from "./inputs"
import { clearSendAttachments, loadSendAttachments, saveSendAttachments } from "./send-attachments"
import type { MarkupPicture } from "../session/ImageMarkup.js"
import { useBotCall } from "./BotCall"
import { botCallSendID, handoffInputRefused, isBotCallSend, type CallInput } from "./bot-call"
import type { Words } from "./words"
import { retryAllowed, retryOnce, type RetryFailure, type RetryOutcome } from "./UnsentRetry"
import type { ChatAttachments } from "./chat-attachments"
import type { ChatSendStore, ChatSessionStore } from "./chat-session-store"

import { useEffect, type Dispatch, type RefObject, type SetStateAction } from "react"

export const TURN_REVIEW_PREFIX = "review-interrupted-"
export const sendReplay = new WeakMap<HeldOutcome,{source:SourceClient;origin:ChatObservation}>()
export const sendFailure = new WeakMap<HeldOutcome,RetryFailure>()

export function hasPendingCleanup(rows: readonly HeldOutcome[]): boolean {
  return rows.some(row => {
    const f = sendFailure.get(row)
    return !admittedReceipt(row.receipt) && f?.code === "pa_capacity_full" && f.field === "owned_cleanup"
  })
}

export function clearPendingCleanup(
  rows: readonly HeldOutcome[],
  sendState: ChatSendStore,
  session: ChatSessionStore,
) {
  session.clearErrorAndField()
  let cleared = false
  for (const row of rows) {
    const f = sendFailure.get(row)
    if (f?.code === "pa_capacity_full" && f.field === "owned_cleanup") {
      sendFailure.delete(row)
      cleared = true
    }
  }
  if (cleared) sendState.repaintJournal()
}

export async function transmitChatSend(
  source:SourceClient, current:()=>readonly SourceClient[], intent:W.ProjectAssistantSendRequest,
  prepare:(signal:AbortSignal)=>Promise<void>, rebind?: (signal:AbortSignal)=>Promise<boolean>,
):Promise<{attempted:boolean;receipt:W.ProjectAssistantReceipt|null;error:unknown}> {
  const signal=new AbortController().signal
  let attempted=false, receipt:W.ProjectAssistantReceipt|null=null
  const post=()=>authorized(source,current,async s=>{
    attempted=true
    const answer=await source.send(intent,s)
    if(!sendAcknowledgement(answer,intent))throw failure("pa_outcome_unknown")
    receipt=answer.receipt
  },signal)
  try{
    await prepare(signal)
    try{await post()}
    catch(error){
      const refusal=(error as Partial<W.ProjectAssistantErrorResponse>|null)?.error
      if(receipt||refusal?.code!=="pa_stale_generation"||refusal.field!=="fence"||!await rebind?.(signal).catch(()=>false))throw error
      await post()
    }
    return {attempted,receipt,error:undefined}
  }catch(error){return {attempted,receipt,error}}
}
export function retryOnReentry(row:HeldOutcome,source:SourceClient,observation:ChatObservation,recovering:string) {
  const replay=sendReplay.get(row)
  return replay?.source===source&&replay.origin!==observation&&row.intent.command.idempotency_key!==recovering
}

export function settledRetry(held:HeldOutcome,outcome:RetryOutcome):HeldOutcome {
  if(outcome.kind==="admitted")return {...held,receipt:outcome.receipt}
  const rejected=outcome.kind==="rejected"
  const refusal=rejected?{code:"pa_declined",at:Date.now()}:outcome.failure
  const row={...held,...(rejected||outcome.editable&&!retryAllowed(refusal)?{needsEdit:true}:{}),...(rejected?{superseded:true}:{})}
  sendFailure.set(row,refusal)
  return row
}

export interface SendContext {
  assetKey: (id: string, attempt?: string | undefined) => string
  attachments: ChatAttachments
  attachmentsFor: (held: HeldOutcome) => string
  call: ReturnType<typeof useBotCall>["call"]
  canTryText: boolean
  changeText: (value: string) => void
  current: () => readonly SourceClient[]
  draftKey: string
  editingHandoff: boolean
  enabled: boolean
  fail: (e: unknown) => void
  fence: (d: W.ProjectAssistantGetResponse) => W.ProjectAssistantFence
  flush: () => void
  followingRef: RefObject<boolean>
  handoff: ReturnType<typeof useHandoffCard>
  key: W.ProjectAssistantBotKey
  leadSetup: ReturnType<typeof useLeadSetup>
  legacyBlocked: () => boolean
  messages: W.ProjectAssistantMessage[]
  mutate: ChatMutate
  observation: ChatObservation
  pausedKey: string
  pendingRows: HeldOutcome[]
  read: ChatReader["read"]
  reads: RefObject<Set<AbortController>>
  recoveryKey: string
  refresh: (manual?: boolean) => Promise<void>
  request: ChatReader["request"]
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  scroll: RefObject<HTMLDivElement | null>
  sendAuthorityLost: boolean
  sendState: ChatSendStore
  session: ChatSessionStore
  setFollowing: Dispatch<SetStateAction<boolean>>
  source: SourceClient
  thread: W.ProjectAssistantBackgroundTaskSummary | undefined
  uncertain: () => boolean
  valid: () => boolean
  view: ViewState
  w: Words
}

export function clearHeldAttachmentStorage(
  attachmentsFor: (held: HeldOutcome) => string,
  sendState: ChatSendStore,
  valid: () => boolean,
  held: HeldOutcome,
) {
  const saved=attachmentsFor(held)
  if(valid())sendState.deletePendingAttachment(saved)
  void clearSendAttachments(saved)
}

export function restoreSendDraft(ctx:SendContext,held:HeldOutcome) {
  const {attachments,attachmentsFor,changeText,draftKey,flush,scope,scroll,sendState,valid,view}=ctx
  const {rememberFiles,setFileError,setFiles,setFilesLost,setImages,setRecovery,setRecoveryNotice}=attachments
  const {busy,paused,pendingAttachments,recoveringID}=sendState.get()
  const intent=held.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
  const assets=pendingAttachments[attachmentsFor(held)]
  if(busy||recoveringID||paused||!valid()||!sameConversation(intent.fence,scope))return
  sendReplay.delete(held)
  pauseComposerDraft(ctx)
  changeText(intent.text);sendState.setQuote(intent.quote_message_id)
  if(intent.quote_message_id)view.quotes.set(draftKey,intent.quote_message_id);else view.quotes.delete(draftKey)
  setImages(assets?.images??intent.images?.map(url=>({id:crypto.randomUUID(),url}))??[]);setFiles(assets?.files??[])
  setFilesLost(false);rememberFiles(false);setFileError("");setRecoveryNotice("")
  setRecovery(id);flush()
  scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()
}

export function pauseComposerDraft(ctx:SendContext) {
  const {assetKey,attachments,draftKey,pausedKey,recoveryKey,sendState,view}=ctx
  const {composerState,pausedAssets,skipMissing}=attachments
  const {quote,images,files}=composerState.current
  const text=view.draft(draftKey),recoveringID=view.draft(recoveryKey)
  const present=!!(text||quote||images.length||files.length)
  view.stage(pausedKey,present?JSON.stringify({text,quote,recoveringID,skipMissing,pictureCount:images.length,fileCount:files.length}):"")
  view.flush(pausedKey);sendState.setPaused(present)
  pausedAssets.current={images,files}
  if(images.length||files.length)void saveSendAttachments(assetKey(pausedKey),{images,files}).catch(()=>sendState.setDraftDurable(false))
  else void clearSendAttachments(assetKey(pausedKey))
}

export async function resumeComposerDraft(ctx:SendContext) {
  const {assetKey,attachments,changeText,draftKey,flush,pausedKey,sendState,valid,view}=ctx
  const {pausedAssets,rememberFiles,setFiles,setFilesLost,setImages,setRecovery,setSkipMissing}=attachments
  const serialized=view.draft(pausedKey)
  if(!serialized)return
  let previous:{text:string;quote:string;recoveringID?:string;skipMissing?:boolean;pictureCount?:number;fileCount?:number}
  try{previous=JSON.parse(serialized)}catch{return}
  const assets=pausedAssets.current??await loadSendAttachments(assetKey(pausedKey)).catch(()=>null)
  if(!valid()||view.draft(pausedKey)!==serialized)return
  pauseComposerDraft(ctx)
  changeText(previous.text);sendState.setQuote(previous.quote)
  if(previous.quote)view.quotes.set(draftKey,previous.quote);else view.quotes.delete(draftKey)
  setImages(assets?.images??[]);setFiles(assets?.files??[]);setFilesLost((previous.pictureCount??0)>(assets?.images.length??0)||(previous.fileCount??0)>(assets?.files.length??0));rememberFiles(!!assets?.files.length)
  const previousID=previous.recoveringID
  setRecovery(previousID&&view.heldOutcomes.find(draftKey,previousID)?previousID:"")
  setSkipMissing(!!previous.skipMissing);flush()
}

export async function retryHeldSend(ctx:SendContext,held:HeldOutcome) {
  const {attachmentsFor,current,draftKey,enabled,observation,refresh,sendState,source,valid,view}=ctx
  const {busy,pendingAttachments}=sendState.get()
  const intent=held.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
  if(!enabled||busy||sendState.retryInFlightRef.current||!valid()||view.heldOutcomes.transporting(draftKey,id)||view.heldOutcomes.find(draftKey,id)!==held)return
  const pictures=intent.images??pendingAttachments[attachmentsFor(held)]?.images.map(picture=>picture.url)??[]
  if(pictures.length!==(held.pictures??0))return
  sendState.retryInFlightRef.current=true;sendState.setRetrying(id);view.heldOutcomes.beginTransport(draftKey,id);sendReplay.delete(held)
  const q={...intent,...(pictures.length?{images:pictures}:{})}
  const outcome=await retryOnce(()=>authorized(source,current,s=>source.send(q,s),new AbortController().signal),
    answer=>!sendAcknowledgement(answer,q)?null:admittedReceipt(answer.receipt)?answer.receipt:answer.receipt.state==="failed"?"rejected":null)
  const accepted=outcome.kind==="admitted"?outcome.receipt:null
  const replacement=settledRetry(held,outcome)
  view.heldOutcomes.settle(draftKey,id,replacement)
  sendState.retryInFlightRef.current=false;view.heldOutcomes.endTransport(draftKey,id,accepted)
  if(valid()){
    if(accepted)observation.accept(accepted)
    sendState.setRetrying("");void refresh(true)
  }
}

export function discardHeldSend(ctx:SendContext,held:HeldOutcome) {
  const {draftKey,observation,sendState,view}=ctx
  const {retrying}=sendState.get()
  const id=held.intent.command.idempotency_key
  if(retrying===id||view.heldOutcomes.transporting(draftKey,id)||view.heldOutcomes.find(draftKey,id)!==held)return
  const active=view.heldOutcomes.get(draftKey)===held
  if(!view.heldOutcomes.discard(draftKey,id)){sendState.setDiscardFailed(id);sendState.repaintJournal();return}
  if(active){sendState.setSending(null);sendState.setUnknown(false)}
  if(admittedReceipt(held.receipt))observation.stop(held.receipt!.resource_id)
  sendState.setDiscardFailed("");clearHeldAttachmentStorage(ctx.attachmentsFor,sendState,ctx.valid,held)
  sendState.repaintJournal()
}

export async function submitCallSend(ctx:SendContext,input:CallInput) {
  const {draftKey,editingHandoff,handoff,key,legacyBlocked,mutate,observation,refresh,sendState,source,uncertain,valid,view}=ctx
  if(!handoff.ready||editingHandoff||handoff.mutating()||handoff.error||handoff.card?.state==="draft")return {state:"sendFailed" as const}
  const intent:W.ProjectAssistantSendRequest={
    command:command(key,"send",input.greeting?`lead-call-${input.callID}`:botCallSendID(input.callID)),
    fence:input.fence,text:input.text,quote_message_id:"",...(input.greeting?{call_started:true}:{}),
  }
  const id=intent.command.idempotency_key
  let attempted=false
  const received:{answer:W.ProjectAssistantReceipt|null}={answer:null}
  try{
    await mutate(async(d,s,page)=>{
      const idleRequired=input.greeting||!input.allowQueue
      const waiting=d.conversation.active_turn_id||page.snapshot!.queued_messages.length||page.head.queued_turn_count
      if(input.signal.aborted||!sameFence(input.fence,page.head.current_fence)||idleRequired&&waiting
        ||page.head.unknown_turn_count||view.heldOutcomes.has(draftKey)||legacyBlocked())throw failure("pa_read_only")
      view.heldOutcomes.set(draftKey,{intent,receipt:null});view.heldOutcomes.beginTransport(draftKey,id)
      attempted=true
      // Once the source might have admitted the turn, hangup only ends the
      // audio lease. The original command still settles its own journal.
      const result=await source.send(intent,s)
      if(!sendAcknowledgement(result,intent))throw failure("pa_outcome_unknown")
      received.answer=result.receipt
    })
  }catch(e){
    if(attempted&&(handoffInputRefused(e)||input.greeting&&errorCode(e)==="pa_read_only")) {
      view.heldOutcomes.settle(draftKey,id,null);view.heldOutcomes.endTransport(draftKey,id,null)
      if(valid()){sendState.setReceipt(null);sendState.setUnknown(false);sendState.repaintJournal();void handoff.refresh()}
      return {state:input.greeting&&errorCode(e)==="pa_read_only"?"skipped" as const:"sendFailed" as const}
    }
    if(!attempted||provablyNotSent(e)) {
      if(attempted){view.heldOutcomes.settle(draftKey,id,null);view.heldOutcomes.endTransport(draftKey,id,null);sendState.repaintJournal()}
      return {state:input.greeting?"skipped" as const:"sendFailed" as const}
    }
  }
  const {answer}=received
  const admitted=admittedReceipt(answer)
  const hold=admitted||!answer||answer.state==="unknown"
  view.heldOutcomes.settle(draftKey,id,hold?{intent,receipt:answer}:null)
  view.heldOutcomes.endTransport(draftKey,id,answer)
  if(answer)observation.accept(answer)
  if(valid()){
    sendState.setReceipt(answer);sendState.setUnknown(uncertain());sendState.repaintJournal();void refresh(true)
  }
  if(admitted&&answer)return {state:"admitted" as const,turn:answer.resource_id,eventSeq:answer.event_seq}
  return {state:hold?"sendUnknown" as const:"sendFailed" as const}
}

export async function checkHeldReceipts(ctx:SendContext,control:AbortController) {
  const {attachments,attachmentsFor,changeText,current,draftKey,flush,observation,pendingRows,reads,recoveryKey,refresh,sendState,source,valid,view,w}=ctx
  const {composerState,rememberFiles,setFiles,setImages,setRecovery,setRecoveryNotice}=attachments
  const {pendingAttachments}=sendState.get()
  let received=false
  try{
    for(const row of pendingRows){
      if(control.signal.aborted)break
      if(row.superseded||admittedReceipt(row.receipt)||sendFailure.get(row)?.initial)continue
      const intent=row.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
      if(view.heldOutcomes.transporting(draftKey,id))continue
      const answer=source.sendReceipt&&source.canRecoverSend?.()!==false
        ?await authorized(source,current,s=>source.sendReceipt!(intent,s),control.signal).catch(()=>null):null
      if(control.signal.aborted||!valid()||view.heldOutcomes.find(draftKey,id)!==row)continue
      const actual=answer?.receipt?.command?.client_attempt_id
      if(!sendAcknowledgement(answer,{...intent,command:{...intent.command,client_attempt_id:actual}})||!admittedReceipt(answer.receipt)){
        if(!retryOnReentry(row,source,observation,view.draft(recoveryKey)))continue
        void retryHeldSend(ctx,row)
        break
      }
      const different=actual!==intent.command.client_attempt_id
      const editing=view.draft(recoveryKey)===id
      if(different&&intent.command.client_attempt_id&&!editing){
        view.heldOutcomes.settle(draftKey,id,{...row,needsEdit:true,superseded:true})
      }else{
        view.heldOutcomes.settle(draftKey,id,{...row,receipt:answer.receipt})
        if(editing){
          const composer=composerState.current
          const sentPictures=intent.images??pendingAttachments[attachmentsFor(row)]?.images.map(picture=>picture.url)??[]
          const samePictures=sentPictures.length===(row.pictures??0)&&composer.images.length===sentPictures.length
            &&composer.images.every((picture,index)=>picture.url===sentPictures[index])
          const sameFiles=composer.files.length===(intent.upload_ids?.length??0)
            &&composer.files.every((file,index)=>file.id===intent.upload_ids?.[index])
          if(!different&&view.draft(draftKey)===intent.text&&composer.quote===intent.quote_message_id&&samePictures&&sameFiles){
            changeText("");sendState.setQuote("");view.quotes.delete(draftKey);setImages([]);setFiles([]);rememberFiles(false);flush()
          }else setRecoveryNotice(w.originalAlreadyReceived)
          setRecovery("")
        }
      }
      received=true
    }
    if(received){sendState.repaintJournal();void refresh(true)}
  }finally{reads.current.delete(control)}
}

// One send in flight: what was captured at submission and what its later
// steps read back.
interface SendRun {
  additional?: {message?:W.ProjectAssistantMessage;text:string}
  artifact?: W.ProjectAssistantMessage
  review: boolean
  plain: boolean
  submitted: string
  pictures: MarkupPicture[]
  selected: DraftInput[]
  recovered?: HeldOutcome
  originalID?: string
  intent: W.ProjectAssistantSendRequest
  id: string
  saved?: Promise<unknown>
}

function holdSend(r:SendRun,receipt:W.ProjectAssistantReceipt|null):HeldOutcome {
  return {intent:r.intent,receipt,...(r.pictures.length?{pictures:r.pictures.length}:{}),...(r.selected.length?{files:r.selected.map(f=>f.file.name)}:{})}
}

// sendRefused reports whether this send may not start now; a held, already
// admitted send is set aside so the new one takes its place.
function sendRefused(ctx:SendContext,additional:SendRun["additional"],plain:boolean):boolean {
  const {attachments,call,draftKey,editingHandoff,handoff,leadSetup,legacyBlocked,scope,sendState,session,valid,view}=ctx
  const {files,filesLost,imageReads,images,missingFiles,missingPictures,skipMissing}=attachments
  const {busy,text,unknown}=sendState.get()
  const artifact=additional?.message
  if(!valid()||leadSetup.blocked||call.active||busy||sendState.sendInFlightRef.current||imageReads.current>0||unknown||legacyBlocked()||(!additional&&(filesLost||(!skipMissing&&(missingPictures>0||missingFiles>0))))||editingHandoff||handoff.mutating()
    ||(!additional&&!text.trim()&&images.length===0&&files.length===0)
    ||handoff.error||(!plain&&!session.dataRef.current))return true
  const earlier=view.heldOutcomes.get(draftKey)
  if(earlier){
    if(earlier.intent.command.operation!=="send"||!admittedReceipt(earlier.receipt))return true
    view.heldOutcomes.setAside(draftKey)
  }
  const handoffRef=handoff.card?.state==="draft"?handoff.card.ref:undefined
  if(additional&&(!additional.text.trim()||handoffRef))return true
  return !!artifact&&(!artifact.output?.artifact_id||!sameConversation(artifact.fence,scope))
}

// This send's own answer changes only its own journal entry: never a newer
// held send, and a send set aside stays aside. Then any Chat showing this
// Bot, including one opened after this one was left, is told once.
function landSend(ctx:SendContext,r:SendRun,outcome:HeldOutcome|null) {
  const {attachmentsFor,draftKey,view}=ctx
  const {recovered,originalID,id}=r
  const replacement=outcome??(originalID===id?recovered:null)??null
  if(view.heldOutcomes.settle(draftKey,id,replacement)==="active"&&replacement&&!admittedReceipt(replacement.receipt))view.heldOutcomes.setAside(draftKey)
  if(!outcome&&(!replacement||attachmentsFor(replacement)!==attachmentsFor(holdSend(r,null))))clearHeldAttachmentStorage(attachmentsFor,ctx.sendState,ctx.valid,holdSend(r,null))
  if(outcome&&recovered&&attachmentsFor(recovered)!==attachmentsFor(outcome)){
    if(originalID!==id)view.heldOutcomes.settleAside(draftKey,originalID!)
    clearHeldAttachmentStorage(attachmentsFor,ctx.sendState,ctx.valid,recovered)
  }
}

function clearSendRecovery(ctx:SendContext,r:SendRun) {
  const {attachments,recoveryKey,valid,view}=ctx
  if(!r.recovered)return
  view.stage(recoveryKey,"");view.flush(recoveryKey)
  if(valid())attachments.setRecovery("")
}

function restoreUnsentDraft(ctx:SendContext,r:SendRun) {
  const {attachments,draftKey,sendState,valid,view}=ctx
  const {rememberFiles,setFiles,setImages}=attachments
  const {additional,submitted,selected,pictures,intent}=r
  if(additional)return
  const quote=intent.quote_message_id
  const currentDraft=view.draft(draftKey)
  if(currentDraft!==submitted)view.stage(draftKey,currentDraft?`${submitted}

${currentDraft}`:submitted)
  if(quote&&!view.quotes.get(draftKey))view.quotes.set(draftKey,quote)
  if(selected.length)rememberFiles(true)
  if(!valid())return
  sendState.setDraft(view.draft(draftKey),view.quotes.get(draftKey)??"")
  setImages(old=>old.length?old:pictures);setFiles(old=>old.length?old:selected)
}

async function prepareSend(ctx:SendContext,r:SendRun,lifetime:AbortSignal) {
  const {attachments,draftKey,fence,mutate,source,valid,view}=ctx
  const {setUploading,uploadControl}=attachments
  const {plain,review,intent,selected}=r
  const prepared=plain&&!review?undefined:mutate(async(d,s,page)=>{
    if(review&&(page.head.unknown_turn_count===0||page.snapshot!.pending_turns.some(turn=>turn.state==="running"||turn.state==="waiting_permission")||
      page.snapshot!.queued_messages.some(message=>message.notice?.key==="restart_continuation")))throw failure("pa_stale_version")
    intent.fence=fence(d)
    if(selected.length){
      const upload=new AbortController();uploadControl.current=upload;const cancel=()=>upload.abort();s.addEventListener("abort",cancel,{once:true})
      try{if(valid())setUploading("0%");intent.upload_ids=await uploadInputs(source,intent.fence,selected,upload.signal,(n,total)=>{if(valid()&&!upload.signal.aborted)setUploading((total?Math.floor(n*100/total):100)+"%")},d.bot.instructions.revision)}
      finally{s.removeEventListener("abort",cancel);uploadControl.current=null;if(valid())setUploading("")}
    }
    view.heldOutcomes.set(draftKey,holdSend(r,null))
  },{reportReadFailure:!review,lifetime})
  try{await prepared}finally{await r.saved}
}

async function rebindSend(ctx:SendContext,r:SendRun,s:AbortSignal):Promise<boolean> {
  const {draftKey,read,request,scope,view}=ctx
  const fresh=await read(request("snapshot","",chatPreflightPageRows),s)
  if(!sameConversation(fresh.head.current_fence,scope)||sameFence(r.intent.fence,fresh.head.current_fence))return false
  r.intent.fence=fresh.head.current_fence;view.heldOutcomes.set(draftKey,holdSend(r,null))
  return true
}

// startSend captures the submission, journals it and clears the composer.
function startSend(ctx:SendContext,additional:SendRun["additional"],plain:boolean):SendRun {
  const {attachments,attachmentsFor,changeText,draftKey,fence,followingRef,handoff,key,messages,scope,sendState,session,setFollowing,source,valid,view}=ctx
  const {files,images,recovering,rememberFiles,setImages}=attachments
  const {quote,text}=sendState.get()
  const artifact=additional?.message
  const review=!!additional&&!artifact
  const submitted=additional?.text??text,pictures=additional?[]:images,selected=additional?[]:files
  const handoffRef=handoff.card?.state==="draft"?handoff.card.ref:undefined
  const captured=session.headRef.current?.current_fence??(session.dataRef.current?fence(session.dataRef.current):{...scope,binding_id:"",generation:0})
  const recovered=additional?undefined:recovering
  const originalID=recovered?.intent.command.idempotency_key
  const idempotencyKey=review?TURN_REVIEW_PREFIX+crypto.randomUUID():recovered&&!recovered.superseded?originalID:undefined
  const sendCommand=command(key,"send",idempotencyKey)
  if(recovered&&!recovered.superseded&&source.canRecoverSend?.())sendCommand.client_attempt_id=crypto.randomUUID()
  const intent:W.ProjectAssistantSendRequest={command:sendCommand,fence:captured,text:submitted,quote_message_id:additional?artifact?.id??"":quote,...(handoffRef?{handoff:handoffRef}:{}),...(pictures.length?{images:pictures.map(picture=>picture.url)}:{})}
  const r:SendRun={additional,artifact,review,plain,submitted,pictures,selected,recovered,originalID,intent,id:intent.command.idempotency_key}
  sendState.beginSend(r.id,submitted,messages.reduce((max,m)=>m.seq>max?m.seq:max,0))
  followingRef.current=true;setFollowing(true)
  // Journal at submission, before the attachment preflight can yield to navigation.
  view.heldOutcomes.activate(draftKey,holdSend(r,null));view.heldOutcomes.beginTransport(draftKey,r.id)
  if(!additional){changeText("");setImages([]);sendState.setQuote("");view.quotes.delete(draftKey);rememberFiles(false);view.flush(draftKey)}
  const asset=attachmentsFor(holdSend(r,null)),assets={images:pictures,files:selected}
  r.saved=pictures.length||selected.length?saveSendAttachments(asset,assets).catch(()=>{if(valid())sendState.setDraftDurable(false)}):undefined
  return r
}

export async function sendMessage(ctx:SendContext,additional?:{message?:W.ProjectAssistantMessage;text:string}):Promise<ArtifactSendResult> {
  const {canTryText,current,draftKey,fail,handoff,observation,refresh,sendAuthorityLost,sendState,session,source,thread,uncertain,valid,view}=ctx
  const {text}=sendState.get()
  const plain=additional
    ?!thread&&!sendAuthorityLost&&handoff.card?.state!=="draft"&&!!additional.text.trim()
    :canTryText&&!!text.trim()
  if(sendRefused(ctx,additional,plain))return {state:"refused"}
  const r=startSend(ctx,additional,plain)
  const {review,recovered,intent,id}=r
  const rebind=plain&&!review?(s:AbortSignal)=>rebindSend(ctx,r,s):undefined
  const {receipt:answer,error:sendError,attempted}=await transmitChatSend(source,current,intent,lifetime=>prepareSend(ctx,r,lifetime),rebind)
  const accepted=admittedReceipt(answer),unresolved=answer?.state==="unknown"||!answer&&attempted&&uncertainAfterSend(sendError)
  const code=answer?.state==="failed"?"pa_declined":errorCode(sendError)
  const handoffRefused=(sendError as Partial<W.ProjectAssistantErrorResponse>|null)?.error?.field?.startsWith("handoff_")
  const refusedSend=!accepted&&!unresolved&&!additional&&!recovered&&!handoffRefused
    &&(attempted&&!provablyNotSent(sendError)||!valid())
  const row=accepted||unresolved||refusedSend?holdSend(r,answer?.state==="failed"?null:answer):null
  if(row&&unresolved&&!recovered&&!additional)sendReplay.set(row,{source,origin:observation})
  if(row&&refusedSend){
    const field=errorField(sendError)||undefined
    const refusal:RetryFailure={code,field,at:Date.now(),initial:true,...(sendBlockedByInterruptedTurn(sendError)?{interrupted:true}:{})}
    if(!retryAllowed(refusal)&&!refusal.interrupted)row.needsEdit=true
    sendFailure.set(row,refusal)
  }
  landSend(ctx,r,row)
  if(accepted||unresolved&&!recovered)clearSendRecovery(ctx,r)
  if(!row||unresolved&&recovered)restoreUnsentDraft(ctx,r)
  view.flush(draftKey)
  view.heldOutcomes.endTransport(draftKey,id,answer);sendState.sendInFlightRef.current=false
  if(valid()){
    if(answer)observation.accept(answer)
    sendState.finishSend(answer,uncertain(),accepted)
    if(handoffRefused)handoff.conflict(code)
    if(!row&&!review&&!handoffRefused)fail(sendError);else session.clearErrorCodeOnly()
    if(row)void refresh(!accepted)
  }
  return accepted?{state:"accepted",turn:answer!.resource_id}:{state:unresolved?"unknown":"refused",code}
}

export interface SendJournalInputs {
  attachmentsFor: (held: HeldOutcome) => string
  clearPendingAttachments: (held: HeldOutcome) => void
  current: () => readonly SourceClient[]
  draftKey: string
  enabled: boolean
  messages: W.ProjectAssistantMessage[]
  reads: RefObject<Set<AbortController>>
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  sendCtx: () => SendContext
  sendState: ChatSendStore
  session: ChatSessionStore
  source: SourceClient
  valid: () => boolean
  view: ViewState
}

export function useSendJournal(c:SendJournalInputs) {
  const {attachmentsFor,clearPendingAttachments,current,draftKey,enabled,messages,reads,scope,sendCtx,sendState,session,source,valid,view}=c
  const {head,timeline}=useStore(session)
  const {busy,journalRevision,pendingAttachments,receiptCheckRevision,retrying}=useStore(sendState)
  const pendingRows=view.heldOutcomes.aside(draftKey).filter(row=>
    !isBotCallSend(row.intent.command.idempotency_key)&&sameConversation(row.intent.fence,scope))
  const pendingKey=JSON.stringify(pendingRows.map(attachmentsFor))
  // effect-exception(other): Loads each pending row's stored attachments into a per-key map as each answers; useRead has one answer per key.
  useEffect(()=>{
    let active=true
    for(const row of pendingRows){
      const storageKey=attachmentsFor(row)
      if(pendingAttachments[storageKey]!==undefined)continue
      void loadSendAttachments(storageKey).catch(()=>undefined).then(value=>{
        if(active)sendState.setPendingAttachment(storageKey,value??null)
      })
    }
    return()=>{active=false}
  },[pendingKey,draftKey])
  useEffect(()=>{
    for(const row of pendingRows){
      if(!admittedReceipt(row.receipt)||!messages.some(m=>m.kind==="user"&&m.turn_id===row.receipt?.resource_id&&sameConversation(m.fence,scope)))continue
      const id=row.intent.command.idempotency_key
      view.heldOutcomes.settleAside(draftKey,id);clearPendingAttachments(row);sendState.repaintJournal()
    }
  },[timeline,journalRevision,draftKey])
  // effect-exception(write): Checks send receipts and retries unadmitted sends.
  useEffect(()=>{
    if(!enabled||busy||retrying||document.visibilityState==="hidden")return
    const control=new AbortController()
    reads.current.add(control)
    void checkHeldReceipts(sendCtx(),control)
    return()=>{control.abort();reads.current.delete(control)}
  },[enabled,busy,retrying,head?.event_frontier,pendingKey,journalRevision,receiptCheckRevision,draftKey,source,current,valid])
  return {pendingRows}
}
