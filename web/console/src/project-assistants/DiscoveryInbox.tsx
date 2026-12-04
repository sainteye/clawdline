import {identityOf,useEvery,useRead} from "../reads/hooks"
import {useEffect,useState} from "react"
import type {ProjectAssistantMessage,ProjectAssistantBotKey} from "@clawdline/contract"
import {InboxIcon} from "./DiscoveryIcon"
import type {ChatToolEntryState} from "./ChatToolEntry"
import type {SourceClient} from "./client"
import {authorized,errorCode} from "./client"
import {discoveryBadge,roundRunning,type DiscoveryQuery,type DiscoveryPage,type DiscoveryProject,type DiscoveryRound} from "./discovery-model"
import {discoveryWord as tr} from "./discovery-copy"
import {DiscoveryWorkspace} from "./DiscoveryWorkspace"
import "./discovery.css"

export function useDiscoveryInbox({source,current,key,enabled,writable,sequence,messages}:{
  source:SourceClient;current:()=>readonly SourceClient[];key:ProjectAssistantBotKey
  enabled:boolean;writable:boolean;sequence:number;messages:readonly ProjectAssistantMessage[]
}) {
  const [open,setOpen]=useState<{project?:string}|null>(null)
  const [seenError,setSeenError]=useState("")
  const owner=JSON.stringify([identityOf(source),source.authorizationRevision,key])
  const enabledRead=enabled&&source.discoverySource?.canDiscovery?.()&&source.discoverySource.discovery
  const discover=<T,>(query:DiscoveryQuery,signal:AbortSignal)=>
    authorized(source,current,live=>source.discoverySource!.discovery!<T>(key,query,live),signal)
  const inbox=useRead(enabledRead?JSON.stringify([owner,sequence]):null,async signal=>({
    owner,projects:await discover<DiscoveryProject[]>({collection:"projects"},signal),
  }),{keep:true})
  const projects=inbox.data?.owner===owner?inbox.data.projects:[]
  const {pending,running,done}=discoveryBadge(projects)
  const cardQuery=(ids:string[],offset:number,signal:AbortSignal)=>
    discover<DiscoveryPage<DiscoveryRound>>({collection:"cards",round_id:JSON.stringify(ids),offset},signal)
  const cards=useRead(enabledRead&&projects.length?JSON.stringify([
    owner,messages[0]?.id,messages.at(-1)?.id,projects.map(p=>[p.id,p.rounds]),
  ]):null,async signal=>({
    owner,rounds:await readCards(messages.filter(m=>m.kind==="user").map(m=>m.id),(ids,offset)=>cardQuery(ids,offset,signal)),
  }),{keep:true})
  const history=cards.data?.owner===owner?cards.data.rounds:[]
  const active=history.filter(roundRunning).map(round=>round.card_message_id)
  const progress=useRead(enabledRead&&active.length?JSON.stringify([owner,active,running]):null,
    signal=>readCards(active,(ids,offset)=>cardQuery(ids,offset,signal)))
  const rounds=history.map(round=>progress.data?.find(update=>update.id===round.id)??round)
  useEffect(()=>{setOpen(null);setSeenError("")},[owner])
  useEvery(5000,inbox.refresh,!!enabledRead&&(running||!!open))
  useEvery(5000,progress.refresh,!!enabledRead&&running&&!!active.length)
  const refresh=()=>{void inbox.refresh();void cards.refresh();void progress.refresh()}
  const loadingError=[inbox.status,cards.status,progress.status].includes("failed")

  const show=(project?:string)=>{
    setOpen({project})
    if(writable&&projects.some(p=>p.unseen)&&source.discoverySource?.discoveryAction){
      void authorized(source,current,signal=>source.discoverySource!.discoveryAction!(key,{action:"seen"},signal),new AbortController().signal).then(()=>{setSeenError("");refresh()},cause=>setSeenError(errorCode(cause)))
    }
  }
  const label=[tr("title"),pending?tr("pendingCount",{count:pending}):"",running?tr("running"):"",done?tr("complete"):""].filter(Boolean).join(" · ")
  const entry:ChatToolEntryState|undefined=enabled&&projects.length>0?{
    label,running,onOpen:()=>show(),icon:<InboxIcon/>,
    badge:pending>0?pending:done?<svg viewBox="0 0 12 12" width="10" height="10" aria-hidden="true">
      <path d="m2 6 3 3 5-6" fill="none" stroke="currentColor" strokeWidth="1.6"/>
    </svg>:undefined,
  }:undefined
  const workspace=enabled&&open&&<DiscoveryWorkspace source={source} current={current} botKey={key} writable={writable}
    projects={projects} initialProject={open.project} refreshInbox={refresh}
    inboxError={loadingError} seenError={seenError} close={()=>{setSeenError("");setOpen(null)}}/>
  const afterMessage=(message:ProjectAssistantMessage)=>{
    const roundMessage=(round:DiscoveryRound)=>{
      const origin=messages.find(m=>m.id===round.card_message_id)
      if(!origin?.turn_id)return round.card_message_id
      return messages.filter(m=>m.turn_id===origin.turn_id&&m.kind==="assistant"&&!m.output&&m.text).at(-1)?.id??origin.id
    }
    return rounds.filter(round=>roundMessage(round)===message.id).map(round=><DiscoveryRoundCard key={round.id} round={round} open={()=>show(round.project_id)}/>)
  }
  return {entry,workspace,afterMessage}
}

function DiscoveryRoundCard({round,open}:{round:DiscoveryRound;open:()=>void}) {
  const details=roundRunning(round)?[tr(round.status==="waiting"?"queued":"running"),round.progress.looking_at,tr("found",{count:round.progress.found}),tr("discardedCount",{count:round.progress.discarded})]
    :[tr(round.status),round.pending?tr("pendingCount",{count:round.pending}):tr("judgedAll"),round.accepted?tr("acceptedCount",{count:round.accepted}):""]
  return <article className="pa-discovery-card">
    <span className="pa-discovery-card-icon"><InboxIcon size={17}/></span>
    <div><strong>{tr("round")} · {round.project_name}</strong><small>{details.filter(Boolean).join(" · ")}</small></div>
    <button type="button" className="pa-pill" onClick={open}>{tr("open")}</button>
  </article>
}


async function readCards(ids:readonly string[],
  read:(ids:string[],offset:number)=>Promise<DiscoveryPage<DiscoveryRound>>) {
  const rounds:DiscoveryRound[]=[]
  // This is the source's existing Bot history page size. Older chat pages
  // bring their cards with them as that conversation history is opened.
  const messagePageSize=100
  for(let start=0;start<ids.length;start+=messagePageSize){
    const pageIDs=ids.slice(start,start+messagePageSize)
    let offset=0
    do{
      const page=await read(pageIDs,offset)
      rounds.push(...page.items)
      offset=typeof page.next==="number"?page.next:0
    }while(offset)
  }
  return rounds
}
