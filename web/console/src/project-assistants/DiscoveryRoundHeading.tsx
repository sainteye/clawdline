import {useLayoutEffect,useRef,useState} from "react"
import {useNow} from "../reads/hooks"
import {bindNativeModalBackdrop} from "../modal-backdrop.js"
import {ControlIcon} from "../ui/ControlIcon"
import {InboxIcon} from "./DiscoveryIcon"
import {discoveryWord as tr} from "./discovery-copy"
import {discoveryRoundStatus,discoveryRoundTitle,roundRunning,type DiscoveryRound} from "./discovery-model"

/** One-line status of a round: what it looks at while it runs, then its outcome. */
export function discoveryRoundSummary(round:DiscoveryRound) {
  const progress=round.progress
  return [roundRunning(round)&&progress.looking_at?tr("lookingAt",{text:progress.looking_at}):tr(discoveryRoundStatus(round)),
    tr("found",{count:progress.found}),tr("discardedCount",{count:progress.discarded})].join(" · ")
}

/** The workspace's header pill names the latest round; its full brief, Project,
 *  status and controls open in a centered dialog at every width. */
export function DiscoveryRoundHeading({round,projectName,stop,disabled,showHistory}:{
  round?:DiscoveryRound;projectName?:string;stop:()=>void;disabled:boolean;showHistory:()=>void
}) {
  const [open,setOpen]=useState(false)
  if(!round)return <span className="pa-artifact-heading"><InboxIcon size={17}/><span>{[tr("title"),projectName].filter(Boolean).join(" · ")}</span></span>
  const title=discoveryRoundTitle(round)
  const summary=discoveryRoundSummary(round)
  return <>
    <button type="button" className="pa-artifact-heading pa-discovery-heading" aria-haspopup="dialog"
      title={[tr("roundHeading",{title}),round.project_name||projectName,summary].filter(Boolean).join("\n")} onClick={()=>setOpen(true)}>
      <InboxIcon size={17}/>
      <span className="pa-discovery-heading-text"><span>{tr("title")} · {title}</span><small>{summary}</small></span>
    </button>
    {open&&<DiscoveryRoundDialog round={round} title={title} summary={summary} projectName={round.project_name||projectName}
      stop={stop} disabled={disabled} close={()=>setOpen(false)} showHistory={()=>{setOpen(false);showHistory()}}/>}
  </>
}

function DiscoveryRoundDialog({round,title,summary,projectName,stop,disabled,close,showHistory}:{
  round:DiscoveryRound;title:string;summary:string;projectName?:string;stop:()=>void;disabled:boolean;close:()=>void;showHistory:()=>void
}) {
  const dialog=useRef<HTMLDialogElement>(null)
  useLayoutEffect(()=>{
    const node=dialog.current,opener=document.activeElement
    if(!node)return
    bindNativeModalBackdrop(node)
    node.showModal()
    return ()=>{node.close();if(opener instanceof HTMLElement&&opener.isConnected)opener.focus({preventScroll:true})}
  },[])
  const running=roundRunning(round)
  const now=useNow(1000,running&&!!round.time_budget)
  const elapsed=round.started_at?Math.max(0,Math.floor((now-Date.parse(round.started_at))/1000)):0
  return <dialog ref={dialog} className="pa-discovery-round-dialog" aria-label={tr("roundDetails")} data-modal-dismiss="true"
    onCancel={event=>{event.preventDefault();close()}}
    // The workspace's judgment shortcuts and its Esc stay with the workspace.
    onKeyDown={event=>{event.stopPropagation();if(event.key==="Escape"){event.preventDefault();close()}}}>
    <header>
      <h2>{tr("roundHeading",{title})}</h2>
      <button type="button" className="pa-circle" aria-label={tr("close")} title={tr("close")} onClick={close}><ControlIcon name="close"/></button>
    </header>
    <dl>
      {projectName&&<><dt>{tr("roundProject")}</dt><dd>{projectName}</dd></>}
      <dt>{tr("roundStatus")}</dt><dd>{summary}</dd>
      <dt>{tr("roundFocus")}</dt><dd className="pa-discovery-round-focus">{round.focus}</dd>
    </dl>
    {running&&!!round.time_budget&&<progress aria-label={tr("elapsed")} value={Math.min(elapsed,round.time_budget)} max={round.time_budget}/>}
    <footer>
      <button type="button" className="pa-pill" onClick={showHistory}>{tr("history")}</button>
      {running&&<button type="button" className="pa-pill" disabled={disabled} onClick={stop}>{tr("stop")}</button>}
    </footer>
  </dialog>
}
