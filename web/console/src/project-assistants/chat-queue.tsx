import { useLayoutEffect, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { command, errorCode, failure, steeringRefused } from "./client"
import { botIdentity, type ViewState } from "./view-state"
import { decisionReplyOf } from "./decision-reply"
import { queuedAttachments, queuedLabel } from "./chat-items"
import { queuedSendNow, steerFallback, steerFallbackReason } from "./read-views"
import { BotMentionText, type BotMentionCandidate } from "./BotMentionField"
import { decodeBotMentions, encodeBotMentions } from "./bot-mentions"
import type { ChatMutate } from "./chat-outcome"
import type { Words } from "./words"
import { queueWords } from "./queue-words"
import { ControlIcon } from "../ui/ControlIcon.js"

const refusedSteeringByView = new WeakMap<ViewState, Map<string, string>>()

function refusedSteeringTurn(view: ViewState, scope: string) {
  return refusedSteeringByView.get(view)?.get(scope)
}

function rememberSteeringRefusal(view: ViewState, scope: string, reply: string | undefined) {
  if (!reply) return
  let refused = refusedSteeringByView.get(view)
  if (!refused) {
    refused = new Map()
    refusedSteeringByView.set(view, refused)
  }
  refused.set(scope, reply)
}

async function submitQueuedAction(
  source: SourceClient, request: NonNullable<SourceClient["sendNow"]>, input: W.ProjectAssistantSendNowRequest,
  signal: AbortSignal, refusal: {view: ViewState; scope: string; reply: string; valid: () => boolean},
) {
  try {
    return await request.call(source,input,signal)
  } catch (error) {
    if (signal.aborted||!refusal.valid()) return null
    if (input.command.operation!=="send_now"||!steeringRefused(error)) throw error
    rememberSteeringRefusal(refusal.view,refusal.scope,refusal.reply)
    return null
  }
}

export type QueueEditor = {turnID:string;editID:string;text:string}

/** The queued-message editor's state; the chat's scroll position follows `editor`. */
export function useQueueState() {
  const [action,setAction]=useState<{id:string;operation:"send_now"|"stop"}|null>(null)
  const inFlight=useRef(false)
  const [editor,setEditor]=useState<QueueEditor|null>(null)
  const input=useRef<HTMLTextAreaElement>(null)
  const [editBusy,setEditBusy]=useState(false)
  const [editError,setEditError]=useState("")
  return {action,setAction,inFlight,editor,setEditor,input,editBusy,setEditBusy,editError,setEditError}
}
export type QueueState = ReturnType<typeof useQueueState>

export interface QueueActionsInput {
  queue: QueueState
  source: SourceClient
  botKey: W.ProjectAssistantBotKey
  view: ViewState
  /** Where a refused Send now is remembered: this draft, conversation and grant. */
  steeringScope: string
  turns: readonly W.ProjectAssistantReadTurnSummary[]
  busy: boolean
  setBusy: (busy:boolean)=>void
  valid: () => boolean
  recovering: () => boolean
  mutate: ChatMutate
  fence: (d:W.ProjectAssistantGetResponse)=>W.ProjectAssistantFence
  refresh: (manual?:boolean)=>Promise<void>
  setReceipt: (receipt:W.ProjectAssistantReceipt)=>void
  fail: (error:unknown)=>void
}

/** Editing, sending now and removing a queued message, each checked against a fresh snapshot. */
export function useQueueActions({queue,source,botKey,view,steeringScope,turns,busy,setBusy,valid,recovering,mutate,fence,refresh,setReceipt,fail}:QueueActionsInput) {
  const {editor,setEditor,inFlight,setAction,setEditBusy,setEditError}=queue
  const editorOpen=!!editor&&turns.some(turn=>turn.id===editor.turnID&&turn.queue_edit_id===editor.editID)
  useLayoutEffect(()=>{
    if(!editorOpen)return
    const input=queue.input.current,viewport=window.visualViewport
    input?.focus({preventScroll:true})
    const reveal=()=>input?.closest(".pa-queued")?.scrollIntoView({block:"nearest"})
    let frame=0
    const later=()=>{cancelAnimationFrame(frame);frame=requestAnimationFrame(reveal)}
    const scroller=input?.closest(".pa-chat-scroll")
    const sizes=new ResizeObserver(later)
    if(scroller)sizes.observe(scroller)
    reveal();viewport?.addEventListener("resize",later)
    return()=>{sizes.disconnect();cancelAnimationFrame(frame);viewport?.removeEventListener("resize",later)}
  },[editorOpen])
  const editQueued=async(action:"begin"|"save"|"cancel",turnID:string,editID:string,text:string)=>{
    if(!source.editQueue||inFlight.current||busy||!valid()||recovering())return
    inFlight.current=true
    setEditBusy(true)
    setEditError("")
    const editCommand=command(botKey,"queue_edit")
    try{
      let original=text
      const result=await mutate((d,s,page)=>{
        const turn=page.snapshot!.pending_turns.find(row=>row.id===turnID&&row.state==="queued")
        const message=page.snapshot!.queued_messages.find(row=>row.id===turn?.message_id)
        if(!turn||!message||(turn.queue_edit_id??"")!==editID)throw failure("pa_stale_version")
        original=message.text
        return source.editQueue!({command:editCommand,fence:fence(d),turn_id:turnID,action,edit_id:editID,text:action==="save"?text:""},s)
      })
      if(!valid())return
      const receipt=result.receipt
      if(result.contract_version!=="project-assistants.v1"||receipt?.state!=="delivered"||!receipt.resource_id||
        receipt.command?.idempotency_key!==editCommand.idempotency_key||receipt.command.operation!=="queue_edit"||
        botIdentity(receipt.command.key)!==botIdentity(botKey)||action!=="begin"&&receipt.resource_id!==editID)throw failure("pa_outcome_unknown")
      setEditor(action==="begin"?{turnID,editID:receipt.resource_id,text:original}:null)
    }catch(e){if(valid())setEditError(errorCode(e))}
    finally{
      inFlight.current=false
      if(valid()){setEditBusy(false);void refresh(true)}
    }
  }
  const actOnQueued=async(id:string,turnID:string,operation:"send_now"|"stop")=>{
    const request=operation==="send_now"?source.sendNow:source.unqueue
    if(!request||inFlight.current||busy||!valid()||recovering())return
    inFlight.current=true
    setAction({id,operation})
    setBusy(true)
    try{
      const result=await mutate((d,s)=>submitQueuedAction(source,request,{command:command(botKey,operation),fence:fence(d),turn_id:turnID},s,
        {view,scope:steeringScope,reply:d.conversation.active_turn_id,valid}))
      if(result&&valid()){setReceipt(result.receipt);await refresh()}
    }catch(e){if((e as Error|null)?.name!=="AbortError")fail(e)}
    finally{
      inFlight.current=false
      if(valid()){setAction(null);setBusy(false)}
    }
  }
  return {editorOpen,editQueued,actOnQueued}
}
export type QueueActions = ReturnType<typeof useQueueActions>

/** A queued message's words: a decision card's answer on one line, else the text or its pictures. */
function QueuedText({message,mentions,w}:{message:W.ProjectAssistantMessage;mentions:BotMentionCandidate[];w:Words}){
  const reply=decisionReplyOf(message)
  if(reply)return <><span className="pa-queued-decision">{w.decisionReplyLabel} · </span>{reply.answer}</>
  return message.text?<BotMentionText text={message.text} candidates={mentions}/>:<>{queuedAttachments(message,w.heldPictures)}</>
}

export interface ChatQueueProps {
  queued: readonly W.ProjectAssistantMessage[]
  turns: readonly W.ProjectAssistantReadTurnSummary[]
  queue: QueueState
  actions: QueueActions
  thread: boolean
  source: SourceClient
  view: ViewState
  steeringScope: string
  enabled: boolean
  busy: boolean
  mentions: BotMentionCandidate[]
  activeTurn: W.ProjectAssistantReadTurnSummary | undefined
  paused: boolean
  language: string
  w: Words
}

/** The messages waiting behind the running turn, each with its edit, Send now and remove actions. */
export function ChatQueue({queued,turns,queue,actions,thread,source,view,steeringScope,enabled,busy,mentions,activeTurn,paused,language,w}:ChatQueueProps) {
  if(!queued.length)return null
  const q=queueWords(language)
  const {editor:queueEditor,setEditor,editBusy}=queue
  const {editorOpen,editQueued,actOnQueued}=actions
  return <div className="pa-queue" role="list" aria-label={w.queued}>{queued.map(message=>{
    const queuedTurn=turns.find(turn=>turn.message_id===message.id&&turn.state==="queued")
    const pending=queue.action?.id===message.id?queue.action.operation:null
    const hold=queuedTurn?.queue_edit_id
    // Being sent into the running reply: every action waits for the agent's answer.
    const steering=!!queuedTurn?.steering
    const editable=!thread&&message.kind==="user"&&!decisionReplyOf(message)&&!!queuedTurn&&source.canEditQueue?.()&&!!source.editQueue
    const editor=editable&&queueEditor&&queueEditor.turnID===queuedTurn.id&&queueEditor.editID===hold?queueEditor:null
    return <div className="pa-queued" role="listitem" data-editing={editor?true:undefined} data-steering={steering||undefined} key={message.id} aria-busy={pending||steering?true:undefined}>
      <div className="pa-queued-content">
        <span className="pa-queued-preview"><span className="pa-queued-label">{queuedLabel(message.id,turns,w)} · </span><QueuedText message={message} mentions={mentions} w={w}/></span>
        {(steering||!paused)&&<small className="pa-queued-reason" role={steering?"status":undefined}>{steering?q.steering:steerFallbackReason(steerFallback(queuedTurn),w)}</small>}
        {editor&&<textarea className="pa-queued-editor" ref={queue.input} rows={1} cols={1}
          aria-label={w.editQueued} aria-description={w.queueHeld} value={decodeBotMentions(editor.text).display} disabled={!enabled||editBusy}
          onChange={event=>setEditor({...editor,text:encodeBotMentions(event.target.value,decodeBotMentions(editor.text).picks)})}/>}
      </div>
      <div className="pa-queued-actions">{editor?<>
        <button className="pa-queued-action" type="button" aria-label={w.save} title={w.save}
          disabled={!enabled||busy||editBusy||!editor.text.trim()&&!message.files?.length&&!message.attachments?.length}
          onClick={()=>void editQueued("save",editor.turnID,editor.editID,editor.text)}>
          <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m3.5 8 3 3 6-6"/></svg>
        </button>
        <button className="pa-queued-action" type="button" aria-label={w.queueKeepOriginal} title={w.queueKeepOriginal}
          disabled={!enabled||busy||editBusy}
          onClick={()=>void editQueued("cancel",editor.turnID,editor.editID,"")}>
          <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" aria-hidden="true"><path d="m4.5 4.5 7 7m0-7-7 7"/></svg>
        </button>
      </>:<>
        {editable&&<button className="pa-queued-action pa-queued-edit" type="button" aria-label={w.editQueued}
          aria-description={steering?q.steering:hold?w.queueHeld:undefined} title={steering?`${w.editQueued} · ${q.steering}`:hold?`${w.editQueued} · ${w.queueHeld}`:w.editQueued}
          disabled={!enabled||busy||editBusy||editorOpen||steering}
          onClick={()=>hold?setEditor({turnID:queuedTurn.id,editID:hold,text:message.text}):void editQueued("begin",queuedTurn.id,"",message.text)}>
          <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M10.5 2.5l3 3L6 13H3v-3z"/></svg>
        </button>}
        {queuedTurn&&(source.canReplyInput?.()||!message.files?.length&&!message.attachments?.length)&&queuedSendNow(source,queuedTurn,activeTurn,refusedSteeringTurn(view,steeringScope))&&
          <button type="button" className="pa-queued-action pa-queued-send" aria-label={w.sendNow} title={w.sendNow}
            disabled={!enabled||busy||editBusy||!!hold||steering} onClick={()=>void actOnQueued(message.id,queuedTurn.id,"send_now")}>
            {pending==="send_now"?<span className="pa-send-spinner" aria-hidden="true"/>:<ControlIcon name="reply"/>}
          </button>}
        {queuedTurn&&source.canUnqueue?.()&&
          <button type="button" className="pa-queued-action pa-queued-remove" aria-label={w.removeQueued} title={steering?`${w.removeQueued} · ${q.steering}`:w.removeQueued}
            disabled={!enabled||busy||editBusy||steering} onClick={()=>void actOnQueued(message.id,queuedTurn.id,"stop")}>
            {pending==="stop"?<span className="pa-send-spinner" aria-hidden="true"/>:<ControlIcon name="close"/>}
          </button>}
      </>}</div>
    </div>
  })}</div>
}
