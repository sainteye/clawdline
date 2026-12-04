import {identityOf,useRead} from "../reads/hooks"
import {useEffect,useState} from "react"
import {ControlIcon} from "../ui/ControlIcon"
import {loadOutput,artifactFrame,sniffImageBlob} from "./outputs"
import type {SourceClient} from "./client"
import type {DiscoveryAsset,DiscoveryEvidence as Evidence} from "./discovery-model"
import {discoveryWord as tr} from "./discovery-copy"

export function DiscoveryEvidence({side,value,title,round,machine,source}:{
  side:"before"|"after";value:Evidence;title:string;round:string;machine:string;source:SourceClient
}) {
  const illustration=side==="after"&&!value.comparable
  return <section className="pa-discovery-evidence" data-side={side}>
    <header><strong>{tr(side)}{illustration&&<small> · {tr("illustration")}</small>}</strong>{value.seconds!==undefined&&<span>{tr("seconds",{count:value.seconds})}</span>}</header>
    {value.asset&&<EvidenceMedia key={value.asset.output_id} asset={value.asset} round={round} machine={machine} source={source} title={title}/>}
    {!!value.steps?.length&&<ol>{value.steps.map((step,index)=><li key={index}>{step}</li>)}</ol>}
    {value.quote&&<blockquote>{value.quote}</blockquote>}
  </section>
}

function EvidenceMedia({asset,round,machine,source,title}:{
  asset:DiscoveryAsset;round:string;machine:string;source:SourceClient;title:string
}) {
  const read=useRead(JSON.stringify([identityOf(source),source.authorizationRevision,machine,round,asset]),async signal=>{
    const {blob,output}=await loadOutput(source,{key:{bot_id:asset.worker_id,machine_id:machine},conversation_id:round,
      message_id:asset.message_id,id:asset.output_id,artifact_id:"",offset:0},signal)
    if(asset.kind==="html")return {html:artifactFrame(await blob.text(),true)}
    if(asset.kind==="image"&&!await sniffImageBlob(blob))throw Error("discovery_image")
    return {blob:asset.kind==="video"?blob.slice(0,blob.size,output.name.toLowerCase().endsWith(".webm")?"video/webm":"video/mp4"):blob}
  })
  const [url,setURL]=useState<{blob:Blob;url:string}|null>(null)
  const blob=read.data?.blob
  useEffect(()=>{
    if(!blob)return
    const url=URL.createObjectURL(blob)
    setURL({blob,url})
    return()=>URL.revokeObjectURL(url)
  },[blob])
  if(read.status==="failed")return <p role="alert">{tr("evidenceFailed")} <button type="button" onClick={()=>void read.refresh()}>{tr("retry")}</button></p>
  if(read.data?.html)return <iframe title={title} className="pa-discovery-media" sandbox="allow-scripts" referrerPolicy="no-referrer" srcDoc={read.data.html}/>
  const data=url?.blob===blob?url?.url:undefined
  if(!data)return <p role="status">{tr("loading")}</p>
  if(asset.kind==="video")return <video className="pa-discovery-media" controls playsInline src={data} aria-label={title}/>
  return <img className="pa-discovery-media" src={data} alt={title}/>
}

export function DiscoveryArrows({position,total,move,back}:{
  position:number;total:number;move:(delta:number)=>void;back:()=>void
}) {
  return <nav className="pa-discovery-nav">
    <button className="pa-circle pa-discovery-back" onClick={back} aria-label={tr("back")}><ControlIcon name="reply"/></button>
    <span>{tr("position",{position,total})}</span>
    <button className="pa-circle" onClick={()=>move(-1)} disabled={position<2} aria-label={tr("previous")}><ControlIcon name="arrowUp"/></button>
    <button className="pa-circle" onClick={()=>move(1)} disabled={position>=total} aria-label={tr("next")}><ControlIcon name="arrowDown"/></button>
  </nav>
}
