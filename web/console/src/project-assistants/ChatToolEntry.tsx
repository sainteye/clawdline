import type {ReactNode} from "react"
import "./chat-tool-entry.css"

export type ChatToolEntryState = {
  label:string
  icon:ReactNode
  badge?:ReactNode
  running:boolean
  onOpen:()=>void
}

export function ChatToolEntry({entry}:{entry:ChatToolEntryState|undefined}) {
  if(!entry)return null
  return <button type="button" className="pa-circle pa-chat-tool-entry" aria-label={entry.label} title={entry.label}
    data-running={entry.running||undefined} onClick={entry.onOpen}>
    {entry.icon}{entry.badge&&<span aria-hidden="true">{entry.badge}</span>}
  </button>
}
