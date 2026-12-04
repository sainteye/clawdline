import {identityOf,useEvery,useRead} from "../reads/hooks"
import {useEffect,useState} from "react"
import type {ProjectAssistantMessage,ProjectAssistantBotKey} from "@clawdline/contract"
import {InboxIcon} from "./DiscoveryIcon"
import type {ChatToolEntryState} from "./ChatToolEntry"
import type {SourceClient} from "./client"
import {authorized,errorCode} from "./client"
import {discoveryBadge,discoveryRoundStatus,roundRunning,type DiscoveryQuery,type DiscoveryPage,type DiscoveryProject,type DiscoveryRound} from "./discovery-model"
import {discoveryWord as tr} from "./discovery-copy"
import {DiscoveryWorkStatus} from "./DiscoveryWorkStatus"
import type {OpenWorkDestination} from "./work-destination"
import {DiscoveryWorkspace} from "./DiscoveryWorkspace"
import "./discovery.css"

export function useDiscoveryInbox({source,current,key,enabled,writable,sequence,messages,openWork,takeoverOff}:{
  source:SourceClient;current:()=>readonly SourceClient[];key:ProjectAssistantBotKey
  enabled:boolean;writable:boolean;sequence:number;messages:readonly ProjectAssistantMessage[];openWork?:OpenWorkDestination;takeoverOff:boolean
}) {
  const [open,setOpen]=useState<{project?:string;finding?:string}|null>(null)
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
  const messagesWithCards=messages.filter(m=>m.kind==="user"||m.kind==="notice").map(m=>m.id)
  const cards=useRead(enabledRead&&projects.length&&messagesWithCards.length?JSON.stringify([
    owner,messagesWithCards,projects.map(p=>[p.id,p.rounds,p.running]),
  ]):null,async signal=>({
    owner,rounds:await readCards(messagesWithCards,(ids,offset)=>cardQuery(ids,offset,signal)),
  }),{keep:true})
  const rounds=cards.data?.owner===owner?cards.data.rounds:[]
  useEffect(()=>{setOpen(null);setSeenError("")},[owner])
  useEvery(5000,inbox.refresh,!!enabledRead&&(running||!!open))
  useEvery(5000,cards.refresh,!!enabledRead&&(running||rounds.some(round=>roundRunning(round)||round.work&&round.work.state!=="deployed")))
  const refresh=()=>{void inbox.refresh();void cards.refresh()}
  const loadingError=[inbox.status,cards.status].includes("failed")

  const show=(project?:string,finding?:string)=>{
    setOpen({project,finding})
    if(writable&&projects.some(p=>p.unseen)&&source.discoverySource?.discoveryAction){
      void authorized(source,current,signal=>source.discoverySource!.discoveryAction!(key,{action:"seen"},signal),new AbortController().signal).then(()=>{setSeenError("");refresh()},cause=>setSeenError(errorCode(cause)))
    }
  }
  const label=[tr("title"),pending?tr("pendingCount",{count:pending}):"",running?tr("running"):"",done?tr("complete"):""].filter(Boolean).join(" · ")
  const entry:ChatToolEntryState|undefined=enabled&&projects.length>0?{
    id:"discovery",name:tr("title"),label,running,count:pending,onOpen:()=>show(),icon:<InboxIcon/>,
    badge:pending>0?pending:done?<svg viewBox="0 0 12 12" width="10" height="10" aria-hidden="true">
      <path d="m2 6 3 3 5-6" fill="none" stroke="currentColor" strokeWidth="1.6"/>
    </svg>:undefined,
  }:undefined
  const workspace=enabled&&open&&<DiscoveryWorkspace source={source} current={current} botKey={key} writable={writable}
    projects={projects} initialProject={open.project} initialFinding={open.finding} openWork={openWork} takeoverOff={takeoverOff} workPulse={sequence} refreshInbox={refresh}
    inboxError={loadingError} seenError={seenError} close={()=>{setSeenError("");setOpen(null)}}/>
  const byMessage=new Map<string,DiscoveryRound[]>()
  const turnReplies=new Map(messages.filter(m=>m.kind==="assistant"&&!m.output&&m.text).map(m=>[m.turn_id,m.id]))
  const messageTurns=new Map(messages.map(m=>[m.id,m.turn_id]))
  for(const round of rounds){
    const turn=messageTurns.get(round.card_message_id)
    const anchor=(turn&&turnReplies.get(turn))||round.card_message_id
    const anchored=byMessage.get(anchor)??[]
    anchored.push(round)
    byMessage.set(anchor,anchored)
  }
  const afterMessage=(message:ProjectAssistantMessage)=>byMessage.get(message.id)?.map(round=>
    <DiscoveryRoundCard key={round.id} round={round} botKey={key} takeoverOff={takeoverOff}
      openWork={openWork} open={()=>show(round.project_id,round.pending?undefined:round.work?.proposal_id)}/>)
  return {entry,workspace,afterMessage}
}

function DiscoveryRoundCard({round,open,botKey,openWork,takeoverOff}:{
  round:DiscoveryRound;open:()=>void;botKey:ProjectAssistantBotKey;openWork?:OpenWorkDestination;takeoverOff:boolean
}) {
  const running=roundRunning(round)
  const status=tr(discoveryRoundStatus(round))
  const details=[
    status,running?round.progress.looking_at:"",
    tr("found",{count:round.progress.found}),tr("discardedCount",{count:round.progress.discarded}),
    !running?(round.pending?tr("pendingCount",{count:round.pending}):tr("judgedAll")):"",
    !running&&round.accepted>1?tr("acceptedCount",{count:round.accepted}):"",
  ]
  return <article className="pa-discovery-card">
    <span className="pa-discovery-card-icon"><InboxIcon size={17}/></span>
    <div><strong>{tr("round")} · {round.project_name}</strong><small>{details.filter(Boolean).join(" · ")}</small>
      {round.work&&<DiscoveryWorkStatus work={round.work} botKey={botKey} takeoverOff={takeoverOff} open={openWork} showTitle/>}
    </div>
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
