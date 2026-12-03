import { useCallback, useEffect, useRef, useState, type DragEvent } from "react"
import { droppedFiles, type DroppedFiles } from "../session/file-drop.js"
import type { Words } from "./words"

/** What decides whether a file dragged over the chat can land. */
export interface ChatDropState {
  thread: boolean
  canAttach: boolean
  canInput: boolean
  offline: boolean
  readOnly: boolean
  busy: boolean
  /** Attachments can be added now; a drop is ignored otherwise. */
  accepting: boolean
}

export function fileDrag(transfer:DataTransfer) {
  return Array.from(transfer.types).includes("Files")||transfer.files.length>0
}

/** Why a file drag cannot land here, in the person's words; "" when it can. */
export function dropRefusal(state:ChatDropState,transfer:DataTransfer,w:Words) {
  if(state.thread)return w.dropBlockedThread
  if(!state.canAttach&&!state.canInput)return w.dropBlockedUnavailable
  if(state.offline)return w.dropBlockedOffline
  if(state.readOnly)return w.dropBlockedReadOnly
  if(state.busy)return w.dropBlockedBusy
  // Browsers expose each dragged file's type before the drop; an empty type is decided by name on drop.
  if(!state.canInput&&Array.from(transfer.items??[]).some(item=>item.kind==="file"&&!!item.type&&!item.type.startsWith("image/")))return w.dropBlockedImagesOnly
  return ""
}

/**
 * The chat's file drop target: handlers for its surface and the overlay state.
 * Dropped files go to `attach`; a drop holding folders also calls `folders`, which adds their paths.
 */
export function useChatFileDrop(state:ChatDropState,w:Words,attach:(files:File[])=>void,folders:(drop:DroppedFiles)=>void) {
  const [dropTarget,setDropTarget]=useState<{refusal:string}|null>(null),dragDepth=useRef(0)
  const showDropTarget=(transfer:DataTransfer)=>{const refusal=dropRefusal(state,transfer,w);setDropTarget(old=>old?.refusal===refusal?old:{refusal});return refusal}
  const endFileDrag=useCallback(()=>{dragDepth.current=0;setDropTarget(null)},[])
  useEffect(()=>{
    if(!dropTarget)return
    // A drag dropped elsewhere on the page or cancelled with Esc may not send the chat its last dragleave.
    const key=(e:KeyboardEvent)=>{if(e.key==="Escape")endFileDrag()}
    window.addEventListener("drop",endFileDrag,true);window.addEventListener("dragend",endFileDrag,true);window.addEventListener("keydown",key,true)
    return ()=>{window.removeEventListener("drop",endFileDrag,true);window.removeEventListener("dragend",endFileDrag,true);window.removeEventListener("keydown",key,true)}
  },[dropTarget,endFileDrag])
  const dropFiles=(event:DragEvent<HTMLDivElement>)=>{
    const transfer=event.dataTransfer
    if(!fileDrag(transfer))return
    event.preventDefault()
    if(state.thread||!state.accepting)return
    // The drag data expires with the event, so the folder names are read before anything waits.
    const drop=droppedFiles(transfer),names=new Set(drop.directories)
    const selected=Array.from(transfer.files)
    const files=(selected.length?selected:Array.from(transfer.items??[]).flatMap(item=>{const file=item.getAsFile();return file?[file]:[]})).filter(file=>!names.has(file.name))
    if(files.length||!names.size)attach(files)
    if(names.size)folders(drop)
  }
  const dragHandlers={
    onDragEnter:(e:DragEvent<HTMLDivElement>)=>{if(!fileDrag(e.dataTransfer))return;e.preventDefault();dragDepth.current++;showDropTarget(e.dataTransfer)},
    onDragOver:(e:DragEvent<HTMLDivElement>)=>{if(!fileDrag(e.dataTransfer))return;e.preventDefault();e.dataTransfer.dropEffect=showDropTarget(e.dataTransfer)?"none":"copy"},
    // Moving between children sends enter before leave, so the count never reaches zero mid-chat.
    onDragLeave:(e:DragEvent<HTMLDivElement>)=>{if(!fileDrag(e.dataTransfer)||dragDepth.current===0)return;if(--dragDepth.current===0)setDropTarget(null)},
    onDrop:(e:DragEvent<HTMLDivElement>)=>{endFileDrag();dropFiles(e)},
  }
  return {dropTarget,dragHandlers}
}

export function ChatDropTarget({refusal,canInput,w}:{refusal:string;canInput:boolean;w:Words}) {
  return <div className="pa-drop-target" data-refused={refusal?true:undefined} role="status" aria-live="polite">
    <div className="pa-drop-target-label">
      <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{refusal?<><circle cx="12" cy="12" r="8.5"/><path d="M6 6l12 12"/></>:<><path d="M12 15V4"/><path d="M7.5 8.5L12 4l4.5 4.5"/><path d="M5 14v4.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V14"/></>}</svg>
      <strong>{refusal?w.dropBlocked:canInput?w.dropAttach:w.dropAttachImages}</strong>
      <span>{refusal||w.dropAttachHint}</span>
    </div>
  </div>
}
