import {useLayoutEffect,useRef,useState,type KeyboardEventHandler,type ReactNode} from "react"
import {afterSurfaceExit} from "./surface-motion"
import "./artifact-workspace.css"

export function WorkspaceDialog({name,className,onClose,onEscape,onKeyDown,children}:{
  name:string;className?:string;onClose:()=>void;onEscape?:()=>boolean
  onKeyDown?:KeyboardEventHandler<HTMLDialogElement>;children:(close:()=>void)=>ReactNode
}) {
  const dialog=useRef<HTMLDialogElement>(null)
  const action=useRef(onClose)
  action.current=onClose
  const [closing,setClosing]=useState(false)
  useLayoutEffect(()=>{
    const node=dialog.current,opener=document.activeElement
    node?.showModal()
    node?.querySelector<HTMLButtonElement>("header > button")?.focus()
    return()=>{
      node?.close()
      if(opener instanceof HTMLElement&&opener.isConnected)opener.focus({preventScroll:true})
    }
  },[])
  useLayoutEffect(()=>{
    if(closing&&dialog.current)return afterSurfaceExit(dialog.current,()=>action.current())
  },[closing])
  return <dialog ref={dialog} className={["pa-artifact-workspace",className].filter(Boolean).join(" ")}
    data-closing={closing||undefined} inert={closing} aria-label={name} onKeyDown={onKeyDown}
    onCancel={event=>{
      event.preventDefault()
      if(onEscape?.()!==false)setClosing(true)
    }}>
    {children(()=>setClosing(true))}
  </dialog>
}
