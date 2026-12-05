import "../session/jump.css"
import type * as W from "@clawdline/contract"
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
import { clearSendAttachments, loadSendAttachments, saveSendAttachments, type SendAttachments } from "./send-attachments"
import type { MarkupPicture } from "../session/ImageMarkup.js"
import { useBotCall } from "./BotCall"
import { botCallSendID, handoffInputRefused, isBotCallSend, type CallInput } from "./bot-call"
import type { Words } from "./words"
import { retryAllowed, retryOnce, type RetryFailure, type RetryOutcome } from "./UnsentRetry"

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
  repaint: () => void,
  setError: Dispatch<SetStateAction<string>>,
  setErrorField: Dispatch<SetStateAction<string | undefined>>,
) {
  setError("")
  setErrorField(undefined)
  let cleared = false
  for (const row of rows) {
    const f = sendFailure.get(row)
    if (f?.code === "pa_capacity_full" && f.field === "owned_cleanup") {
      sendFailure.delete(row)
      cleared = true
    }
  }
  if (cleared) repaint()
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
  attachmentsFor: (held: HeldOutcome) => string
  busy: boolean
  changeText: (value: string) => void
  clearPendingAttachments: (held: HeldOutcome) => void
  composerState: RefObject<{ text: string; quote: string; images: MarkupPicture[]; files: DraftInput[]; }>
  current: () => readonly SourceClient[]
  draftKey: string
  editingHandoff: boolean
  enabled: boolean
  flush: () => void
  handoff: ReturnType<typeof useHandoffCard>
  key: W.ProjectAssistantBotKey
  legacyBlocked: () => boolean
  mutate: ChatMutate
  observation: ChatObservation
  pauseComposer: () => void
  paused: boolean
  pausedAssets: RefObject<SendAttachments | null>
  pausedKey: string
  pendingAttachments: Record<string, SendAttachments | null>
  pendingRows: HeldOutcome[]
  reads: RefObject<Set<AbortController>>
  recoveringID: string
  recoveryKey: string
  refresh: (manual?: boolean) => Promise<void>
  rememberFiles: (selected: boolean) => void
  repaintJournal: () => void
  retryInFlight: RefObject<boolean>
  retrySend: (held: HeldOutcome) => Promise<void>
  retrying: string
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  scroll: RefObject<HTMLDivElement | null>
  setDiscardFailed: Dispatch<SetStateAction<string>>
  setDraftDurable: Dispatch<SetStateAction<boolean>>
  setFileError: Dispatch<SetStateAction<string>>
  setFiles: Dispatch<SetStateAction<DraftInput[]>>
  setFilesLost: Dispatch<SetStateAction<boolean>>
  setImages: Dispatch<SetStateAction<MarkupPicture[]>>
  setPaused: Dispatch<SetStateAction<boolean>>
  setPendingAttachments: Dispatch<SetStateAction<Record<string, SendAttachments | null>>>
  setQuote: Dispatch<SetStateAction<string>>
  setReceipt: Dispatch<SetStateAction<W.ProjectAssistantReceipt | null>>
  setRecovery: (id: string) => void
  setRecoveryNotice: Dispatch<SetStateAction<string>>
  setRetrying: Dispatch<SetStateAction<string>>
  setSending: Dispatch<SetStateAction<string | null>>
  setSkipMissing: Dispatch<SetStateAction<boolean>>
  setUnknown: Dispatch<SetStateAction<boolean>>
  skipMissing: boolean
  source: SourceClient
  uncertain: () => boolean
  valid: () => boolean
  view: ViewState
  w: Words
  call: ReturnType<typeof useBotCall>["call"]
  canTryText: boolean
  currentData: RefObject<W.ProjectAssistantGetResponse | null>
  fail: (e: unknown) => void
  fence: (d: W.ProjectAssistantGetResponse) => W.ProjectAssistantFence
  files: DraftInput[]
  filesLost: boolean
  followingRef: RefObject<boolean>
  headRef: RefObject<W.ProjectAssistantReadViewHead | null>
  imageReads: RefObject<number>
  images: MarkupPicture[]
  leadSetup: ReturnType<typeof useLeadSetup>
  messages: W.ProjectAssistantMessage[]
  missingFiles: number
  missingPictures: number
  quote: string
  read: ChatReader["read"]
  recovering: HeldOutcome | undefined
  request: ChatReader["request"]
  sendAuthorityLost: boolean
  sendBaselineSeq: RefObject<number>
  sendInFlight: RefObject<boolean>
  setBusy: Dispatch<SetStateAction<boolean>>
  setError: Dispatch<SetStateAction<string>>
  setFollowing: Dispatch<SetStateAction<boolean>>
  setLocalSend: Dispatch<SetStateAction<string>>
  setText: Dispatch<SetStateAction<string>>
  setUploading: Dispatch<SetStateAction<string>>
  text: string
  thread: W.ProjectAssistantBackgroundTaskSummary | undefined
  unknown: boolean
  uploadControl: RefObject<AbortController | null>
}

export function restoreSendDraft(ctx:SendContext,held:HeldOutcome) {
  const {attachmentsFor,busy,changeText,draftKey,flush,pauseComposer,paused,pendingAttachments,recoveringID,rememberFiles,scope,scroll,setFileError,setFiles,setFilesLost,setImages,setQuote,setRecovery,setRecoveryNotice,valid,view}=ctx
  const intent=held.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
  const assets=pendingAttachments[attachmentsFor(held)]
  if(busy||recoveringID||paused||!valid()||!sameConversation(intent.fence,scope))return
  sendReplay.delete(held)
  pauseComposer()
  changeText(intent.text);setQuote(intent.quote_message_id)
  if(intent.quote_message_id)view.quotes.set(draftKey,intent.quote_message_id);else view.quotes.delete(draftKey)
  setImages(assets?.images??intent.images?.map(url=>({id:crypto.randomUUID(),url}))??[]);setFiles(assets?.files??[])
  setFilesLost(false);rememberFiles(false);setFileError("");setRecoveryNotice("")
  setRecovery(id);flush()
  scroll.current?.parentElement?.querySelector<HTMLTextAreaElement>(".pa-composer textarea")?.focus()
}

export function pauseComposerDraft(ctx:SendContext) {
  const {assetKey,composerState,draftKey,pausedAssets,pausedKey,recoveryKey,setDraftDurable,setPaused,view,skipMissing}=ctx
  const {quote,images,files}=composerState.current
  const text=view.draft(draftKey),recoveringID=view.draft(recoveryKey)
  const present=!!(text||quote||images.length||files.length)
  view.stage(pausedKey,present?JSON.stringify({text,quote,recoveringID,skipMissing,pictureCount:images.length,fileCount:files.length}):"")
  view.flush(pausedKey);setPaused(present)
  pausedAssets.current={images,files}
  if(images.length||files.length)void saveSendAttachments(assetKey(pausedKey),{images,files}).catch(()=>setDraftDurable(false))
  else void clearSendAttachments(assetKey(pausedKey))
}

export async function resumeComposerDraft(ctx:SendContext) {
  const {assetKey,changeText,draftKey,flush,pauseComposer,pausedAssets,pausedKey,rememberFiles,setFiles,setFilesLost,setImages,setQuote,setRecovery,setSkipMissing,valid,view}=ctx
  const serialized=view.draft(pausedKey)
  if(!serialized)return
  let previous:{text:string;quote:string;recoveringID?:string;skipMissing?:boolean;pictureCount?:number;fileCount?:number}
  try{previous=JSON.parse(serialized)}catch{return}
  const assets=pausedAssets.current??await loadSendAttachments(assetKey(pausedKey)).catch(()=>null)
  if(!valid()||view.draft(pausedKey)!==serialized)return
  pauseComposer()
  changeText(previous.text);setQuote(previous.quote)
  if(previous.quote)view.quotes.set(draftKey,previous.quote);else view.quotes.delete(draftKey)
  setImages(assets?.images??[]);setFiles(assets?.files??[]);setFilesLost((previous.pictureCount??0)>(assets?.images.length??0)||(previous.fileCount??0)>(assets?.files.length??0));rememberFiles(!!assets?.files.length)
  const previousID=previous.recoveringID
  setRecovery(previousID&&view.heldOutcomes.find(draftKey,previousID)?previousID:"")
  setSkipMissing(!!previous.skipMissing);flush()
}

export async function retryHeldSend(ctx:SendContext,held:HeldOutcome) {
  const {attachmentsFor,busy,current,draftKey,enabled,observation,pendingAttachments,refresh,retryInFlight,setRetrying,source,valid,view}=ctx
  const intent=held.intent as W.ProjectAssistantSendRequest,id=intent.command.idempotency_key
  if(!enabled||busy||retryInFlight.current||!valid()||view.heldOutcomes.transporting(draftKey,id)||view.heldOutcomes.find(draftKey,id)!==held)return
  const pictures=intent.images??pendingAttachments[attachmentsFor(held)]?.images.map(picture=>picture.url)??[]
  if(pictures.length!==(held.pictures??0))return
  retryInFlight.current=true;setRetrying(id);view.heldOutcomes.beginTransport(draftKey,id);sendReplay.delete(held)
  const q={...intent,...(pictures.length?{images:pictures}:{})}
  const outcome=await retryOnce(()=>authorized(source,current,s=>source.send(q,s),new AbortController().signal),
    answer=>!sendAcknowledgement(answer,q)?null:admittedReceipt(answer.receipt)?answer.receipt:answer.receipt.state==="failed"?"rejected":null)
  const accepted=outcome.kind==="admitted"?outcome.receipt:null
  const replacement=settledRetry(held,outcome)
  view.heldOutcomes.settle(draftKey,id,replacement)
  retryInFlight.current=false;view.heldOutcomes.endTransport(draftKey,id,accepted)
  if(valid()){
    if(accepted)observation.accept(accepted)
    setRetrying("");void refresh(true)
  }
}

export function discardHeldSend(ctx:SendContext,held:HeldOutcome) {
  const {clearPendingAttachments,draftKey,observation,repaintJournal,retrying,setDiscardFailed,setSending,setUnknown,view}=ctx
  const id=held.intent.command.idempotency_key
  if(retrying===id||view.heldOutcomes.transporting(draftKey,id)||view.heldOutcomes.find(draftKey,id)!==held)return
  const active=view.heldOutcomes.get(draftKey)===held
  if(!view.heldOutcomes.discard(draftKey,id)){setDiscardFailed(id);repaintJournal();return}
  if(active){setSending(null);setUnknown(false)}
  if(admittedReceipt(held.receipt))observation.stop(held.receipt!.resource_id)
  setDiscardFailed("");clearPendingAttachments(held)
  repaintJournal()
}

export async function submitCallSend(ctx:SendContext,input:CallInput) {
  const {draftKey,editingHandoff,handoff,key,legacyBlocked,mutate,observation,refresh,repaintJournal,setReceipt,setUnknown,source,uncertain,valid,view}=ctx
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
      if(valid()){setReceipt(null);setUnknown(false);repaintJournal();void handoff.refresh()}
      return {state:input.greeting&&errorCode(e)==="pa_read_only"?"skipped" as const:"sendFailed" as const}
    }
    if(!attempted||provablyNotSent(e)) {
      if(attempted){view.heldOutcomes.settle(draftKey,id,null);view.heldOutcomes.endTransport(draftKey,id,null);repaintJournal()}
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
    repaintJournal();setReceipt(answer);setUnknown(uncertain());void refresh(true)
  }
  if(admitted&&answer)return {state:"admitted" as const,turn:answer.resource_id,eventSeq:answer.event_seq}
  return {state:hold?"sendUnknown" as const:"sendFailed" as const}
}

export function clearHeldAttachments(ctx:SendContext,held:HeldOutcome) {
  const {attachmentsFor,setPendingAttachments,valid}=ctx
  const saved=attachmentsFor(held)
  if(valid())setPendingAttachments(old=>{if(!(saved in old))return old;const next={...old};delete next[saved];return next})
  void clearSendAttachments(saved)
}

export async function checkHeldReceipts(ctx:SendContext,control:AbortController) {
  const {attachmentsFor,changeText,composerState,current,draftKey,flush,observation,pendingAttachments,pendingRows,reads,recoveryKey,refresh,rememberFiles,repaintJournal,retrySend,setFiles,setImages,setQuote,setRecovery,setRecoveryNotice,source,valid,view,w}=ctx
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
        void retrySend(row)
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
            changeText("");setQuote("");view.quotes.delete(draftKey);setImages([]);setFiles([]);rememberFiles(false);flush()
          }else setRecoveryNotice(w.originalAlreadyReceived)
          setRecovery("")
        }
      }
      received=true
    }
    if(received){repaintJournal();void refresh(true)}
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
  const {busy,call,currentData,draftKey,editingHandoff,files,filesLost,handoff,imageReads,images,leadSetup,legacyBlocked,missingFiles,missingPictures,scope,sendInFlight,skipMissing,text,unknown,valid,view}=ctx
  const artifact=additional?.message
  if(!valid()||leadSetup.blocked||call.active||busy||sendInFlight.current||imageReads.current>0||unknown||legacyBlocked()||(!additional&&(filesLost||(!skipMissing&&(missingPictures>0||missingFiles>0))))||editingHandoff||handoff.mutating()
    ||(!additional&&!text.trim()&&images.length===0&&files.length===0)
    ||handoff.error||(!plain&&!currentData.current))return true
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
  const {attachmentsFor,clearPendingAttachments,draftKey,view}=ctx
  const {recovered,originalID,id}=r
  const replacement=outcome??(originalID===id?recovered:null)??null
  if(view.heldOutcomes.settle(draftKey,id,replacement)==="active"&&replacement&&!admittedReceipt(replacement.receipt))view.heldOutcomes.setAside(draftKey)
  if(!outcome&&(!replacement||attachmentsFor(replacement)!==attachmentsFor(holdSend(r,null))))clearPendingAttachments(holdSend(r,null))
  if(outcome&&recovered&&attachmentsFor(recovered)!==attachmentsFor(outcome)){
    if(originalID!==id)view.heldOutcomes.settleAside(draftKey,originalID!)
    clearPendingAttachments(recovered)
  }
}

function clearSendRecovery(ctx:SendContext,r:SendRun) {
  const {recoveryKey,setRecovery,valid,view}=ctx
  if(!r.recovered)return
  view.stage(recoveryKey,"");view.flush(recoveryKey)
  if(valid())setRecovery("")
}

function restoreUnsentDraft(ctx:SendContext,r:SendRun) {
  const {draftKey,quote,rememberFiles,setFiles,setImages,setQuote,setText,valid,view}=ctx
  const {additional,submitted,selected,pictures}=r
  if(additional)return
  const currentDraft=view.draft(draftKey)
  if(currentDraft!==submitted)view.stage(draftKey,currentDraft?`${submitted}

${currentDraft}`:submitted)
  if(quote&&!view.quotes.get(draftKey))view.quotes.set(draftKey,quote)
  if(selected.length)rememberFiles(true)
  if(!valid())return
  setText(view.draft(draftKey));setQuote(view.quotes.get(draftKey)??"");setImages(old=>old.length?old:pictures);setFiles(old=>old.length?old:selected)
}

async function prepareSend(ctx:SendContext,r:SendRun,lifetime:AbortSignal) {
  const {draftKey,fence,mutate,setUploading,source,uploadControl,valid,view}=ctx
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
  const {attachmentsFor,changeText,currentData,draftKey,fence,files,followingRef,handoff,headRef,images,key,messages,quote,recovering,rememberFiles,sendBaselineSeq,sendInFlight,setBusy,setDraftDurable,setFollowing,setImages,setLocalSend,setQuote,setReceipt,setSending,source,text,valid,view,scope}=ctx
  const artifact=additional?.message
  const review=!!additional&&!artifact
  const submitted=additional?.text??text,pictures=additional?[]:images,selected=additional?[]:files
  const handoffRef=handoff.card?.state==="draft"?handoff.card.ref:undefined
  const captured=headRef.current?.current_fence??(currentData.current?fence(currentData.current):{...scope,binding_id:"",generation:0})
  const recovered=additional?undefined:recovering
  const originalID=recovered?.intent.command.idempotency_key
  const idempotencyKey=review?TURN_REVIEW_PREFIX+crypto.randomUUID():recovered&&!recovered.superseded?originalID:undefined
  const sendCommand=command(key,"send",idempotencyKey)
  if(recovered&&!recovered.superseded&&source.canRecoverSend?.())sendCommand.client_attempt_id=crypto.randomUUID()
  const intent:W.ProjectAssistantSendRequest={command:sendCommand,fence:captured,text:submitted,quote_message_id:additional?artifact?.id??"":quote,...(handoffRef?{handoff:handoffRef}:{}),...(pictures.length?{images:pictures.map(picture=>picture.url)}:{})}
  const r:SendRun={additional,artifact,review,plain,submitted,pictures,selected,recovered,originalID,intent,id:intent.command.idempotency_key}
  sendBaselineSeq.current=messages.reduce((max,m)=>m.seq>max?m.seq:max,0)
  sendInFlight.current=true;setBusy(true);setSending(submitted);setLocalSend(r.id);setReceipt(null)
  followingRef.current=true;setFollowing(true)
  // Journal at submission, before the attachment preflight can yield to navigation.
  view.heldOutcomes.activate(draftKey,holdSend(r,null));view.heldOutcomes.beginTransport(draftKey,r.id)
  if(!additional){changeText("");setImages([]);setQuote("");view.quotes.delete(draftKey);rememberFiles(false);view.flush(draftKey)}
  const asset=attachmentsFor(holdSend(r,null)),assets={images:pictures,files:selected}
  r.saved=pictures.length||selected.length?saveSendAttachments(asset,assets).catch(()=>{if(valid())setDraftDurable(false)}):undefined
  return r
}

export async function sendMessage(ctx:SendContext,additional?:{message?:W.ProjectAssistantMessage;text:string}):Promise<ArtifactSendResult> {
  const {canTryText,current,draftKey,fail,handoff,observation,refresh,repaintJournal,sendAuthorityLost,sendInFlight,setBusy,setError,setReceipt,setSending,setUnknown,source,text,thread,uncertain,valid,view}=ctx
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
  view.heldOutcomes.endTransport(draftKey,id,answer);sendInFlight.current=false
  if(valid()){
    if(answer)observation.accept(answer)
    setReceipt(answer);setUnknown(uncertain());setBusy(false);repaintJournal()
    if(!accepted)setSending(null)
    if(handoffRefused)handoff.conflict(code)
    if(!row&&!review&&!handoffRefused)fail(sendError);else setError("")
    if(row)void refresh(!accepted)
  }
  return accepted?{state:"accepted",turn:answer!.resource_id}:{state:unresolved?"unknown":"refused",code}
}

export interface SendJournalInputs {
  attachmentsFor: (held: HeldOutcome) => string
  busy: boolean
  clearPendingAttachments: (held: HeldOutcome) => void
  current: () => readonly SourceClient[]
  draftKey: string
  enabled: boolean
  head: W.ProjectAssistantReadViewHead | null
  journalRevision: number
  messages: W.ProjectAssistantMessage[]
  pendingAttachments: Record<string, SendAttachments | null>
  reads: RefObject<Set<AbortController>>
  receiptCheckRevision: number
  repaintJournal: () => void
  retrying: string
  scope: Pick<W.ProjectAssistantFence,"key"|"project"|"conversation_id">
  sendCtx: () => SendContext
  setPendingAttachments: Dispatch<SetStateAction<Record<string, SendAttachments | null>>>
  source: SourceClient
  timeline: W.ProjectAssistantReadViewItem[]
  valid: () => boolean
  view: ViewState
}

export function useSendJournal(c:SendJournalInputs) {
  const {attachmentsFor,busy,clearPendingAttachments,current,draftKey,enabled,head,journalRevision,messages,pendingAttachments,reads,receiptCheckRevision,repaintJournal,retrying,scope,sendCtx,setPendingAttachments,source,timeline,valid,view}=c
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
        if(active)setPendingAttachments(old=>({...old,[storageKey]:value??null}))
      })
    }
    return()=>{active=false}
  },[pendingKey,draftKey])
  useEffect(()=>{
    for(const row of pendingRows){
      if(!admittedReceipt(row.receipt)||!messages.some(m=>m.kind==="user"&&m.turn_id===row.receipt?.resource_id&&sameConversation(m.fence,scope)))continue
      const id=row.intent.command.idempotency_key
      view.heldOutcomes.settleAside(draftKey,id);clearPendingAttachments(row);repaintJournal()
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
