import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { useRead } from "../reads/hooks"
import { MAX_FIND_PAGES, MESSAGE_SEARCH_DELAY_MS, searchableQuery } from "./message-search"
import { botIdentity } from "./view-state"
import type { Words } from "./words"

/** What the roster's chat result asks one Bot's chat to show. */
export interface FindRequest {bot:string;query:string;message:string;nonce:number}

// The one outstanding roster request. The chat it names takes it when drawn
// and spends it when find closes or the chat goes away, so opening that Bot
// again later does not reopen an old search.
let pending:FindRequest|null=null
const listeners=new Set<()=>void>()
const changed=()=>listeners.forEach(listener=>listener())
const subscribe=(listener:()=>void)=>{listeners.add(listener);return ()=>{listeners.delete(listener)}}
export function requestFind(key:W.ProjectAssistantBotKey,query:string,message:string) {
  pending={bot:botIdentity(key),query,message,nonce:(pending?.nonce??0)+1};changed()
}
function spendFind(nonce:number) {if(pending?.nonce===nonce){pending=null;changed()}}

const HIGHLIGHT="pa-chat-find"
const CURRENT="pa-chat-find-current"

type HighlightRegistry={set(name:string,value:unknown):void;delete(name:string):void}
type HighlightConstructor=new(...ranges:Range[])=>unknown
const highlights=()=>(globalThis.CSS as unknown as {highlights?:HighlightRegistry}|undefined)?.highlights
const HighlightClass=()=>(globalThis as unknown as {Highlight?:HighlightConstructor}).Highlight

/** Marks every term inside one chat row, where the browser can draw highlights. */
function markTerms(row:Element|null,terms:readonly string[]) {
  const registry=highlights(),Make=HighlightClass()
  if(!registry||!Make)return
  registry.delete(HIGHLIGHT)
  if(!row||!terms.length)return
  const fold=(s:string)=>s.replace(/[A-Z]/g,c=>c.toLowerCase())
  const wanted=terms.map(fold).filter(Boolean),ranges:Range[]=[]
  const walker=document.createTreeWalker(row,NodeFilter.SHOW_TEXT)
  for(let node=walker.nextNode();node&&ranges.length<200;node=walker.nextNode()){
    const text=fold(node.textContent??"")
    for(const term of wanted){
      for(let at=text.indexOf(term);at>=0&&ranges.length<200;at=text.indexOf(term,at+term.length)){
        const range=document.createRange();range.setStart(node,at);range.setEnd(node,at+term.length);ranges.push(range)
      }
    }
  }
  registry.set(HIGHLIGHT,new Make(...ranges))
}

/**
 * Centres one row in the chat's own scroller. scrollIntoView also scrolls
 * every clipped ancestor, which slid the whole chat pane sideways.
 */
function centreRow(viewport:HTMLElement,row:HTMLElement) {
  const box=viewport.getBoundingClientRect(),at=row.getBoundingClientRect()
  const offset=at.top-box.top+viewport.scrollTop
  viewport.scrollTop=at.height>=viewport.clientHeight?offset-8:offset-(viewport.clientHeight-at.height)/2
}

function clearMarks(scroll:HTMLElement|null) {
  highlights()?.delete(HIGHLIGHT)
  scroll?.querySelectorAll(`.${CURRENT}`).forEach(el=>el.classList.remove(CURRENT))
}

/**
 * Find in one Bot's chat: the daemon searches the whole current conversation,
 * and each step loads earlier history until that message is on screen.
 */
export function ChatFind({source,botID,request,scroll,reveal,onClose,w}:{
  source:SourceClient;botID:string;request?:FindRequest
  scroll:{current:HTMLElement|null}
  reveal:(id:string,signal:AbortSignal)=>Promise<Element|null>
  onClose:()=>void;w:Words
}) {
  const [query,setQuery]=useState(request?.query??"")
  const [step,setStep]=useState<{index:number;nonce:number}>({index:-1,nonce:0})
  const input=useRef<HTMLInputElement>(null)
  const text=searchableQuery(query)
  const searchKey=text&&source.canMessageSearch?.()?JSON.stringify([source.machineID,source.authorizationRevision,botID,text]):null
  const found=useRead<W.ProjectAssistantMessageSearchResponse>(searchKey,signal=>source.messageSearch!(text??"",botID,signal),{delayMs:request&&text===searchableQuery(request.query)?0:MESSAGE_SEARCH_DELAY_MS})
  const hits=found.status==="ready"?found.data?.bots[0]?.hits??[]:[]
  const terms=found.data?.terms??[]
  // The roster opened this chat at one match; otherwise start at the newest.
  const wanted=request&&text===searchableQuery(request.query)?hits.findIndex(hit=>hit.message_id===request.message):-1
  const index=step.index>=0&&step.index<hits.length?step.index:wanted>=0?wanted:hits.length?0:-1
  const hit=index>=0?hits[index]:undefined
  const shown=useRead<boolean>(hit&&searchKey?JSON.stringify([searchKey,hit.message_id,step.nonce,request?.nonce??0]):null,async signal=>{
    clearMarks(scroll.current)
    const row=await reveal(hit!.message_id,signal)
    if(signal.aborted)return false
    row?.classList.add(CURRENT)
    markTerms(row,terms)
    return !!row
  })
  useEffect(()=>{input.current?.focus({preventScroll:true})},[])
  useEffect(()=>()=>clearMarks(scroll.current),[scroll])
  const move=(by:number)=>{if(hits.length)setStep(old=>({index:((index<0?0:index)+by+hits.length)%hits.length,nonce:old.nonce+1}))}
  const status=!text?"":found.status==="loading"?w.findSearching:found.status==="failed"?w.findFailed:!hits.length?w.findNone
    :w.findPosition.replace("{index}",String(index+1)).replace("{count}",String(hits.length)+(found.data?.truncated?"+":""))
  return <div className="pa-chat-find" role="search">
    <label className="pa-search">
      <svg className="pa-search-icon" viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="6.5" cy="6.5" r="4.5"/><path d="M10 10l3.5 3.5"/></svg>
      <input ref={input} type="search" value={query} placeholder={w.findPlaceholder} aria-label={w.findPlaceholder}
        onChange={e=>{setQuery(e.target.value);setStep(old=>({index:-1,nonce:old.nonce+1}))}}
        onKeyDown={e=>{if(e.key==="Enter"){e.preventDefault();move(e.shiftKey?-1:1)}else if(e.key==="Escape"){e.preventDefault();onClose()}}}/>
      {status&&<span className="pa-chat-find-status" role="status">{status}</span>}
    </label>
    {/* Matches arrive newest first, so "previous" (up) is an older message. */}
    <button type="button" className="pa-circle" aria-label={w.findPrevious} title={w.findPrevious} disabled={hits.length<2} onClick={()=>move(1)}>
      <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3.5 10 8 5.5 12.5 10"/></svg></button>
    <button type="button" className="pa-circle" aria-label={w.findNext} title={w.findNext} disabled={hits.length<2} onClick={()=>move(-1)}>
      <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3.5 6 8 10.5 12.5 6"/></svg></button>
    <button type="button" className="pa-circle" aria-label={w.findClose} title={w.findClose} onClick={onClose}>
      <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M4 4l8 8M12 4L4 12"/></svg></button>
    {shown.status==="ready"&&shown.data===false&&<p className="pa-chat-find-note" role="status">{w.findNotLoaded}</p>}
  </div>
}

/** Find's header button and its bar, for one Bot's chat. */
export function useChatFind({source,bot,thread,scroll,more,earlier,followingRef,setFollowing,w}:{
  source:SourceClient;bot:W.ProjectAssistantBotKey;thread:boolean;scroll:{current:HTMLElement|null}
  more:string;earlier:()=>Promise<unknown>;followingRef:{current:boolean};setFollowing:(following:boolean)=>void;w:Words
}):{button:ReactNode;panel:ReactNode} {
  const request=useSyncExternalStore(subscribe,()=>pending)
  const mine=request?.bot===botIdentity(bot)?request:undefined
  const [open,setOpen]=useState(false)
  const paging=useRef({more,earlier});paging.current={more,earlier}
  useEffect(()=>()=>{if(mine)spendFind(mine.nonce)},[mine])
  if(thread||!source.canMessageSearch?.())return {button:null,panel:null}
  const shown=open||!!mine
  const close=()=>{setOpen(false);if(mine)spendFind(mine.nonce)}
  // A match may be older than the loaded pages: read earlier history, a page
  // at a time, until its row is drawn.
  const reveal=async(id:string,signal:AbortSignal)=>{
    for(let pages=0;pages<=MAX_FIND_PAGES&&!signal.aborted;pages++){
      await new Promise(done=>requestAnimationFrame(done))
      const viewport=scroll.current,row=viewport?.querySelector<HTMLElement>(`[data-message-id="${CSS.escape(id)}"]`)
      if(viewport&&row){
        followingRef.current=false;setFollowing(false);centreRow(viewport,row)
        // Pictures and late rows above it can still move the row: centre it
        // again once the chat has settled.
        await new Promise(done=>setTimeout(done,250))
        if(!signal.aborted&&row.isConnected)centreRow(viewport,row)
        return row
      }
      if(!paging.current.more)return null
      await paging.current.earlier()
    }
    return null
  }
  return {
    button:<button type="button" className="pa-circle pa-chat-find-toggle" aria-label={w.findInChat} title={w.findInChat} aria-pressed={shown} onClick={()=>shown?close():setOpen(true)}>
      <svg viewBox="0 0 16 16" width="17" height="17" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="6.5" cy="6.5" r="4.5"/><path d="M10 10l3.5 3.5"/></svg></button>,
    panel:shown&&<ChatFind key={mine?.nonce??"find"} source={source} botID={bot.bot_id} request={mine} scroll={scroll} reveal={reveal} onClose={close} w={w}/>,
  }
}
