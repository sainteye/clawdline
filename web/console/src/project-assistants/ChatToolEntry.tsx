import {useEffect,useId,useRef,useState,type ReactNode} from "react"
import type {Words} from "./words"
import "./chat-tool-entry.css"

/** One Bot tool's entry in the chat header. count is what waits for the person
 *  (it adds into the toolbox badge); badge overrides how this tool shows it. */
export type ChatToolEntryState = {
  id:string
  name:string
  label:string
  icon:ReactNode
  count:number
  badge?:ReactNode
  running:boolean
  onOpen:()=>void
}

export function ChatToolEntry({entry}:{entry:ChatToolEntryState|undefined}) {
  if(!entry)return null
  const badge=entry.badge??(entry.count>0?entry.count:undefined)
  return <button type="button" className="pa-circle pa-chat-tool-entry" aria-label={entry.label} title={entry.label}
    data-tool={entry.id} data-running={entry.running||undefined} onClick={entry.onOpen}>
    {entry.icon}{badge!==undefined&&<span aria-hidden="true">{badge}</span>}
  </button>
}

/** The header shows nothing without an enabled tool, the tool itself when one
 *  is enabled, and one toolbox whose menu lists every tool when several are. */
export function ChatToolEntries({entries,w}:{entries:readonly ChatToolEntryState[];w:Pick<Words,"chatTools"|"chatToolsCount">}) {
  if(entries.length===0)return null
  if(entries.length===1)return <ChatToolEntry entry={entries[0]}/>
  return <ChatToolbox entries={entries} w={w}/>
}

function ChatToolbox({entries,w}:{entries:readonly ChatToolEntryState[];w:Pick<Words,"chatTools"|"chatToolsCount">}) {
  const [open,setOpen]=useState(false)
  const root=useRef<HTMLDivElement>(null),button=useRef<HTMLButtonElement>(null)
  const menuID=useId()
  const total=entries.reduce((sum,entry)=>sum+entry.count,0)
  const running=entries.some(entry=>entry.running)
  const label=total>0?w.chatToolsCount.replace("{count}",String(total)):w.chatTools
  useEffect(()=>{
    if(!open)return
    const outside=(event:PointerEvent)=>{if(!root.current?.contains(event.target as Node))setOpen(false)}
    document.addEventListener("pointerdown",outside)
    root.current?.querySelector<HTMLButtonElement>("[role=menuitem]")?.focus()
    return ()=>document.removeEventListener("pointerdown",outside)
  },[open])
  const choose=(entry:ChatToolEntryState)=>{setOpen(false);entry.onOpen()}
  return <div ref={root} className="pa-chat-toolbox" onKeyDown={event=>{
    if(event.key==="Escape"&&open){event.stopPropagation();setOpen(false);button.current?.focus()}
    if(!open||(event.key!=="ArrowDown"&&event.key!=="ArrowUp"))return
    event.preventDefault()
    const items=[...root.current?.querySelectorAll<HTMLButtonElement>("[role=menuitem]")??[]]
    const at=items.indexOf(document.activeElement as HTMLButtonElement)
    items[(at+(event.key==="ArrowDown"?1:-1)+items.length)%items.length]?.focus()
  }}>
    <button ref={button} type="button" className="pa-circle pa-chat-tool-entry" aria-label={label} title={label}
      aria-haspopup="menu" aria-expanded={open} aria-controls={open?menuID:undefined} data-tool="toolbox"
      data-running={running||undefined} onClick={()=>setOpen(value=>!value)}>
      <ToolboxIcon/>{total>0&&<span aria-hidden="true">{total}</span>}
    </button>
    {open&&<div id={menuID} role="menu" aria-label={w.chatTools} className="pa-chat-tool-menu">
      {entries.map(entry=>{
        const badge=entry.badge??(entry.count>0?entry.count:undefined)
        return <button key={entry.id} type="button" role="menuitem" data-tool={entry.id} aria-label={entry.label} onClick={()=>choose(entry)}>
          <span className="pa-chat-tool-menu-icon" data-running={entry.running||undefined}>{entry.icon}</span>
          <span className="pa-chat-tool-menu-name">{entry.name}</span>
          {badge!==undefined&&<span className="pa-chat-tool-menu-badge" aria-hidden="true">{badge}</span>}
        </button>
      })}
    </div>}
  </div>
}

function ToolboxIcon() {
  return <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M3 8.5h14v7.5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z"/><path d="M7 8.5V5.5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v3"/><path d="M3 12h5.5M11.5 12H17"/><path d="M8.5 11h3v2h-3z"/>
  </svg>
}
