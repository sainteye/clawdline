/** The thread page's progress card and the main chat's trace disclosure on synthetic steps. No daemon, provider or model. */
import React from "react"
import {createRoot} from "react-dom/client"
import type * as W from "@clawdline/contract"
import {ThreadProgress} from "./ThreadProgress"
import {Trace} from "./Trace"
import {BackgroundStop} from "./BackgroundTasks"
import {words} from "./words"
import "./styles.css"
import "./chat-presentation.css"
import "./background-tasks.css"

const params=new URL(location.href).searchParams
const w=words(params.get("lang")==="en"?"en":"zh-Hant")
const quietFor=Number(params.get("quiet")??"10")*1000
const now=Date.now(),at=(ago:number)=>new Date(now-ago).toISOString()
const step=(id:string,category:string,complete:boolean,started:number,updated:number):W.ProjectAssistantReadTraceSummary=>
  ({id,turn_id:"t1",category,complete,detail_cursor:id+"@1",started_at:at(started),updated_at:at(updated)})
const steps=[
  step("s5","tool_call",false,quietFor+80_000,quietFor),
  step("s4","tool_call",true,quietFor+140_000,quietFor+120_000),
  step("s3","tool_call",true,quietFor+200_000,quietFor+198_000),
  step("s2","plan",true,quietFor+260_000,quietFor+260_000),
  step("s1","agent_message_chunk",true,quietFor+300_000,quietFor+300_000),
]
const trace=(id:string,category:string,text:string,complete:boolean):W.ProjectAssistantTrace=>({id,turn_id:"t1",category,text,complete} as W.ProjectAssistantTrace)
const details:Record<string,W.ProjectAssistantTrace>={
  s5:trace("s5","tool_call","`go test ./internal/app/projectassistant/...`\nin_progress",false),
  s4:trace("s4","tool_call","Edit `internal/app/projectassistant/runtime.go`\ncompleted\n@@ -10,3 +10,4 @@\n+ stop now waits for the receipt",true),
  s3:trace("s3","tool_call","Read /repo/internal/app/projectassistant/runtime.go\ncompleted",true),
  s2:trace("s2","plan",JSON.stringify([{content:"讀 stop 路徑",status:"completed"},{content:"補上收據等待",status:"in_progress"},{content:"跑測試",status:"pending"}]),true),
  s1:trace("s1","agent_message_chunk","先說打算怎麼做：先讀 stop 的程式，再補上等待收據，最後跑測試。",true),
}
function Page(){
  return <div className="project-assistants" style={{maxWidth:params.get("wide")?960:undefined,margin:"0 auto"}}>
    <div className="pa-chat pa-chat-surface">
      <header className="pa-chat-header pa-thread-header"><div className="pa-thread-heading"><h2>修正背景停止</h2><small>{w.backgroundRunning??"執行中"}</small></div></header>
      <ThreadProgress steps={steps} details={details} onDetail={async()=>true} w={w}
        onAddMessage={()=>document.querySelector<HTMLTextAreaElement>("textarea")?.focus()}
        stop={<BackgroundStop labeled w={w} action={()=>{document.body.dataset.stopped="1"}}/>}/>
      <div style={{padding:16}} data-main-trace>
        <Trace summaries={steps} details={details} onDetail={async()=>true} w={w}/>
      </div>
      <textarea aria-label="composer" style={{margin:16,width:"calc(100% - 32px)"}}/>
    </div>
  </div>
}
createRoot(document.getElementById("app")!).render(<Page/>)
