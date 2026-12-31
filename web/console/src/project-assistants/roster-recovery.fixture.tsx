/** Synthetic faults around the real roster; no daemon, provider or external API. */
import React, {useState,useSyncExternalStore} from "react"
import {createRoot} from "react-dom/client"
import type * as W from "@clawdline/contract"
import {Bots} from "./Bots"
import {fixtureSource} from "./fixtures"
import {ViewerEventLog} from "../cloud/viewer-events.ts"
import {failure,type SourceClient} from "./client"
import {capturedAssistantRelayFetch,ProjectAssistantRegistry,ProjectAssistantSourceClient,type AssistantGrant} from "../cloud/project-assistants"
import {connectionLightState, connectionLightWords} from "../connection-state"
import "../legacy/tokens.css"
import "../legacy/base.css"
import "../legacy/header.css"
import "../legacy/list.css"
import "../page-skeleton.css"
import "./styles.css"

function controlled(machine:string,live:boolean,initial:W.ProjectAssistantErrorCode="pa_offline") {
  const base=fixtureSource(machine)
  let code:W.ProjectAssistantErrorCode|null=initial,hold=false,release:(()=>void)|undefined,drop:(()=>void)|undefined
  let reads=0,active=0,maxActive=0,streams=0,maxStreams=0
  const cursors:string[]=[]
  const observe=async<T,>(signal:AbortSignal, read:()=>Promise<T>):Promise<T>=>{
    reads++;active++;maxActive=Math.max(maxActive,active)
    try {
      if(hold)await new Promise<void>(resolve=>{release=resolve;signal.addEventListener("abort",()=>resolve(),{once:true})})
      if(signal.aborted)throw new DOMException("Aborted","AbortError")
      if(code)throw failure(code)
      return await read()
    }finally{active--}
  }
  const source:SourceClient={...base,canRoster:()=>live,canRosterActions:()=>true,canManage:()=>true,
    async deleteBot(){throw new Error("Deletion must stay at the confirmation step in this fixture")},
    status:signal=>live?observe(signal,()=>base.status(signal)):Promise.reject(new Error("Snapshot roster must not probe machine status")),
    list:(request,signal)=>live?base.list(request,signal):observe(signal,()=>base.list(request,signal)),
    ...(live?{async subscribeRoster(request:W.ProjectAssistantRosterRequest,receive:(frame:W.ProjectAssistantRosterFrame)=>void,signal:AbortSignal){
      cursors.push(request.cursor??"");streams++;maxStreams=Math.max(maxStreams,streams)
      try {
        const response=await base.list({machine_id:machine,cursor:"",query:"",page_size:100},signal)
        receive({type:"hello",source_epoch:"fixture-epoch"})
        receive({type:"snapshot-complete",source_epoch:"fixture-epoch",cursor:"fixture-cursor",changes:response.items.map((summary,index)=>({key:summary.bot.key,revision:index+1,removed:false,summary}))})
        await new Promise<void>(resolve=>{drop=resolve;signal.addEventListener("abort",()=>resolve(),{once:true})})
        if(!signal.aborted)throw failure(code??"pa_offline")
      }finally{streams--;drop=undefined}
    }}:{}),
  }
  return {source,setCode(value:W.ProjectAssistantErrorCode|null){code=value;drop?.()},hold(){hold=true},release(){hold=false;release?.();release=undefined},snapshot:()=>({reads,active,maxActive,streams,maxStreams,cursors})}
}
function cloudRoster(transportCode="offline") {
  const registry = new ProjectAssistantRegistry("cloud-fixture", "fixture")
  const machines = new Map(["studio","notebook"].map(id=>[id,{source:fixtureSource(id),ready:false,reads:0}]))
  const word = "project-assistants.list"
  const connection = {
    machineDescriptor:()=>({machine:{commands:["transcript"]}}),
    async _machineRequest(id:string,command:string,fields:Record<string,unknown>) {
      const machine = machines.get(id)
      if(!machine||command!==word||fields.machine_id!==id)throw Error("Unexpected roster destination")
      machine.reads++
      if(!machine.ready)throw Object.assign(new Error("Roster transport failed"),{code:transportCode})
      return machine.source.list(fields as unknown as W.ProjectAssistantListRequest,new AbortController().signal)
    },
  }
  registry.sync([...machines.keys()].map(machineID=>({accountKey:registry.accountKey,readerID:registry.readerID,
    authorizationRevision:"fixture",machineID,apiLevel:undefined,paired:true,online:true,writable:true})),
    grant=>capturedAssistantRelayFetch(grant.machineID,()=>connection,[word]))
  Object.assign(window,{cloudRoster:{
    restore(id:string){machines.get(id)!.ready=true},
    reads(id:string){return machines.get(id)!.reads},
  }})
  return registry.getSnapshot()
}

function cloudChat() {
  const machineID = "studio"
  const base = fixtureSource(machineID)
  const list = "project-assistants.list", view = "project-assistants.view"
  const snapshots = new Map<string,unknown>()
  const registry = new ProjectAssistantRegistry("cloud-chat-fixture", "fixture")
  const grant: AssistantGrant = {accountKey:"cloud-chat-fixture",readerID:"fixture",machineID,authorizationRevision:"fixture",
    apiLevel:undefined,descriptorPending:true,paired:true,online:true,writable:true}
  let snapshotsRead = 0, listFails = false, listReads = 0
  const connection = {
    orchestratorSnapshots:snapshots,
    machineDescriptor:()=>({machine:{commands:[list]}}),
    async _machineRequest(id:string,command:string,fields:Record<string,unknown>) {
      if(id!==machineID)throw Error("Unexpected chat destination")
      const signal = new AbortController().signal
      if(command===list){
        listReads++
        if(listFails)throw Object.assign(new Error("Roster transport failed"),{code:"offline"})
        return base.list(fields as unknown as W.ProjectAssistantListRequest,signal)
      }
      if(command!==view)throw Error("Unexpected chat read")
      if(fields.mode==="snapshot")snapshotsRead++
      return base.view(fields as unknown as W.ProjectAssistantReadViewRequest,signal)
    },
  }
  const relay = capturedAssistantRelayFetch(machineID,()=>connection,[list,view])
  const sync = () => registry.sync([{...grant}], () => relay)
  sync()
  Object.assign(window,{cloudChat:{
    advertise(supportsChat:boolean, failNextList = false){
      listFails = failNextList
      grant.apiLevel=115
      grant.descriptorPending=false
      snapshots.set(machineID,{machine:{commands:supportsChat?[list,view]:[list]}})
      sync()
    },
    snapshotsRead:()=>snapshotsRead,
    listReads:()=>listReads,
  }})
  return registry
}

const params=new URL(location.href).searchParams
const initial=params.has("retry")?"pa_invalid":"pa_offline"
const studio=controlled("studio",!params.has("snapshots"),initial),notebook=controlled("notebook",false,initial)
const language=params.get("lang")??"en"
const connectionTest=params.has("connection")
const chatRegistry=params.has("chat")?cloudChat():null
const staticSources=chatRegistry?null:params.has("cloud")?cloudRoster(connectionTest?"request_timeout":undefined):[studio.source,notebook.source]
if(params.has("hold")){studio.hold();notebook.hold()}
const diagnostic = new ViewerEventLog({storage:localStorage,key:connectionTest?"roster-connection-diagnostic":"roster-recovery-diagnostic"})
function RecoveryFixture() {
  const liveSources = useSyncExternalStore(
    chatRegistry ? chatRegistry.subscribe : () => () => {},
    chatRegistry ? chatRegistry.getSnapshot : () => staticSources!,
    chatRegistry ? chatRegistry.getSnapshot : () => staticSources!,
  )
  const [connection, setConnection] = useState(() => connectionLightState(false,false,false))
  const words = language === "en"
    ? {webConnConnecting:"connecting",webConnLive:"connected",webConnOffline:"offline"}
    : {webConnConnecting:"連線中",webConnLive:"已連上",webConnOffline:"離線"}
  const {label} = connectionLightWords(connection,words,undefined)
  Object.assign(window,{setRosterConnection:(live:boolean,answered:boolean,failed:boolean)=>
    setConnection(connectionLightState(live,answered,failed))})
  return <>
    {connectionTest&&<header className="top">
      <span className="counts"/>
      <button className="conn" data-state={connection}><span className="dot" aria-hidden="true"/>{label}</button>
    </header>}
    <Bots sources={liveSources} language={language} accountKey="roster-recovery-fixture" readerID="fixture" onClose={()=>{}}
      connection={connectionTest?connection:undefined}
      onRosterUnavailable={params.has("hold")||connectionTest ? evidence => diagnostic.recordImmediately("cloud.bots.roster.unavailable",evidence) : undefined}/>
  </>
}
document.documentElement.lang=language
createRoot(document.getElementById("app")!).render(<RecoveryFixture/>)
Object.assign(window,{rosterRecovery:{studio,notebook}})
