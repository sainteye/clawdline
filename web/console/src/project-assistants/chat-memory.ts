import { useEffect, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { MemoryReadDetail, ProjectMemoryPage, SourceClient } from "./client"
import { authorized, command, errorCode, errorField as refusalField, failure } from "./client"
import { sameConversation } from "./view-state"
import { memoryOpener } from "./loading"
import { projectMemoryPageSize, type MemoryNoteDraft } from "./MemoryPanel"
import { memoryOutcomeUnknown, type ChatMutate } from "./chat-outcome"

export type ChatLineFailure = { code: ReturnType<typeof errorCode>; field: string }

function useBotMemoryPanel(read: () => Promise<W.ProjectAssistantMemoryViewResponse>, revision: number | undefined, valid: () => boolean) {
  const [memory, setMemory] = useState<W.ProjectAssistantMemoryViewResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [timedOut, setTimedOut] = useState(false)
  const [error, setError] = useState<ChatLineFailure | null>(null)
  const shown = useRef(false)
  const latest = useRef({read, valid})
  latest.current = {read, valid}
  const opener = useRef<ReturnType<typeof memoryOpener<W.ProjectAssistantMemoryViewResponse>> | null>(null)
  const panel = opener.current ??= memoryOpener(() => latest.current.read(), {
    open: open => { shown.current = open; if (!open) setMemory(null) },
    loading: waiting => { if (waiting) setTimedOut(false); setLoading(waiting) },
    loaded: value => {
      if (!latest.current.valid()) return
      setMemory(previous => previous && previous.view.memory.revision > value.view.memory.revision ? previous : value)
      setError(null)
    },
    fail: (error, opening) => {
      if (!latest.current.valid()) return
      const failure = {code: errorCode(error), field: refusalField(error)}
      if (opening && failure.field === "read_deadline") {
        setTimedOut(true)
        setError(previous => previous && failure)
      } else setError(failure)
    },
  })
  useEffect(() => {
    if (shown.current) void panel.open()
  }, [revision, panel])
  return { memory, loading, timedOut, shown, panel, error }
}

export interface ChatMemoryInput {
  source: SourceClient
  current: () => readonly SourceClient[]
  botKey: W.ProjectAssistantBotKey
  scope: {key:W.ProjectAssistantBotKey;project:W.ProjectAssistantProjectScope;conversation_id:string}
  valid: () => boolean
  mutate: ChatMutate
  /** The head's memory revision: an open panel reads again when it changes. */
  revision: number | undefined
  /** A forget changed what the Bot remembers, which a handoff card may cite. */
  onForgotten: () => void
  refresh: (manual?:boolean)=>Promise<void>
}

/**
 * The Bot's memory as the chat's side panel shows it, with saving and
 * forgetting. An uncertain save or forget keeps its request, so trying again
 * resends the same one instead of writing a second entry.
 */
export function useChatMemory({source,current,botKey,scope,valid,mutate,revision,onForgotten,refresh}:ChatMemoryInput) {
  const [memoryNoteDraft,setMemoryNoteDraft]=useState<MemoryNoteDraft|null>(null)
  const memorySave=useRef<W.ProjectAssistantMemoryWriteRequest|null>(null),memoryForget=useRef<W.ProjectAssistantForgetRequest|null>(null)
  const projectMemoryPages=source.canProjectMemoryPages?.()===true
  const readMemory=async(signal:AbortSignal,detail?:MemoryReadDetail,page?:ProjectMemoryPage)=>{
    if(!source.canMemorySettings?.()||!source.memoryView)throw failure("pa_unsupported")
    const value=await authorized(source,current,s=>source.memoryView!(botKey,scope.conversation_id,s,detail,page),signal)
    if(!valid()||!sameConversation({key:value.view.bot.key,project:value.view.bot.project,conversation_id:value.view.conversation_id},scope))throw failure("pa_scope_denied")
    return value
  }
  const botMemoryPage=projectMemoryPages?{page:0,page_size:projectMemoryPageSize}:undefined
  const {memory,loading:memoryLoading,timedOut:memoryTimedOut,shown:memoryShown,panel:memoryPanel,error:memoryError}=useBotMemoryPanel(
    () => readMemory(new AbortController().signal,undefined,botMemoryPage), revision, valid)
  const saveMemory=async(input:string|MemoryNoteDraft)=>{
    const note=typeof input==="string"?null:input,text=typeof input==="string"?input:input.text
    if(!memory||!text.trim())return
    if(note&&!source.canTopicMemory?.())throw failure("pa_unsupported")
    if(memoryForget.current)throw failure("pa_outcome_unknown")
    // Keep the same request after an uncertain reply; a second click cannot
    // turn one note into two entries or move it onto a newer revision.
    let intent=memorySave.current
    if(intent&&(intent.entry.text!==text||(intent.entry.kind??"")!==(note?"note":"")||(note&&(intent.entry.id!==note.entry_id||intent.entry.title!==note.title||intent.entry.summary!==note.summary||intent.expected_revision!==note.expected_revision))))throw failure("pa_outcome_unknown")
    if(!intent){
      const id=note?.entry_id??crypto.randomUUID(),revision=note?.expected_revision??memory.view.memory.revision
      intent={command:command(botKey,"memory_save"),expected_revision:revision,entry:{id,key:botKey,project:memory.view.bot.project,text,revision,sources:[],forgotten:false,...(note?{kind:"note",title:note.title,summary:note.summary}:{})}}
      memorySave.current=intent
    }
    const request=intent
    let attempted=false
    try{await mutate((_,signal)=>{attempted=true;return source.saveMemory(request,signal)})}
    catch(error){if(!attempted||!memoryOutcomeUnknown(error))memorySave.current=null;throw error}
    memorySave.current=null
    await memoryPanel.open()
  }
  const forgetMemory=async(sourceIDs:string[])=>{
    if(!memory||!sourceIDs.length)return
    if(memorySave.current)throw failure("pa_outcome_unknown")
    let intent=memoryForget.current
    const ids=[...new Set(sourceIDs)].sort()
    if(intent&&JSON.stringify(intent.source_ids)!==JSON.stringify(ids))throw failure("pa_outcome_unknown")
    if(!intent){intent={command:command(botKey,"forget"),project:memory.view.bot.project,expected_revision:memory.view.memory.revision,source_ids:ids};memoryForget.current=intent}
    const request=intent
    let attempted=false
    try{await mutate((_,signal)=>{attempted=true;return source.forget(request,signal)})}
    catch(error){if(!attempted||!memoryOutcomeUnknown(error))memoryForget.current=null;throw error}
    memoryForget.current=null
    onForgotten()
    await memoryPanel.open()
    void refresh(true)
  }
  return {projectMemoryPages,readMemory,botMemoryPage,memory,memoryLoading,memoryTimedOut,memoryShown,memoryPanel,memoryError,
    saveMemory,forgetMemory,memorySave,memoryForget,memoryNoteDraft,setMemoryNoteDraft}
}
