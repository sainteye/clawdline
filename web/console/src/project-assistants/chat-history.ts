import type { RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { errorCode, failure } from "./client"
import { sameFence, type ViewState } from "./view-state"
import { mergeTimeline } from "./read-views"
import type { BotReadObservation } from "./read-observation"
import { chatInitialPageRows, type Cell, type ChatReader } from "./chat-reader"
import type { ChatSessionStore } from "./chat-session-store"
import { useEarlierHistoryScroll } from "./useEarlierHistoryScroll"

export interface EarlierInput {
  source: SourceClient
  reader: ChatReader
  data: W.ProjectAssistantGetResponse|null
  /** The history cursor the newest snapshot or the last earlier page left. */
  cursor: string
  /** Cursors already read since the snapshot; a repeated one is a broken page chain. */
  historyCursors: Cell<Set<string>>
  timelineRef: Cell<W.ProjectAssistantReadViewItem[]>
  applyEarlier: (rows:W.ProjectAssistantReadViewItem[],nextCursor:string)=>void
  setEarlierLoading: (loading:boolean)=>void
  prepareReadDisplay: (trace?:BotReadObservation)=>void
}

/**
 * Reads the page of history before the oldest shown message; the caller
 * captures and restores the reading anchor synchronously around `applyEarlier`.
 */
export async function readEarlier({source,reader,data,cursor,historyCursors,timelineRef,applyEarlier,setEarlierLoading,prepareReadDisplay}:EarlierInput) {
  const captured=reader.headRef.current,capturedEpoch=reader.epoch.current
  if(!data||!cursor||!captured||reader.recovery.current||reader.collectionBusy.current.has("history"))return
  const control=new AbortController();reader.reads.current.add(control);reader.collectionBusy.current.set("history",control)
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
    prepareReadDisplay(trace);adopted=true;applyEarlier(rows,page.next_cursor)
  }catch(e){
    trace?.finish(control.signal.aborted?"abandoned":"refused",errorCode(e))
    if(!control.signal.aborted)reader.readFailed(e)
  }finally{
    if(!adopted)trace?.finish("abandoned")
    reader.reads.current.delete(control);if(reader.collectionBusy.current.get("history")===control)reader.collectionBusy.current.delete("history");if(reader.valid())setEarlierLoading(false)
  }
}

export interface ChatEarlierHistoryOptions {
  source: SourceClient
  reader: RefObject<ChatReader|null>
  data: W.ProjectAssistantGetResponse|null
  more: string
  earlierLoading: boolean
  error: string
  recoveryRequired: boolean
  draftKey: string
  timeline: readonly W.ProjectAssistantReadViewItem[]
  scroll: RefObject<HTMLDivElement|null>
  historyCursors: Cell<Set<string>>
  session: ChatSessionStore
  followingRef: Cell<boolean>
  setFollowing: (following:boolean)=>void
  setEarlierLoading: (loading:boolean)=>void
  view: ViewState
  prepareReadDisplay: (trace?:BotReadObservation)=>void
}

/** Wires automatic top-scroll loading and exact anchor restoration for a Bot chat. */
export function useChatEarlierHistory(options: ChatEarlierHistoryOptions): () => Promise<void> {
  const earlier = () => readEarlier({
    source: options.source,
    reader: options.reader.current!,
    data: options.data,
    cursor: options.more,
    historyCursors: options.historyCursors,
    timelineRef: options.session.timelineRef,
    applyEarlier: (rows, nextCursor) => {
      earlierScroll.captureBeforePrepend()
      options.followingRef.current = false
      options.session.prependTimeline(rows, nextCursor)
    },
    setEarlierLoading: options.setEarlierLoading,
    prepareReadDisplay: options.prepareReadDisplay,
  })
  const earlierScroll = useEarlierHistoryScroll({
    scroll: options.scroll,
    active: !!options.data,
    hasMore: !!options.more,
    loading: options.earlierLoading,
    paused: !!options.error || options.recoveryRequired || !options.data,
    resetKey: options.draftKey,
    contentKey: options.timeline,
    anchorAttr: "data-message-id",
    onLoadEarlier: () => void earlier(),
    onRestored: (position) => {
      options.followingRef.current = position.following
      options.setFollowing(position.following)
      options.view.position.set(options.draftKey, position)
    },
  })
  return earlier
}
