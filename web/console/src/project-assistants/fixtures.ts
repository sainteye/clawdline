/** Synthetic source fixture. No HTTP, provider, recorder, real Session or model dependency. */
import React from "react"
import { createRoot } from "react-dom/client"
import type * as W from "@clawdline/contract"
import type { SourceClient } from "./client"
import { failure } from "./client"
import { Bots } from "./Bots"
import { BotOrb } from "./BotOrb"
import { BotAvatar } from "./BotAvatar"
import { avatarPaths, palette } from "./avatar-paths"
import { createViewState, sameBot, sameFence } from "./view-state"
import { turnSummary } from "./read-views"
import { bootCatalog } from "../catalog"
export const contractVersion="project-assistants.v1"
export interface FixtureLog {method:string;machine:string;request:unknown}
function applyFixtureBotEdit(bot:W.ProjectAssistantBot,settings:W.ProjectAssistantEditSettings,contextUsage:{bot:string;usage:W.ProjectAssistantContextUsage}|undefined) {
  Object.assign(bot,{name:settings.name,appearance:settings.appearance,instructions:{...bot.instructions,text:settings.instructions,revision:bot.instructions.revision+1},version:bot.version+1,...(settings.background_threads!==undefined?{background_threads:settings.background_threads}:{})})
  return settings.roster?.fresh_context&&contextUsage?.bot===bot.key.bot_id?undefined:contextUsage
}
function seedExchangeLayout(input:{
  language:string;at:string;bots:W.ProjectAssistantBot[];messages:Map<string,W.ProjectAssistantMessage[]>
  backgroundTasks:Map<string,W.ProjectAssistantBackgroundTaskSummary[]>
  fence:(bot:W.ProjectAssistantBot)=>W.ProjectAssistantFence;push:(event:W.ProjectAssistantEvent)=>void
},review:boolean) {
  const {language,at,bots,messages,backgroundTasks,fence,push}=input
  const bot=bots[2]!,peer=bots[3]!,zh=language==="zh-Hant"
  bot.name="Beacon"
  bot.agent="codex"
  peer.name="Clawdline"
  const {machine_id:machineID}=bot.key,project=bot.project
  const f=fence(bot),rows:W.ProjectAssistantMessage[]=[],tasks:W.ProjectAssistantBackgroundTaskSummary[]=[]
  const append=(id:string,text:string,extra:Partial<W.ProjectAssistantMessage>={})=>rows.push({id,seq:rows.length+1,kind:"notice",text,at,fence:f,turn_id:"",quote_message_id:"",...extra})
  append("exchange-layout-reply",zh?"我會在這裡整理檢查結果。":"I’ll collect the check results here.",{kind:"assistant"})
  const exchange=(id:string,request:string,reply:string,ended_at:string)=>{
    const worker:W.ProjectAssistantBot={...bot,hidden:true,key:{machine_id:machineID,bot_id:`thread-${id}`},conversation_id:id}
    bots.push(worker)
    messages.set(worker.key.bot_id,[{id:`${id}-brief`,seq:1,kind:"user",text:request,at,fence:fence(worker),turn_id:"",quote_message_id:""},{id:`${id}-reply`,seq:2,kind:"assistant",text:reply,at:ended_at,fence:fence(worker),turn_id:"",quote_message_id:""}])
    append(`${id}-input`,request,{exchange:{id,project,source:{key:peer.key,conversation_id:peer.conversation_id},target:{key:bot.key,conversation_id:bot.conversation_id},source_turn_id:`${id}-source`,request_turn_id:`${id}-request`,request,reply,outcome:"completed",delivery:"delivered",request_at:at,reply_at:ended_at,revision:3,hops:1}})
    tasks.push({id,origin_message_id:`${id}-input`,title:request,state:"succeeded",worker:worker.key,started_at:at,ended_at})
  }
  exchange("exchange-layout-first",zh?"整理今天的檢查結果。":"Summarize today’s checks.",zh
    ?"**11 月 12 日（台北時間）**\n\n### 需要處理\n\n1. **今日｜檢查匯出報表**，確認每個欄位都有值，並記錄任何需要補查的項目。\n2. 更新排程清單，先安排仍在等待回覆的項目。\n3. 將檢查結果整理給交接的同事。"
    :"**November 12 (Taipei time)**\n\n### Needs attention\n\n1. **Today | Review the export**, check that every field has a value, and record anything that still needs investigating.\n2. Update the schedule and prioritize items awaiting a reply.\n3. Summarize the results for the handover.","2026-11-12T06:25:11Z")
  const turn:W.ProjectAssistantTurn={id:"exchange-layout-compact",message_id:"compact-request",origin:"compact",state:"succeeded",fence:f,started_at:at,idempotency_key:"exchange-layout-compact",memory_revision:1,instructions:bot.instructions}
  append(turn.message_id,"Compact now / 立即壓縮",{turn_id:turn.id})
  append(`compacted-${turn.id}`,"Earlier context was summarized to make room",{turn_id:turn.id,notice:{key:"compacted"}})
  push({id:turn.id,seq:0,at,version:contractVersion,kind:"turn_updated",fence:f,turn})
  exchange("exchange-layout-second",zh?"核對更新後的清單。":"Check the updated list.",zh
    ?"### 檢查結果\n\n1. **已確認｜欄位完整**，新舊資料的欄位一致。\n2. **待追蹤｜排程更新**，已把相關時間寫進交接摘要，請在下一次同步時再核對。"
    :"### Review results\n\n1. **Confirmed | Complete fields** in both versions of the export.\n2. **Follow-up | Schedule update** recorded in the handover notes for the next sync.","2026-11-12T06:22:47Z")
  messages.set(bot.key.bot_id,rows)
  backgroundTasks.set(bot.key.bot_id,tasks)
  if(review)seedExchangeReview(input)
}

function seedExchangeReview({language,at,bots,messages,backgroundTasks,fence,push}:Parameters<typeof seedExchangeLayout>[0]) {
  const bot=bots[2]!,peer=bots[3]!,f=fence(bot),zh=language==="zh-Hant"
  const worker:W.ProjectAssistantBot={...bot,hidden:true,key:{...bot.key,bot_id:"thread-exchange-layout-incoming"},conversation_id:"exchange-layout-incoming"}
  bots.push(worker)
  const rows=messages.get(bot.key.bot_id)!
  const history=Array.from({length:16},(_,index):W.ProjectAssistantMessage=>({
    id:`exchange-history-${index}`,seq:0,kind:index%2?"assistant":"user",
    text:zh?"請核對清單內容，確認下一步。":"Check the list and confirm the next step.",at,fence:f,turn_id:"",quote_message_id:"",
  }))
  const turn:W.ProjectAssistantTurn={id:"exchange-layout-current",message_id:"exchange-layout-current-request",origin:"user",state:"running",fence:f,started_at:at,idempotency_key:"exchange-layout-current",memory_revision:1,instructions:bot.instructions}
  const workerTurn:W.ProjectAssistantTurn={...turn,id:"exchange-layout-worker",message_id:"exchange-layout-worker-brief",origin:"bot_request",exchange_id:worker.conversation_id,hops:1,fence:fence(worker)}
  const current:W.ProjectAssistantMessage={...rows[0]!,id:turn.message_id,kind:"user",turn_id:turn.id,text:zh?"請和 Orbit 核對最後一筆。":"Check the last item with Orbit."}
  const outgoing:W.ProjectAssistantMessage={...rows[1]!,id:"exchange-layout-outgoing",turn_id:turn.id,exchange:{
    id:"exchange-layout-outgoing",project:bot.project,source:{key:bot.key,conversation_id:bot.conversation_id},target:{key:peer.key,conversation_id:peer.conversation_id},
    source_turn_id:turn.id,request_turn_id:"orbit-request",request:current.text,outcome:"sent",request_at:at,revision:2,hops:1,
  }}
  const incoming:W.ProjectAssistantMessage={...rows[1]!,id:"exchange-layout-incoming",turn_id:"",exchange:{
    ...rows[1]!.exchange!,id:worker.conversation_id,source_turn_id:"orbit-source-turn",request_turn_id:workerTurn.id,
    reply:undefined,reply_at:undefined,outcome:"sent",revision:2,
  }}
  peer.name="Orbit"
  messages.set(bot.key.bot_id,[...history,...rows,current,outgoing,incoming].map((message,index)=>({...message,seq:index+1})))
  backgroundTasks.get(bot.key.bot_id)!.push({
    id:worker.conversation_id,origin_message_id:incoming.id,title:zh?"核對排程的最後一筆並整理結果":"Check the final scheduled item and summarize the results",state:"active",worker:worker.key,started_at:at,
  })
  push({id:turn.id,seq:0,at,version:contractVersion,kind:"turn_updated",fence:f,turn})
  messages.set(worker.key.bot_id,[{...incoming,id:workerTurn.message_id,kind:"user",seq:1,fence:workerTurn.fence,turn_id:workerTurn.id,exchange:undefined}])
  push({id:workerTurn.id,seq:0,at,version:contractVersion,kind:"turn_updated",fence:workerTurn.fence,turn:workerTurn})
}

const stepKey=(t:W.ProjectAssistantTrace)=>JSON.stringify([t.turn_id,t.id||t.category])
// Like the store, a step with its own id is its own row; others share their category's row.
const traceRowID=(t:W.ProjectAssistantTrace)=>`trace-${t.turn_id}-${t.id||t.category}`
// Like the store: a step's first event dates it, its latest event dates its last change.
function traceTimes(events:readonly W.ProjectAssistantEvent[],trace:W.ProjectAssistantTrace) {
  const dated=events.filter(e=>e.trace&&stepKey(e.trace)===stepKey(trace)).map(e=>e.at)
  return {started_at:trace.id?dated[0]:dated.at(-1),updated_at:dated.at(-1)}
}
// The store's detail cursor follows the step's latest snapshot, so a changed step is read again.
const traceSeq=(events:readonly W.ProjectAssistantEvent[],trace:W.ProjectAssistantTrace)=>events.filter(e=>e.trace&&stepKey(e.trace)===stepKey(trace)).at(-1)?.seq??0

/** The review seed's running thread: one recorded step at a time, then its end. */
function threadControls({machineID,events,messages,backgroundTasks,fence,push,find}:{machineID:string;events:W.ProjectAssistantEvent[];
  messages:Map<string,W.ProjectAssistantMessage[]>;backgroundTasks:Map<string,W.ProjectAssistantBackgroundTaskSummary[]>;
  fence:(bot:W.ProjectAssistantBot)=>W.ProjectAssistantFence;push:(event:W.ProjectAssistantEvent)=>void;find:(key:W.ProjectAssistantBotKey)=>W.ProjectAssistantBot}) {
  const worker=()=>find({machine_id:machineID,bot_id:"thread-exchange-layout-incoming"})
  return {
    threadStep(id:string,category:string,text:string,complete:boolean,time:string){
      push({id:`thread-step-${id}-${events.length}`,seq:0,at:time,version:contractVersion,kind:"trace_updated",fence:fence(worker()),trace:{id,turn_id:"exchange-layout-worker",category,text,complete}})
    },
    finishThread(reply:string,time:string){
      const bot=worker(),f=fence(bot)
      const turn=[...events].reverse().find(e=>e.turn?.id==="exchange-layout-worker")!.turn!
      push({id:"thread-finished",seq:0,at:time,version:contractVersion,kind:"turn_updated",fence:f,turn:{...turn,state:"succeeded",completed_at:time} as W.ProjectAssistantTurn})
      const rows=messages.get(bot.key.bot_id)??[]
      const message:W.ProjectAssistantMessage={id:"thread-reply",seq:rows.length+1,kind:"assistant",text:reply,at:time,fence:f,turn_id:turn.id,quote_message_id:""}
      messages.set(bot.key.bot_id,[...rows,message])
      push({id:"thread-reply-created",seq:0,at:time,version:contractVersion,kind:"message_created",fence:f,message})
      for(const task of [...backgroundTasks.values()].flat())if(task.id===bot.conversation_id)Object.assign(task,{state:"succeeded",ended_at:time})
    },
  }
}

export function fixtureSource(machineID="studio",log:FixtureLog[]=[]) {
  const project:W.ProjectAssistantProjectScope={machine_id:machineID,project_id:"project",canonical_id:"canonical",kind:"repository"}
  const at="2026-11-12T06:20:00Z"
  const names=["Project assistant","Code review","Interface design","Documentation","Research","Testing"]
  const shapes=Object.keys(avatarPaths) as W.ProjectAssistantShape[]
  const bots:W.ProjectAssistantBot[]=names.map((name,i)=>({key:{machine_id:machineID,bot_id:`bot-${i}`},project,name,appearance:{shape:shapes[i],color:palette[i]},agent:i%2?"codex":"claude",conversation_id:`chat-${i}`,created_at:at,updated_at:at,version:1,permission_policy:"ask",instructions:{text:"Plan work and delegate changes through isolated tasks.",revision:1,role_snapshot_ref:""}}))
  let state:W.ProjectAssistantSourceState="online",access:W.ProjectAssistantAccess="interactive",seq=0
  const events:W.ProjectAssistantEvent[]=[],messages=new Map<string,W.ProjectAssistantMessage[]>(),receipts=new Map<string,W.ProjectAssistantReceipt>(),readSequences=new Map<string,number>()
  let getGate:Promise<void>|null=null,releaseGet:(()=>void)|null=null
  let releaseStop:((state:W.ProjectAssistantEffectState)=>void)|undefined,stopReply:Promise<W.ProjectAssistantEffectState>|undefined
  let generation=1,expiredCursor=false,exportFailure:"ok"|"pa_offline"|"pa_revoked"|"pa_capacity_full"="ok"
  let eventGate:Promise<void>|null=null,exportGate:Promise<void>|null=null,releaseEvents:(()=>void)|null=null,releaseExport:(()=>void)|null=null
  const conversation=(bot:W.ProjectAssistantBot):W.ProjectAssistantConversation=>({id:bot.conversation_id,key:bot.key,binding_id:"fixture-binding",generation,active_turn_id:"",last_message_seq:messages.get(bot.key.bot_id)?.length??0,memory_revision:1,version:1})
  const fence=(bot:W.ProjectAssistantBot):W.ProjectAssistantFence=>({key:bot.key,project:bot.project,conversation_id:bot.conversation_id,binding_id:"fixture-binding",generation})
  for(const bot of bots)messages.set(bot.key.bot_id,[{id:`${bot.key.bot_id}-user`,seq:1,kind:"user",text:"Help me plan the next tasks.",at,fence:fence(bot),turn_id:"turn-1",quote_message_id:""},{id:`${bot.key.bot_id}-reply`,seq:2,kind:"assistant",text:"I split the work into five tasks. First freeze the shared contract, then work in parallel.\nYou can give me the next task.",at,fence:fence(bot),turn_id:"turn-1",quote_message_id:""}])
  let projectCount=1,projectRevision=1,projectFailure:W.ProjectAssistantErrorCode|null=null,projectInvalid:string|null=null,unknownCreate=false
  let projectGate:Promise<void>|null=null,releaseProjects:(()=>void)|null=null
  let createGate:Promise<void>|null=null,releaseCreate:(()=>void)|null=null
  let statusGate:Promise<void>|null=null,releaseStatus:(()=>void)|null=null
  const created=new Set<string>()
  let lostCreateReply=false
  let contextUsage:{bot:string;usage:W.ProjectAssistantContextUsage}|undefined
  const backgroundTasks=new Map<string,W.ProjectAssistantBackgroundTaskSummary[]>()
  let sharedFile:{output:W.ProjectAssistantOutput;bytes:Uint8Array;message:W.ProjectAssistantMessage}|undefined
  const capabilities=(bot:W.ProjectAssistantBot):W.ProjectAssistantCapabilities=>({key:bot.key,project,agent:bot.agent,cli_version:"scripted",adapter_version:"fixture",read_only_enforced:false,resume:false,send_message:false,native_memory:"unknown",native_memory_verified:false,evidence:"synthetic metadata; no native provider admitted",unavailable:failure("adapter_not_found").error})
  const status=():W.ProjectAssistantSourceStatus=>({machine_id:machineID,state,access,readable:state!=="revoked"&&state!=="unpaired",writable:state==="online"&&access==="interactive",fresh:state==="online",observed_at:at,capabilities:bots.map(capabilities)})
  const check=(method:string,request:unknown,signal:AbortSignal,write=false)=>{
    log.push({method,machine:machineID,request})
    if(signal.aborted)throw new DOMException("Aborted","AbortError")
    if(state!=="online")throw failure(state==="revoked"?"pa_revoked":state==="unsupported"?"pa_unsupported":state==="unpaired"?"pa_unpaired":"pa_offline")
    if(write&&access!=="interactive")throw failure("pa_read_only")
  }
  const find=(key:W.ProjectAssistantBotKey)=>{const bot=bots.find(b=>sameBot(b.key,key));if(!bot)throw failure("pa_not_found");return bot}
  let decisionTurn="",decisionQuestion=""
  const receive=(cmd:W.ProjectAssistantCommand):W.ProjectAssistantReceipt=>{let r=receipts.get(cmd.idempotency_key);if(!r){r={id:crypto.randomUUID(),command:cmd,state:"accepted",event_seq:seq,resource_id:cmd.key.bot_id};receipts.set(cmd.idempotency_key,r)}return r}
  const summary=(bot:W.ProjectAssistantBot):W.ProjectAssistantBotSummary=>{
    const rows=messages.get(bot.key.bot_id),seq=readSequences.get(bot.conversation_id)??(bot.key.bot_id==="bot-0"?0:rows?.length??0)
    const question=bot.key.bot_id==="bot-0"?decisionQuestion:""
    return {bot,source:status(),activity:question?"Asks: "+question:bot.key.bot_id==="bot-2"?"Working through the interface flow…":"",activity_at:at,latest_message:rows?.at(-1)?.text??"",latest_message_kind:rows?.at(-1)?.kind,unread_count:Math.max(0,(rows?.length??0)-seq),pending_permissions:question||bot.key.bot_id==="bot-1"?1:0,read_cursor:{key:bot.key,conversation_id:bot.conversation_id,reader_id:"fixture",message_seq:seq},version:bot.version}
  }
  const push=(event:W.ProjectAssistantEvent)=>{events.push({...event,seq:++seq,id:event.id||crypto.randomUUID()})}
  const permissionBot=bots[1]
  push({id:"offer-event",seq:0,at,version:contractVersion,kind:"permission_offered",fence:fence(permissionBot),permission:{id:"permission-1",native_request_id:"request-1",turn_id:"turn-1",fence:fence(permissionBot),state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",options:[{id:"yes",kind:"allow_once",label:"Allow once",allow:true,read_only:true},{id:"no",kind:"reject_once",label:"Deny",allow:false,read_only:true},{id:"always",kind:"allow_always",label:"Always",allow:true,read_only:true}]}})
  push({id:"work-event",seq:0,at,version:contractVersion,kind:"work_updated",fence:fence(bots[0]),work:{id:"work-1",fence:fence(bots[0]),turn_id:"turn-1",board_item_id:"PA-01",task_id:"task-1",state:"accepted",landing_commit:"",auto_close:true,result_message_id:""}})
  push({id:"trace-event",seq:0,at,version:contractVersion,kind:"trace_updated",fence:fence(bots[0]),trace:{turn_id:"turn-1",category:"read",complete:true,text:"Reviewed the shared contract and split independent changes."}})
  const memory:W.ProjectAssistantMemoryRevision={key:bots[0].key,project,revision:1,forgotten_through:0,forgotten_source_ids:[]}
  let detailFailure:W.ProjectAssistantErrorCode|null=null,detailFenceChange=false
  let snapshotHolds:{release:()=>void;signal:AbortSignal}[]|null=null
  let compactTurn:W.ProjectAssistantTurn|null=null
  let viewFailure:W.ProjectAssistantErrorCode|null=null,viewInvalid:string|null=null,viewUnsupported=false,legacyForbidden=false,viewOversized=false
  let viewGate:Promise<void>|null=null,releaseView:(()=>void)|null=null,holdMode:W.ProjectAssistantReadViewMode|null=null
  let historyGate:Promise<void>|null=null,releaseHistory:(()=>void)|null=null
  let progressEnabled=false
  const traceKey=(t:W.ProjectAssistantTrace)=>JSON.stringify([t.turn_id,t.id||t.category])
  const readEpoch=`${machineID}-epoch-1`
  const latest=<T,>(rows:readonly T[],identity:(row:T)=>string):T[]=>[...new Map(rows.map(row=>[identity(row),row])).values()]
  const readPage=(r:W.ProjectAssistantReadViewRequest):W.ProjectAssistantReadViewResponse=>{
    const bot=find(r.key),f=fence(bot),own=events.filter(e=>sameBot(e.fence.key,r.key)),current=own.filter(e=>sameFence(e.fence,f))
    const offers=latest(current.flatMap(e=>e.permission?[e.permission]:[]),p=>p.id).filter(p=>p.state==="pending")
    const traces=latest(current.flatMap(e=>e.trace?[e.trace]:[]),traceKey)
    const detailID=(trace:W.ProjectAssistantTrace)=>progressEnabled?traceKey(trace):traceRowID(trace)
    const turns=latest(own.flatMap(e=>e.turn?[e.turn]:[]),t=>t.id)
    const pending=turns.filter(t=>["accepted","queued","running","waiting_permission"].includes(t.state))
    const head:W.ProjectAssistantReadViewHead={key:bot.key,project:bot.project,conversation:conversation(bot),current_fence:f,bot_version:bot.version,memory_revision:memory.revision,event_frontier:seq,unknown_turn_count:turns.filter(t=>t.state==="unknown").length,queued_turn_count:pending.filter(t=>t.state==="queued"||t.state==="accepted").length,pending_permission_count:offers.length,background_tasks:backgroundTasks.get(bot.key.bot_id),trace_category_count:r.defer_trace_count&&r.mode!=="traces"?0:traces.length}
    head.conversation.memory_revision=memory.revision
    head.conversation.active_turn_id=pending.find(t=>sameFence(t.fence,f)&&["running","waiting_permission"].includes(t.state))?.id??offers[0]?.turn_id??""
    if(contextUsage?.bot===bot.key.bot_id&&!head.conversation.active_turn_id)head.context_usage={...contextUsage.usage}
    const response:W.ProjectAssistantReadViewResponse={contract_version:contractVersion,mode:r.mode,source:status(),source_epoch:readEpoch,head,items:[],has_more:false,next_cursor:"",next_seq:0}
    const work=latest(own.filter(e=>e.work),e=>e.work!.id)
    const timeline:W.ProjectAssistantReadViewItem[]=[...(messages.get(bot.key.bot_id)??[]).map(message=>({id:message.id,kind:"message" as const,anchor_message_seq:message.seq,observed_event_seq:seq,message})),...work.map(event=>({id:event.work!.id,kind:"work" as const,anchor_message_seq:messages.get(bot.key.bot_id)?.find(m=>m.turn_id===event.work!.turn_id)?.seq??0,observed_event_seq:seq,work:event.work}))].sort((a,b)=>a.anchor_message_seq-b.anchor_message_seq||(a.kind<b.kind?-1:a.kind>b.kind?1:0)||(a.id<b.id?-1:a.id>b.id?1:0))
    const ref=(kind:string,id:string)=>`${readEpoch}:${generation}:${kind}:${encodeURIComponent(id)}`
    const paginate=(rows:W.ProjectAssistantReadViewItem[],mode:string)=>{const offset=r.cursor?Number(r.cursor.split(":").at(-1)):0;response.items=rows.slice(offset,offset+r.page_size);response.has_more=offset+response.items.length<rows.length;response.next_cursor=response.has_more?`${mode}:${offset+response.items.length}`:""}
    if(r.mode==="snapshot"||r.mode==="history"){
      const count=r.mode==="snapshot"?timeline.length:Number(r.cursor.split(":").at(-1)),start=Math.max(0,count-r.page_size)
      response.items=timeline.slice(start,count);response.has_more=start>0;response.next_cursor=start?`history:${start}`:""
      if(r.mode==="snapshot"){
        const queued=new Set(pending.filter(t=>t.state==="queued"||t.state==="accepted").map(t=>t.message_id)),last=turns.filter(t=>sameFence(t.fence,f)&&!["accepted","queued","running","waiting_permission"].includes(t.state)).at(-1)
        response.snapshot={bot,pending_turns:pending.map(turnSummary),queued_messages:(messages.get(bot.key.bot_id)??[]).filter(m=>queued.has(m.id)),...(last?{last_turn:turnSummary(last)}:{})}
      }
    }else if(r.mode==="events"){
      const matching=own.filter(e=>e.seq>r.after_seq);response.items=matching.slice(0,r.page_size).map(event=>({id:event.id,kind:"event",anchor_message_seq:0,observed_event_seq:event.seq,event}));response.has_more=matching.length>response.items.length;response.next_seq=response.items.at(-1)?.event?.seq??r.after_seq
    }else if(r.mode==="permissions")paginate(offers.map(permission=>({id:permission.id,kind:"permission_summary",anchor_message_seq:0,observed_event_seq:seq,permission_summary:{id:permission.id,fence:permission.fence,turn_id:permission.turn_id,state:permission.state,expires_at:permission.expires_at,detail_cursor:ref("permission",permission.id),...(permission.kind==="decision"?{tool_kind:"decision",title:permission.decision?.question??""}:{})}})),"permissions")
    else if(r.mode==="progress"){
      const steps=latest(own.filter(e=>e.trace?.category==="agent_message_chunk"),e=>traceKey(e.trace!))
      paginate(steps.map(event=>{
        const trace=event.trace!,id=traceKey(trace)
        const chunks=trace.id?own.filter(e=>e.trace&&traceKey(e.trace)===id):[event]
        return {id,kind:"trace" as const,anchor_message_seq:0,observed_event_seq:event.seq,
          occurred_at:chunks[0].at,trace:{...trace,text:chunks.map(e=>e.trace!.text).join("")}}
      }).reverse(),"progress")
    }
    else if(r.mode==="traces")paginate(traces.map((trace,i)=>({id:detailID(trace),kind:"trace_summary" as const,anchor_message_seq:0,observed_event_seq:seq,trace_summary:{id:detailID(trace),turn_id:trace.turn_id,category:trace.category,complete:trace.complete,detail_cursor:ref("trace",`${i}.${traceSeq(current,trace)}`),...traceTimes(current,trace)}})).reverse(),"traces")
    else{
      const prefix=`${readEpoch}:${generation}:`,parts=r.cursor.slice(prefix.length).split(":")
      if(!r.cursor.startsWith(prefix))throw failure("pa_cursor_expired")
      if(parts[0]==="permission"){const permission=offers.find(p=>p.id===decodeURIComponent(parts[1]));if(!permission)throw failure("pa_not_found");response.items=[{id:permission.id,kind:"permission",anchor_message_seq:0,observed_event_seq:seq,permission}]}
      else{const trace=traces[Number.parseInt(parts[1],10)];if(!trace)throw failure("pa_not_found");response.items=[{id:detailID(trace),kind:"trace",anchor_message_seq:0,observed_event_seq:seq,trace}]}
    }
    return structuredClone(response)
  }
  const api:SourceClient={machineID,machineName:machineID,authorizationRevision:`${machineID}-grant-1`,
    canReadProgress:()=>progressEnabled,
    async status(signal){log.push({method:"status",machine:machineID,request:null});if(signal.aborted)throw new DOMException("Aborted","AbortError");const answer={contract_version:contractVersion,sources:[status()]};if(statusGate)await statusGate;return answer},
    async projects(r,signal){
      check("projects",r,signal)
      if(r.machine_id!==machineID)throw failure("pa_scope_denied")
      if(projectFailure)throw failure(projectFailure)
      const offset=r.cursor?Number(r.cursor.split(":")[1]):0
      if(r.cursor&&!r.cursor.startsWith(`${projectRevision}:`))throw failure("pa_cursor_expired")
      const items=Array.from({length:projectCount},(_,i)=>({target:{machine_id:machineID,project_id:i?`project-${i}`:"project"},label:i<2?"Clawdline":`Project ${i+1}`})).slice(offset,offset+r.page_size)
      const more=offset+items.length<projectCount
      const answer:W.ProjectAssistantProjectsResponse={contract_version:contractVersion,source:status(),agents:["claude","codex","antigravity"],revision:String(projectRevision),items,next_cursor:more?`${projectRevision}:${offset+items.length}`:"",has_more:more}
      if(projectInvalid==="foreign"&&items[0])items[0].target.machine_id="foreign"
      if(projectInvalid==="duplicate"&&items[0])items.push(items[0])
      if(projectInvalid==="cursor"){answer.next_cursor=r.cursor;answer.has_more=true}
      if(projectInvalid==="revision"&&r.cursor)answer.revision="different"
      // Deliberately ignore cancellation after capture to test the publication fence.
      if(projectGate)await projectGate
      return answer
    },
    async list(r,s){check("list",r,s);const matches=bots.filter(b=>!r.query||`${b.name} Clawdline ${summary(b).latest_message}`.toLowerCase().includes(r.query.toLowerCase()));const offset=Number(r.cursor||0);const items=matches.slice(offset,offset+3);return{contract_version:contractVersion,items:items.map(summary),sources:[status()],next_cursor:offset+3<matches.length?String(offset+3):""}},
    async output(r,s){
      check("output",r,s)
      const file=sharedFile
      if(!file||r.id!==file.output.id||r.message_id!==file.message.id||!sameBot(r.key,file.message.fence.key))throw failure("pa_not_found")
      let raw=""
      for(const byte of file.bytes.slice(r.offset,r.offset+384*1024))raw+=String.fromCharCode(byte)
      return {contract_version:contractVersion,key:r.key,conversation_id:r.conversation_id,message_id:r.message_id,output:file.output,source:status(),offset:r.offset,data:btoa(raw)}
    },
    async get(r,s){if(legacyForbidden)throw new Error("legacy GET forbidden");if(getGate)await getGate;check("get",r,s);const bot=find(r);return{contract_version:contractVersion,bot,conversation:conversation(bot),source:status()}},
    async create(r,s){check("create",r,s,true);if(createGate)await createGate;if(unknownCreate)throw failure("pa_outcome_unknown");let bot=bots.find(b=>sameBot(b.key,r.command.key));if(!bot){bot={...bots[0],key:r.command.key,name:r.settings.name,appearance:r.settings.appearance,agent:r.settings.agent,permission_policy:r.settings.permission_policy,conversation_id:crypto.randomUUID(),instructions:{text:r.settings.instructions,revision:1,role_snapshot_ref:r.settings.role_snapshot_ref}};bot.project={...project,...r.settings.target};bots.push(bot);created.add(bot.key.bot_id);messages.set(bot.key.bot_id,[])}if(lostCreateReply)throw failure("pa_outcome_unknown");return{contract_version:contractVersion,bot,receipt:receive(r.command)}},
    async edit(r,s){check("edit",r,s,true);const bot=find(r.command.key);if(bot.version!==r.settings.expected_version)throw failure("pa_stale_version");contextUsage=applyFixtureBotEdit(bot,r.settings,contextUsage);return{contract_version:contractVersion,bot,receipt:receive(r.command)}},
    async history(r,s){if(legacyForbidden)throw new Error("legacy history forbidden");check("history",r,s);const bot=find(r.key),all=(messages.get(r.key.bot_id)??[]).filter(m=>!r.before_seq||m.seq<r.before_seq),items=all.slice(-r.page_size);return{contract_version:contractVersion,conversation:conversation(bot),items,has_more:all.length>items.length,next_before_seq:items[0]?.seq??0}},
    async view(r,s){
      check("view",r,s)
      if(viewUnsupported)throw failure("pa_unsupported")
      if(r.mode!=="snapshot"&&r.source_epoch!==readEpoch)throw failure("pa_cursor_expired")
      if(r.mode==="events"&&expiredCursor&&sameBot(r.key,bots[0].key))throw failure("pa_cursor_expired")
      if(r.mode==="snapshot"&&sameBot(r.key,bots[0].key)){
        if(viewFailure||exportFailure!=="ok")throw failure(viewFailure??exportFailure as W.ProjectAssistantErrorCode)
        expiredCursor=false
      }
      if(viewOversized&&r.mode==="detail")throw failure("pa_capacity_full")
      if(detailFailure&&r.mode==="detail")throw failure(detailFailure)
      const answer=readPage(r)
      if(detailFenceChange&&r.mode==="detail"){
        answer.head.current_fence.generation++;answer.head.conversation.generation++
        if(answer.items[0].permission)answer.items[0].permission.fence.generation=answer.head.current_fence.generation
      }
      if(snapshotHolds&&r.mode==="snapshot")await new Promise<void>(resolve=>snapshotHolds!.push({release:resolve,signal:s}))
      if(viewInvalid==="mode")answer.mode="detail"
      if(viewInvalid==="scope")answer.head.project={...answer.head.project,canonical_id:"foreign"}
      if(viewInvalid==="cursor"){answer.has_more=true;answer.next_cursor=r.cursor}
      // Ignore cancellation after capture, as an adversarial transport can do.
      if(viewGate&&(!holdMode||holdMode===r.mode))await viewGate
      if(historyGate&&r.mode==="history")await historyGate
      if(eventGate&&r.mode==="events"&&sameBot(r.key,bots[0].key))await eventGate
      return answer
    },
    async send(r,s){check("send",r,s,true);if(created.has(r.command.key.bot_id))throw failure("adapter_not_found");const bot=find(r.command.key);const receipt=receive(r.command)
      // Compact now: the receipt names a running compaction turn that finishCompaction ends.
      if(r.compact){receipt.resource_id="compact-turn-"+receipt.id;compactTurn={id:receipt.resource_id,fence:fence(bot),message_id:"compact-request",state:"running",started_at:at,idempotency_key:r.command.idempotency_key,memory_revision:1,instructions:{revision:1,role_snapshot_ref:"",text:""}};push({id:"compact-running-"+receipt.id,seq:0,at,version:contractVersion,kind:"turn_updated",fence:fence(bot),turn:compactTurn});return{contract_version:contractVersion,receipt}}
      if(r.text==="unknown"){receipt.state="unknown";return{contract_version:contractVersion,receipt}}
      const rows=messages.get(bot.key.bot_id)??[];const message:W.ProjectAssistantMessage={id:receipt.id,seq:rows.length+1,at,fence:fence(bot),kind:"user",text:r.text,quote_message_id:r.quote_message_id,turn_id:receipt.id};if(!rows.some(m=>m.id===message.id)){messages.set(bot.key.bot_id,[...rows,message]);push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"message_created",fence:fence(bot),message})}return{contract_version:contractVersion,receipt}},
    async stop(r,s){
      check("stop",r,s,true)
      const receipt=Object.assign(receive(r.command),{resource_id:r.turn_id})
      if(stopReply)receipt.state=await stopReply
      return {contract_version:contractVersion,receipt}
    },
    async answer(r,s){check("answer",r,s,true);const receipt=receive(r.command);if(decisionTurn)receipt.resource_id=decisionTurn;if(r.offer_id==="decision-7")decisionQuestion="";return{contract_version:contractVersion,receipt}},
    async markRead(r,s){
      check("markRead",r,s)
      const {cursor}=r,bot=find(r.command.key)
      if(!sameBot(bot.key,cursor.key)||bot.conversation_id!==cursor.conversation_id)throw failure("pa_scope_denied")
      const message_seq=Math.max(readSequences.get(bot.conversation_id)??0,cursor.message_seq)
      readSequences.set(bot.conversation_id,message_seq)
      return {contract_version:contractVersion,cursor:{...cursor,message_seq}}
    },
    async observe(r,s){check("observe",r,s);return{contract_version:contractVersion,receipt:receive(r.command)}},
    async events(r,s){if(legacyForbidden)throw new Error("legacy events forbidden");if(eventGate&&sameBot(r.key,bots[0].key))await eventGate;check("events",r,s);if(expiredCursor&&sameBot(r.key,bots[0].key))throw failure("pa_cursor_expired");return{contract_version:contractVersion,items:events.filter(e=>sameBot(e.fence.key,r.key)&&e.seq>r.after_seq),has_more:false,next_seq:seq}},
    async forget(r,s){check("forget",r,s,true);memory.revision++;memory.forgotten_source_ids.push(...r.source_ids);memory.forgotten_through=memory.revision;return{contract_version:contractVersion,memory:{...memory,key:r.command.key}}},
    async saveMemory(r,s){check("saveMemory",r,s,true);return{contract_version:contractVersion,memory:{...memory,key:r.command.key}}},
    async export(r,s){if(legacyForbidden)throw new Error("huge legacy Export forbidden");if(exportGate)await exportGate;check("export",r,s);if(exportFailure!=="ok"&&sameBot(r,bots[0].key))throw failure(exportFailure);if(sameBot(r,bots[0].key))expiredCursor=false;const bot=find(r),revision={...memory,key:r},ownEvents=events.filter(e=>sameBot(e.fence.key,r));return{contract_version:contractVersion,schema_version:1,bot,conversation:conversation(bot),messages:messages.get(r.bot_id)??[],memory:revision,memory_entries:[],context:{memory:revision,provenance_complete:true,sources:[],text:""},bindings:[],permissions:ownEvents.flatMap(e=>e.permission?[e.permission]:[]),read_cursors:[],receipts:[...receipts.values()].filter(receipt=>sameBot(receipt.command.key,r)),turns:ownEvents.flatMap(e=>e.turn?[e.turn]:[]),work_links:[...new Map(ownEvents.flatMap(e=>e.work?[[e.work.id,e.work] as const]:[])).values()],events:ownEvents}},
  }
  return Object.assign(api,{configureProjects(options:{count?:number;failure?:W.ProjectAssistantErrorCode|null;invalid?:"duplicate"|"foreign"|"cursor"|"revision"|null}){if(options.count!==undefined){projectCount=options.count;projectRevision++}if("failure" in options)projectFailure=options.failure??null;if("invalid" in options)projectInvalid=options.invalid??null},
    ...threadControls({machineID,events,messages,backgroundTasks,fence,push,find}),
    exchangeLayoutFixture:(language:string,review:boolean)=>seedExchangeLayout({language,at,bots,messages,backgroundTasks,fence,push},review),
    // A Codex Bot after its first turn: one compaction notice stored with a key,
    // one stored earlier in both languages, and the reading kept from that turn.
    compactionFixture(){
      const bot=bots[2],rows=messages.get(bot.key.bot_id)!
      bot.agent="codex"
      const notice=(id:string,seq:number,text:string,ref?:W.ProjectAssistantNoticeRef):W.ProjectAssistantMessage=>({id,seq,kind:"notice",text,at,fence:fence(bot),turn_id:"turn-1",quote_message_id:"",...(ref?{notice:ref}:{})})
      messages.set(bot.key.bot_id,[rows[0]!,notice("compacted-turn-0",2,"Earlier context was summarized to make room / 已摘要較早的內容，騰出空間：345K → 41K"),notice("compacted-turn-1",3,"Earlier context was summarized to make room: 26.2K → 22.1K",{key:"compacted",tokens_before:26182,tokens_after:22113}),{...rows[1]!,seq:4}])
      contextUsage={bot:bot.key.bot_id,usage:{live:false,turn_id:"turn-1",used_tokens:22024,window_tokens:475000}}
    },
    // Ends the running compaction turn: its notice with sizes, or a failure that reported none.
    finishCompaction(done:boolean){
      const turn=compactTurn!,bot=bots.find(b=>sameBot(b.key,turn.fence.key))!,rows=messages.get(bot.key.bot_id)??[]
      if(done){
        const message:W.ProjectAssistantMessage={id:"compacted-"+turn.id,seq:rows.length+1,kind:"notice",text:"Earlier context was summarized to make room: 694.2K → 41K",at,fence:turn.fence,turn_id:turn.id,quote_message_id:"",notice:{key:"compacted",tokens_before:694200,tokens_after:41000}}
        messages.set(bot.key.bot_id,[...rows,message]);push({id:"compact-notice-"+turn.id,seq:0,at,version:contractVersion,kind:"message_created",fence:turn.fence,message})
      }
      push({id:"compact-finished-"+turn.id,seq:0,at,version:contractVersion,kind:"turn_updated",fence:turn.fence,turn:{...turn,state:done?"succeeded":"failed",...(done?{}:{failure:{code:"pa_unsupported",field:"compaction_not_reported",retry_after_seconds:0}})}})
    },
    headerFixture(owned:boolean,readOnly:boolean){
      const bot=bots[0]
      if(readOnly)access="history_only"
      api.browser=async<T>(key:W.ProjectAssistantBotKey,conversation:string,method:"GET"|"POST",url:string,_body:unknown,signal:AbortSignal):Promise<T>=>{
        check("browser",{key,conversation,method,url},signal,method==="POST")
        if(!sameBot(key,bot.key)||conversation!==bot.conversation_id)throw failure("pa_scope_denied")
        const pathname=new URL(url,"http://fixture").pathname
        if(pathname==="/v1/browser/status")return {owner:"synthetic-bot",mode:"isolated",enabled:true,person_open:true,status:{connected:true,tabs:owned?[{tab:1,conversation:"synthetic-bot",current:true,url:"about:blank"}]:[]}} as T
        if(pathname==="/v1/browser/activity")return {rows:[]} as T
        throw failure("pa_unsupported")
      }
      api.canMemorySettings=()=>true
      api.memoryView=async(key,conversation_id,signal)=>{
        check("memoryView",key,signal)
        return {contract_version:contractVersion,source_epoch:readEpoch,view:{bot,conversation_id,layers:[],memory:{key,project,revision:1,forgotten_through:0,forgotten_count:0}}}
      }
      api.canRoutines=()=>true
      api.routines=async(r,signal)=>{
        check("routines",r,signal)
        return {contract_version:contractVersion,source:status(),fence:fence(bot),definitions:[],runs:[],next_cursor:""}
      }
      const refuse=async()=>{throw failure("pa_unsupported")}
      api.saveRoutine=refuse;api.enableRoutine=refuse;api.deleteRoutine=refuse;api.testRoutine=refuse
    },
    holdProjects(){projectGate=new Promise(resolve=>{releaseProjects=resolve})},releaseProjects(){releaseProjects?.();projectGate=null;releaseProjects=null},unknownCreate(value:boolean){unknownCreate=value},
    loseCreateReply(){lostCreateReply=true},
    async shareFixtureFile(name:string,content:string|Uint8Array){
      const bot=bots[0],rows=messages.get(bot.key.bot_id)??[],bytes=typeof content==="string"?new TextEncoder().encode(content):new Uint8Array(content)
      const hash=new Uint8Array(await crypto.subtle.digest("SHA-256",bytes))
      const output={id:"synthetic-file",name,artifact_id:"",bytes:bytes.length,sha256:[...hash].map(n=>n.toString(16).padStart(2,"0")).join("")}
      const message:W.ProjectAssistantMessage={id:"shared-file",seq:rows.length+1,at,fence:fence(bot),kind:"assistant",text:"",turn_id:"file-turn",quote_message_id:"",output}
      sharedFile={output,bytes,message}
      messages.set(bot.key.bot_id,[...rows,message])
    },
    holdStatus(){statusGate=new Promise(resolve=>{releaseStatus=resolve})},releaseStatus(){releaseStatus?.();statusGate=null;releaseStatus=null},
    holdCreate(){createGate=new Promise(resolve=>{releaseCreate=resolve})},releaseCreate(){releaseCreate?.();createGate=null;releaseCreate=null},
    setState(next:W.ProjectAssistantSourceState,nextAccess=access){state=next;access=nextAccess},push,log,bots,
    scriptMessage(bot:W.ProjectAssistantBot,id:string,kind:W.ProjectAssistantMessageKind,text:string,turn_id:string,createdAt=at){
      const rows=messages.get(bot.key.bot_id)??[]
      const message:W.ProjectAssistantMessage={id,seq:rows.length+1,at:createdAt,fence:fence(bot),kind,text,quote_message_id:"",turn_id}
      messages.set(bot.key.bot_id,[...rows,message])
      push({id:"published-"+id,seq:0,at:createdAt,version:contractVersion,kind:"message_created",fence:fence(bot),message})
      return message
    },
    expireCursor(mode:"ok"|"pa_offline"|"pa_revoked"|"pa_capacity_full"="ok"){
      expiredCursor=true;exportFailure=mode
      const bot=bots[0],oldFence=fence(bot),options=events.find(e=>e.permission)?.permission?.options??[]
      push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"permission_offered",fence:oldFence,permission:{id:"old-generation-offer",fence:oldFence,turn_id:"old-turn",native_request_id:"old-request",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",options}})
      generation++
      push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"permission_offered",fence:fence(bot),permission:{id:"new-generation-offer",fence:fence(bot),turn_id:"new-turn",native_request_id:"new-request",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",options}})
    },
    setTaskExampleMessages(request:string,reply:string){
      const rows=messages.get(bots[0].key.bot_id)!
      rows[0]={...rows[0],text:request}
      rows[1]={...rows[1],text:reply}
    },
    setTaskExampleState(state:W.ProjectAssistantWorkState){
      const f=fence(bots[0])
      push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"work_updated",fence:f,work:{
        id:"work-1",fence:f,turn_id:"turn-1",board_item_id:"",
        task_id:"synthetic-session-task-reference-123456",state,landing_commit:"",auto_close:true,result_message_id:""
      }})
    },
    emitMessage(text:string,kind:W.ProjectAssistantMessage["kind"]="assistant"){const bot=bots[0],rows=messages.get(bot.key.bot_id)??[];const message:W.ProjectAssistantMessage={id:crypto.randomUUID(),seq:rows.length+1,at,fence:fence(bot),kind,text,quote_message_id:"",turn_id:"after-snapshot"};messages.set(bot.key.bot_id,[...rows,message]);push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"message_created",fence:fence(bot),message})},
    completePreviousWork(){
      const bot=bots[0],oldFence=fence(bot),rows=messages.get(bot.key.bot_id)??[]
      generation++
      for(const kind of ["user","assistant","work"] as const){const message:W.ProjectAssistantMessage={id:crypto.randomUUID(),seq:rows.length+1,at,fence:oldFence,kind,text:`Saved previous execution ${kind}`,turn_id:"previous-turn",quote_message_id:""};rows.push(message);push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"message_created",fence:oldFence,message})}
      messages.set(bot.key.bot_id,rows)
      push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"work_updated",fence:oldFence,work:{id:"work-1",fence:oldFence,turn_id:"turn-1",board_item_id:"PA-01",task_id:"task-1",state:"landed",landing_commit:"synthetic-landing",auto_close:true,result_message_id:rows.at(-1)!.id}})
    },
    holdEvents(){eventGate=new Promise(resolve=>{releaseEvents=resolve})},releaseEvents(){releaseEvents?.();eventGate=null;releaseEvents=null},
    failExport(){exportFailure="pa_offline"},
    holdExport(){exportGate=new Promise(resolve=>{releaseExport=resolve})},releaseExport(){releaseExport?.();exportGate=null;releaseExport=null},
    holdGet(){getGate=new Promise(resolve=>{releaseGet=resolve})},releaseGet(){releaseGet?.();getGate=null;releaseGet=null},
    configureViews(options:{failure?:W.ProjectAssistantErrorCode|null;invalid?:string|null;unsupported?:boolean;forbidLegacy?:boolean;oversizedDetail?:boolean;detailFailure?:W.ProjectAssistantErrorCode|null;detailFenceChange?:boolean}){if("failure" in options)viewFailure=options.failure??null;if("invalid" in options)viewInvalid=options.invalid??null;if(options.unsupported!==undefined)viewUnsupported=options.unsupported;if(options.forbidLegacy!==undefined)legacyForbidden=options.forbidLegacy;if(options.oversizedDetail!==undefined)viewOversized=options.oversizedDetail;if("detailFailure" in options)detailFailure=options.detailFailure??null;if(options.detailFenceChange!==undefined)detailFenceChange=options.detailFenceChange},
    holdSnapshots(){snapshotHolds=[]},releaseSnapshot(index:number){snapshotHolds?.[index]?.release()},heldSnapshotSignals(){return snapshotHolds?.map(row=>row.signal.aborted)??[]},
    expireSameFence(){expiredCursor=true},
    holdView(mode?:W.ProjectAssistantReadViewMode){holdMode=mode??null;viewGate=new Promise(resolve=>{releaseView=resolve})},releaseView(){releaseView?.();viewGate=null;releaseView=null;holdMode=null},
    holdHistory(){historyGate=new Promise(resolve=>{releaseHistory=resolve})},releaseHistory(){releaseHistory?.();historyGate=null;releaseHistory=null},
    seedHistory(count:number){
      const bot=bots[0],rows:W.ProjectAssistantMessage[]=Array.from({length:count},(_,i)=>({id:`history-${i+1}`,seq:i+1,kind:i%2?"assistant":"user",text:`History message ${i+1}`,at,fence:fence(bot),turn_id:`history-turn-${i+1}`,quote_message_id:""}));messages.set(bot.key.bot_id,rows)
      events.length=0;seq=0
      for(const message of rows)push({id:`journal-${message.id}`,seq:0,at,version:contractVersion,kind:"message_created",fence:message.fence,message})
      for(const message of messages.get(bots[2].key.bot_id)??[])push({id:`other-${message.id}`,seq:0,at,version:contractVersion,kind:"message_created",fence:message.fence,message})
    },
    seedInlineProgress(){
      progressEnabled=true
      const bot=bots[0]
      const rows=(messages.get(bot.key.bot_id)??[]).slice(0,1)
      events.length=0;seq=0
      messages.set(bot.key.bot_id,rows)
      this.inlineProgress("earlier","Earlier checkpoint.","2026-11-12T06:20:01Z")
      for(let i=0;i<19;i++){
        this.scriptMessage(bot,`progress-filler-${i}`,"assistant",`Earlier reply ${i}`,"history-turn",new Date(Date.parse(at)+(i+2)*1000).toISOString())
      }
      this.scriptMessage(bot,"progress-question","user","Check this integration","turn-1","2026-11-12T06:21:00Z")
      ;([
        ["start","Checking the integration.","2026-11-12T06:21:01Z"],
        ["thought","Private scratch note","2026-11-12T06:21:02Z","agent_thought_chunk"],
        ["tool","Run the fixture checks","2026-11-12T06:21:03Z","tool_call"],
      ] as const).forEach(([id,text,time,category])=>this.inlineProgress(id,text,time,category))
      this.scriptMessage(bot,"progress-ack","assistant","One check has finished.","turn-1","2026-11-12T06:21:04Z")
      ;([
        ["finding","I found another result.","2026-11-12T06:21:05Z"],
        ["final","Verified integration.","2026-11-12T06:21:06Z"],
      ] as const).forEach(([id,text,time])=>this.inlineProgress(id,text,time))
      this.scriptMessage(bot,"progress-final","assistant","Verified integration.","turn-1","2026-11-12T06:21:07Z")
      this.inlineProgress("wrapup","Post-reply wrap-up summary.","2026-11-12T06:21:08Z")
    },
    inlineProgress(id:string,text:string,time:string,category="agent_message_chunk",turnID="turn-1"){
      const f=fence(bots[0])
      push({id:`inline-${id}-${seq}`,seq:0,at:time,version:contractVersion,kind:"trace_updated",
        fence:f,trace:{id,turn_id:turnID,category,text,complete:false}})
    },
    seedCollections(count:number,withPermissions=true){
      const bot=bots[0],f=fence(bot)
      for(let i=events.length-1;i>=0;i--)if(events[i].trace&&sameBot(events[i].fence.key,bot.key))events.splice(i,1)
      for(let i=0;i<count;i++){
        if(withPermissions)push({id:`offer-${i}`,seq:0,at,version:contractVersion,kind:"permission_offered",fence:f,permission:{id:`offer-${i}`,fence:f,turn_id:"collection-turn-0",native_request_id:`request-${i}`,state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",options:Array.from({length:101},(_,j)=>({id:`option-${j}`,kind:j?"reject_once":"allow_once",label:`stored ${j}`,allow:j===0,read_only:true}))}})
        push({id:`trace-${i}`,seq:0,at,version:contractVersion,kind:"trace_updated",fence:f,trace:{turn_id:`collection-turn-${i}`,category:"read",complete:true,text:`Complete trace ${i}`}})
      }
    },
    seedWork(state:W.ProjectAssistantWorkState){const bot=bots[0],f={...fence(bot),generation:0};push({id:crypto.randomUUID(),seq:0,at,version:contractVersion,kind:"work_updated",fence:f,work:{id:"late-work",fence:f,turn_id:"history-turn-1",board_item_id:"item",task_id:"task",state,landing_commit:state==="landed"?"newer-work-observation":"",auto_close:true,result_message_id:""}})},
    holdStop(){stopReply=new Promise(resolve=>{releaseStop=resolve})},
    releaseStop(state:W.ProjectAssistantEffectState){releaseStop?.(state);releaseStop=undefined;stopReply=undefined},
    seedWorkDetails(){
      const bot=bots[0],f=fence(bot)
      const rows=[
        ["tool_activity","host-aa-teamAvailable"],
        ["agent_message_chunk","(pass)"],
        ["agent_thought_chunk","Check the saved work before changing anything."],
        ["tool_call","Inspect the project files\ncompleted\nFound the project definition."],
        ["tool_call_update","Read the missing file\nfailed\nThe source file was absent."],
        ["plan",JSON.stringify([{content:"Read the project definition",status:"completed"},{content:"Review the changes",status:"pending"}])],
      ]
      for(const [category,text] of rows)push({id:"progress-"+category,seq:0,at,version:contractVersion,kind:"trace_updated",fence:f,
        trace:{turn_id:"turn-1",category,text,complete:true}})
    },
    // A long chat whose pending ask_person question sits above the fold, for
    // the push link that opens the chat at it; its reply starts "turn-1".
    decisionFixture(count=30,includeOlderQuestion=false){
      this.seedHistory(count)
      const bot=bots[0],f=fence(bot)
      decisionQuestion="Merge and deploy this release now?"
      push({id:"decision-event",seq:0,at,version:contractVersion,kind:"permission_offered",fence:f,permission:{id:"decision-7",fence:f,turn_id:"",native_request_id:"",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",kind:"decision",anchor_message_seq:4,
        options:[{id:"ship",kind:"allow_once",label:"Ship it now",allow:true,read_only:true},{id:"wait",kind:"reject_once",label:"Wait until tomorrow",allow:false,read_only:true}],
        decision:{question:decisionQuestion}} as W.ProjectAssistantPermissionOffer})
      if(includeOlderQuestion){
        const older={...events.at(-1)!.permission!,id:"decision-8",anchor_message_seq:2,decision:{question:"Which report should I finish first?"}}
        push({id:"older-decision-event",seq:0,at,version:contractVersion,kind:"permission_offered",fence:f,permission:older})
      }
      decisionTurn="turn-1"
    },
    workTurn(state:W.ProjectAssistantTurnState,turnID="turn-1"){
      const bot=bots[0],f=fence(bot)
      const turn:W.ProjectAssistantTurn={id:turnID,fence:f,message_id:"bot-0-user",state,started_at:at,
        idempotency_key:"fixture-work",memory_revision:1,
        instructions:{revision:1,role_snapshot_ref:"",text:""}}
      push({id:"fixture-work-"+state,seq:0,at,version:contractVersion,kind:"turn_updated",fence:f,turn})
    },
    seedPending(queuedCount:number,unknownCount:number){
      const bot=bots[0],rows=messages.get(bot.key.bot_id)??[]
      for(let i=0;i<queuedCount+unknownCount;i++){
        const id=`pending-${i}`,state=i<queuedCount?"queued":"unknown",f=i<queuedCount?fence(bot):{...fence(bot),generation:0}
        const message:W.ProjectAssistantMessage={id:`message-${id}`,seq:rows.length+1,at,fence:f,kind:"user",text:`Pending message ${i}`,turn_id:id,quote_message_id:""};rows.push(message)
        push({id:`event-${id}`,seq:0,at,version:contractVersion,kind:"turn_updated",fence:f,turn:{id,fence:f,message_id:message.id,state,started_at:at,completed_at:"",instructions:{bot_revision:1,role_snapshot_ref:"",text:"not copied into summary",memory:{...memory,key:bot.key},sources:[]}} as unknown as W.ProjectAssistantTurn})
      }
      messages.set(bot.key.bot_id,rows)
    },

  })
}

/** Synthetic Bot request cards held by studio's bot-2, answered as the card routes answer them. */
function heldCardsFixture(source:SourceClient,language:string){
  const zh=language.startsWith("zh"),hour=3_600_000,now=Date.now(),at=(ago:number)=>new Date(now-ago).toISOString()
  const card=(id:string,title:string,extra:Partial<W.BotRequestView>):W.BotRequestView=>({id,title,project_id:"project",project_path:"/fixture",created_by:"bot-1",created_at:at(5*hour),updated_at:at(hour),
    authority:[],baton:{bot:"bot-2",role:"maker"},chain:["bot-1","bot-2"],checklist:[],cycle:1,done:0,total:0,progress_state:"in_progress",state:"open",version:2,...extra})
  const cards=[
    card("held-ci",zh?"追蹤 GitHub main CI，有紅燈就派修":"Watch GitHub main CI and dispatch a fix on red",{progress_state:"stalled",stalled_reason:"turn_and_work",total:3,updated_at:at(3*hour)}),
    card("held-export",zh?"匯出報表欄位補查":"Recheck the export fields",{progress_state:"waiting_for_you",waiting:"q1",created_by:"person",chain:["bot-2"],done:3,total:3}),
    card("held-checks",zh?"整理今天的檢查結果":"Summarize today’s checks",{baton:{bot:"bot-2",role:"reviewer"},done:2,total:4,updated_at:at(300_000)}),
    ...[1,2,3,4].map(n=>card(`held-done-${n}`,(zh?"已完成的工作 ":"Finished work ")+n,{state:"done",progress_state:"done",updated_at:at(n*24*hour)})),
  ]
  const fetcher=async(input:string)=>{
    const url=new URL(input,"http://fixture.invalid"),id=decodeURIComponent(url.pathname.split("/")[4]??"")
    if(id){const found=cards.find(c=>c.id===id);return Response.json(found?{...found,events:[]}:{error:"bot_request_not_found"},{status:found?200:404})}
    const bot=url.searchParams.get("bot"),state=url.searchParams.get("state")
    return Response.json({cards:cards.filter(c=>(!bot||c.baton.bot===bot||c.chain.includes(bot))&&(!state||c.state===state)),next_cursor:""})
  }
  Object.assign(source,{canBotRequests:()=>true,canWriteBotRequests:()=>true,botRequestFetch:()=>fetcher})
}

export function mountFixture() {
  const log:FixtureLog[]=[],a=fixtureSource("studio",log),b=fixtureSource("notebook",log)
  let sourceList:SourceClient[]=[a,b]
  const params=new URLSearchParams(location.search)
  const root=createRoot(document.getElementById("fixture")!),language=params.get("lang")??"zh-Hant"
  if(params.has("exchange-layout"))a.exchangeLayoutFixture(language,params.get("exchange-layout")==="review")
  if(params.has("held-cards"))heldCardsFixture(a,language)
  const view=createViewState(window.localStorage)
  let accountKey="fixture-account",hostGeneration=0,opened=false,opener:HTMLElement|null=null
  const paint=()=>root.render(React.createElement(React.Fragment,null,
    React.createElement("div",{className:"fixture-sessions",hidden:opened},React.createElement("h1",null,"clawdline"),React.createElement("h2",null,"Sessions"),React.createElement("p",null,"Synthetic Session list · existing voice owner remains mounted"),React.createElement("button",{id:"session-opener"},"Original Session"),React.createElement(BotOrb,{onOpen:(element?:HTMLElement)=>{opener=element??null;opened=true;paint()},language,unread:4,pendingPermissions:2})),
    opened?React.createElement(Bots,{key:hostGeneration,viewState:view,sources:sourceList,onClose:()=>{opened=false;paint()},language,accountKey,readerID:"fixture-reader",manageHistory:true,returnFocus:opener}):null,
    React.createElement("button",{id:"voice-owner",onClick:()=>{},"aria-label":"Existing voice stop control"},"Voice stop")))
  const controls={log,a,b,
    compactionFixture(){a.compactionFixture()},
    finishCompaction(done:boolean){a.finishCompaction(done)},
    headerFixture(owned:boolean,readOnly:boolean){
      // This fixture exercises the explicit roster observation independently of viewport observations.
      Object.defineProperty(document,"hasFocus",{value:()=>false})
      a.headerFixture(owned,readOnly)
    },
    // Update authority before the host renders: selected ref and abort stay unchanged.
    revokeBeforeRender(){sourceList.splice(sourceList.indexOf(a),1)},
    replaceGrantBeforeRender(){sourceList.splice(sourceList.indexOf(a),1,Object.assign(Object.create(a),{authorizationRevision:"replacement-grant"}))},
    account(next:string){accountKey=next;hostGeneration++;paint()},
    remount(){hostGeneration++;paint()},open(){opened=true;paint()},revoke(){sourceList=[b];paint()},offline(){a.setState("offline");paint()},readOnly(){a.setState("online","history_only");sourceList=[Object.assign(Object.create(a),{authorizationRevision:"readonly-grant"}),b];paint()},shapes(){root.render(React.createElement("div",{className:"project-assistants fixture-shapes"},Object.keys(avatarPaths).map((shape,i)=>React.createElement("figure",{key:shape},React.createElement(BotAvatar,{appearance:{shape:shape as W.ProjectAssistantShape,color:palette[i]},size:92}),React.createElement("figcaption",null,shape))),React.createElement(BotOrb,{onOpen:()=>{},language})))}}
  const mount=()=>{Object.assign(window,{botsFixture:controls});paint()}
  if(params.has("header")||params.has("exchange-layout"))void bootCatalog(tag=>`/catalog/${tag}.json`).then(mount)
  else mount()
}
