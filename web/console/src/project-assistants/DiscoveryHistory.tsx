import {useState} from "react"
import {roundRunning,type DiscoveryAction,type DiscoveryDiscarded,type DiscoveryRound,type DiscoveryRule} from "./discovery-model"
import {type DiscoveryRead,useDiscoveryPage} from "./discovery-reads"
import {discoveryWord as tr} from "./discovery-copy"

export type DiscoveryPanel="history"|"rules"|"discarded"

export function DiscoveryHistory({panel,project,round,read,revision,close,writable,mutate}:{
  panel:DiscoveryPanel;project:string;round?:DiscoveryRound;read:DiscoveryRead;revision:number;close:()=>void
  writable:boolean;mutate:(q:DiscoveryAction)=>Promise<boolean>
}) {
  return <section className="pa-discovery-history">
    <header><h2>{tr(panel)}</h2><button className="pa-pill" type="button" onClick={close}>{tr("back")}</button></header>
    {panel==="history"?<RoundHistory project={project} read={read} revision={revision}/>:panel==="rules"?
      <RuleHistory project={project} read={read} revision={revision} writable={writable} mutate={mutate}/>:
      <DiscardHistory round={round?.id??""} read={read} revision={revision}/>}
  </section>
}

function RoundHistory({project,read,revision}:{project:string;read:DiscoveryRead;revision:number}) {
  const rounds=useDiscoveryPage<DiscoveryRound>(read,{collection:"rounds",project_id:project},revision)
  const [discards,setDiscards]=useState("")
  if(discards)return <>
    <button type="button" className="pa-pill" onClick={()=>setDiscards("")}>{tr("history")}</button>
    <DiscardHistory round={discards} read={read} revision={revision}/>
  </>
  return <><ul>{rounds.items.map(round=><li key={round.id}><strong>{round.focus}</strong>
    <span>{tr(roundRunning(round)?"running":round.status)} · {tr("found",{count:round.progress.found})} · {tr("discardedCount",{count:round.progress.discarded})}</span>
    {round.started_at&&<time dateTime={round.started_at}>{new Date(round.started_at).toLocaleString()}</time>}
    {round.progress.discarded>0&&<button type="button" className="pa-pill" onClick={()=>setDiscards(round.id)}>{tr("discarded")}</button>}
  </li>)}</ul><DiscoveryPageControls page={rounds}/></>
}

function DiscardHistory({round,read,revision}:{round:string;read:DiscoveryRead;revision:number}) {
  const candidates=useDiscoveryPage<DiscoveryDiscarded>(read,{collection:"discarded",round_id:round},revision,!!round)
  return <><ul>{candidates.items.map(row=><li key={row.id}><strong>{row.title}</strong><span>{
    ["invalid_type","missing_information","no_product_source","no_before_evidence","no_after_mock","dont_raise"].includes(row.reason)
      ?tr(row.reason):row.reason
  }</span></li>)}</ul><DiscoveryPageControls page={candidates}/></>
}

function RuleHistory({project,read,revision,writable,mutate}:{
  project:string;read:DiscoveryRead;revision:number;writable:boolean;mutate:(q:DiscoveryAction)=>Promise<boolean>
}) {
  const [topic,setTopic]=useState("")
  const rules=useDiscoveryPage<DiscoveryRule>(read,{collection:"rules",project_id:project},revision)
  return <>
    {writable&&<form onSubmit={event=>{
      event.preventDefault()
      void mutate({action:"save_rule",project_id:project,topic:topic.trim()}).then(ok=>{if(ok)setTopic("")})
    }}><label>{tr("topic")} <input value={topic} onChange={event=>setTopic(event.target.value)}/></label>
      <button className="pa-pill" disabled={!topic.trim()}>{tr("add")}</button></form>}
    <ul>{rules.items.map(rule=><li key={rule.id}><strong>{rule.topic}</strong>{rule.reason&&<span>{rule.reason}</span>}
      {writable&&<button type="button" className="pa-pill" onClick={()=>void mutate({action:"remove_rule",project_id:project,id:rule.id})}>{tr("remove")}</button>}
    </li>)}</ul><DiscoveryPageControls page={rules}/>
  </>
}

type PageState={initial:boolean;busy:boolean;error:boolean;hasMore:boolean;next:()=>void;retry:()=>void}

export function DiscoveryPageControls({page,rows=3}:{page:PageState;rows?:number}) {
  if(page.error)return <p className="pa-discovery-page-error" role="alert">{tr("loadFailed")} <button className="pa-pill" type="button" onClick={page.retry}>{tr("retry")}</button></p>
  if(page.initial)return <DiscoverySkeleton rows={rows}/>
  // The button keeps its place while the next page loads, so the list does not jump.
  return page.hasMore&&<button type="button" className="pa-pill pa-discovery-more" disabled={page.busy} onClick={page.next}>{tr(page.busy?"loading":"more")}</button>
}

export function DiscoverySkeleton({rows,className="pa-discovery-skeleton"}:{rows:number;className?:string}) {
  return <div className={className} role="status" aria-label={tr("loading")}>
    {Array.from({length:rows},(_,index)=><span key={index} aria-hidden="true"><i/><i/></span>)}
  </div>
}
