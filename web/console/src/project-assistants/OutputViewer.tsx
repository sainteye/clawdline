import { useModalBackdrop } from "../modal-backdrop.js"
import type * as W from "@clawdline/contract"
import {ArtifactIcon,ArtifactWorkspace,type ArtifactComposerAccess} from "./ArtifactWorkspace"
import {ArtifactRename} from "./ArtifactRename"
import {BotMessageMarkdown} from "./BotMessageMarkdown"
import {useEffect,useRef,useState} from "react"
import type {SourceClient} from "./client"
import {errorCode} from "./client"
import {catalogWord} from "../catalog"
import {DOCUMENT_MAX_BYTES} from "../legacy/js/net/document-links.js"
import {ARTIFACT_CSP,ARTIFACT_TAB_LINK_SCRIPT,artifactFrame,loadOutput,safeArtifactLinkURL,sniffImageBlob,subscribeArtifactLinks} from "./outputs"
import {loadInput} from "./inputs"
import type {LibraryItem} from "./library-items"
import type {Words} from "./words"

const tr=(key:string)=>catalogWord("projectAssistants",key)
export function libraryItemName(item:LibraryItem):string {
  return item.kind==="output"?item.message.output!.name:item.kind==="input"?item.file.name:tr("libraryPicture")+" "+item.attachment.id.slice(0,8)
}

async function markdownText(blob:Blob):Promise<string|null> {
  // Match the existing document reader's text budget. The original stays downloadable.
  if(blob.size>DOCUMENT_MAX_BYTES)return null
  const bytes=await blob.arrayBuffer()
  try {
    const text=new TextDecoder("utf-8",{fatal:true}).decode(bytes)
    return text.includes("\0")?null:text
  } catch {
    return null
  }
}

function previewObjectURL(blob:Blob,pictureType:string,isPDF:boolean):string {
  if(pictureType)return URL.createObjectURL(blob.type===pictureType?blob:blob.slice(0,blob.size,pictureType))
  if(isPDF)return URL.createObjectURL(blob.slice(0,blob.size,"application/pdf"))
  return ""
}

function LibraryPicture({url,alt}:{url:string;alt:string}) {
  const [broken,setBroken]=useState(false)
  return broken?null:<img className="pa-library-picture" alt={alt} src={url} onError={()=>setBroken(true)}/>
}

function artifactReferrerMeta(shell:Document):HTMLMetaElement {
  const meta=shell.createElement("meta")
  meta.name="referrer"
  meta.content="no-referrer"
  return meta
}

function artifactTabLinkScript(shell:Document):HTMLScriptElement {
  const script=shell.createElement("script")
  script.textContent=ARTIFACT_TAB_LINK_SCRIPT
  return script
}

/** Shared transfer/view UI for chat outputs and every library item. */
export function OutputViewer({item,source,w,onClose,onRenamed,onResolved,artifactComposer}:{artifactComposer?:ArtifactComposerAccess;item:LibraryItem;source:SourceClient;w:Words;onClose:()=>void;onRenamed?:()=>void;onResolved?:(output:W.ProjectAssistantOutput)=>void}) {
  const [value,setValue]=useState<{blob:Blob;name:string;html:string;links:string[];pictureURL:string;pdfURL:string;markdown:string|null;output?:W.ProjectAssistantOutput}|null>(null),[error,setError]=useState(""),[progress,setProgress]=useState(0),[attempt,setAttempt]=useState(0),[cancelled,setCancelled]=useState(false)
  const panel = useRef<HTMLDivElement>(null)
  const backdrop = useModalBackdrop(() => {
    if (!panel.current?.querySelector(".pa-artifact-rename form")) onClose()
  })
  const close=useRef<HTMLButtonElement>(null),active=useRef<AbortController|null>(null),tabURLs=useRef<string[]>([])
  const name=libraryItemName(item),artifact=item.kind==="output"&&!!item.message.output!.artifact_id
  const pdf=!artifact&&/\.pdf$/i.test(name)
  const markdownFile=!artifact&&item.kind!=="picture"&&/\.(?:md|markdown)$/i.test(name)
  const kind=item.kind,message=item.message,file=item.kind==="input"?item.file:null,attachment=item.kind==="picture"?item.attachment:null
  // A resolved display title replaces the row objects without changing what is
  // read, so the transfer follows the bytes' authority and revision, not object identity.
  const o=message.output
  const content=JSON.stringify([message.fence.key,message.fence.conversation_id,message.id,kind,
    kind==="output"?[o!.id,o!.artifact_id,o!.sha256,o!.bytes]:file?[file.id,file.sha256,file.bytes]:attachment?[attachment.id,attachment.bytes,attachment.media_type]:null])
  const latest=useRef({message,file,attachment,name,onResolved});latest.current={message,file,attachment,name,onResolved}
  useEffect(()=>{if(artifact)return subscribeArtifactLinks();close.current?.focus();const escape=(e:KeyboardEvent)=>{if(e.key==="Escape"&&!e.defaultPrevented&&!(e.target instanceof HTMLElement&&e.target.closest("form"))){e.stopImmediatePropagation();onClose()}};document.addEventListener("keydown",escape);return()=>document.removeEventListener("keydown",escape)},[onClose,artifact])
  useEffect(()=>()=>{tabURLs.current.forEach(url=>URL.revokeObjectURL(url))},[])
  // effect-exception(object-url): Downloads with progress and owns the preview's object URL.
  useEffect(()=>{
    const control=new AbortController();active.current=control;setValue(null);setError("");setProgress(0);setCancelled(false)
    const {message,file,attachment,name,onResolved}=latest.current
    let previewURL=""
    const progress=(n:number,total:number)=>{if(!control.signal.aborted)setProgress(total?Math.floor(n*100/total):100)}
    void (async()=>{
      let blob:Blob,loadedName=name,html="",output:W.ProjectAssistantOutput|undefined
      if(kind==="output"){
        const o=message.output!,result=await loadOutput(source,{key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:o.artifact_id?"":o.id,artifact_id:o.artifact_id,offset:0},control.signal,progress)
        blob=result.blob;output=result.output;loadedName=result.output.name;html=artifact?await blob.text():""
      }else if(file)blob=await loadInput(source,{key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:file.id,offset:0},file,control.signal,progress)
      else {
        if(!source.attachment||!attachment)throw {error:{code:"pa_unsupported"}}
        blob=await source.attachment(message.fence.key,attachment.id,control.signal)
        if(blob.size!==attachment.bytes||blob.type!==attachment.media_type)throw {error:{code:"pa_invalid"}}
        loadedName=attachment.id+"."+({"image/png":"png","image/jpeg":"jpg","image/gif":"gif","image/webp":"webp"}[blob.type]??"bin");progress(blob.size,blob.size)
      }
      // Only render verified files with a PDF header in the native PDF viewer.
      const isPDF=pdf&&(await blob.slice(0,5).text())==="%PDF-"
      const markdown=markdownFile?await markdownText(blob):null
      const pictureType=artifact?"":attachment?attachment.media_type:await sniffImageBlob(blob)
      if(control.signal.aborted||source.current?.()===false)return
      if(output)onResolved?.(output)
      const inert=document.createElement("template")
      inert.innerHTML=html
      const links=[...new Set([...inert.content.querySelectorAll("a[href]")].map(a=>safeArtifactLinkURL(a.getAttribute("href"))).filter((h):h is string=>h!==null))]
      previewURL=previewObjectURL(blob,pictureType,isPDF)
      setValue({blob,name:loadedName,html,links,pictureURL:pictureType?previewURL:"",pdfURL:isPDF?previewURL:"",markdown,output})
    })().catch(e=>{if(!control.signal.aborted)setError(errorCode(e))})
    // effect-exception(object-url): Watches whether the output's source still exists and revokes the object URLs it owns when it does not.
    const timer=setInterval(()=>{if(source.current?.()===false){control.abort();if(previewURL)URL.revokeObjectURL(previewURL);tabURLs.current.forEach(url=>URL.revokeObjectURL(url));setValue(null);setError("pa_revoked")}},3000)
    return()=>{control.abort();clearInterval(timer);if(previewURL)URL.revokeObjectURL(previewURL)}
  },[source,kind,content,pdf,markdownFile,attempt])
  const save=()=>{if(!value||source.current?.()===false)return;const url=URL.createObjectURL(value.blob),a=document.createElement("a");a.href=url;a.download=value.name.replace(/[\/\\]/g,"_")+(artifact?".html":"");a.click();setTimeout(()=>URL.revokeObjectURL(url),0)}
  const openBrowser=()=>{
    if(!value||!artifact||source.current?.()===false)return
    // Untrusted HTML stays in TWO sandboxed opaque frames in the new tab too.
    const shell=document.implementation.createHTMLDocument(value.name),policy=shell.createElement("meta"),frame=shell.createElement("iframe")
    policy.httpEquiv="Content-Security-Policy";policy.content=ARTIFACT_CSP;shell.head.append(policy,artifactReferrerMeta(shell))
    const style=shell.createElement("style");style.textContent="html,body,iframe{margin:0;width:100%;height:100%;border:0}";shell.head.append(style)
    frame.setAttribute("sandbox","allow-scripts");frame.referrerPolicy="no-referrer";frame.title=value.name;frame.srcdoc=artifactFrame(value.html);shell.body.append(frame,artifactTabLinkScript(shell))
    const url=URL.createObjectURL(new Blob(["<!doctype html>"+shell.documentElement.outerHTML],{type:"text/html"}));tabURLs.current.push(url)
    const a=document.createElement("a");a.href=url;a.target="_blank";a.rel="noopener noreferrer";a.click()
  }
  const loading=!value&&!error&&!cancelled&&<><p role="status">{pdf?w.openingPDF:w.openingOutput}{progress>0&&` ${progress}%`}</p>{!pdf&&<button type="button" onClick={()=>{active.current?.abort();setCancelled(true)}}>{tr("libraryCancel")}</button>}</>
  const unavailable=cancelled?<p role="status">{tr("libraryCancelled")} <button type="button" onClick={()=>setAttempt(n=>n+1)}>{w.retry}</button></p>:
    error?<p role="alert">{w.outputFailed} ({error}) <button type="button" onClick={()=>setAttempt(n=>n+1)}>{w.retry}</button></p>:null
  if(artifact)return <ArtifactWorkspace name={value?.name??name} message={message} html={value?.html} links={value?.links??[]}
    w={w} access={artifactComposer} onClose={onClose} save={save} openBrowser={openBrowser} refresh={()=>setAttempt(n=>n+1)}
    rename={value?.output&&source.renameArtifact&&source.canRenameArtifact?.()===true?<ArtifactRename titleIcon={<ArtifactIcon size={17}/>} source={source} message={message} output={value.output} w={w} onRenamed={()=>{setAttempt(n=>n+1);onRenamed?.()}}/>:undefined}
    state={loading||unavailable}/>
  return <div className="pa-output-scrim" {...backdrop}><div ref={panel} className="pa-output-overlay" data-markdown={markdownFile||undefined} role="dialog" aria-modal="true" aria-label={value?.name??name}>
    <header><h3 title={value?.name??name}>{value?.name??name}</h3>
      {markdownFile&&<button type="button" disabled={!value} onClick={save}>{w.downloadFile}</button>}
      <button type="button" ref={close} onClick={onClose}>{w.close}</button>
    </header>
    {loading}{unavailable}
    {value&&(markdownFile?<div className="pa-markdown-preview">
      {value.markdown===null?<p>{w.markdownPreviewUnavailable}</p>:
        value.markdown.trim()?<BotMessageMarkdown text={value.markdown} w={w}/>:<p>{w.markdownEmpty}</p>}
    </div>:<><div className="pa-library-actions">
      {value.pdfURL&&<a href={value.pdfURL} target="_blank" rel="noopener noreferrer" onClick={event=>{if(source.current?.()===false)event.preventDefault()}}>{w.openPDF}</a>}
      <button type="button" onClick={save}>{w.downloadFile}</button></div>
      {value.pdfURL&&navigator.pdfViewerEnabled&&<iframe className="pa-pdf-frame" title={value.name} src={value.pdfURL} referrerPolicy="no-referrer"/>}
      {value.pictureURL&&<LibraryPicture key={value.pictureURL} url={value.pictureURL} alt={value.name}/>} {!!value.links.length&&<details><summary>{w.artifactLinks}</summary>{value.links.map(h=><p key={h}><a href={h} target="_blank" rel="noopener noreferrer">{h}</a></p>)}</details>}</>)}
  </div></div>
}
