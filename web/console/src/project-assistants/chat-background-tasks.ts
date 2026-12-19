import { useEffect, useRef, useState, type RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { authorized, command, errorCode, failure } from "./client"
import { botIdentity, canWrite } from "./view-state"
import { readView } from "./read-views"
import { liveBackgroundTask, type BackgroundStopOutcome, type BackgroundTask } from "./BackgroundTasks"
import { memoryOutcomeUnknown } from "./chat-outcome"
import type { Words } from "./words"

export type BackgroundStopResult = BackgroundStopOutcome | "failed" | "idle" | "unavailable"

export interface BackgroundTasksInput {
  source: SourceClient
  current: () => readonly SourceClient[]
  bot: W.ProjectAssistantBot
  /** Changes when the chat shows another Bot; a stop in flight is abandoned. */
  identity: string
  enabled: boolean
  valid: () => boolean
  recovering: () => boolean
  refresh: () => Promise<void>
  /** The background task rows of the latest head, when the head has them. */
  taskRows: readonly BackgroundTask[] | undefined
  openDetails: () => void
  /** Whether the Bot's details panel is showing when a thread is opened. */
  detailsOpen: boolean
  /** Closes the details panel when a thread opened from the chat goes back. */
  closeDetails: () => void
  identityButton: RefObject<HTMLButtonElement | null>
  w: Words
}

/**
 * The chat's background threads: which one is open beside the chat, and
 * stopping one. A stop reads the worker's own snapshot first so it names the
 * turn that is running there, and its outcome stays shown until the task ends.
 */
export function useBackgroundTasks({source,current,bot,identity,enabled,valid,recovering,refresh,taskRows,openDetails,detailsOpen,closeDetails,identityButton,w}:BackgroundTasksInput) {
  const [selectedTask,setSelectedTask]=useState("")
  const [selectedTaskEntry,setSelectedTaskEntry]=useState<{identity:string;task:BackgroundTask}|null>(null)
  const taskOpener=useRef<HTMLButtonElement|null>(null)
  // A thread opened from the chat itself goes back to the chat, not to the
  // details panel that only opened to hold it.
  const openedFromChat=useRef(false)
  const [stopping,setStopping]=useState("")
  const [outcomes,setOutcomes]=useState<Record<string,BackgroundStopOutcome>>({})
  const stopControl=useRef<AbortController|null>(null)
  const [error,setError]=useState("")
  useEffect(()=>()=>stopControl.current?.abort(),[identity,source])
  useEffect(()=>{
    if(!taskRows)return
    setOutcomes(old=>{
      const pending=Object.entries(old)
      const live=pending.filter(([id])=>taskRows.some(task=>task.id===id&&liveBackgroundTask(task)))
      return pending.length===live.length?old:Object.fromEntries(live)
    })
  },[taskRows])
  const openTask=(task:BackgroundTask,button:HTMLButtonElement)=>{
    taskOpener.current=button
    openedFromChat.current=!detailsOpen
    if(task.worker){setSelectedTask(task.id);setSelectedTaskEntry({identity,task})}
    openDetails()
  }
  const closeTask=()=>{
    setSelectedTask("");setSelectedTaskEntry(null)
    if(openedFromChat.current){openedFromChat.current=false;closeDetails()}
    requestAnimationFrame(()=>{const opener=taskOpener.current;if(opener?.getClientRects().length)opener.focus({preventScroll:true});else identityButton.current?.focus({preventScroll:true})})
  }
  /** Resolves to what the stop achieved, so a caller never reports an unconfirmed stop as done. */
  const stopTask=async(task:BackgroundTask):Promise<BackgroundStopResult>=>{
    const worker=task.worker
    if(outcomes[task.id])return outcomes[task.id]
    if(!worker||!source.view||!enabled||!valid()||recovering()||stopControl.current)return "unavailable"
    const control=new AbortController()
    stopControl.current=control
    setStopping(task.id);setError("")
    const settle=(outcome:BackgroundStopOutcome)=>{setOutcomes(old=>({...old,[task.id]:outcome}));return outcome}
    let attempted=false
    try{
      const query:W.ProjectAssistantReadViewRequest={key:worker,conversation_id:task.id,mode:"snapshot",source_epoch:"",cursor:"",after_seq:0,page_size:1}
      const snapshot=readView(await authorized(source,current,signal=>source.view!(query,signal),control.signal),query,{key:worker,conversation_id:task.id,project:bot.project})
      if(!canWrite(snapshot.source))throw failure("pa_read_only")
      const turnID=snapshot.head.conversation.active_turn_id||snapshot.snapshot?.pending_turns.find(turn=>turn.state==="accepted"||turn.state==="queued")?.id
      if(!turnID){if(valid())void refresh();return "idle"}
      const action=command(worker,"stop")
      const result=await authorized(source,current,signal=>{
        attempted=true
        return source.stop({command:action,fence:snapshot.head.current_fence,turn_id:turnID},signal)
      },control.signal)
      if(!valid())return attempted?"unknown":"unavailable"
      const {receipt}=result
      let outcome:BackgroundStopResult
      if(result.contract_version!=="project-assistants.v1"||receipt?.command?.operation!=="stop"||
        receipt.command.idempotency_key!==action.idempotency_key||botIdentity(receipt.command.key)!==botIdentity(worker)||receipt.resource_id!==turnID){
        outcome=settle("unknown")
      }else if(receipt.state==="failed"){setError(w.failed);outcome="failed"}
      else outcome=settle(receipt.state==="accepted"||receipt.state==="delivered"?"acknowledged":"unknown")
      void refresh()
      return outcome
    }catch(error){
      if(valid()&&!control.signal.aborted){
        if(attempted&&memoryOutcomeUnknown(error))settle("unknown")
        else setError(errorCode(error))
        void refresh()
      }
      return attempted&&memoryOutcomeUnknown(error)?"unknown":"failed"
    }finally{stopControl.current=null;if(valid())setStopping("")}
  }
  const resolveSelected=(tasks:readonly BackgroundTask[])=>detailsOpen?(tasks.find(task=>task.id===selectedTask&&task.worker)??(selectedTaskEntry?.identity===identity&&selectedTaskEntry.task.id===selectedTask&&selectedTaskEntry.task.worker?selectedTaskEntry.task:undefined)):undefined
  const routineRefreshKey=`${detailsOpen?1:0}:${selectedTask?1:0}:${(taskRows??[]).map(task=>`${task.id}=${task.state}`).join(",")}`
  return {selectedTask,resolveSelected,routineRefreshKey,setSelectedTask,openTask,closeTask,stopTask,stopping,outcomes,error}
}
