import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { command, errorCode, failure, uncertainAfterSend } from "./client"
import { canWrite, currentPermission, sameBot, sameFence } from "./view-state"
import { admittedReceipt } from "./chat-observation"
import { traceDecision } from "./decision-trace-send"
import { permissionState, samePermission } from "./PermissionCard"
import type { ChatMutate } from "./chat-outcome"
import type { Cell, ChatReader } from "./chat-reader"
import type { useChatCollections } from "./chat-collections"

export async function withPermissionRecovery<T>(run:()=>Promise<T>,current:()=>boolean,recover:()=>void):Promise<T> {
  try{return await run()}
  catch(error){
    const code=errorCode(error)
    if(current()&&(code==="pa_cursor_expired"||code==="pa_stale_generation"))recover()
    throw error
  }
}

export interface PermissionAnswerContext {
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  reader: ChatReader
  collections: ReturnType<typeof useChatCollections>
  mutate: ChatMutate
  fence: (d:W.ProjectAssistantGetResponse)=>W.ProjectAssistantFence
  /** The source shows team permission cards in the timeline itself. */
  teamCards: boolean
  timelineRef: Cell<W.ProjectAssistantReadViewItem[]>
  refresh: (manual?:boolean)=>Promise<void>
  /** A decision's answer started a turn; the card follows that turn. */
  decided: (offerID:string,turnID:string)=>void
}

/**
 * Answers a permission or decision card the person sees. The card is read
 * again under the write's preflight, and an answer is sent only for the same
 * card, still pending, in the same fence and epoch, with an option it offered.
 */
export async function answerPermission(ctx:PermissionAnswerContext,offer:W.ProjectAssistantPermissionOffer,option:W.ProjectAssistantPermissionOption|null,text?:string,attempt?:string) {
  const {source,botKey,reader,collections,mutate,fence,teamCards,timelineRef,refresh}=ctx
  let attempted=false,sentAt=0,idempotency=""
  const trace=(phase:"request"|"settled"|"failed",code="")=>{if(attempt)traceDecision({attempt,phase,bot_id:botKey.bot_id,offer_id:offer.id,option:option?.id,idempotency_key:idempotency,code,ms:sentAt?performance.now()-sentAt:0})}
  const displayed=()=>collections.detailRows.current[offer.id]===offer||teamCards&&timelineRef.current.some(row=>row.permission===offer)
  // A decision card belongs to the conversation and carries one idempotency key
  // per offer, so once preflight passes its answer should survive a background
  // snapshot refresh, turn generation change, or leaving the chat (still bound
  // to authorization by preflightWrite's authorized() check).
  const decisionLifetime=offer.kind==="decision"?new AbortController().signal:undefined
  try{
    const result=await withPermissionRecovery(()=>mutate(async(d,s)=>{
      if(!displayed())throw failure("pa_read_only")
      const summary=collections.permissionRows.current.find(p=>p.id===offer.id),capturedEpoch=reader.epoch.current
      if(!summary||!samePermission(summary,offer)||!currentPermission(summary,reader.headRef.current)||reader.headRef.current?.pending_permission_count===0)throw failure("pa_stale_generation")
      if(permissionState(offer)==="expired"||permissionState(summary)==="expired")throw failure("pa_expired")
      const page=await reader.read(reader.request("detail",summary.detail_cursor,1),s),live=page.items[0]?.permission
      // The second read also has an effect fence; ignored cancellation grants no action.
      if(!reader.valid()||s.aborted||reader.recovery.current||capturedEpoch!==reader.epoch.current||!displayed())throw failure("pa_read_only")
      if(!canWrite(page.source)||!reader.headRef.current||!sameFence(page.head.current_fence,reader.headRef.current.current_fence)||!sameFence(page.head.current_fence,fence(d)))throw failure("pa_stale_generation")
      if(!live||!samePermission(live,offer))throw failure("pa_stale_generation")
      if(permissionState(live)==="expired")throw failure("pa_expired")
      if(live.kind==="decision"&&live.state==="answered")throw {contract_version:"project-assistants.v1",error:{code:"pa_stale_version",field:"decision_answered",retry_after_seconds:0}}
      if(live.state!=="pending"||!currentPermission(live,page.head)||!currentPermission(live,reader.headRef.current))throw failure("pa_stale_generation")
      // Any option the agent offered, Always allow and Never included (Codync; decided 2026-11-14).
      if(option?!live.options.some(o=>o.id===option.id&&o.kind===option.kind):live.kind!=="decision"||!text)throw failure("pa_scope_denied")
      const intent:W.ProjectAssistantPermissionAnswerRequest={command:command(botKey,"answer"),fence:live.fence,offer_id:live.id,turn_id:live.turn_id,option_id:option?.id??"",...(text?{text}:{})}
      attempted=true;sentAt=performance.now();idempotency=intent.command.idempotency_key;trace("request")
      return source.answer(intent,s)
    },{reportReadFailure:false,...(decisionLifetime?{lifetime:decisionLifetime}:{})}),reader.valid,()=>void refresh())
    const receipt=result?.receipt
    if(result?.contract_version!=="project-assistants.v1"||!admittedReceipt(receipt)||!receipt?.resource_id||
      !receipt.command?.key||!sameBot(receipt.command.key,botKey))throw failure("pa_outcome_unknown")
    trace("settled",`${receipt.state}${reader.valid()&&!reader.recovery.current?"":"-unapplied"}`)
    if(reader.valid()&&!reader.recovery.current){
      if(displayed()){
        collections.setDetail(offer.id,{...offer,state:"answered" as const,selected_option_id:option?.id??"",...(offer.decision?{decision:{...offer.decision,answer_text:option?.label??text??""}}:{})})
      }
      if(offer.kind==="decision"&&receipt.state!=="unknown")ctx.decided(offer.id,receipt.resource_id)
      void refresh()
    }else if(offer.kind==="decision"&&reader.valid()){
      if(receipt.state!=="unknown")ctx.decided(offer.id,receipt.resource_id)
      void refresh(true)
    }
  }catch(e){
    const code=errorCode(e)
    trace("failed",code||"unknown")
    if(code==="pa_expired"||code==="pa_stale_version")void refresh()
    // Only a request that left and may have taken effect is unknown; a
    // typed refusal from the source keeps its code and field.
    if(attempted&&code!=="pa_outcome_unknown"&&uncertainAfterSend(e))
      throw failure("pa_outcome_unknown")
    throw e
  }
}
