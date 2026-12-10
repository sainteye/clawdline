import { useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { command, errorCode, failure } from "./client"
import { admittedReceipt, sendAcknowledgement } from "./chat-observation"
import { compactRefusalCode } from "./compact-status"
import type { CompactStatus } from "./compact-status"
import { memoryOutcomeUnknown, type ChatMutate } from "./chat-outcome"
import type { Cell } from "./chat-reader"

export type StopStatus = {turn:string;state:"sending"|"acknowledged"|"unknown"}

export interface TurnStopInput {
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  currentData: Cell<W.ProjectAssistantGetResponse|null>
  busy: boolean
  setBusy: (busy:boolean)=>void
  valid: () => boolean
  recovering: () => boolean
  mutate: ChatMutate
  fence: (d:W.ProjectAssistantGetResponse)=>W.ProjectAssistantFence
  setReceipt: (receipt:W.ProjectAssistantReceipt)=>void
  fail: (error:unknown)=>void
  clearError: ()=>void
  refresh: (manual?:boolean)=>Promise<void>
}

/**
 * Stopping the running turn, and releasing a Bot whose earlier cleanup is
 * unconfirmed. A stop names the turn it was asked for; its status shows
 * until that turn is no longer the active one.
 */
export function useTurnStop({source,botKey,currentData,busy,setBusy,valid,recovering,mutate,fence,setReceipt,fail,clearError,refresh}:TurnStopInput) {
  const stopping=useRef(false)
  const [stopStatus,setStopStatus]=useState<StopStatus|null>(null)
  const stop=async(expectedTurn?:string,signal?:AbortSignal)=>{
    const active=currentData.current?.conversation.active_turn_id
    if(!active||expectedTurn&&expectedTurn!==active||signal?.aborted||stopping.current||stopStatus?.turn===active||busy||!valid()||recovering())return "stop_unavailable"
    stopping.current=true;setBusy(true);setStopStatus({turn:active,state:"sending"})
    const action=command(botKey,"stop")
    let attempted=false
    try{
      const result=await mutate((d,s)=>{
        if(signal?.aborted||d.conversation.active_turn_id!==active)throw failure("pa_stale_generation")
        attempted=true
        return source.stop({command:action,fence:fence(d),turn_id:active},s)
      })
      if(valid()){
        setReceipt(result.receipt)
        if(result.receipt.state==="failed"){setStopStatus(null);fail(new Error("Stop request failed"));return "stop_refused"}
        setStopStatus({turn:active,state:result.receipt.state==="unknown"?"unknown":"acknowledged"})
        void refresh()
      }
      return result.receipt.state==="unknown"?"stop_outcome_unknown":result.receipt.state
    }catch(e){
      const uncertain=attempted&&memoryOutcomeUnknown(e)
      if(valid()&&uncertain)setStopStatus({turn:active,state:"unknown"})
      else if(valid()){setStopStatus(null);fail(e)}
      return uncertain?"stop_outcome_unknown":"stop_refused"
    }finally{stopping.current=false;if(valid())setBusy(false)}
  }
  // Releases a Bot whose earlier Agent cleanup is unconfirmed; the earlier
  // turn keeps its unknown outcome and nothing is sent again.
  const releaseUnconfirmed=async()=>{
    if(busy||!valid()||recovering())return
    setBusy(true)
    try{
      await mutate((d,s)=>source.stop({command:command(botKey,"stop"),fence:fence(d),turn_id:"",release_unconfirmed:true},s))
      if(valid()){clearError();void refresh(true)}
    }catch(e){if(valid())fail(e)}
    finally{if(valid())setBusy(false)}
  }
  return {stop,stopStatus,releaseUnconfirmed}
}

/** Asks the agent to compact its context, only while nothing runs, waits or is queued. */
export async function compactConversation({source,botKey,mutate,valid,refresh}:{source:SourceClient;botKey:W.ProjectAssistantBotKey;mutate:ChatMutate;valid:()=>boolean;refresh:(manual?:boolean)=>Promise<void>},
  compacting:boolean,setCompactRequest:(status:CompactStatus|null)=>void) {
  if(compacting)return
  setCompactRequest({state:"sending"})
  let turnID=""
  try{
    await mutate(async(d,s,page)=>{
      if(d.conversation.active_turn_id||page.snapshot!.queued_messages.length||page.head.queued_turn_count||page.head.unknown_turn_count)throw failure("pa_capacity_full")
      const intent:W.ProjectAssistantSendRequest={command:command(botKey,"send",`compact-${crypto.randomUUID()}`),fence:page.head.current_fence,text:"",quote_message_id:"",compact:true}
      const result=await source.send(intent,s)
      if(!sendAcknowledgement(result,intent)||!result.receipt.resource_id)throw failure("pa_outcome_unknown")
      turnID=result.receipt.resource_id
    })
    if(valid())setCompactRequest({state:"running",turnID})
  }catch(e){if(valid())setCompactRequest({state:"failed",code:compactRefusalCode(e)})}
  finally{if(valid())void refresh(true)}
}

export async function resumeInterruptedTurn({source,botKey,mutate,valid,refresh}:{source:SourceClient;botKey:W.ProjectAssistantBotKey;mutate:ChatMutate;valid:()=>boolean;refresh:(manual?:boolean)=>Promise<void>}, turnID:string):Promise<"accepted"|"refused"|"unknown"|"unavailable"> {
  let attempted=false
  try{
    return await mutate(async(_data,signal,page)=>{
      const intent:W.ProjectAssistantSendRequest={
        command:command(botKey,"send","runtime-resume-"+turnID),fence:page.head.current_fence,
        text:"",quote_message_id:"",resume_turn_id:turnID,
      }
      attempted=true
      const result=await source.send(intent,signal)
      if(!sendAcknowledgement(result,intent)||result.receipt.state==="unknown")return "unknown"
      return admittedReceipt(result.receipt)?"accepted":"refused"
    },{reportReadFailure:false})
  }catch(e){
    if(["resume_unsupported","pa_context_stale","pa_unsupported"].includes(errorCode(e)))return "unavailable"
    return attempted&&memoryOutcomeUnknown(e)?"unknown":"refused"
  }finally{if(valid())void refresh(true)}
}
