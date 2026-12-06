import type { ProjectAssistantTrace,ProjectAssistantReadTraceSummary,ProjectAssistantPermissionOffer } from "@clawdline/contract"
import { useEffect, useRef, useState } from "react"
import { plainPreview } from "./BotRow"
import { richText } from "../lib/markdown.ts"
import { ThinkingOrb } from "./ThinkingOrb"
import type { Words } from "./words"

type Summary=ProjectAssistantReadTraceSummary

export function Trace({summaries,details,incomplete=false,more=false,inline=false,expanded=false,onMore,onDetail,onPreview,w}:{
  summaries:readonly Summary[];details:Readonly<Record<string,ProjectAssistantTrace|ProjectAssistantPermissionOffer>>;
  incomplete?:boolean;more?:boolean;inline?:boolean;expanded?:boolean;onMore?:()=>void;
  onDetail:(row:Summary)=>Promise<boolean|undefined>;onPreview?:(row:Summary,signal:AbortSignal)=>Promise<boolean|undefined>;w:Words
}) {
  const [open,setOpen]=useState(false)
  const [opened,setOpened]=useState(false)
  const visible=inline?expanded:open
  const [settled,setSettled]=useState<Record<string,{cursor:string;ok:boolean}>>({})
  const [retry,setRetry]=useState(0)
  const activeRead=useRef({summaries,onDetail,onPreview,settled})
  activeRead.current={summaries,onDetail,onPreview,settled}

  const eligible=summaries.filter(row=>workingCategory(row.category)||!inline&&!internalTrace(row.category))
  const signature=JSON.stringify(eligible.map(row=>row.detail_cursor))
  // effect-exception(other): Asks the parent's onDetail per row and records each outcome in a per-row map.
  useEffect(()=>{
    if(!visible)return
    let cancelled=false
    const allowed=new Set<string>(JSON.parse(signature))
    const load=async()=>{
      for(const row of activeRead.current.summaries){
        if(cancelled)return
        const current=activeRead.current
        if(!allowed.has(row.detail_cursor)||current.settled[row.id]?.cursor===row.detail_cursor)continue
        const received=await current.onDetail(row)
        if(!cancelled)setSettled(old=>({...old,[row.id]:{cursor:row.detail_cursor,ok:received===true}}))
      }
    }
    void load()
    return()=>{cancelled=true}
  },[visible,signature,retry])

  const ready=eligible.flatMap(row=>{
    const trace=details[row.id]
    return trace&&"text" in trace&&visibleTrace(trace)?[{row,trace}]:[]
  })
  const waiting=eligible.some(row=>!details[row.id]&&settled[row.id]?.cursor!==row.detail_cursor)
  const failed=eligible.some(row=>!details[row.id]&&settled[row.id]?.cursor===row.detail_cursor&&settled[row.id]?.ok===false)
  // A summary can still be an empty or private step. Find one viewable detail
  // before offering a disclosure. The rest of the details wait for expansion.
  const previewCursor=!inline&&!visible&&!ready.length&&!failed
    ?eligible.find(row=>settled[row.id]?.cursor!==row.detail_cursor)?.detail_cursor:undefined
  // effect-exception(other): Asks the parent's onPreview for one row and records its outcome in the per-row map.
  useEffect(()=>{
    const {summaries,onPreview}=activeRead.current
    const row=summaries.find(item=>item.detail_cursor===previewCursor)
    if(!row||!onPreview)return
    const control=new AbortController()
    void onPreview(row,control.signal).then(received=>{
      if(!control.signal.aborted)setSettled(old=>({...old,[row.id]:{cursor:row.detail_cursor,ok:received===true}}))
    })
    return()=>control.abort()
  },[previewCursor])

  const count=visible&&!waiting&&!failed?ready.length:eligible.length
  const retryButton=failed&&<button type="button" className="pa-trace-more-btn" onClick={()=>{
    setSettled(old=>Object.fromEntries(Object.entries(old).filter(([,read])=>read.ok)));setRetry(value=>value+1)
  }}>{w.traceRetry}</button>
  const moreButton=more&&<button type="button" className="pa-trace-more-btn" onClick={onMore}>{w.moreTrace}</button>
  if(!inline&&!ready.length)return failed||more?<div className="pa-trace-list">{retryButton}{moreButton}</div>:null
  const content=<div className="pa-trace-list" data-trace-live={inline?"true":undefined}>
    {ready.map(({row,trace},index)=><TraceStep key={row.id} id={row.id} trace={trace} w={w} unfolded={inline} latest={inline&&index===0}/>)}
    {waiting&&<span className="pa-trace-state" role="status"><ThinkingOrb size={14} color="var(--pa-dim)"/>{w.traceLoading}</span>}
    {!waiting&&retryButton}
    {!ready.length&&!waiting&&!failed&&!more&&<p className="pa-trace-state">{w.workNoSteps}</p>}
    {moreButton}
  </div>
  return inline?content:<details open={open} className="pa-trace pa-flow-disclosure" data-trace-count={eligible.length} onToggle={event=>{
    const open=event.currentTarget.open
    if(open)setOpened(true)
    setOpen(open)
  }}>
    <summary className="pa-trace-summary" title={w.trace}><TraceIcon icon="steps"/>{count>0
      ?<span className="pa-trace-count">{w.turnStepCount.replace("{count}",count+(incomplete?"+":""))}</span>:<span>{w.trace}</span>}<TraceIcon icon="chevron"/></summary>
    {opened&&content}
  </details>
}

export function internalTrace(category:string){return category==="tool_activity"||category==="no_visible_reply"||category==="bot_request"}
export function workingCategory(category:string){
  return isNarration(category)||category==="thought"||category==="plan"||isTool(category)
}
function isTool(category:string){return category==="tool_call"||category==="tool_call_update"||category==="tool"}
export function visibleTrace(trace:ProjectAssistantTrace){
  const text=trace.text.trim()
  if(!text||internalTrace(trace.category))return false
  if(trace.category==="agent_message_chunk"&&/^\(?pass\)?$/i.test(text.replace(/^[".*]+|[".*]+$/g,"").trim()))return false
  if(!isTool(trace.category))return true
  const title=text.split("\n",1)[0].trim()
  return !/^(?:mcp[. _]+)?(?:clawdline[. _-]+)?(?:chat|memory)[. _:]+(?:send_message|read_memory|write_memory|edit_memory|search_memory|list_memory)(?:$|[ (])/i.test(title)
}

function TraceStep({id,trace,w,unfolded,latest}:{id:string;trace:ProjectAssistantTrace;w:Words;unfolded:boolean;latest:boolean}) {
  const text=trace.text.trim()
  const info=formatTraceItem(trace.category,text,w)
  const latestAttr=latest?"true":undefined
  const orbColor=latest?"#f5f5f7":unfolded?"color-mix(in srgb,var(--pa-dim) 82%,var(--pa-bg))":"var(--pa-dim)"
  if(isTool(trace.category)){
    const [title,...lines]=text.split("\n")
    const first=lines[0]?.trim()
    const status=/^(completed|failed|in_progress|pending)$/.test(first??"")?lines.shift()!.trim():""
    const body=lines.join("\n").trim()
    const label=<><TraceIcon icon={info.icon}/>
      <span className="pa-trace-tool-title">{info.text||title}</span>
      {status==="completed"||status==="failed"?<span className="pa-trace-result" data-failed={status==="failed"||undefined}
        role="img" aria-label={status==="failed"?w.traceToolFailed:w.traceToolCompleted}><TraceIcon icon={status==="failed"?"failed":"completed"}/></span>:
        !trace.complete?<ThinkingOrb state={info.icon==="search"?"searching":"working"} size={15} color={orbColor}/>:null}
    </>
    return body?<details className="pa-trace-row pa-trace-tool pa-flow-disclosure" data-trace-id={id} data-trace-latest={latestAttr}>
      <summary className="pa-trace-line">{label}<TraceIcon icon="chevron"/></summary>
      <pre className="pa-trace-body">{body}</pre>
    </details>:<div className="pa-trace-row pa-trace-line" data-trace-id={id} data-trace-latest={latestAttr}>{label}</div>
  }
  if(trace.category==="agent_thought_chunk"||trace.category==="thought")return <ThoughtStep id={id} text={text} unfolded={unfolded} latest={latest} orbColor={orbColor} w={w}/>
  if(trace.category==="plan")return <PlanStep id={id} text={text} latest={latest} w={w}/>
  return <div className="pa-trace-row" data-trace-id={id} data-trace-latest={latestAttr} role="group" aria-label={trace.category==="agent_message_chunk"?w.traceNarration:info.label}>
    <div className="pa-trace-narration pa-markdown" dangerouslySetInnerHTML={{__html:richText(text)}}/>
  </div>
}

function ThoughtStep({id,text,unfolded,latest,orbColor,w}:{id:string;text:string;unfolded:boolean;latest:boolean;orbColor:string;w:Words}){
  const [open,setOpen]=useState(unfolded)
  return <details open={open} className="pa-trace-row pa-trace-thought pa-flow-disclosure" data-trace-id={id} data-trace-latest={latest?"true":undefined}
    onToggle={event=>setOpen(event.currentTarget.open)}>
    <summary className="pa-trace-line"><ThinkingOrb size={15} animated={false} color={orbColor}/><span>{w.traceThought}</span><TraceIcon icon="chevron"/></summary>
    {/* Thoughts arrive as Markdown, like narration: render it through the same escaping renderer. */}
    <div className="pa-trace-narration pa-markdown" dangerouslySetInnerHTML={{__html:richText(text)}}/>
  </details>
}

type PlanEntry={content:string;status:"completed"|"in_progress"|"pending"}
function PlanStep({id,text,latest,w}:{id:string;text:string;latest:boolean;w:Words}){
  let plan:PlanEntry[]|undefined
  try {
    const items:unknown=JSON.parse(text)
    if(Array.isArray(items))plan=items.filter((item):item is PlanEntry=>!!item&&typeof item.content==="string"&&["completed","in_progress","pending"].includes(item.status))
  }catch{/* Older plan traces are ordinary text. */}
  return <div className="pa-trace-row pa-trace-plan" data-trace-id={id} data-trace-latest={latest?"true":undefined}>
    <span className="pa-trace-title"><TraceIcon icon="steps"/>{w.tracePlan}</span>
    {plan?.length?<ul>{plan.map((item,index)=><li key={index} data-plan-state={item.status}>
      <TraceIcon icon={item.status==="completed"?"completed":item.status==="in_progress"?"progress":"pending"}/>{item.content}
    </li>)}</ul>:<p className="pa-trace-narration">{text}</p>}
  </div>
}

const traceIcons={
  search:"M7 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8Zm3 7 3 3",
  tool:"m3 3 2 2 2-1 4 4 2-1 1 1-1 4-3 1-1-1 1-2-4-4-1 2-2-2-1-2 1-1Z",
  terminal:"M2.5 4h11v8h-11V4ZM5 6l2 2-2 2m4 0h2",
  file:"M5 2h4l3 3v9H4V2h1Zm2 6h3m-3 2h3",
  steps:"M6 4h7M6 8h7m-7 4h7M3 4h.1M3 8h.1M3 12h.1",
  completed:"m4.5 8 2.2 2.3 4.8-5",
  failed:"m5 5 6 6m0-6-6 6",
  pending:"M8 4a4 4 0 1 0 0 8 4 4 0 0 0 0-8Z",
  progress:"M8 4a4 4 0 1 0 4 4M8 5.5V8h2",
  chevron:"m6 4 4 4-4 4",
} as const
type TraceIconName=keyof typeof traceIcons
function TraceIcon({icon}:{icon:TraceIconName}){
  return <svg className={icon==="chevron"?"pa-trace-chevron":"pa-trace-icon"} viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={traceIcons[icon]}/></svg>
}

/** What one trace step is, in the person's words; the provider's own category name stays out of view. */
export function traceLabel(category:string,w:Words){
  const said:Record<string,string>={agent_message_chunk:w.traceReply,agent_thought_chunk:w.traceThought,tool_call:w.traceTool,tool_call_update:w.traceTool,tool:w.traceTool,plan:w.tracePlan,no_visible_reply:w.traceNoReply,tool_activity:w.traceTool}
  return said[category]??w.traceStep
}

/** Present trace steps with clear icons and human-readable tool descriptions. */
export function formatTraceItem(category: string, rawText: string | undefined, w: Words): { label: string; text?: string; icon: TraceIconName } {
  let label = traceLabel(category, w)
  let text = rawText?.split("\n",1)[0]
  let icon:TraceIconName = "steps"

  if (category === "agent_thought_chunk" || category === "thought") {
    label = w.traceThought
  } else if (category === "tool_call" || category === "tool_call_update" || category === "tool" || category === "tool_activity") {
    const title=text??""
    icon=/^(?:web search|search tools|search)\b/i.test(title)?"search":/^(?:shell|terminal|bash|command)\b/i.test(title)?"terminal":/^(?:read|open file)\b/i.test(title)?"file":"tool"
    label = w.traceTool
  } else if (category === "plan") {
    label = w.tracePlan
  } else if (category === "agent_message_chunk") {
    if (text && text.trim().length <= 2 && !/\p{L}|\p{N}/u.test(text.trim())) {
      text = undefined
    }
  }

  if (text) {
    const hostMatch = /^host-[a-f0-9]+-([A-Za-z0-9_-]+)(?:-\d+)?$/.exec(text.trim())
    if (hostMatch) {
      const tool = hostMatch[1]
      const isZh = typeof w.trace === "string" && w.trace.includes("處理")
      const toolNamesZh: Record<string, string> = {
        teamAvailable: "檢查團隊協同狀態",
        connector: "載入擴充連接器",
        team: "協調整合團隊任務",
        networkBot: "建立跨機器網路通訊",
        listBots: "查詢團隊 Bot 名單",
        bash: "執行終端命令",
        read_file: "讀取檔案",
        write_file: "寫入檔案",
        web_search: "搜尋網路",
        browser: "操作瀏覽器網頁",
      }
      const toolNamesEn: Record<string, string> = {
        teamAvailable: "Check team availability",
        connector: "Load extension connector",
        team: "Coordinate team tasks",
        networkBot: "Connect cross-machine network",
        listBots: "List available team bots",
        bash: "Run terminal command",
        read_file: "Read file",
        write_file: "Write file",
        web_search: "Search the web",
        browser: "Browser action",
      }
      text = (isZh ? toolNamesZh : toolNamesEn)[tool] ?? tool
    }
  }

  return { label, text: text&&isNarration(category)?plainPreview(text):text, icon }
}

function isNarration(category:string) {return category==="agent_message_chunk"||category==="agent_thought_chunk"}
