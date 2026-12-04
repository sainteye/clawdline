/** Synthetic source around the real host and Chat; no HTTP, provider or model. */
import React from "react"
import {createRoot} from "react-dom/client"
import {useProjectAssistantsHost} from "../pages/project-assistants"
import {fixtureSource} from "./fixtures"
import {createViewState} from "./view-state"
import {Chat} from "./Chat"
import {FallbackSourceScope} from "./FallbackSettings"
import {words} from "./words"
import {failure} from "./client"
import {useRead} from "../reads/hooks.js"
import type * as W from "@clawdline/contract"
import {setupDiscoveryFixture} from "./discovery-fixture"
import {extraChatTools,type ChatTool} from "./chat-tools"
import {WorkspaceDialog} from "./WorkspaceDialog"
import {useState} from "react"
import {ControlIcon} from "../ui/ControlIcon"
import "./styles.css"

const source=fixtureSource("motion"),baseList=source.list.bind(source),baseView=source.view!.bind(source)
const params=new URL(location.href).searchParams
const addDiscovery=params.has("discovery")?setupDiscoveryFixture(source,params.get("discovery")!=="never",params.get("discovery")==="queued"):null
// tools=none turns every Bot tool off; tools=two adds a second, synthetic tool so
// the header shows its toolbox. Discovery is enabled whenever its data is staged.
const toolsParam=params.get("tools")
if(addDiscovery)source.bots[0].tools=toolsParam==="none"?[]:["discovery"]
if(toolsParam==="two")extraChatTools.push(useFixtureNotesTool)
function useFixtureNotesTool(bot:W.ProjectAssistantBot,active:boolean):ChatTool {
  const [open,setOpen]=useState(false)
  if(!active||bot.key.bot_id!==source.bots[0].key.bot_id)return {}
  return {
    entry:{id:"fixture-notes",name:"Notes",label:"Notes · 2 waiting",count:2,running:true,onOpen:()=>setOpen(true),
      icon:<svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true"><path d="M5 3h10v14H5zM8 7h4M8 10h4M8 13h2"/></svg>},
    workspace:open&&<WorkspaceDialog name="Notes" onClose={()=>setOpen(false)}>{close=><header className="pa-artifact-bar">
      <button type="button" className="pa-circle" aria-label="Close notes" onClick={close}><ControlIcon name="close"/></button><h2>Notes</h2></header>}</WorkspaceDialog>,
  }
}
const failureField=params.get("failure")??""
const threadTitles=params.has("threadTitles")
const projectCursors:string[]=[]
if(threadTitles){
  const projects=source.projects.bind(source)
  let expired=params.has("expireProjectCursor")
  source.projects=async(request,signal)=>{
    projectCursors.push(request.cursor)
    if(request.cursor&&expired){
      expired=false
      throw failure("pa_cursor_expired")
    }
    const original=await projects({...request,cursor:""},signal)
    const first={...original.items[0],target:{...original.items[0].target,project_id:"earlier-project"},label:"Earlier Project"}
    const real={...original.items[0],label:"clawdline"}
    return {...original,items:[request.cursor?real:first],has_more:!request.cursor,next_cursor:request.cursor?"":"next-page"}
  }
}
// A header with too little room: a long name and a long project subtitle.
if(params.has("crowded")){
  source.bots[0].name="Lens｜品質管理主管與介面審查暨發版負責人"
  const baseProjects=source.projects.bind(source)
  source.projects=async(r,s)=>{const page=await baseProjects(r,s);return {...page,items:page.items.map((item,i)=>i?item:{...item,label:"Clawdline Cloud Console Workspace"})}}
}
let phase:"idle"|"working"|"needsInput"|"error"=failureField?"error":"working",revision=1
let background:"waiting"|"active"|"waiting_permission"|undefined,backgroundActivity=""
let handoff:"active"|"succeeded"|undefined
const listeners=new Set<(frame:W.ProjectAssistantRosterFrame)=>void>()
const disconnects=new Set<()=>void>()
const query={machine_id:source.machineID,cursor:"",query:"",page_size:100}
source.list=async(r,s)=>{
  const page=await baseList(r,s)
  return {...page,items:page.items.map((item,i)=>({...item,status:i===0?phase:i===1&&phase!=="idle"?"working":"idle",activity:i===0&&phase==="working"?"Read notes.md":"",pending_permissions:i===0&&phase==="needsInput"?1:0,
    background_work:i===0&&background?{working:Number(background==="active"),waiting:Number(background==="waiting"),needs_input:Number(background==="waiting_permission")}:undefined}))}
}
source.view=async(r,s)=>{
  const page=await baseView(r,s)
  if(r.key.bot_id!==source.bots[0].key.bot_id)return page
  const terminal=phase==="idle"||phase==="error"
  page.head.conversation.active_turn_id=terminal?"":"motion-turn"
  page.head.unknown_turn_count=phase==="error"?1:0
  page.head.pending_permission_count=phase==="needsInput"?1:0
  if(background){
    page.head.background_tasks=[{
      id:"fixture-background", title:"Check the notes", origin_message_id:"motion-message", state:background,
      ...(backgroundActivity?{activity:backgroundActivity}:{}),
      ...(background==="waiting"?{}:{started_at:new Date().toISOString(),worker:{...r.key,bot_id:"thread-fixture-background"}}),
    }]
  }
  if(threadTitles){
    const start=new Date(Date.now()-137000).toISOString()
    const worker=(id:string)=>({...r.key,bot_id:"thread-"+id})
    page.head.background_tasks=[
      {id:"audit",title:"核對手機版執行緒的標題與狀態，並逐一檢查等待、允許及完成畫面是否正確顯示時間與開啟按鈕",sender_name:"測試窗口",state:"active",activity:"git status",started_at:start,worker:worker("audit"),origin_message_id:"motion-message"},
      {id:"review",title:"確認第二頁的專案名稱",sender_name:"測試窗口",state:"active",activity:"git status",started_at:start,worker:worker("review"),origin_message_id:"motion-message"},
      {id:"report",title:"整理驗收結果",state:"active",activity:"writing",started_at:start,worker:worker("report"),origin_message_id:"motion-message"},
      {id:"waiting",title:"回查佇列項目",sender_name:"測試窗口",state:"waiting",origin_message_id:"motion-message"},
      {id:"recent",title:"比對正式版的手機畫面",sender_name:"測試窗口",state:"succeeded",started_at:start,ended_at:new Date().toISOString(),worker:worker("recent"),origin_message_id:"motion-message"},
    ]
  }
  if(handoff){
    // Another Bot's message answered in a background thread.
    const peer=source.bots[1],at="2026-11-12T06:21:00Z",seq=page.head.conversation.last_message_seq+1
    const exchange:W.ProjectAssistantExchange={id:"fixture-exchange",hops:1,outcome:handoff==="active"?"queued":"completed",project:peer.project,
      request:"Please review today's three cards.",request_turn_id:"fixture-exchange-request-turn",revision:1,source_turn_id:"peer-turn",
      source:{key:peer.key,conversation_id:peer.conversation_id},target:{key:r.key,conversation_id:page.head.conversation.id}}
    const message:W.ProjectAssistantMessage={id:"fixture-exchange-request",seq,kind:"notice",text:exchange.request,at,fence:page.head.current_fence,turn_id:"",quote_message_id:"",exchange}
    page.head.conversation.last_message_seq=seq
    page.items=[...page.items,{id:message.id,kind:"message",anchor_message_seq:seq,observed_event_seq:page.head.event_frontier,message}]
    page.head.background_tasks=[...(page.head.background_tasks??[]),{id:"fixture-exchange",title:"Review today’s three cards",sender_name:peer.name,origin_message_id:message.id,state:handoff,
      started_at:new Date(Date.now()-192000).toISOString(),...(handoff==="active"?{activity:"writing"}:{ended_at:new Date().toISOString()}),worker:{...r.key,bot_id:"thread-fixture-exchange"}}]
  }
  if(page.snapshot){
    const turn:W.ProjectAssistantReadTurnSummary={id:"motion-turn",message_id:"motion-message",fence:page.head.current_fence,state:phase==="error"?"unknown":phase==="idle"?"succeeded":phase==="needsInput"?"waiting_permission":"running",started_at:"2026-11-16T00:00:00Z",failure_code:phase==="error"?"execution_effect_unknown":"",failure_field:failureField}
    page.snapshot.pending_turns=terminal?[]:[turn]
    page.snapshot.last_turn=terminal?turn:undefined
  }
  return addDiscovery?.(page)??page
}
source.canRoster=()=>true
source.subscribeRoster=async(r,receive,signal)=>{
  receive({type:"hello",source_epoch:"motion"})
  const page=await source.list(query,signal)
  receive({type:"snapshot-complete",source_epoch:"motion",cursor:String(revision),changes:page.items.map(summary=>({key:summary.bot.key,revision,removed:false,summary}))})
  listeners.add(receive)
  await new Promise<void>((resolve,reject)=>{
    const fail=()=>{listeners.delete(receive);disconnects.delete(fail);reject({code:"pa_offline"})}
    disconnects.add(fail)
    signal.addEventListener("abort",()=>{listeners.delete(receive);disconnects.delete(fail);resolve()},{once:true})
    if(signal.aborted)resolve()
  })
}
const sources=[source],registry={accountKey:"motion",readerID:"motion",viewState:createViewState(),subscribe:()=>()=>{},getSnapshot:()=>sources}
async function publish(){
  revision++
  const page=await source.list(query,new AbortController().signal)
  for(const receive of listeners)receive({type:"changes",source_epoch:"motion",cursor:String(revision),changes:page.items.map(summary=>({key:summary.bot.key,revision,removed:false,summary}))})
}
const fixture={
  phase(next:typeof phase){phase=next;return publish()},
  background(next:typeof background,activity=""){background=next;backgroundActivity=activity;return publish()},
  handoff(next:typeof handoff){handoff=next;return publish()},
  offline(){source.setState("offline");for(const disconnect of [...disconnects])disconnect()},
  subscribers:()=>listeners.size,
  projectCursors:()=>projectCursors,
  writes:()=>source.log.filter(row=>["send","stop","answer","create"].includes(row.method)).length,
}
;(window as unknown as {fixtureMotion:typeof fixture}).fixtureMotion=fixture
function App(){
  const language=new URL(location.href).searchParams.get("lang")??"en"
  const host=useProjectAssistantsHost({registry:registry as never,cloud:false,language})
  return <><main className="pane-list"><h1>Sessions</h1></main><footer aria-label="Status bar">{host.dock}</footer>{host.content}</>
}
function FailureChat(){
  const summary=useRead<W.ProjectAssistantBotSummary>("motion",signal=>source.list(query,signal).then(page=>page.items[0])).data
  const language=new URL(location.href).searchParams.get("lang")??"en"
  return summary?<div className="project-assistants" style={{height:"100vh"}}><FallbackSourceScope source={source}><Chat summary={summary} source={source} current={()=>sources} accountKey="motion" view={registry.viewState} w={words(language)} language={language} onBack={()=>{}} onBotChanged={()=>{}}/></FallbackSourceScope></div>:null
}
createRoot(document.querySelector("#app")!).render(failureField?<FailureChat/>:<App/>)
