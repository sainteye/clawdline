import { useCallback, useEffect, useRef, useState } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { errorCode, errorField, failure } from "./client"
import { sameFence } from "./view-state"
import type { ChatPermissionSummary } from "./chat-items"
import { isMemoryProposal } from "./DecisionCard"
import { samePermission } from "./PermissionCard"
import { botBrowserSupported, browserToolTrace, toolTraceCategory } from "./bot-browser-entry"
import type { ChatReader } from "./chat-reader"

export type ChatCollection = "permissions" | "traces"
export type ChatDetail = W.ProjectAssistantPermissionOffer | W.ProjectAssistantTrace

function chatPermissionSummary(row:W.ProjectAssistantReadViewItem):ChatPermissionSummary {
  return {...row.permission_summary!,anchor_message_seq:row.anchor_message_seq}
}

export function refreshChatCollections(modes: ChatCollection[], pending: Set<ChatCollection>,
  busy: ReadonlyMap<string,AbortController>, collection: (mode:ChatCollection)=>Promise<unknown>, valid: ()=>boolean,
  onError?: (mode:ChatCollection)=>void) {
  // Keep timeline reads moving even when an auxiliary projection is slow.
  for(const mode of modes)pending.add(mode)
  for(const mode of pending){
    if(busy.has(mode))continue
    pending.delete(mode)
    void collection(mode).catch(()=>{if(valid()){pending.add(mode);onError?.(mode)}})
  }
}

/** The collection rows and setters the two readers below write. */
interface CollectionRows {
  permissionRows: {current:ChatPermissionSummary[]}
  pendingEventApprovalRows?: {current:W.ProjectAssistantPermissionOffer[]}
  traceRows: {current:W.ProjectAssistantReadTraceSummary[]}
  detailRows: {current:Record<string,ChatDetail>}
  setPermissions: (rows:ChatPermissionSummary[])=>void
  setPermissionMore: (cursor:string)=>void
  setPermissionsRead: (read:boolean)=>void
  setPermissionsFrontier?: (frontier:number|null)=>void
  setPermissionsFailed?: (failed:boolean)=>void
  setPendingEventApprovals?: (rows:W.ProjectAssistantPermissionOffer[])=>void
  setTraceSummaries: (rows:W.ProjectAssistantReadTraceSummary[])=>void
  setTraceMore: (cursor:string)=>void
  setDetails: (rows:Record<string,ChatDetail>)=>void
  collectionCursors: {current:Record<ChatCollection,Set<string>>}
  pendingCollections: {current:Set<ChatCollection>}
  requestedTraceReferences: {current:Map<string,string>}
  setObservedBrowserTraces: (update:(old:Record<string,W.ProjectAssistantTrace>)=>Record<string,W.ProjectAssistantTrace>)=>void
}

/** Reads one page of a collection; the first page replaces the rows, a later page extends them. */
export async function readCollection(reader:ChatReader,held:CollectionRows,mode:ChatCollection,cursor:string) {
  const before=reader.headRef.current,capturedEpoch=reader.epoch.current
  if(!before||reader.recovery.current||!reader.valid()||reader.collectionBusy.current.has(mode))return
  const control=new AbortController();reader.reads.current.add(control);reader.collectionBusy.current.set(mode,control)
  try{
    const page=await reader.read(reader.request(mode,cursor),control.signal)
    if(!reader.valid()||control.signal.aborted||reader.epoch.current!==capturedEpoch||!reader.headRef.current||!sameFence(before.current_fence,reader.headRef.current.current_fence)||reader.recovery.current)return
    // Let catch propagate this typed boundary before lock aborts the read.
    // Aborting here would misclassify our own transition as external cancel.
    if(!sameFence(page.head.current_fence,before.current_fence))throw failure("pa_stale_generation")
    if(held.pendingCollections.current.has(mode)&&page.head.event_frontier<reader.lastSeq.current)return
    if(!cursor)held.collectionCursors.current[mode]=new Set()
    const cursors=held.collectionCursors.current[mode]
    if(page.has_more&&cursors.has(page.next_cursor))throw failure("pa_invalid")
    if(cursor)cursors.add(cursor)
    reader.adoptHead(page)
    if(mode==="permissions"){
      const added=page.items.map(chatPermissionSummary)
      const rows=new Map((cursor?held.permissionRows.current:[]).map(row=>[row.id,row]))
      for(const row of added){
        const prior=rows.get(row.id)
        // An open suggestion can move into history between pages.
        if(prior&&!(prior.state==="pending"&&row.state==="answered"&&isMemoryProposal(row)&&samePermission(prior,row)))throw failure("pa_invalid")
        rows.set(row.id,row)
      }
      const merged=[...rows.values()]
      held.permissionRows.current=merged;held.setPermissions(merged);held.setPermissionMore(page.next_cursor)
      held.setPermissionsRead(true);held.setPermissionsFrontier?.(page.head.event_frontier);held.setPermissionsFailed?.(false)
      if(held.pendingEventApprovalRows&&held.setPendingEventApprovals){
        const nextEvents=cursor?held.pendingEventApprovalRows.current.filter(offer=>!rows.has(offer.id)):[]
        if(nextEvents.length!==held.pendingEventApprovalRows.current.length){held.pendingEventApprovalRows.current=nextEvents;held.setPendingEventApprovals(nextEvents)}
      }
    }else{
      const added=page.items.map(row=>row.trace_summary!)
      const base=cursor?held.traceRows.current:[],ids=new Set(base.map(row=>row.id));if(added.some(row=>ids.has(row.id)))throw failure("pa_invalid");const rows=[...base,...added];held.traceRows.current=rows;held.setTraceSummaries(rows);held.setTraceMore(page.next_cursor)
    }
    return true
  }catch(e){if(!control.signal.aborted&&reader.valid())throw e}
  finally{reader.reads.current.delete(control);if(reader.collectionBusy.current.get(mode)===control)reader.collectionBusy.current.delete(mode)}
}

/** Reads one row's detail and keeps it only while the row it was asked for is still the one shown. */
export async function readDetail(reader:ChatReader,held:CollectionRows,kind:"permission"|"trace",id:string,reference:string,quiet:boolean) {
  const captured=reader.headRef.current,capturedEpoch=reader.epoch.current
  if(!captured||!reader.valid()||reader.recovery.current||reader.collectionBusy.current.has(reference))return
  const permission=kind==="permission"?held.permissionRows.current.find(p=>p.id===id&&p.detail_cursor===reference):undefined
  if(kind==="permission"&&!permission)return
  const control=new AbortController();reader.reads.current.add(control);reader.collectionBusy.current.set(reference,control)
  try{
    const page=await reader.read(reader.request("detail",reference,1),control.signal)
    if(!reader.valid()||control.signal.aborted||reader.recovery.current||capturedEpoch!==reader.epoch.current||!reader.headRef.current||!sameFence(captured.current_fence,reader.headRef.current.current_fence))return
    if(!sameFence(page.head.current_fence,captured.current_fence))throw failure("pa_stale_generation")
    const row=page.items[0]
    if(!row||row.kind!==kind||kind==="permission"&&row.permission?.id!==id)throw failure("pa_invalid")
    if(permission){
      const current=held.permissionRows.current.find(p=>p.id===id)
      if(!current||!samePermission(permission,current))return
      if(!row.permission||!samePermission(current,row.permission))throw failure("pa_stale_generation")
    }
    if(kind==="trace"){
      if(!row.trace)throw failure("pa_invalid")
      if(row.trace.id&&row.id!==id)throw failure("pa_invalid")
      if(held.traceRows.current.find(t=>t.id===id)?.detail_cursor!==reference)return
      if(!held.traceRows.current.some(t=>t.id===id&&t.turn_id===row.trace?.turn_id&&t.category===row.trace?.category)){
        if(quiet)return
        throw failure("pa_stale_generation")
      }
    }
    const prior=held.detailRows.current[id]
    if(row.permission?.state==="pending"&&row.permission.decision?.memory&&prior&&"state" in prior&&prior.state==="answered"&&samePermission(prior,row.permission))return true
    reader.adoptHead(page);const next={...held.detailRows.current,[id]:row.permission??row.trace!};held.detailRows.current=next;held.setDetails(next)
    if(row.trace){held.requestedTraceReferences.current.set(id,reference);if(browserToolTrace(row.trace)){const trace=row.trace;held.setObservedBrowserTraces(old=>({...old,[trace.turn_id]:trace}))}}
    return true
  }catch(e){
    if(!control.signal.aborted&&reader.valid()){
      if(kind==="trace"&&errorCode(e)==="pa_cursor_expired"){
        if(errorField(e)==="read_view_detail"){
          // Process traces are deleted as soon as a turn ends; drop only the
          // missing row instead of stranding a permanently failing retry button.
          const next=held.traceRows.current.filter(row=>row.detail_cursor!==reference)
          if(next.length!==held.traceRows.current.length){
            held.traceRows.current=next
            held.setTraceSummaries(next)
          }
          if(held.requestedTraceReferences.current.get(id)===reference)held.requestedTraceReferences.current.delete(id)
          if(held.detailRows.current[id]){
            const details={...held.detailRows.current}
            delete details[id]
            held.detailRows.current=details
            held.setDetails(details)
          }
          return
        }
        // Epoch or fence expiry requires chat recovery rather than pruning a single row.
        reader.readFailed(e)
        return
      }
      if(quiet&&kind==="permission")throw e
      if(!quiet)reader.readFailed(e)
    }
  }
  finally{reader.reads.current.delete(control);if(reader.collectionBusy.current.get(reference)===control)reader.collectionBusy.current.delete(reference)}
  return false
}

/** Clears cached collection rows and details, marking permissions unread until reloaded. */
export function resetCollections(held:Pick<CollectionRows,"permissionRows"|"pendingEventApprovalRows"|"traceRows"|"detailRows"|"setPermissions"|"setPermissionMore"|"setPermissionsRead"|"setPermissionsFrontier"|"setPermissionsFailed"|"setPendingEventApprovals"|"setTraceSummaries"|"setTraceMore"|"setDetails"|"requestedTraceReferences"|"setObservedBrowserTraces">,backgroundTraceReferences:{current:Map<string,string>}) {
  held.setPermissions([]);held.permissionRows.current=[]
  held.setPermissionsRead(false);held.setPermissionsFrontier?.(null);held.setPermissionsFailed?.(false)
  if(held.pendingEventApprovalRows){held.pendingEventApprovalRows.current=[]}
  held.setPendingEventApprovals?.([])
  held.requestedTraceReferences.current.clear();backgroundTraceReferences.current.clear()
  held.setObservedBrowserTraces(()=>({}))
  held.setTraceSummaries([]);held.traceRows.current=[]
  held.setDetails({});held.detailRows.current={}
  held.setPermissionMore("");held.setTraceMore("")
}

/** Applies a permission offer or settlement event before the next permissions page arrives. */
export function applyPermissionEvent(held:Pick<CollectionRows,"permissionRows"|"pendingEventApprovalRows"|"detailRows"|"setPermissions"|"setPendingEventApprovals"|"setDetails">,permission:W.ProjectAssistantPermissionOffer) {
  const isMemory=permission.kind==="decision"&&!!permission.decision?.memory
  const events=held.pendingEventApprovalRows?.current??[]
  if(permission.state==="pending"){
    if(isMemory||!held.pendingEventApprovalRows||!held.setPendingEventApprovals)return
    if(held.permissionRows.current.some(row=>samePermission(row,permission)))return
    const next=[...events.filter(offer=>offer.id!==permission.id),permission]
    held.pendingEventApprovalRows.current=next;held.setPendingEventApprovals(next)
    return
  }
  if(held.pendingEventApprovalRows&&held.setPendingEventApprovals&&events.some(offer=>offer.id===permission.id)){
    const next=events.filter(offer=>offer.id!==permission.id)
    held.pendingEventApprovalRows.current=next;held.setPendingEventApprovals(next)
  }
  const index=held.permissionRows.current.findIndex(row=>samePermission(row,permission))
  if(index>=0){
    const current=held.permissionRows.current[index]
    const selected=permission.selected_option_id||current.selected_option_id
    if(current.state!==permission.state||current.selected_option_id!==selected){
      const next=[...held.permissionRows.current]
      next[index]={...current,state:permission.state,...(selected?{selected_option_id:selected}:{})}
      held.permissionRows.current=next;held.setPermissions(next)
    }
  }
  if(!held.detailRows.current[permission.id])return
  const next={...held.detailRows.current},prior=next[permission.id]
  if(permission.decision?.memory&&"fence" in prior&&samePermission(prior,permission))next[permission.id]=permission
  else delete next[permission.id]
  held.detailRows.current=next;held.setDetails(next)
}

/**
 * The chat's two bounded collections beside its timeline, permission
 * summaries and trace summaries, and the details read for single rows of
 * them. Each page and detail is checked against the epoch and fence it was
 * asked under; a rebuild clears all of it. `lent` is the chat's read engine.
 */
export function useChatCollections(lent:{current:ChatReader|null},source:SourceClient,recoveryRequired:boolean) {
  const [permissionsRead,setPermissionsRead]=useState(false)
  const [permissionsFrontier,setPermissionsFrontier]=useState<number|null>(null)
  const [permissionsFailed,setPermissionsFailed]=useState(false)
  const [permissions,setPermissions]=useState<ChatPermissionSummary[]>([])
  const permissionRows=useRef(permissions)
  const [pendingEventApprovals,setPendingEventApprovals]=useState<W.ProjectAssistantPermissionOffer[]>([])
  const pendingEventApprovalRows=useRef(pendingEventApprovals)
  const [observedBrowserTraces,setObservedBrowserTraces]=useState<Record<string,W.ProjectAssistantTrace>>({})
  const [traceSummaries,setTraceSummaries]=useState<W.ProjectAssistantReadTraceSummary[]>([])
  const traceRows=useRef(traceSummaries)
  const [details,setDetails]=useState<Record<string,ChatDetail>>({})
  const detailRows=useRef(details)
  const requestedTraceReferences=useRef(new Map<string,string>())
  const backgroundTraceReferences=useRef(new Map<string,string>())
  const traceDetailTail=useRef(Promise.resolve())
  const traceDetailReads=useRef(new Map<string,Promise<boolean|undefined>>())
  const permissionDetailTail=useRef(Promise.resolve())
  const [permissionMore,setPermissionMore]=useState(""),[traceMore,setTraceMore]=useState("")
  const collectionCursors=useRef({permissions:new Set<string>(),traces:new Set<string>()})
  const pendingCollections=useRef(new Set<ChatCollection>())
  permissionRows.current=permissions;pendingEventApprovalRows.current=pendingEventApprovals;traceRows.current=traceSummaries;detailRows.current=details
  const rows=useRef<CollectionRows>(null!)
  rows.current={permissionRows,pendingEventApprovalRows,traceRows,detailRows,setPermissions,setPermissionMore,setPermissionsRead,setPermissionsFrontier,setPermissionsFailed,setPendingEventApprovals,setTraceSummaries,setTraceMore,setDetails,
    collectionCursors,pendingCollections,requestedTraceReferences,setObservedBrowserTraces}
  /** Forgets every row and detail, as a fence change or rebuild requires. */
  const clear=useCallback(()=>{
    resetCollections(rows.current,backgroundTraceReferences)
  },[])
  /** A fresh snapshot starts both collections from their first page. */
  const restartCursors=useCallback(()=>{collectionCursors.current={permissions:new Set(),traces:new Set()}},[])
  const setDetail=(id:string,value:ChatDetail)=>{const next={...detailRows.current,[id]:value};detailRows.current=next;setDetails(next)}
  const observeBrowserTrace=(trace:W.ProjectAssistantTrace)=>setObservedBrowserTraces(old=>({...old,[trace.turn_id]:trace}))
  const settlePermission=(permission:W.ProjectAssistantPermissionOffer)=>applyPermissionEvent(rows.current,permission)
  const collection=useCallback((mode:ChatCollection,cursor="")=>readCollection(lent.current!,rows.current,mode,cursor),[lent])
  const refreshCollections=(modes:ChatCollection[])=>refreshChatCollections(modes,pendingCollections.current,lent.current!.collectionBusy.current,collection,lent.current!.valid,mode=>{if(mode==="permissions")setPermissionsFailed(true)})
  const detail=(kind:"permission"|"trace",id:string,reference:string,quiet=false)=>readDetail(lent.current!,rows.current,kind,id,reference,quiet)
  const readTraceDetail=(row:W.ProjectAssistantReadTraceSummary)=>{
    if(requestedTraceReferences.current.get(row.id)===row.detail_cursor&&detailRows.current[row.id])return Promise.resolve(true)
    const pending=traceDetailReads.current.get(row.detail_cursor)
    if(pending)return pending
    const read=detail("trace",row.id,row.detail_cursor,true).finally(()=>traceDetailReads.current.delete(row.detail_cursor))
    traceDetailReads.current.set(row.detail_cursor,read)
    return read
  }
  const readTracePreview=(row:W.ProjectAssistantReadTraceSummary,signal:AbortSignal)=>{
    const read=traceDetailTail.current.then(async()=>{
      if(!signal.aborted&&traceRows.current.some(candidate=>candidate.detail_cursor===row.detail_cursor))return readTraceDetail(row)
    })
    traceDetailTail.current=read.then(()=>{},()=>{})
    return read
  }
  const readPermissionDetails=(id:string,reference:string)=>{
    const read=permissionDetailTail.current.then(async()=>await detail("permission",id,reference,true)===true)
    permissionDetailTail.current=read.then(()=>{},()=>{})
    return read
  }
  // Summaries contain no tool name. Read tool details serially within the existing
  // bounded collection; leave thoughts and reply text behind the explicit Details action.
  // effect-exception(other): Serial background trace-detail reads into refs, sharing one chain with the explicit Details action.
  useEffect(()=>{
    if(recoveryRequired||!botBrowserSupported(source))return
    const reader=lent.current!
    let cancelled=false
    traceDetailTail.current=traceDetailTail.current.then(async()=>{
      for(const row of traceSummaries){
        if(cancelled||reader.recovery.current)return
        const value=detailRows.current[row.id]
        if(!toolTraceCategory(row.category)||backgroundTraceReferences.current.get(row.id)===row.detail_cursor||requestedTraceReferences.current.get(row.id)===row.detail_cursor||value&&"text" in value&&browserToolTrace(value))continue
        // A failed background read is retried only when the source supplies a
        // new reference, or through the person's explicit Details action.
        backgroundTraceReferences.current.set(row.id,row.detail_cursor)
        await readTraceDetail(row)
      }
    })
    return()=>{cancelled=true}
  },[traceSummaries,details,recoveryRequired,source])
  return {permissionsRead,permissionsFrontier,permissionsFailed,permissions,permissionRows,pendingEventApprovals,observedBrowserTraces,traceSummaries,traceRows,details,detailRows,permissionMore,traceMore,
    clear,restartCursors,setDetail,observeBrowserTrace,settlePermission,collection,refreshCollections,readTraceDetail,readTracePreview,readPermissionDetails}
}
