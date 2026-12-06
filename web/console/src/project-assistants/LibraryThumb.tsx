import {useEffect,useRef,useState} from "react"
import {identityOf,useRead} from "../reads/hooks"
import type * as W from "@clawdline/contract"
import type {SourceClient} from "./client"
import type {LibraryItem} from "./library-items"
import {inlineImageType,loadOutput,loadOutputThumb} from "./outputs"
import {loadInput} from "./inputs"

/** The bytes a Library row can show as a thumbnail, or null for a row that shows none. */
export function thumbLoader(item:LibraryItem,source:SourceClient):{token:string;load:(signal:AbortSignal)=>Promise<Blob>}|null {
  const message=item.message
  if(item.kind==="picture"){
    if(!source.attachment||source.pictures?.()===false)return null
    const attachment=item.attachment
    return {token:JSON.stringify([message.fence.key,attachment.id]),load:signal=>source.attachment!(message.fence.key,attachment.id,signal)}
  }
  if(item.kind==="output"){
    const output=message.output!
    if(!inlineImageType(output)||!source.output||source.canOutputs?.()===false)return null
    const request:W.ProjectAssistantOutputRequest={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:output.id,artifact_id:"",offset:0}
    return {
      token:JSON.stringify([message.fence.key,message.fence.conversation_id,message.id,output.id,output.sha256]),
      load:async signal=>{
        if(source.canOutputThumb?.()&&source.outputThumb){
          try{return await loadOutputThumb(source,{key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:output.id,kind:"output"},output.sha256,signal)}
          catch{if(signal.aborted)throw new DOMException("Aborted","AbortError")}
        }
        return loadOutput(source,request,signal,()=>{},{expectedSHA256:output.sha256}).then(({blob})=>blob)
      },
    }
  }
  if(item.kind==="input"){
    const file=item.file
    if(!inlineImageType({name:file.name,bytes:file.bytes,artifact_id:""})||!source.input||source.canInputs?.()===false)return null
    const request:W.ProjectAssistantInputRequest={key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:file.id,offset:0}
    return {
      token:JSON.stringify([message.fence.key,message.fence.conversation_id,message.id,file.id,file.sha256]),
      load:async signal=>{
        if(source.canOutputThumb?.()&&source.outputThumb){
          try{return await loadOutputThumb(source,{key:message.fence.key,conversation_id:message.fence.conversation_id,message_id:message.id,id:file.id,kind:"input"},file.sha256,signal)}
          catch{if(signal.aborted)throw new DOMException("Aborted","AbortError")}
        }
        return loadInput(source,request,file,signal,()=>{})
      },
    }
  }
  return null
}

/** A Library picture loads only once its row nears the screen, so a long
 * Library on a phone does not fetch every picture it lists. A picture that
 * cannot be read or decoded leaves an empty square; opening the row shows why. */
export function LibraryThumb({token,load,source}:{token:string;load:(signal:AbortSignal)=>Promise<Blob>;source:SourceClient}){
  const box=useRef<HTMLSpanElement>(null)
  const [visible,setVisible]=useState(false),[url,setURL]=useState(""),[broken,setBroken]=useState(false)
  useEffect(()=>{
    const element=box.current
    if(!element||visible)return
    if(typeof IntersectionObserver==="undefined"){setVisible(true);return}
    const observer=new IntersectionObserver(entries=>{
      if(entries.some(entry=>entry.isIntersecting)){setVisible(true);observer.disconnect()}
    },{rootMargin:"200px"})
    observer.observe(element)
    return()=>observer.disconnect()
  },[visible])
  const read=useRead<Blob>(visible?identityOf(source)+" "+token:null,signal=>load(signal))
  const blob=read.data
  // Owns and revokes the thumbnail's object URL; a read that fails leaves the square empty.
  useEffect(()=>{
    if(!blob||source.current?.()===false)return
    const made=URL.createObjectURL(blob)
    setURL(made);setBroken(false)
    return()=>{URL.revokeObjectURL(made);setURL("")}
  },[blob,source])
  return <span className="pa-library-thumb" ref={box} aria-hidden="true">
    {url&&!broken&&<img src={url} alt="" draggable={false} decoding="async" onError={()=>setBroken(true)}/>}
  </span>
}
