import { useEffect, useRef, type RefObject } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { seenThrough } from "./read-position"
import { canMarkConversationRead, markConversationRead } from "./conversation-read"
import type { Cell } from "./chat-reader"
import { errorCode } from "./client"

export interface ReadCursorInput {
  /** A background thread has no read cursor of its own. */
  thread: boolean
  scroll: RefObject<HTMLDivElement|null>
  currentData: Cell<W.ProjectAssistantGetResponse|null>
  readerID: string|undefined
  valid: () => boolean
  recovering: () => boolean
  reads: Cell<Set<AbortController>>
  summary: W.ProjectAssistantBotSummary
  scope: {conversation_id:string;key:W.ProjectAssistantBotKey;project:W.ProjectAssistantProjectScope}
  source: SourceClient
  current: () => readonly SourceClient[]
  fail: (error:unknown)=>void
  onRead?: ()=>void
  /** Values whose change can bring new messages into view. */
  changed: readonly unknown[]
}

/**
 * Advances the conversation's read cursor to the newest message the person
 * can see: on scroll, on focus, and whenever `changed` does. One cursor
 * write is in flight at a time; a message that came into view meanwhile is
 * acknowledged when it settles.
 */
export function useReadCursor({thread,scroll,currentData,readerID,valid,recovering,reads,summary,scope,source,current,fail,onRead,changed}:ReadCursorInput) {
  const lastRead=useRef(0),reading=useRef(false)
  const markVisible=()=>{
    if(thread)return
    const el=scroll.current,d=currentData.current
    // A source the chat has not seen fresh refuses the write before sending it.
    if(!el||!d||!readerID||!valid()||recovering()||reading.current||!canMarkConversationRead(d.source)||!d.source.fresh||el.closest("[inert]")||document.visibilityState==="hidden"||!document.hasFocus())return
    const rect=el.getBoundingClientRect()
    const rows=[...el.querySelectorAll<HTMLElement>("[data-message-seq]")].map(row=>{const r=row.getBoundingClientRect();return{top:r.top,bottom:r.bottom,seq:Number(row.dataset.messageSeq)}})
    const saved=summary.read_cursor,seq=seenThrough(rows,rect.top,rect.bottom)
    const readSeq=saved.conversation_id===scope.conversation_id?saved.message_seq:0
    if(seq<=Math.max(lastRead.current,readSeq))return
    const control=new AbortController()
    let advanced=false
    reading.current=true;reads.current.add(control)
    void markConversationRead(source,current,scope,readerID,control.signal,seq).then(cursor=>{
      if(!valid()||control.signal.aborted)return
      lastRead.current=cursor.message_seq;onRead?.()
      advanced=true
    }).catch(error=>{
      // Acknowledging is housekeeping the person did not ask for: a machine that
      // did not answer, or whose answer was lost, is asked again on the next read or scroll.
      if(!control.signal.aborted&&!["pa_offline","pa_outcome_unknown"].includes(errorCode(error)))fail(error)
    }).finally(()=>{
      reading.current=false;reads.current.delete(control)
      // A newer message can enter the viewport while the preceding cursor is in flight.
      if(advanced)markVisible()
    })
  }
  // effect-exception(write): markVisible acknowledges the read cursor for messages in view.
  useEffect(()=>{markVisible()},changed)
  return markVisible
}
