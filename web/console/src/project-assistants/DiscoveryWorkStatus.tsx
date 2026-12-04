import type {ProjectAssistantBotKey} from "@clawdline/contract"
import type {DiscoveryWork} from "./discovery-model"
import {discoveryWord as tr} from "./discovery-copy"
import type {OpenWorkDestination,WorkDestination} from "./work-destination"

export function DiscoveryWorkStatus({work,botKey,takeoverOff,open,showTitle=false}:{
  work:DiscoveryWork;botKey:ProjectAssistantBotKey;takeoverOff:boolean;open?:OpenWorkDestination;showTitle?:boolean
}) {
  const target:WorkDestination={
    board_item_id:work.work_id,task_id:work.task_id??"",worker_session:work.worker_session,worker_terminal:work.worker_terminal,
    fence:{key:botKey,project:{machine_id:botKey.machine_id,project_id:work.project_id}},
  }
  return <div className="pa-discovery-work">
    <small>{showTitle&&work.title?work.title+" · ":""}{tr(work.state)}</small>
    {work.state==="workCreated"&&(work.handoff==="off"||!work.handoff&&takeoverOff)&&<small>{tr("takeoverOff")}</small>}
    {work.state==="workCreated"&&work.handoff==="failed"&&<small>{tr("handoffFailed")}</small>}
    {open&&<div className="pa-discovery-work-links">
      <button type="button" className="pa-pill" onClick={()=>open(target)}>{tr("openBoard")}</button>
      {target.worker_session&&target.worker_terminal&&
        <button type="button" className="pa-pill" onClick={()=>open(target,"session")}>{tr("openSession")}</button>}
    </div>}
  </div>
}
