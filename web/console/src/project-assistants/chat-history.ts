import type { RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { errorCode, failure } from "./client"
import { sameFence } from "./view-state"
import { mergeTimeline } from "./read-views"
import type { BotReadObservation } from "./read-observation"
import { chatInitialPageRows, type Cell, type ChatReader } from "./chat-reader"

export interface EarlierInput {
  source: SourceClient
  reader: ChatReader
  data: W.ProjectAssistantGetResponse|null
  /** The history cursor the newest snapshot or the last earlier page left. */
  cursor: string
  scroll: RefObject<HTMLDivElement|null>
  /** Cursors already read since the snapshot; a repeated one is a broken page chain. */
  historyCursors: Cell<Set<string>>
  timelineRef: Cell<W.ProjectAssistantReadViewItem[]>
  setTimeline: (rows:W.ProjectAssistantReadViewItem[])=>void
  setMore: (cursor:string)=>void
  setEarlierLoading: (loading:boolean)=>void
  prepareReadDisplay: (trace?:BotReadObservation)=>void
}

/**
 * Reads the page of history before the oldest shown message and keeps the
 * reader's place: the scroll offset grows by exactly what was added above.
 */
export async function readEarlier({source,reader,data,cursor,scroll,historyCursors,timelineRef,setTimeline,setMore,setEarlierLoading,prepareReadDisplay}:EarlierInput) {
  const captured=reader.headRef.current,capturedEpoch=reader.epoch.current
  if(!data||!cursor||!captured||reader.recovery.current||reader.collectionBusy.current.has("history"))return
  const control=new AbortController();reader.reads.current.add(control);reader.collectionBusy.current.set("history",control)
  const el=scroll.current,oldHeight=el?.scrollHeight??0,oldTop=el?.scrollTop??0
  setEarlierLoading(true)
  const trace=source.beginReadObservation?.("history",performance.now())
  let adopted=false
  try{
    const page=await reader.read(reader.request("history",cursor,source.browserRemote?chatInitialPageRows:undefined),control.signal,trace)
    if(!reader.valid()||control.signal.aborted||reader.epoch.current!==capturedEpoch||reader.recovery.current)return
    if(page.has_more&&historyCursors.current.has(page.next_cursor))throw failure("pa_invalid")
    if(!reader.headRef.current||!sameFence(captured.current_fence,reader.headRef.current.current_fence))return
    if(!sameFence(page.head.current_fence,captured.current_fence))throw failure("pa_stale_generation")
    historyCursors.current.add(cursor)
    const rows=mergeTimeline([timelineRef.current,page.items])
    prepareReadDisplay(trace);adopted=true;timelineRef.current=rows;setTimeline(rows)
    setMore(page.next_cursor)
    requestAnimationFrame(()=>{if(el&&reader.valid()&&reader.epoch.current===capturedEpoch)el.scrollTop=oldTop+el.scrollHeight-oldHeight})
  }catch(e){
    trace?.finish(control.signal.aborted?"abandoned":"refused",errorCode(e))
    if(!control.signal.aborted)reader.readFailed(e)
  }finally{
    if(!adopted)trace?.finish("abandoned")
    reader.reads.current.delete(control);if(reader.collectionBusy.current.get("history")===control)reader.collectionBusy.current.delete("history");if(reader.valid())setEarlierLoading(false)
  }
}
