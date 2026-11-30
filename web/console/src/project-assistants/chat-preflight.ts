import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { authorized, failure } from "./client"
import { canWrite, sameFence } from "./view-state"
import { chatPreflightPageRows, type Cell, type ChatReader } from "./chat-reader"

export interface PreflightContext {
  reader: ChatReader
  currentData: Cell<W.ProjectAssistantGetResponse|null>
  /** Writes in flight; a rebuild, a disabled feature or leaving aborts them. */
  activeMutations: Cell<Set<AbortController>>
  source: SourceClient
  current: () => readonly SourceClient[]
  fence: (d:W.ProjectAssistantGetResponse)=>W.ProjectAssistantFence
}

/**
 * Runs a write after a one-row snapshot proves the chat still shows the
 * source's current epoch and fence. The snapshot updates the head but never
 * the visible rows. A `lifetime` signal keeps the write past leaving the
 * chat (a send's own journal settles it); otherwise leaving aborts it.
 */
export async function preflightWrite<T>({reader,currentData,activeMutations,source,current,fence}:PreflightContext,
  operation:(d:W.ProjectAssistantGetResponse,s:AbortSignal,head:W.ProjectAssistantReadViewResponse)=>Promise<T>,
  {reportReadFailure=true,lifetime}:{reportReadFailure?:boolean;lifetime?:AbortSignal}={}):Promise<T> {
  const captured=currentData.current,capturedEpoch=reader.epoch.current
  if(reader.recovery.current||!captured||!canWrite(captured.source)||!reader.valid())throw failure("pa_read_only")
  const control=lifetime?null:new AbortController()
  if(control)activeMutations.current.add(control)
  const currentView=()=>!reader.recovery.current&&reader.epoch.current===capturedEpoch&&(!!lifetime||reader.valid())
  try{return await authorized(source,current,async s=>{
    let page:W.ProjectAssistantReadViewResponse
    try{page=await reader.read(reader.request("snapshot","",chatPreflightPageRows),s)}catch(e){if(reportReadFailure&&!s.aborted)reader.readFailed(e);throw e}
    if(s.aborted||!currentView())throw failure("pa_read_only")
    if(!canWrite(page.source))throw failure("pa_read_only")
    const stale=page.source_epoch!==capturedEpoch?"pa_cursor_expired":!sameFence(fence(captured),page.head.current_fence)?"pa_stale_generation":null
    if(stale){const error=failure(stale);if(reportReadFailure)reader.readFailed(error);throw error}
    if(reader.valid())reader.adoptHead(page)
    const fresh:W.ProjectAssistantGetResponse={contract_version:page.contract_version,bot:page.snapshot!.bot,conversation:page.head.conversation,source:page.source}
    // Preflight cannot replace the visible window or advance replay past unseen facts.
    if(s.aborted||!currentView()||!reader.headRef.current||!sameFence(page.head.current_fence,reader.headRef.current.current_fence))throw failure("pa_read_only")
    return operation(fresh,s,page)
  },lifetime??control!.signal)}finally{if(control)activeMutations.current.delete(control)}
}
