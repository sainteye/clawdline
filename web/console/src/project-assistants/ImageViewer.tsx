import {useEffect,useRef,useState,type ReactNode} from "react"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {errorCode} from "./client"
import {loadOutput} from "./outputs"
import {useModalBackdrop} from "../modal-backdrop.js"
import {identityOf,useRead} from "../reads/hooks.js"
import {ImageZoomStage} from "../ui/ImageZoomStage"
import type {Words} from "./words"

/** Shared full-screen zoomable picture dialog for Bot chat pictures and attachments. */
export function ImagePreviewDialog({title,url,w,canDownload,onDownload,onClose,children}:{title:string;url:string;w:Words;canDownload:boolean;onDownload:()=>void;onClose:()=>void;children?:ReactNode}) {
  const dialog=useRef<HTMLDivElement>(null)
  const close=useRef<HTMLButtonElement>(null)
  const backdrop=useModalBackdrop(onClose)
  useEffect(()=>{
    const opener=document.activeElement instanceof HTMLElement?document.activeElement:null
    close.current?.focus({preventScroll:true})
    return()=>{if(opener?.isConnected)opener.focus({preventScroll:true})}
  },[])
  useEffect(()=>{
    const onKeyDown=(e:KeyboardEvent)=>{
      if(e.defaultPrevented||e.isComposing)return
      if(e.key==="Escape"){
        e.preventDefault();e.stopPropagation();e.stopImmediatePropagation();onClose()
        return
      }
      if(e.key==="Tab"&&dialog.current){
        const focusable=[...dialog.current.querySelectorAll<HTMLElement>("button:not([disabled]),a[href],[tabindex]:not([tabindex='-1'])")]
          .filter(el=>el.getClientRects().length>0)
        if(!focusable.length){e.preventDefault();return}
        const first=focusable[0],last=focusable.at(-1)!
        const active=document.activeElement as HTMLElement|null
        if(!active||!dialog.current.contains(active)){e.preventDefault();(e.shiftKey?last:first).focus();return}
        if(e.shiftKey?active===first:active===last){e.preventDefault();(e.shiftKey?last:first).focus()}
      }
    }
    document.addEventListener("keydown",onKeyDown,true)
    return()=>document.removeEventListener("keydown",onKeyDown,true)
  },[onClose])
  return <div className="pa-output-scrim pa-image-viewer-scrim" {...backdrop}>
    <div ref={dialog} className="pa-image-viewer" role="dialog" aria-modal="true" aria-label={title}>
      <header>
        <h3>{title}</h3>
        <button type="button" disabled={!canDownload} onClick={onDownload}>{w.downloadFile}</button>
        <button type="button" ref={close} onClick={onClose}>{w.close}</button>
      </header>
      <ImageZoomStage url={url} alt={title} onClose={onClose}>{children}</ImageZoomStage>
    </div>
  </div>
}

/**
 * A Bot's shared picture, full size, as Codync's AttachmentViewer shows it:
 * the name and download beside close, and the picture itself. It opens on the
 * bytes the chat card already holds, so nothing is fetched again; only a tap
 * before the thumbnail arrived loads it, with a spinner rather than a file
 * transfer. The page disables pinch zoom, so the picture zooms itself with a
 * transform: pinch, double tap, ctrl/⌘ + wheel, trackpad pinch and + − 0 zoom,
 * and a drag moves it once it is zoomed in (see `ImageZoomStage`).
 */
export function ImageViewer({message,source,w,picture,thumb,onClose}:{message:W.ProjectAssistantMessage;source:SourceClient;w:Words;picture:Blob|null;thumb?:Blob|null;onClose:()=>void}) {
  const output=message.output!
  const [url,setURL]=useState("")
  // Load full original bytes when only a thumbnail (or nothing yet) is held.
  const loaded=useRead(picture?null:JSON.stringify([identityOf(source),message.fence.key,message.fence.conversation_id,message.id,output.id]),signal=>{
    const request={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:output.id,artifact_id:"",offset:0}
    return loadOutput(source,request,signal,()=>{},{expectedSHA256:output.sha256}).then(result=>source.current?.()!==false?result.blob:null)
  })
  const fullBlob=picture??loaded.data??null
  const shownBlob=fullBlob??thumb??null
  const error=!shownBlob&&loaded.status==="failed"&&!loaded.reading?errorCode(loaded.error):""
  useEffect(()=>{
    if(!shownBlob)return
    const made=URL.createObjectURL(shownBlob)
    setURL(made)
    return()=>{URL.revokeObjectURL(made);setURL("")}
  },[shownBlob])
  const save=()=>{
    if(!fullBlob||source.current?.()===false)return
    const href=URL.createObjectURL(fullBlob),a=document.createElement("a")
    a.href=href;a.download=output.name.replace(/[\/\\]/g,"_");a.click()
    setTimeout(()=>URL.revokeObjectURL(href),0)
  }
  return <ImagePreviewDialog title={output.name} url={url} w={w} canDownload={!!fullBlob} onDownload={save} onClose={onClose}>
    {error?<p role="alert">{w.outputFailed} ({error}) <button type="button" onClick={loaded.refresh}>{w.retry}</button></p>:
      <span className="pa-send-spinner pa-image-viewer-spinner" role="status" aria-label={w.openingOutput}/>}
  </ImagePreviewDialog>
}
