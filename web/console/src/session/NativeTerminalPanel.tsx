import { useEffect, useRef, useState } from "react"
import type { NativeTerminalFrame, SessionRow } from "@clawdline/contract"
import { client } from "../client.js"
import { catalogWord } from "../catalog.js"
import { pressKey } from "../press-key.js"
import { pendingSends } from "./send.js"
import { nativeTerminalCommand } from "./native-terminal-command.js"
import { assistantLabel } from "./antigravity-ui.js"
import { paintGrid } from "./screen-runtime.ts"
import { FOLLOW_MS } from "./transcript-follow.js"
import "./native-terminal.css"
import { useEvery } from "../reads/hooks.js"

const word = (key: string) => catalogWord("nativeTerminal",key)
const keys = [["up","↑"],["down","↓"],["left","←"],["right","→"],["enter","Enter"],["escape","Esc"],["tab","Tab"],["shift+tab","Shift+Tab"],["backspace","⌫"],["delete","Delete"],["home","Home"],["end","End"],["pageup","PgUp"],["pagedown","PgDn"]] as const
export const hardware:Record<string,string> = {ArrowUp:"up",ArrowDown:"down",ArrowLeft:"left",ArrowRight:"right",Enter:"enter",Escape:"escape",Tab:"tab",Backspace:"backspace",Delete:"delete",Home:"home",End:"end",PageUp:"pageup",PageDown:"pagedown"}

/**
 * Reading and operating the Session's own foreground CLI: its screen, read
 * every FOLLOW_MS while open, and one input at a time bound to the frame it
 * was typed against (`expect`), so a screen that moved refuses the keystroke.
 * The Terminal panel and the sign-in guide (`SignInGuide.tsx`) share it.
 */
export type NativeInputResult = "took" | "refused" | "unknown"

export function useNativeTerminal(row:SessionRow|null,open:boolean,focus?:{current:HTMLElement|null},onFrame?:(frame:NativeTerminalFrame)=>void) {
 const [frame,setFrame] = useState<NativeTerminalFrame|null>(null)
 const [draft,setDraft] = useState("")
 const frameSeen = useRef(onFrame); frameSeen.current=onFrame
 const [busy,setBusy] = useState(false)
 const [blocked,setBlocked] = useState(false)
 const [failure,setFailure] = useState("")
 const epoch = useRef(0)
 const working = useRef(false)
 const reading = useRef(false)
 const held = useRef<NativeTerminalFrame|null>(null)
 const id=row?.id||""
 const destination = useRef(id); destination.current=id

 const read = async (acknowledge=false) => {
  if (!open || !id || reading.current || working.current) return
  const mine=epoch.current;reading.current=true
  try {
   const next=await client.nativeTerminal(id)
   if(mine!==epoch.current || destination.current!==id) return
   if(typeof next.expect!=="string" || !/^[a-f0-9]{64}$/.test(next.expect) || typeof next.text!=="string") throw Error("invalid_frame")
   held.current=next;setFrame(next)
   frameSeen.current?.(next)
   // A delivered slash command has a visible native continuation now; it need
   // not invent a user transcript turn. Uncertain sends retain their receipt.
   for (const card of pendingSends.of(id)) {
    if (card.state === "accepted" && nativeTerminalCommand(card.text,row?.assistant,row?.backend,card.pictures.length)) pendingSends.dismiss(card.token)
   }
   if(acknowledge){setBlocked(false);setFailure("")}
  } catch(error) {
   if(mine!==epoch.current)return
   held.current=null;setFrame(null);setBlocked(true)
   setFailure(word("unavailable")+" ("+String((error as {code?:string}).code||"unanswered")+")")
  } finally {if(mine===epoch.current)reading.current=false}
 }
 // effect-exception(edited-state): Frame reads share an epoch with the person's key and text input writes, which read again after each write and drop older frames.
 useEffect(()=>{
  epoch.current++;reading.current=false;working.current=false;held.current=null
  setFrame(null);setDraft("");setBusy(false);setBlocked(false);setFailure("")
  if(!open || !id)return
  void read()
  focus?.current?.focus({preventScroll:true})
  return()=>{epoch.current++}
 },[open,id,row?.execution_generation])
 useEvery(FOLLOW_MS,()=>void read(),open&&!!id)

 /**
  * What became of one input, once the screen was read again: "took" (the CLI
  * took it), "refused" (nothing was written: not sent, or the screen had moved)
  * or "unknown" (it may have been written).
  */
 const input=async (fields:{key:string}|{text:string}):Promise<NativeInputResult>=>{
  const before=held.current
  if(!open||!id||!before||working.current||blocked)return "refused"
  const mine=++epoch.current;reading.current=false;working.current=true;setBusy(true)
  let result:NativeInputResult="unknown"
  try {
   await client.nativeTerminalInput(id,{expect:before.expect,...fields},pressKey("native-terminal"))
   if(mine===epoch.current)result="took"
  } catch(error) {
   if(mine!==epoch.current)return "unknown"
   setBlocked(true)
   const code=String((error as {code?:string}).code||"unanswered")
   if(code==="input_moved")result="refused"
   setFailure(word(code==="input_moved"?"changed":"uncertain")+" ("+code+")")
  } finally {
   if(mine===epoch.current){working.current=false;setBusy(false);await read()}
  }
  return result
 }
 return {frame,busy,blocked,failure,reading,read,input,draft,setDraft}
}

/** The existing foreground CLI; no new shell, replayed input or implicit Enter. */
export function NativeTerminalPanel({row,open,onClose}:{row:SessionRow|null;open:boolean;onClose:()=>void}) {
 const region = useRef<HTMLPreElement>(null)
 const {frame,busy,blocked,failure,reading,read,input,draft,setDraft} = useNativeTerminal(row,open,region)
 const disabled=!frame||busy||blocked
 return <section className="panel-view native-terminal" id="native-terminal" hidden={!open} aria-labelledby="native-terminal-title">
  <header className="panel-view-head">
   <h2 id="native-terminal-title">{word("title")}</h2>
   <span>{assistantLabel(row?.assistant)}</span>
   <button type="button" className="chip" onClick={onClose}>{word("back")}</button>
  </header>
  <pre ref={region} className="native-terminal-grid" tabIndex={0} aria-label={word("screen")} onKeyDown={event=>{
   if(event.nativeEvent.isComposing||event.altKey||event.ctrlKey||event.metaKey)return
   const key=event.key==="Tab"&&event.shiftKey?"shift+tab":hardware[event.key]
   if(!key)return
   event.preventDefault();event.stopPropagation();void input({key})
  }} {...(frame?.styled ? {dangerouslySetInnerHTML:{__html:paintGrid(frame.styled)}} : {children:frame?.text||word("loading")})} />
  <div className="native-terminal-controls">
   <p>{word("hint")}</p>
   {failure&&<p role="alert">{failure}</p>}
   <button type="button" className="chip" disabled={busy||reading.current} onClick={()=>void read(true)}>{word("refresh")}</button>
   <div className="native-terminal-keys" aria-label={word("keys")}>
    {keys.map(([key,label])=><button key={key} type="button" className="chip" data-native-key={key} disabled={disabled} onClick={()=>void input({key})}>{label}</button>)}
   </div>
   <form onSubmit={event=>{event.preventDefault();const sent=draft;if(sent)void input({text:sent}).then(result=>{if(result==="took")setDraft(now=>now===sent?"":now)})}}>
    <input aria-label={word("text")} value={draft} onChange={event=>setDraft(event.target.value)} disabled={busy||blocked} />
    <button type="submit" className="chip" disabled={disabled||!draft}>{busy?word("sending"):word("type")}</button>
   </form>
  </div>
 </section>
}
