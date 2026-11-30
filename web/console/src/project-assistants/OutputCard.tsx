import {useCallback,useEffect,useMemo,useRef,useState} from "react"
import {byteWords} from "../byte-words.js"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import {OutputViewer} from "./OutputViewer"
import {ImageViewer} from "./ImageViewer"
import {ArtifactIcon,type ArtifactComposerAccess} from "./ArtifactWorkspace"
import {artifactFrame,inlineImageType,loadOutput} from "./outputs"
import {identityOf,useRead} from "../reads/hooks"
import type {Words} from "./words"

export function OutputCard({message,source,w,artifactComposer}:{message:W.ProjectAssistantMessage;source:SourceClient;w:Words;artifactComposer?:ArtifactComposerAccess}) {
  const output=message.output!,[open,setOpen]=useState(false),[picture,setPicture]=useState<Blob|null>(null)
  const close=useCallback(()=>setOpen(false),[])
  const image=!!inlineImageType(output)
  const enabled=!!source.output&&source.canOutputs?.()!==false
  if(output.deleted)return <DeletedFileCard name={output.name} w={w}/>
  return <div className={`pa-output-card${output.artifact_id?" pa-artifact-card":""}`}>
    {output.artifact_id?<><ArtifactPreview message={message} source={source} enabled={enabled}/>
      <button type="button" disabled={!enabled} onClick={()=>setOpen(true)}><span className="pa-artifact-card-footer"><ArtifactIcon size={29}/>
        <span><strong>{output.name}</strong><small>{w.artifact}</small></span></span></button></>:
      <button type="button" disabled={!enabled} onClick={()=>setOpen(true)}>{image&&<ImagePreview message={message} source={source} enabled={enabled} onPicture={setPicture}/>}<strong>{output.name}</strong><small>{w.sharedFile} · {byteWords(output.bytes)}</small></button>}
    {open&&image&&<ImageViewer message={message} source={source} w={w} picture={picture} onClose={close}/>}
    {open&&!image&&<OutputViewer artifactComposer={artifactComposer} item={{kind:"output",key:output.artifact_id||output.id,message}} source={source} w={w} onClose={close}/>}
  </div>
}

/** A file the person deleted from the Library keeps its place in the chat, named, without its bytes. */
export function DeletedFileCard({name,w}:{name:string;w:Words}){
  return <div className="pa-output-card pa-file-deleted"><button type="button" disabled><strong>{name}</strong><small>{w.fileDeleted}</small></button></div>
}

function ArtifactPreview({message,source,enabled}:{message:W.ProjectAssistantMessage;source:SourceClient;enabled:boolean}){
  const box=useRef<HTMLSpanElement>(null)
  const [visible,setVisible]=useState(false)
  const output=message.output!,revision=source.authorizationRevision
  const token=JSON.stringify([message.fence.key,message.id,output.artifact_id,output.sha256])
  useEffect(()=>{
    const element=box.current
    if(!element||visible||!enabled)return
    if(typeof IntersectionObserver==="undefined")return
    const observer=new IntersectionObserver(entries=>{
      if(entries.some(entry=>entry.isIntersecting)){setVisible(true);observer.disconnect()}
    })
    observer.observe(element)
    return()=>observer.disconnect()
  },[visible,enabled])
  // refusal-ok: The thumbnail is decorative. Opening the card shows any source refusal in the full viewer.
  const preview=useRead(visible&&enabled?JSON.stringify([identityOf(source),revision,token,message.fence.conversation_id]):null,signal=>loadOutput(source,{key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:"",artifact_id:output.artifact_id,offset:0},signal).then(({blob})=>blob.text()))
  const html=enabled&&source.current?.()!==false?preview.data:undefined
  const frame=useMemo(()=>html===undefined?undefined:artifactFrame(html),[html])
  return <span className="pa-artifact-preview" ref={box} aria-hidden="true">
    {frame&&<iframe tabIndex={-1} title="" sandbox="allow-scripts" referrerPolicy="no-referrer" srcDoc={frame}/>}
  </span>
}

/** A shared picture shows in the chat once it scrolls into view, as Codync's
 * file card does; one that will not decode leaves the plain file card. */
function ImagePreview({message,source,enabled,onPicture}:{message:W.ProjectAssistantMessage;source:SourceClient;enabled:boolean;onPicture:(blob:Blob|null)=>void}){
  const box=useRef<HTMLSpanElement>(null)
  const [visible,setVisible]=useState(false),[url,setURL]=useState(""),[broken,setBroken]=useState(false)
  const output=message.output!,token=JSON.stringify([message.fence.key,message.fence.conversation_id,message.id,output.id,output.sha256])
  useEffect(()=>{
    const element=box.current
    if(!element||visible||!enabled)return
    if(typeof IntersectionObserver==="undefined"){setVisible(true);return}
    const observer=new IntersectionObserver(entries=>{
      if(entries.some(entry=>entry.isIntersecting)){setVisible(true);observer.disconnect()}
    },{rootMargin:"200px"})
    observer.observe(element)
    return()=>observer.disconnect()
  },[visible,enabled])
  // effect-exception(object-url): Owns and revokes the thumbnail's object URL and reports the blob to the parent.
  useEffect(()=>{
    if(!visible||!enabled)return
    const control=new AbortController()
    let made=""
    const request={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:output.id,artifact_id:"",offset:0}
    void loadOutput(source,request,control.signal).then(({blob})=>{
      if(control.signal.aborted||source.current?.()===false)return
      made=URL.createObjectURL(blob);setURL(made);onPicture(blob)
    },()=>{
      // refusal-ok: The thumbnail is decorative. Opening the card shows any source refusal in the full viewer.
      if(!control.signal.aborted)setURL("")
    })
    return()=>{control.abort();if(made)URL.revokeObjectURL(made);setURL("");onPicture(null)}
  },[source,token,visible,enabled])
  if(broken)return null
  return <span className="pa-image-preview" ref={box} aria-hidden="true">
    {url&&<img src={url} alt="" draggable={false} onError={()=>setBroken(true)}/>}
  </span>
}
