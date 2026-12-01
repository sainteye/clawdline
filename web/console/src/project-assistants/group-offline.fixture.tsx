/** A group room whose machine stops answering for a while; synthetic records only. */
import {useState} from "react"
import {createRoot} from "react-dom/client"
import type * as W from "@clawdline/contract"
import {Bots} from "./Bots"
import {contractVersion,fixtureSource} from "./fixtures"
import {activateCatalog,type CatalogTag} from "../catalog"
import zh from "../../public/catalogs/zh-Hant.json"
import type {SourceClient} from "./client"
import "./styles.css"

const language=(new URL(location.href).searchParams.get("lang")??"en") as CatalogTag
if(language==="zh-Hant")activateCatalog(zh,language)
const status={machine_id:"studio",state:"online",access:"interactive",fresh:true,readable:true,writable:true,capabilities:[],observed_at:""} as W.ProjectAssistantSourceStatus
const offline=(field="")=>({contract_version:contractVersion,error:{code:"pa_offline",field,retry_after_seconds:0}})

/** Toggled from the test: offline makes every read refuse the way Cloud does before it has seen the machine again. */
const control={offline:false,sendOffline:false,history:0,refused:0}
;(window as unknown as {groupFixture:typeof control}).groupFixture=control

function source():SourceClient {
  const base=fixtureSource("studio")
  const project=base.bots[0].project
  const room={key:{machine_id:"studio",bot_id:"room"},name:"產品小組",project,members:base.bots.slice(0,2).map(bot=>({key:bot.key,joined_revision:1})),
    conversation_id:"room-conversation",created_at:"2026-11-17T00:00:00Z",updated_at:"2026-11-17T00:00:00Z",membership_revision:1,version:1,deleted:false,
    room:{revision:1,running:false}} as unknown as W.ProjectAssistantGroup & {room:W.ProjectAssistantGroupHistoryResponse["room"]}
  const lines:W.ProjectAssistantRoomEntry[]=[
    {seq:1,kind:"person",text:"下一版的發布說明誰來寫？",at:"2026-12-01T01:00:00Z"} as W.ProjectAssistantRoomEntry,
    {seq:2,kind:"member",author:base.bots[0].key,text:"我來整理，稍後貼上草稿。",at:"2026-12-01T01:00:30Z"} as W.ProjectAssistantRoomEntry,
  ]
  return {...base,canGroups:()=>true,
    groups:async()=>({contract_version:contractVersion,groups:[room],source:status}),
    groupHistory:async()=>{
      control.history++
      if(control.offline){control.refused++;throw offline()}
      return {contract_version:contractVersion,group:room,room:room.room,lines,source:status,has_more:false,next_before_seq:0}
    },
    sendGroup:async()=>{throw control.sendOffline?offline():{contract_version:contractVersion,error:{code:"pa_capacity_full",field:"",retry_after_seconds:0}}},
  } as SourceClient
}

function App(){
  const [clients]=useState(()=>[source()])
  return <section className="pa-window" style={{position:"fixed",inset:0,zIndex:1000,height:"100dvh"}}>
    <Bots sources={clients} language={language} accountKey="group-offline-fixture" readerID="fixture-reader" onClose={()=>{}}/>
  </section>
}
createRoot(document.querySelector("#app")!).render(<App/>)
