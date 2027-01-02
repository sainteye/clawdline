import { useModalBackdrop } from "../modal-backdrop.js"
import type * as W from "@clawdline/contract"
import {ArtifactIcon,ArtifactWorkspace,type ArtifactComposerAccess} from "./ArtifactWorkspace"
import {ArtifactRename} from "./ArtifactRename"
import {BotMessageMarkdown} from "./BotMessageMarkdown"
import {useEffect,useRef,useState} from "react"
import type {SourceClient} from "./client"
import {errorCode} from "./client"
import {isBotVideo,loadVideoDownload} from "./bot-video"
import {startVideo,type AudioSelection} from "./bot-video-player"
import {catalogFormat,catalogWord} from "../catalog"
import {DOCUMENT_MAX_BYTES} from "../pages/documents/document-links.ts"
import {bindArtifactAssetHydration,isHTMLFileName,MAX_HTML_PREVIEW_BYTES,subscribeArtifactLinks,viewerDownloadName} from "./outputs"
import type {CachedArtifactAsset} from "./output-cache"
import {loadViewerContent,resolveFullArtifact,type ViewerValue} from "./output-viewer-load"
import {openArtifactTab} from "./artifact-export"
import {DocumentSkeleton} from "./PaLoading"
import {ImageZoomStage} from "../ui/ImageZoomStage"
import type {LibraryItem} from "./library-items"
import type {Words} from "./words"

const tr=(key:string)=>catalogWord("projectAssistants",key)
export function libraryItemName(item:LibraryItem):string {
  return item.kind==="output"?item.message.output!.name:item.kind==="input"?item.file.name:tr("libraryPicture")+" "+item.attachment.id.slice(0,8)
}

function downloadViewerBlob(blob:Blob,name:string,artifact:boolean) {
  const url=URL.createObjectURL(blob),a=document.createElement("a");a.href=url;a.download=viewerDownloadName(name,artifact);a.click();setTimeout(()=>URL.revokeObjectURL(url),0)
}

function viewerFormat(item:LibraryItem,name:string) {
  const artifact=item.kind==="output"&&!!item.message.output!.artifact_id
  const pdf=!artifact&&/\.pdf$/i.test(name)
  const markdownFile=!artifact&&item.kind!=="picture"&&/\.(?:md|markdown)$/i.test(name)
  const htmlFile=!artifact&&item.kind!=="picture"&&isHTMLFileName(name)
  const itemBytes=item.kind==="output"?item.message.output!.bytes:item.kind==="input"?item.file.bytes:0
  return {artifact,pdf,markdownFile,htmlFile,canPreviewHTML:htmlFile&&itemBytes>0&&itemBytes<=MAX_HTML_PREVIEW_BYTES}
}

function saveViewerOutput(value:ViewerValue|null,source:SourceClient,artifact:boolean,active:AbortController|null,hydrated:ReadonlyMap<string,CachedArtifactAsset>,message:W.ProjectAssistantMessage) {
  if(!value||source.current?.()===false)return
  if(value.blob){downloadViewerBlob(value.blob,value.name,artifact);return}
  const signal=(active??new AbortController()).signal
  void resolveFullArtifact(value,hydrated,source,message,signal)
    .then(full=>{if(full&&source.current?.()!==false)downloadViewerBlob(full.blob,value.name,true)})
    .catch(()=>{})
}

async function openViewerTab(value:ViewerValue|null,source:SourceClient,artifact:boolean,htmlFile:boolean,print:boolean,active:AbortController|null,hydrated:ReadonlyMap<string,CachedArtifactAsset>,message:W.ProjectAssistantMessage,tabURLs:string[]):Promise<boolean> {
  if(!value||(!artifact&&!htmlFile)||source.current?.()===false)return false
  if(!artifact)return value.html?openArtifactTab(value.name,value.html,print,tabURLs):false
  const signal=(active??new AbortController()).signal
  const full=await resolveFullArtifact(value,hydrated,source,message,signal)
  return full&&source.current?.()!==false?openArtifactTab(value.name,full.html,print,tabURLs):false
}

function LibraryPicture({url,alt,w,onClose}:{url:string;alt:string;w:Words;onClose:()=>void}) {
  const [broken,setBroken]=useState(false)
  return broken?<p role="alert">{w.pictureUnavailable}</p>:<ImageZoomStage url={url} alt={alt} imgClassName="pa-library-picture" onClose={onClose} onError={()=>setBroken(true)}/>
}

/** Shared transfer/view UI for chat outputs and every library item. */
export function OutputViewer({item,source,w,onClose,onRenamed,onResolved,artifactComposer}:{artifactComposer?:ArtifactComposerAccess;item:LibraryItem;source:SourceClient;w:Words;onClose:()=>void;onRenamed?:()=>void;onResolved?:(output:W.ProjectAssistantOutput)=>void}) {
  const [value,setValue]=useState<ViewerValue|null>(null),[error,setError]=useState(""),[progress,setProgress]=useState(0),[attempt,setAttempt]=useState(0),[cancelled,setCancelled]=useState(false)
  const panel = useRef<HTMLDivElement>(null)
  const backdrop = useModalBackdrop(() => {
    if (!panel.current?.querySelector(".pa-artifact-rename form")) onClose()
  })
  const close=useRef<HTMLButtonElement>(null),active=useRef<AbortController|null>(null),tabURLs=useRef<string[]>([])
  const hydratedAssets=useRef<Map<string,CachedArtifactAsset>>(new Map())
  const name=libraryItemName(item)
  const {artifact,pdf,markdownFile,htmlFile,canPreviewHTML}=viewerFormat(item,name)
  const video=isBotVideo(item)
  const player=useRef<HTMLDivElement>(null)
  const [audio,setAudio]=useState<AudioSelection|null>(null)
  const [buffering,setBuffering]=useState(true),[saving,setSaving]=useState(false),[saveError,setSaveError]=useState("")
  const htmlWorkspace=artifact||canPreviewHTML
  const kind=item.kind,message=item.message,file=item.kind==="input"?item.file:null,attachment=item.kind==="picture"?item.attachment:null
  // A resolved display title replaces the row objects without changing what is
  // read, so the transfer follows the bytes' authority and revision, not object identity.
  const o=message.output
  const content=JSON.stringify([message.fence.key,message.fence.conversation_id,message.id,kind,
    kind==="output"?[o!.id,o!.artifact_id,o!.sha256,o!.bytes]:file?[file.id,file.sha256,file.bytes]:attachment?[attachment.id,attachment.bytes,attachment.media_type]:null])
  const latest=useRef({item,message,file,attachment,name,onResolved});latest.current={item,message,file,attachment,name,onResolved}
  useEffect(()=>{if(htmlWorkspace)return subscribeArtifactLinks();close.current?.focus();const escape=(e:KeyboardEvent)=>{if(e.key==="Escape"&&!e.defaultPrevented&&!(e.target instanceof HTMLElement&&e.target.closest("form"))){e.stopImmediatePropagation();onClose()}};document.addEventListener("keydown",escape);return()=>document.removeEventListener("keydown",escape)},[onClose,htmlWorkspace])
  useEffect(()=>()=>{tabURLs.current.forEach(url=>URL.revokeObjectURL(url))},[])
  // effect-exception(object-url): Owns the player, artifact hydration, and object URLs for this source revision.
  useEffect(()=>{
    const control=new AbortController();active.current=control;setValue(null);setError("");setProgress(0);setCancelled(false)
    hydratedAssets.current=new Map()
    const hydrator=artifact?bindArtifactAssetHydration(hydratedAssets.current):null
    const {message,file,attachment,name,onResolved}=latest.current
    let previewURL=""
    let dispose:(()=>void)|undefined
    const selected=latest.current.item
    if(isBotVideo(selected)&&player.current){
      setBuffering(true);setSaving(false);setSaveError("")
      dispose=startVideo(player.current,source,selected,control.signal,catalogWord("documents","videoError"),{
        progress:setProgress,buffering:setBuffering,error:setError,audio:setAudio,
      })
    }else void loadViewerContent({
      source,kind,message,file,attachment,name,artifact,pdf,markdownFile,markdownMaxBytes:DOCUMENT_MAX_BYTES,htmlFile,htmlMaxBytes:MAX_HTML_PREVIEW_BYTES,attempt,
      signal:control.signal,hydrated:hydratedAssets.current,hydrator,
      onProgress:(n,total)=>{if(!control.signal.aborted)setProgress(total?Math.floor(n*100/total):100)},
      onResolved,onValue:setValue,onPreviewURL:url=>{previewURL=url},
      onStaleVersion:()=>setAttempt(n=>n+1),
    }).catch(e=>{if(!control.signal.aborted)setError(errorCode(e))})
    // effect-exception(object-url): Watches whether the output's source still exists and revokes the object URLs it owns when it does not.
    const timer=setInterval(()=>{if(source.current?.()===false){control.abort();dispose?.();hydrator?.close();if(previewURL)URL.revokeObjectURL(previewURL);tabURLs.current.forEach(url=>URL.revokeObjectURL(url));setValue(null);setError("pa_revoked")}},3000)
    return()=>{control.abort();dispose?.();hydrator?.close();clearInterval(timer);if(previewURL)URL.revokeObjectURL(previewURL)}
  },[source,kind,content,pdf,markdownFile,htmlFile,attempt,artifact,video])
  const save=()=>saveViewerOutput(value,source,artifact,active.current,hydratedAssets.current,latest.current.message)
  const openTab=(print:boolean)=>openViewerTab(value,source,artifact,htmlFile,print,active.current,hydratedAssets.current,latest.current.message,tabURLs.current)
  const loading=!video&&!value&&!error&&!cancelled&&<DocumentSkeleton label={pdf?w.openingPDF:w.openingOutput} progress={progress}
    cancel={pdf?undefined:tr("libraryCancel")} onCancel={pdf?undefined:()=>{active.current?.abort();setCancelled(true)}}/>
  const unavailable=cancelled?<p role="status">{tr("libraryCancelled")} <button type="button" onClick={()=>setAttempt(n=>n+1)}>{w.retry}</button></p>:
    error?<p role="alert">{video?catalogWord("documents",error==="video_format_unsupported"?"videoError":"videoReadFailed"):w.outputFailed+" ("+error+")"} <button type="button" onClick={()=>setAttempt(n=>n+1)}>{w.retry}</button></p>:null
  const htmlUnavailable=htmlFile&&value&&!value.html?<div className="pa-library-actions"><p>{w.markdownPreviewUnavailable}</p><button type="button" onClick={save}>{w.downloadFile}</button></div>:null
  if(htmlWorkspace)return <ArtifactWorkspace name={value?.name??name} message={message} html={value&&(artifact||value.html)?value.html:undefined} links={value?.links??[]}
    w={w} access={artifact?artifactComposer:undefined} onClose={onClose} save={save} openTab={openTab} refresh={()=>setAttempt(n=>n+1)}
    rename={artifact&&value?.output&&source.renameArtifact&&source.canRenameArtifact?.()===true?<ArtifactRename titleIcon={<ArtifactIcon size={17}/>} source={source} message={message} output={value.output} w={w} onRenamed={()=>{setAttempt(n=>n+1);onRenamed?.()}}/>:undefined}
    state={loading||unavailable||htmlUnavailable}/>
  const isPicture=!markdownFile&&!value?.pdfURL&&!!value?.pictureURL&&!value?.links.length
  return <div className="pa-output-scrim" {...backdrop}><div ref={panel} className="pa-output-overlay" data-markdown={markdownFile||undefined} data-video={video||undefined} data-picture={isPicture||undefined} role="dialog" aria-modal="true" aria-label={value?.name??name}>
    <header><h3 title={value?.name??name}>{value?.name??name}</h3>
      {video&&<button type="button" disabled={saving||error==="pa_revoked"} aria-busy={saving} onClick={()=>void saveVideo(source,item,name,active.current,setSaving,setSaveError)}>{w.downloadFile}</button>}
      {markdownFile&&<button type="button" disabled={!value} onClick={save}>{w.downloadFile}</button>}
      <button type="button" ref={close} onClick={onClose}>{w.close}</button>
    </header>
    {loading}{unavailable}
    {video&&<>
      {saveError&&<p role="alert">{w.outputFailed} ({saveError})</p>}
      <div className="pa-video-stage" hidden={!!error}>
        <div ref={player}/>
        {buffering&&<span role="status">{catalogFormat("documents","videoLoading",[progress])}</span>}
      </div>
      {audio&&!error&&<label className="pa-video-audio">{catalogWord("documents","videoAudioTrack")}
        <select value={audio.index} disabled={buffering} onChange={e=>audio.select(Number(e.currentTarget.value))}>
          {audio.names.map((label,i)=><option key={i} value={i}>{i+1}{label&&label!=="SoundHandler"?" · "+label:""}</option>)}
        </select>
      </label>}
    </>}
    {value&&(markdownFile?<div className="pa-markdown-preview">
      {value.markdown===null?<p>{w.markdownPreviewUnavailable}</p>:
        value.markdown.trim()?<BotMessageMarkdown text={value.markdown} w={w}/>:<p>{w.markdownEmpty}</p>}
    </div>:<><div className="pa-library-actions">
      {value.pdfURL&&<a href={value.pdfURL} target="_blank" rel="noopener noreferrer" onClick={event=>{if(source.current?.()===false)event.preventDefault()}}>{w.openPDF}</a>}
      <button type="button" onClick={save}>{w.downloadFile}</button></div>
      {htmlFile&&!value.html&&<p>{w.markdownPreviewUnavailable}</p>}
      {value.pdfURL&&navigator.pdfViewerEnabled&&<iframe className="pa-pdf-frame" title={value.name} src={value.pdfURL} referrerPolicy="no-referrer"/>}
      {value.pictureURL&&<LibraryPicture key={value.pictureURL} url={value.pictureURL} alt={value.name} w={w} onClose={onClose}/>} {!!value.links.length&&<details><summary>{w.artifactLinks}</summary>{value.links.map(h=><p key={h}><a href={h} target="_blank" rel="noopener noreferrer">{h}</a></p>)}</details>}</>)}
  </div></div>
}

async function saveVideo(source:SourceClient,item:LibraryItem,name:string,lifetime:AbortController|null,
  setSaving:(b:boolean)=>void,setSaveError:(error:string)=>void) {
  if(!isBotVideo(item)||source.current?.()===false)return
  if(!lifetime)return
  setSaving(true);setSaveError("")
  try{
    const blob=await loadVideoDownload(source,item,lifetime.signal)
    if(!lifetime.signal.aborted&&source.current?.()!==false)downloadViewerBlob(blob,name,false)
  }catch(e){if(!lifetime.signal.aborted)setSaveError(errorCode(e))}
  finally{if(!lifetime.signal.aborted)setSaving(false)}
}
