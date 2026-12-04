import {useEvery,useNow} from "../reads/hooks"
import {useEffect,useRef,useState,type KeyboardEvent} from "react"
import type {ProjectAssistantBotKey} from "@clawdline/contract"
import {ControlIcon} from "../ui/ControlIcon"
import {authorized,errorCode,failure,type SourceClient} from "./client"
import {memoryOutcomeUnknown} from "./chat-outcome"
import {WorkspaceDialog} from "./WorkspaceDialog"
import {DiscoveryArrows,DiscoveryEvidence} from "./DiscoveryEvidence"
import {DiscoveryHistory,DiscoveryPageControls,DiscoverySkeleton,type DiscoveryPanel} from "./DiscoveryHistory"
import {InboxIcon} from "./DiscoveryIcon"
import {discoveryWord as tr} from "./discovery-copy"
import {useDiscoveryPage,useDiscoveryRead} from "./discovery-reads"
import {findingTypes,roundRunning,type DiscoveryAction,type DiscoveryProject,type DiscoveryProposal,type DiscoveryRound,type FindingType} from "./discovery-model"

type WorkspaceProps={
  source:SourceClient;current:()=>readonly SourceClient[];botKey:ProjectAssistantBotKey;writable:boolean
  projects:DiscoveryProject[];initialProject?:string;refreshInbox:()=>void;inboxError:boolean;seenError:string;close:()=>void
}
type Undo={id:string;version:number}

export function DiscoveryWorkspace(props:WorkspaceProps) {
  const [project,setProject]=useState(()=>props.initialProject??props.projects[0]?.id??"")
  return <DiscoveryProjectWorkspace key={project} {...props} project={project} changeProject={setProject}/>
}

function DiscoveryProjectWorkspace({source,current,botKey,writable,projects,project,changeProject,refreshInbox,inboxError,seenError,close}:WorkspaceProps&{
  project:string;changeProject:(id:string)=>void
}) {
  const read=useDiscoveryRead(source,current,botKey)
  const [type,setType]=useState<FindingType|undefined>()
  const [panel,setPanel]=useState<DiscoveryPanel|null>(null)
  const [selected,setSelected]=useState("")
  const [detail,setDetail]=useState(false)
  const [side,setSide]=useState<"before"|"after">("before")
  const [reason,setReason]=useState<string|null>(null)
  const [dontRaise,setDontRaise]=useState(false)
  const [revision,setRevision]=useState(0)
  const [roundRevision,setRoundRevision]=useState(0)
  const refresh=()=>{setRevision(prev=>prev+1);refreshInbox()}
  const {mutate,busy,error,undo,setUndo}=useDiscoveryMutation(source,current,botKey,writable,refresh)
  const rounds=useDiscoveryPage<DiscoveryRound>(read,{collection:"rounds",project_id:project},revision+roundRevision)
  const query={collection:"findings" as const,project_id:project,type}
  const projectPending=projects.find(p=>p.id===project)?.pending??0
  const pending=useDiscoveryPage<DiscoveryProposal>(read,{...query,group:"pending"},revision+projectPending)
  const revisit=useDiscoveryPage<DiscoveryProposal>(read,{...query,group:"revisit"},revision)
  const judged=useDiscoveryPage<DiscoveryProposal>(read,{...query,group:"judged"},revision)
  const groups={pending,revisit,judged}
  const rows=[...pending.items,...revisit.items,...judged.items]
  const position=Math.max(0,rows.findIndex(row=>row.id===selected))
  const row=rows[position]
  const activeRound=rounds.items.find(roundRunning)
  const latestRound=activeRound??rounds.items[0]
  const name=tr("title")
  const projectName=projects.find(item=>item.id===project)?.name
  useEvery(5000,()=>setRoundRevision(old=>old+1),projects.some(p=>p.id===project&&p.running))

  const pick=(id:string)=>{
    setSelected(id);setPanel(null);setDetail(true);setSide("before");setReason(null);setDontRaise(false)
  }
  const back=()=>{setDetail(false);setPanel(null);setReason(null)}
  const move=(delta:number)=>{
    const target=rows[position+delta]
    if(target)pick(target.id)
  }
  const decide=async(decision:"accept"|"revisit"|"reject")=>{
    if(!row||row.state!=="pending"||!writable||busy)return
    const next=pending.items.find(item=>item.id!==row.id)
    if(!await mutate({action:"judge",id:row.id,version:row.version,decision,reason:reason??"",dont_raise:dontRaise}))return
    setReason(null);setDontRaise(false)
    if(next)pick(next.id)
    else if(decision!=="accept")back()
  }
  const undoAccept=async()=>{
    if(undo&&await mutate({action:"judge",id:undo.id,version:undo.version,decision:"undo"})){
      pick(undo.id);setUndo(null)
    }
  }
  const shortcuts=(event:KeyboardEvent<HTMLDialogElement>)=>{
    if(event.altKey||event.ctrlKey||event.metaKey||event.repeat||(event.target instanceof HTMLElement&&event.target.closest("input,textarea,select,[contenteditable=true]")))return
    if(panel||reason!==null)return
    const key=event.key.toLowerCase()
    if(key==="j"||key==="arrowdown"){event.preventDefault();move(1)}
    if(key==="k"||key==="arrowup"){event.preventDefault();move(-1)}
    if(row?.state!=="pending"||!writable||busy)return
    if(key==="y")void decide("accept")
    if(key==="r"&&!row.revisit)void decide("revisit")
    if(key==="n"){event.preventDefault();setReason("")}
  }
  return <WorkspaceDialog className="pa-discovery-workspace" name={name} onClose={close} onKeyDown={shortcuts}
    onEscape={()=>{if(reason!==null){setReason(null);setDontRaise(false);return false}return true}}>{dismiss=><>
    <header className="pa-artifact-bar">
      <button type="button" className="pa-circle" aria-label={tr("close")} onClick={dismiss}><ControlIcon name="close"/></button>
      <span className="pa-artifact-heading"><InboxIcon size={17}/><span>{[name,projectName].filter(Boolean).join(" · ")}</span></span>
      <span className="pa-discovery-keys">Y · R · N · J/K</span>
    </header>
    <div className="pa-discovery-body" data-detail={detail||undefined}>
      {latestRound&&<RoundStrip round={latestRound} stop={()=>void mutate({action:"stop",id:latestRound.id})} disabled={!writable||busy}/>}
      {projects.length>1&&<nav className="pa-discovery-projects" aria-label={tr("projects")}>{projects.map(p=>
        <button type="button" key={p.id} className="pa-pill" aria-pressed={project===p.id} onClick={()=>changeProject(p.id)}>
          {p.name}{p.pending>0&&<span className="pa-discovery-count">{p.pending}</span>}
        </button>)}</nav>}
      {(inboxError||error||seenError)&&<p className="pa-discovery-error" role="alert">{tr(
        error==="pa_outcome_unknown"||seenError==="pa_outcome_unknown"?"actionFailed":
        error==="pa_stale_version"?"staleJudgment":error||seenError?"actionRefused":"loadFailed"
      )} <button type="button" onClick={refresh}>{tr("refresh")}</button></p>}
      <div className="pa-discovery-content">
        <aside className="pa-discovery-list">
          <nav aria-label={tr("types")}>{[undefined,...findingTypes].map(item=>
            <button key={item??"all"} type="button" className="pa-pill" aria-pressed={type===item}
              onClick={()=>{setType(item);setSelected("");setReason(null);setSide("before")}}>{tr(item??"all")}</button>)}</nav>
          {Object.entries(groups).map(([group,page])=>group!=="pending"&&!page.items.length&&!page.error?null:<section key={group}>
            <h3>{tr(group)}{group==="pending"&&projectPending>0&&!type?<span>{projectPending}</span>:null}</h3>
            {group==="pending"&&page.loaded&&!page.items.length&&<p className="pa-discovery-none">{tr("nonePending")}</p>}
            {page.items.map(item=><button key={item.id} type="button" className="pa-discovery-row" aria-current={row?.id===item.id||undefined}
              onClick={()=>pick(item.id)}><strong>{item.title}</strong><small>{item.state==="pending"&&!item.revisit?
                tr(item.finding.type)+" · "+tr(item.finding.size):
                [tr(item.revisit?"revisit":item.state),item.deployed?tr("deployed"):"",item.reason].filter(Boolean).join(" · ")}</small></button>)}
            <DiscoveryPageControls page={page}/>
          </section>)}
          <footer>{(["history","rules","discarded"] as const).map(item=><button key={item} type="button"
            onClick={()=>{setPanel(item);setDetail(true)}}>{tr(item)}</button>)}</footer>
        </aside>
        {panel?<DiscoveryHistory panel={panel} project={project} round={latestRound} read={read} revision={revision} close={back} writable={writable} mutate={mutate}/>:(
          <FindingDetail source={source} machine={botKey.machine_id} row={row} position={position+1} total={rows.length}
            move={move} back={back} side={side} setSide={setSide} loading={pending.initial} undo={undo} undoAccept={undoAccept}
            reason={reason} setReason={setReason} dontRaise={dontRaise} setDontRaise={setDontRaise} decide={decide}
            busy={busy} writable={writable} projectName={projectName}/>
        )}
      </div>
    </div>
  </>}</WorkspaceDialog>
}

function useDiscoveryMutation(source:SourceClient,current:()=>readonly SourceClient[],botKey:ProjectAssistantBotKey,
  writable:boolean,refresh:()=>void) {
  const [undo,setUndo]=useState<Undo|null>(null)
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState("")
  const command=useRef<AbortController|null>(null)
  useEffect(()=>()=>command.current?.abort(),[])
  const mutate=async(q:DiscoveryAction)=>{
    if(!writable||!source.discoverySource?.discoveryAction||command.current)return false
    const control=new AbortController()
    command.current=control
    setBusy(true);setError("")
    try{
      const result=await authorized(source,current,signal=>source.discoverySource!.discoveryAction!(botKey,q,signal),control.signal)
      if(control.signal.aborted)return false
      if(!result.ok)throw failure("pa_outcome_unknown")
      if(q.decision==="accept"&&q.id&&result.version)setUndo({id:q.id,version:result.version})
      refresh()
      return true
    }catch(cause){
      if(!control.signal.aborted){setError(memoryOutcomeUnknown(cause)?"pa_outcome_unknown":errorCode(cause));refresh()}
      return false
    }finally{
      command.current=null
      if(!control.signal.aborted)setBusy(false)
    }
  }
  return {mutate,busy,error,undo,setUndo}
}

function RoundStrip({round,stop,disabled}:{round:DiscoveryRound;stop:()=>void;disabled:boolean}) {
  const progress=round.progress
  const now=useNow(1000,roundRunning(round)&&!!round.time_budget)
  const elapsed=round.started_at?Math.max(0,Math.floor((now-Date.parse(round.started_at))/1000)):0
  return <section className="pa-discovery-round">
    <div>
      <strong>{progress.looking_at?tr("lookingAt",{text:progress.looking_at}):round.focus}</strong>
      <small>{tr(roundRunning(round)?"running":round.status)} · {tr("found",{count:progress.found})} · {tr("discardedCount",{count:progress.discarded})}</small>
    </div>
    {roundRunning(round)&&<>
      {!!round.time_budget&&<progress aria-label={tr("elapsed")} value={Math.min(elapsed,round.time_budget)} max={round.time_budget}/>}
      <button type="button" className="pa-pill" disabled={disabled} onClick={stop}>{tr("stop")}</button>
    </>}
  </section>
}


function FindingDetail({source,machine,row,position,total,move,back,side,setSide,loading,undo,undoAccept,reason,setReason,
  dontRaise,setDontRaise,decide,busy,writable,projectName}:{
  source:SourceClient;machine:string;row:DiscoveryProposal|undefined;position:number;total:number
  move:(delta:number)=>void;back:()=>void;side:"before"|"after";setSide:(side:"before"|"after")=>void
  loading:boolean;undo:Undo|null;undoAccept:()=>void;reason:string|null;setReason:(value:string|null)=>void
  dontRaise:boolean;setDontRaise:(value:boolean)=>void;decide:(decision:"accept"|"revisit"|"reject")=>void
  busy:boolean;writable:boolean;projectName?:string
}) {
  const touch=useRef<number|null>(null)
  const parts=row?.finding
  return <main className="pa-discovery-detail">
  {row&&parts?<><DiscoveryArrows position={position} total={total} move={move} back={back}/>
    <div className="pa-discovery-compare" data-side={side} onTouchStart={event=>{touch.current=event.touches[0]?.clientX??null}}
      onTouchEnd={event=>{
        const end=event.changedTouches[0]?.clientX, start=touch.current
        touch.current=null
        if(start===null||end===undefined)return
        if(start-end>50){if(side==="before")setSide("after");else move(1)}
        if(end-start>50)setSide("before")
      }}>
      <small>{tr(parts.type)} · {tr(parts.size)} · {parts.benefit}</small><h2>{row.title}</h2>
      <div className="pa-discovery-toggle">{(["before","after"] as const).map(item=>
        <button key={item} type="button" className="pa-pill" aria-pressed={side===item} onClick={()=>setSide(item)}>{tr(item)}</button>)}</div>
      <div className="pa-discovery-evidence-pair">{(["before","after"] as const).map(item=>
        <DiscoveryEvidence key={item} side={item} value={parts[item]} title={tr(item)} round={parts.round_id} machine={machine} source={source}/>)}</div>
      <p><strong>{tr("source")}</strong> {parts.source}</p>
    </div>
  </>:loading?<DiscoverySkeleton rows={4} className="pa-discovery-skeleton pa-discovery-detail-skeleton"/>:<p className="pa-discovery-empty">{tr("empty")}</p>}
  {(undo||row?.state==="pending")&&<footer className="pa-discovery-judge">
    {undo&&<div className="pa-discovery-undo" role="status">{tr("workCreated")} <button type="button" disabled={busy||!writable} onClick={()=>void undoAccept()}>{tr("undo")}</button></div>}
    {row?.state==="pending"&&reason===null&&<div>
      <button type="button" className="pa-pill" data-primary onClick={()=>void decide("accept")} disabled={busy||!writable}>{tr("accept")} <kbd>Y</kbd></button>
      <button type="button" className="pa-pill" onClick={()=>void decide("revisit")} disabled={busy||!writable||row.revisit}>{tr("revisit")} <kbd>R</kbd></button>
      <button type="button" className="pa-pill" onClick={()=>setReason("")} disabled={busy||!writable}>{tr("reject")} <kbd>N</kbd></button>
    </div>}
    {row?.state==="pending"&&reason!==null&&<form onSubmit={event=>{event.preventDefault();void decide("reject")}}>
      <label>{tr("optionalReason")} <input autoFocus value={reason} onChange={event=>setReason(event.target.value)}/></label>
      <div>{["rare","already","priority"].map(item=><button key={item} type="button" className="pa-pill" onClick={()=>setReason(tr(item))}>{tr(item)}</button>)}</div>
      <label><input type="checkbox" checked={dontRaise} onChange={event=>setDontRaise(event.target.checked)}/> {tr("dontRaise",{project:projectName??""})}</label>
      <div><button type="submit" className="pa-pill" data-primary disabled={busy||!writable}>{tr("confirm")}</button>
        <button type="button" className="pa-pill" onClick={()=>{setReason(null);setDontRaise(false)}}>{tr("cancel")}</button></div>
    </form>}
  </footer>}
</main>
}
