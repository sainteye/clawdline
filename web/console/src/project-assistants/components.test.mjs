import assert from "node:assert/strict"
import { after, test } from "node:test"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"
// ChatRows renders replies with the console's legacy Markdown reader, whose
// module chain looks up a few elements when it loads; a page always has a
// document, this test environment needs a stand-in.
globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}}),documentElement:{style:{},setAttribute(){},lang:"en"},body:{appendChild(){},classList:{add(){},remove(){},toggle(){},contains:()=>false}}}
// The composer shares the browser recorder; rendering does not open it.
globalThis.location??=new URL("http://synthetic.invalid/")
globalThis.window??={document:globalThis.document,location:globalThis.location,navigator:globalThis.navigator,matchMedia:()=>({matches:false,addEventListener(){},removeEventListener(){}}),addEventListener(){},removeEventListener(){}}
const {outputFiles}=await build({stdin:{contents:'export {BackgroundList,BackgroundCapsule,BackgroundHandoff} from "./BackgroundTasks";export {BotOrb} from "./BotOrb";export {DevServers,ServerRow,DevServerTitle,serverTitle,serverState,serverActions,serverControlRequest,serverAddresses,serverPortSummary,localServerSource,serverCopyFailure} from "./DevServers";export {BotRow} from "./BotRow";export {PaSelect} from "./PaSelect";export {PermissionCard} from "./PermissionCard";export {pendingPermissionView,permissionSections,withPermissionRecovery} from "./Chat";export {Trace,internalTrace,visibleTrace} from "./Trace";export {readView} from "./read-views";export {ChatRows} from "./ChatRows";export {fixtureSource} from "./fixtures";export {words} from "./words";export {BotRoster} from "./BotRoster";export {MemoryPanel} from "./MemoryPanel";export {MemoryDreams as MemoryDreamsList} from "./MemoryDreams";export {ChatSkeleton,DocumentSkeleton,DocumentSkeletonView} from "./PaLoading";export {UnsentActions,UnsentStatusNote,unsentDiscardKind,retryOnce,persistedHeldFailure} from "./UnsentRetry";export {settledRetry,restoreSendDraft} from "./chat-send";export {createViewState,draftIdentity} from "./view-state";export {ContextUsage} from "./ContextUsage";export {ContextMenu} from "./ContextMenu";export {TurnInterruption,RestartControls} from "./TurnInterruption";export {Composer} from "./Composer";export {assistantBadge,ProjectAssistantSourceClient} from "../cloud/project-assistants";export {DecisionCard,decisionFailure,decisionFailureText,DECISION_ANSWER_BYTES} from "./DecisionCard";export {retryAllowed} from "./UnsentRetry";export {default as BotTower} from "./tower/BotTower";export {TowerErrorPanel} from "./tower/TowerErrorPanel";export {towerBots,errorList} from "./tower/tower-state";export {uncertainAfterSend,pictureTarget,steeringRefused,provablyNotSent,errorCode,notSent} from "./client";export {OutputViewer} from "./OutputViewer";export {loadViewerContent} from "./output-viewer-load";export {MAX_HTML_PREVIEW_BYTES} from "./outputs"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"},define:{"import.meta.url":JSON.stringify(import.meta.url)}})
const compiled={exports:{}}
// The browser bridge owns singleton clocks. Keep their lifetime inside this SSR fixture.
const importedTimers=[],nativeTimers={setTimeout:globalThis.setTimeout,setInterval:globalThis.setInterval}
for(const kind of Object.keys(nativeTimers))globalThis[kind]=(...args)=>{const timer=nativeTimers[kind](...args);importedTimers.push(timer);return timer}
try{new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)}
finally{Object.assign(globalThis,nativeTimers)}
after(()=>{for(const timer of importedTimers)clearTimeout(timer)})
const {OutputViewer,loadViewerContent,MAX_HTML_PREVIEW_BYTES,BotTower,TowerErrorPanel,towerBots,errorList,BackgroundList,BackgroundCapsule,BackgroundHandoff,ProjectAssistantSourceClient,DecisionCard,decisionFailure,decisionFailureText,DECISION_ANSWER_BYTES,retryAllowed,uncertainAfterSend,pictureTarget,steeringRefused,provablyNotSent,errorCode,notSent,UnsentActions,UnsentStatusNote,unsentDiscardKind,retryOnce,persistedHeldFailure,settledRetry,restoreSendDraft,createViewState,draftIdentity,BotRow,PaSelect,BotOrb,PermissionCard,pendingPermissionView,permissionSections,withPermissionRecovery,Trace,internalTrace,visibleTrace,readView,ChatRows,fixtureSource,words,BotRoster,MemoryPanel,ChatSkeleton,DocumentSkeleton,DocumentSkeletonView,ContextUsage,ContextMenu,TurnInterruption,RestartControls,Composer,assistantBadge}=compiled.exports
const render=(component,props)=>renderToStaticMarkup(React.createElement(component,props))
const timeline=messages=>messages.map(message=>({id:message.id,kind:"message",anchor_message_seq:message.seq,observed_event_seq:0,message}))
test("fixed global entry is bilingual and has no microphone or model side effect",()=>{
  let opened=0
  for(const language of ["en","zh-Hant"]){const html=render(BotOrb,{onOpen:()=>opened++,language,unread:2,pendingPermissions:1});assert.match(html,/aria-label=/);assert.match(html,/#e39567/);assert.match(html,/>3</);assert.doesNotMatch(html,/microphone|mic|audio/)}
  assert.equal(opened,0)
})
test("permission options keep the persistent grants and disable them in history",async()=>{
  const s=fixtureSource(),page=await s.events({key:s.bots[1].key,after_seq:0,page_size:256},new AbortController().signal),offer=page.items[0].permission
  const html=render(PermissionCard,{offer,enabled:false,onAnswer:()=>assert.fail("render answered"),w:words("en")})
  assert.equal((html.match(/disabled=""/g)||[]).length,3)
  assert.match(html,/Always allow/)
})
test("an answered permission keeps its request and every option, and marks the chosen one with its time",async()=>{
  const s=fixtureSource(),page=await s.events({key:s.bots[1].key,after_seq:0,page_size:256},new AbortController().signal),pending=page.items[0].permission
  const reject=pending.options.find(o=>o.kind==="reject_once")
  const offer={...pending,state:"answered",selected_option_id:reject.id,answered_at:"2026-12-16T09:30:00Z",action:{tool_kind:"execute",title:"npm test -- synthetic",detail:"npm test -- synthetic",diffs:[],shortened:false}}
  const summary={id:offer.id,fence:offer.fence,turn_id:offer.turn_id,state:"answered",expires_at:offer.expires_at,detail_cursor:"d",title:offer.action.title,tool_kind:offer.action.tool_kind}
  const html=render(PermissionCard,{summary,offer,enabled:true,onAnswer:()=>assert.fail("answered card pressed"),language:"en",w:words("en")})
  assert.ok(html.includes(offer.action.title.replace(/&/g,"&amp;").replace(/</g,"&lt;")))
  const buttons=[...html.matchAll(/<button[^>]*data-option-kind="([^"]+)"[^>]*>/g)]
  assert.equal(buttons.length,pending.options.length,"every option stays on the card")
  for(const [tag,kind] of buttons){
    assert.match(tag,/disabled=""/,kind)
    assert.match(tag,kind==="reject_once"?/data-choice="chosen"/:/data-choice="other"/,kind)
  }
  assert.match(html,/<time[^>]*dateTime="2026-12-16T09:30:00Z"/)
})
test("reading, selecting and metadata creation do not start a scripted model",async()=>{
  const log=[],s=fixtureSource("one",log),signal=new AbortController().signal
  await s.status(signal);await s.projects({machine_id:"one",cursor:"",page_size:100},signal);const page=await s.list({machine_id:"one",query:"",cursor:"",page_size:100},signal)
  const bot=page.items[0].bot;await s.get(bot.key,signal);const history=await s.history({key:bot.key,conversation_id:bot.conversation_id,before_seq:0,page_size:100},signal)
  const html=render(ChatRows,{timeline:timeline(history.items),w:words("en"),language:"en",onQuote:()=>{}})
  assert.match(html,/Help me plan/);assert.equal(log.filter(x=>x.method==="send"||x.method==="stop"||x.method==="answer").length,0)
})
test("expired event cursor exports a current-generation snapshot then resumes after its own frontier",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal,key=source.bots[0].key
  source.expireCursor()
  await assert.rejects(source.events({key,after_seq:1,page_size:256},signal),e=>e.error.code==="pa_cursor_expired")
  const snapshot=await source.export(key,signal)
  assert.equal(snapshot.conversation.generation,2)
  assert.equal(snapshot.permissions.some(p=>p.fence.generation===1),true)
  assert.equal(snapshot.permissions.some(p=>p.fence.generation===2),true)
  const frontier=Math.max(...snapshot.events.map(e=>e.seq))
  source.emitMessage("after snapshot")
  const events=await source.events({key,after_seq:frontier,page_size:256},signal)
  assert.deepEqual(events.items.map(e=>e.message?.text),["after snapshot"])
  assert.equal(events.items[0].fence.generation,2)
})
test("durable messages and work retain their original execution in the source snapshot",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal,key=source.bots[0].key
  source.completePreviousWork()
  const snapshot=await source.export(key,signal)
  assert.equal(snapshot.conversation.generation,2)
  assert.deepEqual(snapshot.messages.slice(-3).map(m=>[m.kind,m.fence.generation]),[["user",1],["assistant",1],["work",1]])
  assert.equal(snapshot.work_links.length,1)
  assert.equal(snapshot.work_links[0].state,"landed")
  assert.equal(snapshot.work_links[0].fence.generation,1)
})
test("bounded fixture snapshots begin after a genuine600-event machine frontier and never call Export",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal,key=source.bots[0].key
  source.seedHistory(600);source.configureViews({forbidLegacy:true})
  const request={key,conversation_id:source.bots[0].conversation_id,mode:"snapshot",source_epoch:"",cursor:"",after_seq:0,page_size:100}
  const page=readView(await source.view(request,signal),request,{key,project:source.bots[0].project,conversation_id:request.conversation_id})
  assert.equal(page.items.length,100);assert.equal(page.head.event_frontier,602)
  source.emitMessage("603");source.emitMessage("604")
  const next=await source.view({...request,mode:"events",source_epoch:page.source_epoch,after_seq:602,page_size:256},signal)
  assert.deepEqual(next.items.map(row=>row.event.seq),[603,604])
  assert.equal(next.next_seq,604)
  assert.equal(source.log.filter(row=>["export","get","history","events"].includes(row.method)).length,0)
})
test("101 permission and trace summaries remain separate from complete detail and honest totals",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal,key=source.bots[0].key
  source.seedCollections(101)
  const base={key,conversation_id:source.bots[0].conversation_id,mode:"snapshot",source_epoch:"",cursor:"",after_seq:0,page_size:100}
  const snapshot=await source.view(base,signal)
  assert.equal(snapshot.head.pending_permission_count,101);assert.equal(snapshot.head.trace_category_count,101)
  const first=await source.view({...base,mode:"permissions",source_epoch:snapshot.source_epoch},signal)
  assert.equal(first.items.length,100);assert.equal(first.has_more,true)
  const summary=first.items[0].permission_summary
  const html=render(PermissionCard,{summary,enabled:true,onDetail:()=>assert.fail("render loaded detail"),onAnswer:()=>assert.fail("summary answered"),w:words("en")})
  assert.match(html,/<details\b[^>]*\bopen=""/)
  assert.match(html,/What it will do/);assert.doesNotMatch(html,/Allow once/)
  const last=await source.view({...base,mode:"permissions",source_epoch:snapshot.source_epoch,cursor:first.next_cursor},signal)
  assert.equal(last.items.length,1);assert.equal(last.has_more,false)
  const detail=await source.view({...base,mode:"detail",source_epoch:snapshot.source_epoch,cursor:summary.detail_cursor,page_size:1},signal)
  assert.equal(detail.items[0].permission.options.length,101)
  const traces=await source.view({...base,mode:"traces",source_epoch:snapshot.source_epoch},signal)
  const summaries=traces.items.map(row=>row.trace_summary)
  const firstTrace=await source.view({...base,mode:"detail",source_epoch:snapshot.source_epoch,cursor:summaries[0].detail_cursor,page_size:1},signal)
  const traceHTML=render(Trace,{summaries,details:{[summaries[0].id]:firstTrace.items[0].trace},incomplete:true,more:true,
    onDetail:()=>assert.fail("closed trace requested a detail"),w:words("zh-Hant")})
  assert.match(traceHTML,/100\+/);assert.match(traceHTML,/查看處理過程/);assert.doesNotMatch(traceHTML,/Complete trace|查看詳細內容/)
})
test("a late second permission preflight refusal refreshes only its current scope and never enters the answer effect",async()=>{
  for(const code of ["pa_cursor_expired","pa_stale_generation","pa_capacity_full"])for(const current of [true,false]){
    const refusal={contract_version:"project-assistants.v1",error:{code,field:"detail",retry_after_seconds:0}}
    let rejectDetail,refreshes=0,effects=0,attempts=0
    const detail=new Promise((_,reject)=>{rejectDetail=reject})
    const attempt=withPermissionRecovery(async()=>{attempts++;await detail;effects++;return "answered"},()=>current,()=>{refreshes++})
    rejectDetail(refusal)
    await assert.rejects(attempt,error=>error===refusal)
    assert.equal(refreshes,current&&code!=="pa_capacity_full"?1:0,`${code} current=${current}`)
    assert.equal(effects,0);assert.equal(attempts,1,"no automatic permission replay")
  }
})
// As in Codync (decided 2026-11-14), Always allow and Never are offered.
test("an enabled permission card offers allowing once and always",()=>{
  const offer={id:"offer",fence:{key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1},turn_id:"t",native_request_id:"1",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",
    options:[{id:"once",kind:"allow_once",allow:true,read_only:false,label:"Yes"},{id:"always",kind:"allow_always",allow:true,read_only:false,label:"Always"},{id:"no",kind:"reject_once",allow:false,read_only:false,label:"No"}]}
  const html=render(PermissionCard,{offer,enabled:true,onAnswer:async()=>{},w:words("en")})
  const buttons=[...html.matchAll(/<button\b([^>]*)>([\s\S]*?)<\/button>/g)].map(m=>({text:m[2].replace(/<[^>]*>/g,""),disabled:/disabled=""/.test(m[1])}))
  assert.equal(buttons.length,3)
  for(const [index,label,native] of [[0,"Allow once","Yes"],[1,"Always allow","Always"],[2,"Reject once","No"]]){
    assert.equal(buttons[index].disabled,false)
    assert.ok(buttons[index].text.includes(label))
    assert.ok(buttons[index].text.includes(native))
  }
})
test("a permission card says what the tool will do before it is answered",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1}
  const offer={id:"offer",fence,turn_id:"t",native_request_id:"1",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",options:[{id:"once",kind:"allow_once",allow:true,read_only:false,label:"Yes"}],
    action:{title:"rm -rf /tmp/x",tool_kind:"execute",detail:"rm -rf /tmp/x",diffs:[],shortened:false}}
  const run=render(PermissionCard,{offer,enabled:true,onAnswer:async()=>{},w:words("zh-Hant")})
  assert.match(run,/想執行指令/);assert.match(run,/rm -rf \/tmp\/x/)
  const source={...offer,action:{...offer.action,tool_kind:"source_command"}}
  for(const [locale,authority] of [["en",/outside the Agent&#x27;s terminal sandbox/],["zh-Hant",/在 Agent 的終端沙箱之外執行/]]){
    const card=render(PermissionCard,{offer:source,enabled:true,onAnswer:async()=>{},w:words(locale)})
    assert.match(card,authority);assert.match(card,/rm -rf \/tmp\/x/)
  }
  assert.doesNotMatch(run,/終端沙箱之外/)

  const edit={...offer,action:{title:"Write notes.md",tool_kind:"edit",detail:"/repo/notes.md",diffs:[{path:"/repo/notes.md",old_text:"old line",new_text:"new line"}],shortened:true}}
  const changed=render(PermissionCard,{offer:edit,enabled:true,onAnswer:async()=>{},w:words("en")})
  assert.match(changed,/Wants to change a file/);assert.match(changed,/old line/);assert.match(changed,/new line/);assert.match(changed,/Shortened/)
  const summaryOnly=render(PermissionCard,{summary:{id:"offer",fence,turn_id:"t",state:"pending",expires_at:"2099-01-01T00:00:00Z",detail_cursor:"d",title:"curl example.com",tool_kind:"fetch"},enabled:true,onAnswer:async()=>{},w:words("en")})
  assert.match(summaryOnly,/Wants to use the network/);assert.match(summaryOnly,/curl example.com/)
})

test("a loaded command approval explains missing details before showing the choices",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1}
  const offer={id:"offer",fence,turn_id:"t",native_request_id:"1",state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",
    options:[{id:"no",kind:"reject_once",allow:false,read_only:false,label:"Cancel"}],
    action:{title:"",tool_kind:"execute",detail:"",diffs:[],shortened:false}}
  const card=render(PermissionCard,{offer,enabled:true,onAnswer:async()=>{},w:words("zh-Hant")})
  assert.match(card,/來源未提供這項請求的內容[^]*拒絕這次/)
  const recovered=render(PermissionCard,{offer:{...offer,action:{...offer.action,detail:"git status --short"}},
    enabled:true,onAnswer:async()=>{},w:words("zh-Hant")})
  assert.match(recovered,/<details\b[^>]*\bopen=""[^]*git status --short[^]*拒絕這次/)
  assert.doesNotMatch(recovered,/來源未提供這項請求的內容/)
})

test("a stale cached permission detail cannot supply controls for the current turn",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"current",generation:2}
  const summary={id:"offer",fence,turn_id:"t",state:"pending",expires_at:"2000-01-01T00:00:00Z",detail_cursor:"d"}
  const offer={...summary,fence:{...fence,binding_id:"previous",generation:1},expires_at:"2099-01-01T00:00:00Z",native_request_id:"1",selected_option_id:"",options:[{id:"once",kind:"allow_once",allow:true,read_only:false,label:"Yes"}]}
  const html=render(PermissionCard,{summary,offer,enabled:true,onAnswer:()=>assert.fail("stale permission answered"),w:words("en")})
  assert.match(html,/data-state="expired"/)
  assert.doesNotMatch(html,/data-option-kind/)
})

test("the waiting indicator retires known expired permissions even while the head is unchanged",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal,bot=source.bots[1]
  const base={key:bot.key,conversation_id:bot.conversation_id,mode:"snapshot",source_epoch:"",cursor:"",after_seq:0,page_size:100}
  const snapshot=await source.view(base,signal)
  const response=await source.view({...base,mode:"permissions",source_epoch:snapshot.source_epoch},signal)
  const summary=response.items[0].permission_summary,deadline=Date.parse(summary.expires_at)
  const openOffer={...summary,expires_at:"0001-01-01T00:00:00Z"}
  assert.deepEqual(pendingPermissionView(response.head,[{summary:openOffer}],deadline+1),{count:1,nextDeadline:Infinity})
  const head={...response.head,conversation:{...response.head.conversation,active_turn_id:summary.turn_id}}
  assert.deepEqual(pendingPermissionView(head,[{summary}],deadline-1),{count:1,nextDeadline:deadline})
  assert.deepEqual(pendingPermissionView(head,[{summary}],deadline),{count:0,nextDeadline:Infinity})
  assert.deepEqual(pendingPermissionView({...head,pending_permission_count:2},[{summary}],deadline),{count:1,nextDeadline:Infinity})
  const savedMemory={...summary,id:"saved-memory",turn_id:"",tool_kind:"decision",state:"answered"}
  assert.deepEqual(pendingPermissionView({...head,pending_permission_count:2},[{summary},{summary:savedMemory}],deadline),{count:1,nextDeadline:Infinity})
  assert.equal(pendingPermissionView({...head,conversation:{...head.conversation,active_turn_id:"new-turn"}},[{summary}],deadline-1).count,0)
  const detail=await source.view({...base,mode:"detail",source_epoch:snapshot.source_epoch,cursor:summary.detail_cursor,page_size:1},signal)
  const offer={...detail.items[0].permission,expires_at:new Date(deadline-2).toISOString()}
  assert.equal(pendingPermissionView(head,[{summary,offer}],deadline-1).count,0)
})

test("unclassified pending counts wait for the permissions collection so memory proposals never flash as approvals",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"current",generation:2}
  const now=Date.parse("2026-12-18T15:00:00Z")
  const head={current_fence:fence,conversation:{active_turn_id:"t"},pending_permission_count:2}
  const card=(id,extra={})=>({identity:id,offer:undefined,summary:{id,fence,turn_id:"",state:"pending",expires_at:"2026-12-19T15:00:00Z",detail_cursor:"d-"+id,anchor_message_seq:1,...extra}})
  const mem1=card("m1",{tool_kind:"decision",decision_kind:"memory_save",title:"Save this to memory?"})
  const mem2=card("m2",{tool_kind:"decision",decision_kind:"memory_save",title:"Save this to memory?"})
  const memAnswered=card("m-old",{state:"answered",tool_kind:"decision",decision_kind:"memory_save",selected_option_id:"reply-memory-save"})
  const approval=card("p1",{turn_id:"t",tool_kind:"bash",title:"Run tests"})
  const decision=card("d1",{turn_id:"",tool_kind:"decision",decision_kind:"question",title:"Pick one"})
  const inlineDecision=card("d-inline",{turn_id:"",tool_kind:"decision",decision_kind:"question",title:"Confirm"})
  const inlineTeam=card("team-inline",{turn_id:"t",tool_kind:"team_create",title:"Create team"})
  const decisionOffer={id:"d-new",fence,turn_id:"",state:"pending",expires_at:"2026-12-19T15:00:00Z",kind:"decision",decision:{question:"Continue?"}}

  // Before the permissions collection returns, an empty card list does not guess approvals from the mixed head.
  const unread=permissionSections([],[],2,head,{coherent:false,now})
  assert.equal(unread.pendingApprovals,0)
  assert.equal(unread.showApprovalHeading,false)
  assert.equal(unread.hasUnloadedPending,true)

  // A fresh roster summary (which excludes memory proposals) still exposes a real pending approval before load.
  const unreadReal=permissionSections([],[],2,head,{coherent:false,rosterPending:1,now})
  assert.equal(unreadReal.pendingApprovals,1)
  assert.equal(unreadReal.showApprovalHeading,false)

  // Once the two pending memory proposals load, neither counts as an approval.
  const loadedMemory=permissionSections([mem1,mem2],[mem1,mem2],2,head,{coherent:true,now})
  assert.equal(loadedMemory.pendingMemory.length,2)
  assert.equal(loadedMemory.pendingApprovals,0)
  assert.equal(loadedMemory.showApprovalHeading,false)

  // A stale pending summary in the old collection is capped once a newer head drops to 0 or leaves only memory.
  assert.equal(permissionSections([decision],[decision],0,{...head,pending_permission_count:0},{coherent:false,now}).pendingApprovals,0)
  assert.equal(permissionSections([approval],[approval],0,{...head,pending_permission_count:0},{coherent:false,now}).pendingApprovals,0)
  assert.equal(permissionSections([mem1,decision],[mem1,decision],1,{...head,pending_permission_count:1},{coherent:false,now}).pendingApprovals,0)

  // An unclassified event bump before refresh does not flash a bare approval heading.
  const bumpUnpaged=permissionSections([mem1,mem2],[mem1,mem2],3,head,{coherent:false,now})
  assert.equal(bumpUnpaged.pendingApprovals,0)
  assert.equal(bumpUnpaged.showApprovalHeading,false)

  // A typed non-memory decision offer received via events is counted immediately while refresh is in flight.
  const bumpTypedDecision=permissionSections([mem1],[mem1],2,head,{coherent:false,eventApprovals:[decisionOffer],now})
  assert.equal(bumpTypedDecision.pendingApprovals,1)

  // When another page exists only for answered memory history (pending rows precede answered rows), do not extrapolate.
  const bumpHistoryPage=permissionSections([mem1,mem2,memAnswered],[mem1,mem2,memAnswered],3,head,{hasMore:true,coherent:true,now})
  assert.equal(bumpHistoryPage.pendingApprovals,0)
  assert.equal(bumpHistoryPage.showApprovalHeading,false)

  // When a full pending page has reached priority 1 (approvals) at the same head frontier, extrapolate remaining rows.
  const pagedPending=permissionSections([mem1,approval],[mem1,approval],3,head,{hasMore:true,coherent:true,now})
  assert.equal(pagedPending.pendingApprovals,2)
  assert.equal(pagedPending.showApprovalHeading,true)

  // When a newer event frontier arrives over a paged approval list, do not extrapolate the unseen new row as an approval.
  const pagedStaleFrontier=permissionSections([approval],[approval],3,head,{hasMore:true,coherent:false,now})
  assert.equal(pagedStaleFrontier.pendingApprovals,1)

  // A full page of only priority-0 memory proposals cannot prove the next page holds an approval.
  const pagedMemoryOnly=permissionSections([mem1,mem2],[mem1,mem2],3,head,{hasMore:true,coherent:true,now})
  assert.equal(pagedMemoryOnly.pendingApprovals,0)
  assert.equal(pagedMemoryOnly.showApprovalHeading,false)

  // Inline decisions (empty turn_id) and inline team approvals (active turn_id) do not render an empty section heading.
  for(const inlineCard of [inlineDecision,inlineTeam]){
    const inlineOnly=permissionSections([inlineCard],[],1,head,{coherent:true,now})
    assert.equal(inlineOnly.pendingApprovals,1)
    assert.equal(inlineOnly.showApprovalHeading,false)
  }
})

test("a Bot row names its Project with its mark and says nothing internal",async()=>{
  const s=fixtureSource(),page=await s.list({machine_id:s.bots[0].key.machine_id,query:"",cursor:"",page_size:100},new AbortController().signal),first=page.items[0]
  const item={...first,bot:{...first.bot,project:{...first.bot.project,project_id:"0f45f5f1db4a5785"}}}
  const icon={accent:"#e39567",cells:[["#e39567",null],[null,"#e39567"]]}
  const html=render(BotRow,{item:{...item,unread_count:2,latest_message:"- **改程式與檔案**：在[這裡](https://example.com)看"},selected:false,onSelect:()=>{},w:words("zh-Hant"),language:"zh-Hant",now:Date.parse(item.activity_at)+5*60_000,projectName:"Team site",projectIcon:icon}).replace(/ data-bot-key="[^"]*"/,"")
  assert.match(html,/Team site/);assert.match(html,/<svg class="pa-project-mark"/);assert.match(html,/未讀 2/);assert.match(html,/改程式與檔案：在這裡看/);assert.doesNotMatch(html,/\*\*|example\.com/)
  assert.ok(!html.includes(item.bot.key.machine_id),"the machine ID stays out of a one-machine row")
  assert.ok(!html.includes(item.bot.project.project_id),"the Project ID stays out of the row and its label")
})
test("an ordinary Bot row names only its Project and the lead names only its machine",async()=>{
  const s=fixtureSource(),page=await s.list({machine_id:s.bots[0].key.machine_id,query:"",cursor:"",page_size:100},new AbortController().signal),item=page.items[0]
  const line=(bot,props)=>render(BotRow,{item:{...item,bot:{...item.bot,...bot}},selected:false,onSelect:()=>{},w:words("zh-Hant"),language:"zh-Hant",now:Date.parse(item.activity_at),machineName:"Studio",...props}).match(/<small class="pa-row-project">(.*?)<\/small>/)?.[1]??""
  const ordinary=line({lead:false},{projectName:"Team site"})
  assert.match(ordinary,/Team site/);assert.doesNotMatch(ordinary,/Studio/)
  const lead=line({lead:true},{projectName:"自己的工作區"})
  assert.match(lead,/Studio/);assert.doesNotMatch(lead,/自己的工作區|pa-project-mark/)
})
test("a Bot row shows a count only for what needs the person and a grey dot for other news",async()=>{
  const s=fixtureSource(),page=await s.list({machine_id:s.bots[0].key.machine_id,query:"",cursor:"",page_size:100},new AbortController().signal),item={...page.items[0],pending_permissions:0,status:"idle"}
  const row=extra=>render(BotRow,{item:{...item,...extra},selected:false,onSelect:()=>{},w:words("zh-Hant"),language:"zh-Hant",now:Date.parse(item.activity_at)})
  const news=row({unread_count:0,has_activity:true})
  assert.match(news,/class="pa-activity-dot"/);assert.match(news,/data-activity="true"/);assert.match(news,/有新訊息/)
  assert.doesNotMatch(news,/pa-unread-dot|class="pa-unread"|未讀/)
  const counted=row({unread_count:1,has_activity:true})
  assert.match(counted,/pa-unread-dot/);assert.match(counted,/未讀 1/);assert.doesNotMatch(counted,/pa-activity-dot|有新訊息/)
  const read=row({unread_count:0,has_activity:false})
  assert.doesNotMatch(read,/pa-activity-dot|pa-unread-dot|有新訊息|未讀/)
  assert.match(render(BotRow,{item:{...item,unread_count:0,has_activity:true},selected:false,onSelect:()=>{},w:words("en"),language:"en",now:Date.parse(item.activity_at)}),/New activity/)
})
test("the process trace says what each step is, never its turn ID or provider category",()=>{
  const turn_id="5ba44472905d8854d481db30b022c77f"
  const details={
    t1:{turn_id,category:"agent_message_chunk",text:"Checking the saved work.",complete:true},
    t2:{turn_id,category:"tool_activity",text:"host-aa-teamAvailable",complete:true},
  }
  const summaries=Object.entries(details).map(([id,row])=>({id,turn_id,category:row.category,complete:true,detail_cursor:id}))
  const html=render(Trace,{summaries,details,inline:true,expanded:true,onDetail:()=>assert.fail("render requested a detail"),w:words("zh-Hant")})
  assert.match(html,/進度更新/);assert.match(html,/Checking the saved work/)
  assert.doesNotMatch(html,/5ba44472|agent_message_chunk|host-aa-teamAvailable|查看詳細內容/)
})
test("a thought step renders its Markdown, and markup inside it stays escaped",()=>{
  const turn_id="t"
  const details={t1:{turn_id,category:"agent_thought_chunk",text:"**我先確認瀏覽器操作**\n\n<img src=x onerror=alert(1)>",complete:true}}
  const summaries=[{id:"t1",turn_id,category:"agent_thought_chunk",complete:true,detail_cursor:"t1"}]
  const html=render(Trace,{summaries,details,inline:true,expanded:true,onDetail:()=>assert.fail("render requested a detail"),w:words("zh-Hant")})
  assert.match(html,/<strong>我先確認瀏覽器操作<\/strong>/)
  assert.doesNotMatch(html,/\*\*我先/)
  assert.doesNotMatch(html,/<img/)
})
test("processing steps keep newest first and highlight only the newest live step",()=>{
  const turn_id="t"
  const details={
    newest:{turn_id,category:"agent_thought_chunk",text:"Checking the latest result.",complete:false},
    older:{turn_id,category:"tool_call",text:"Read notes.md\ncompleted",complete:true},
    oldest:{turn_id,category:"agent_thought_chunk",text:"Initial plan.",complete:true},
  }
  const summaries=Object.entries(details).map(([id,row])=>({id,turn_id,category:row.category,complete:row.complete,detail_cursor:id}))
  const liveHTML=render(Trace,{summaries,details,inline:true,expanded:true,onDetail:()=>assert.fail("render requested a detail"),w:words("zh-Hant")})
  assert.match(liveHTML,/data-trace-live="true"/)
  const ids=[...liveHTML.matchAll(/data-trace-id="([^"]+)"/g)].map(match=>match[1])
  assert.deepEqual(ids,["newest","older","oldest"])
  assert.match(liveHTML,/data-trace-id="newest" data-trace-latest="true"/)
  assert.doesNotMatch(liveHTML,/data-trace-id="older" data-trace-latest/)
  assert.doesNotMatch(liveHTML,/data-trace-id="oldest" data-trace-latest/)
  const closedHTML=render(Trace,{summaries,details,inline:false,onDetail:()=>assert.fail("render requested a detail"),w:words("zh-Hant")})
  assert.doesNotMatch(closedHTML,/data-trace-live|data-trace-latest/)
})
test("legacy bot_request traces stay internal and never render a processing disclosure",()=>{
  const turn_id="old-peer-turn"
  const trace={turn_id,category:"bot_request",text:"Older peer reply that already lives on the exchange card.",complete:true}
  const summaries=[{id:"legacy-1",turn_id,category:"bot_request",complete:true,detail_cursor:"legacy-1"}]
  assert.equal(internalTrace("bot_request"),true)
  assert.equal(visibleTrace(trace),false)
  const closedHTML=render(Trace,{summaries,details:{"legacy-1":trace},inline:false,
    onDetail:()=>assert.fail("internal trace requested a detail"),
    onPreview:()=>assert.fail("internal trace requested a preview"),w:words("zh-Hant")})
  assert.equal(closedHTML,"")
  const liveHTML=render(Trace,{summaries,details:{"legacy-1":trace},inline:true,expanded:true,
    onDetail:()=>assert.fail("internal trace requested a detail"),w:words("zh-Hant")})
  assert.doesNotMatch(liveHTML,/Older peer reply|查看處理過程/)
  const pagedHTML=render(Trace,{summaries:[],details:{},inline:false,incomplete:true,more:true,onMore:()=>{},
    onDetail:()=>assert.fail("empty paged trace requested a detail"),
    onPreview:()=>assert.fail("empty paged trace requested a preview"),w:words("zh-Hant")})
  assert.match(pagedHTML,/顯示較早步驟|載入更多|pa-trace-more-btn/)
  assert.doesNotMatch(pagedHTML,/查看處理過程/)
})
test("a Bots drop-down reads as one, with its value and a chevron, and no platform select",()=>{
  const html=render(PaSelect,{label:"Project",value:"",placeholder:"選擇 Project",options:[{value:"a",label:"clawdline"}],onChange:()=>{}})
  assert.match(html,/aria-haspopup="listbox"/);assert.match(html,/aria-expanded="false"/);assert.match(html,/pa-select-chevron/);assert.match(html,/選擇 Project/)
  assert.doesNotMatch(html,/<select/)
})
// A Bot's reply reads as Markdown; the person's own text stays exactly as typed,
// and markup a reply carries is escaped, never run.
test("a Bot reply renders Markdown while the person's message stays literal",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1}
  const message=(id,kind,text,seq)=>({id,kind,text,seq,fence,turn_id:"t",quote_message_id:"",at:"2026-11-14T00:00:00Z"})
  const items=[{id:"u",kind:"message",anchor_message_seq:1,observed_event_seq:1,message:message("u","user","**not bold**",1)},{id:"a",kind:"message",anchor_message_seq:2,observed_event_seq:1,message:message("a","assistant","**bold**\n\n- one\n- two\n\n<script>x()</script>",2)}]
  const html=render(ChatRows,{timeline:items,w:words("en"),language:"en",onQuote:()=>{}})
  assert.match(html,/<strong>bold<\/strong>/);assert.match(html,/<li>one<\/li>/)
  assert.match(html,/\*\*not bold\*\*/)
  assert.ok(!html.includes("<script>"),"a reply's markup was not escaped")
})
test("a message offers a closed action menu without inline Reply",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1}
  const messages=[{id:"u",kind:"user",text:"Hi",seq:1,fence,turn_id:"t",quote_message_id:"",at:"2026-11-14T00:00:00Z"}]
  const html=render(ChatRows,{timeline:timeline(messages),w:words("en"),language:"en",onQuote:()=>{}})
  assert.ok(!html.includes(">Reply<"),"a Reply button was shown on an untouched message")
  assert.match(html,/aria-haspopup="menu"/)
})
test("a Bot reply has one action menu without duplicate inline controls",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"x",generation:1}
  const messages=[{id:"a",kind:"assistant",text:"A long answer",seq:1,fence,turn_id:"t",quote_message_id:"",at:"2026-11-14T00:00:00Z"}]
  const html=render(ChatRows,{timeline:timeline(messages),w:words("en"),language:"en",onQuote:()=>{}})
  assert.equal((html.match(/aria-label="Message actions"/g)??[]).length,1)
  assert.match(html,/aria-haspopup="menu"/)
  assert.doesNotMatch(html,/>Reply<\/button>/,"Reply stays in the unopened menu")
})
test("the roster's first read draws nothing inside its first 150ms, not even the empty line",()=>{
  const w=words("en"),html=render(BotRoster,{items:[],machines:["one"],selected:null,query:"",onQuery:()=>{},machine:"",onMachine:()=>{},onSelect:()=>{},onClose:()=>{},w,language:"en",loading:true,errors:[],projectNames:new Map()})
  assert.doesNotMatch(html,/loading-skeleton|role="status"/);assert.ok(!html.includes(w.empty))
})
test("conversation placeholders say what is loading and show no readable message or control",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language),html=render(ChatSkeleton,{label:w.chatLoading})
    assert.ok(html.includes(w.chatLoading));assert.notEqual(w.chatLoading,w.loading)
    assert.match(html,/role="status"/);assert.match(html,/aria-hidden="true"/);assert.doesNotMatch(html,/<(button|input|textarea|a|p)\b/)
    assert.equal((html.match(/pa-skeleton-bubble/g)||[]).length,4);assert.equal((html.match(/pa-skeleton-mine/g)||[]).length,2)
  }
})
test("an opening document draws nothing inside its first 150ms",()=>{
  assert.equal(render(DocumentSkeleton,{label:"Opening",progress:0}),"")
})
test("an opening document shows a page of bars with only its status and cancel readable",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const waiting=render(DocumentSkeletonView,{label:w.openingOutput,progress:42,cancel:"Cancel",onCancel:()=>{}})
    assert.match(waiting,/role="status"/);assert.ok(waiting.includes(w.openingOutput));assert.match(waiting,/42%/)
    assert.match(waiting,/<div class="pa-document-sheet" aria-hidden="true">/);assert.match(waiting,/scaleX\(0\.42\)/)
    assert.equal((waiting.match(/<button\b/g)||[]).length,1)
    const pdf=render(DocumentSkeletonView,{label:w.openingPDF,progress:0})
    assert.doesNotMatch(pdf,/<button\b|%<\/span>/)
  }
})
test("memory offers Dreams only when the source keeps a dream history",()=>{
  const key={machine_id:"m",bot_id:"b"},project={machine_id:"m",project_id:"p"}
  const view=dreams=>({contract_version:"1",source_epoch:"e",view:{bot:{key,project,name:"Scout"},conversation_id:"c",layers:[],memory:{key,project,revision:1,forgotten_through:0,forgotten_count:0},...(dreams?{dreams}:{})}})
  for(const language of ["en","zh-Hant"]){
    const w=words(language),props={enabled:true,w,onSave:async()=>{},onForget:async()=>{},onRefresh:async()=>{},onClose:()=>{},readDetail:async()=>{throw new Error("unused")}}
    const tab=`>${w.memoryDreams}</button>`
    assert.ok(!render(MemoryPanel,{...props,value:view()}).includes(tab))
    assert.ok(render(MemoryPanel,{...props,value:view({runs:[]})}).includes(tab))
  }
})
test("a kept dream offers Undo once, and only where the source can undo",()=>{
  const key={machine_id:"m",bot_id:"b"},project={machine_id:"m",project_id:"p"}
  const runs=[{id:"r1",at:"2026-11-28T12:00:00Z",added:["Allergic to peanuts"],archived:[],notes:[]},{id:"r0",at:"2026-11-27T12:00:00Z",added:["Old"],archived:[],notes:[],undone:true}]
  const value={contract_version:"1",source_epoch:"e",view:{bot:{key,project,name:"Scout"},conversation_id:"c",layers:[],memory:{key,project,revision:1,forgotten_through:0,forgotten_count:0},dreams:{runs}}}
  for(const language of ["en","zh-Hant"]){
    const w=words(language),props={value,enabled:true,w,onSave:async()=>{},onForget:async()=>{},onRefresh:async()=>{},onClose:()=>{},readDetail:async()=>{throw new Error("unused")}}
    // The Dreams tab renders only once chosen; render the list directly.
    const {MemoryDreamsList}=compiled.exports
    const html=render(MemoryDreamsList,{history:value.view.dreams,w,onUndo:async()=>{}})
    assert.equal(html.split(`>${w.memoryDreamsUndo}</button>`).length-1,1)
    assert.ok(html.includes(w.memoryDreamsUndone))
    assert.ok(!render(MemoryDreamsList,{history:value.view.dreams,w}).includes(`>${w.memoryDreamsUndo}</button>`))
  }
})
test("memory opens with placeholders and a close button before its read answers",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language),html=render(MemoryPanel,{value:null,enabled:true,w,onSave:async()=>{},onForget:async()=>{},onRefresh:async()=>{},onClose:()=>{}})
    assert.ok(html.includes(w.memoryLoading));assert.ok(html.includes(`>${w.close}</button>`));assert.match(html,/aria-busy="true"/)
    assert.doesNotMatch(html,/<(textarea|input|fieldset)\b/);assert.ok(!html.includes(w.emptyMemory))
  }
})

test("the entry prioritizes live input over work without treating unread as activity",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal
  const {items}=await source.list({machine_id:source.machineID,cursor:"",query:"",page_size:100},signal)
  const idle={...items[0],unread_count:5,pending_permissions:0,status:"idle"}
  const running={...items[1],unread_count:0,pending_permissions:0,status:"working"}
  const waiting={...items[2],unread_count:0,pending_permissions:1,status:"needsInput"}
  assert.equal(assistantBadge([idle],[source]).mood,"idle")
  assert.equal(assistantBadge([idle,running],[source]).mood,"working")
  for(const rows of [[running,waiting],[waiting,running]])assert.equal(assistantBadge(rows,[source]).mood,"needsInput")
  for(const row of [{...waiting,bot:{...waiting.bot,hidden:true}},{...waiting,source:{...waiting.source,fresh:false}},{...waiting,source:{...waiting.source,state:"offline"}}]){
    assert.equal(assistantBadge([running,row],[source]).mood,"working")
  }
  assert.equal(assistantBadge([waiting],[]).mood,"idle")
  assert.equal(assistantBadge([waiting],[{...source,current:()=>false}]).mood,"idle")
  assert.equal(assistantBadge([idle],[{...source,current:()=>false}]).unread,5)
  assert.equal(assistantBadge([idle,running,waiting],[source]).unread,5)
})


test("the entry's mood follows what the roster shows for dispatched and background work",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal
  const {items}=await source.list({machine_id:source.machineID,cursor:"",query:"",page_size:100},signal)
  const quiet={...items[0],unread_count:0,pending_permissions:0,status:"idle",activity:""}
  const asking={...quiet,dispatched_work:{running:1,executing:1,needs_you:1,delivered:0}}
  assert.equal(assistantBadge([asking],[source]).mood,"needsInput")
  assert.equal(assistantBadge([asking],[source],false).mood,"idle")
  const helperAsks={...quiet,background_work:{working:0,waiting:0,needs_input:1}}
  assert.equal(assistantBadge([helperAsks],[source]).mood,"needsInput")
  // Waiting on dispatched work ranks after working and does not animate.
  const overseeing={...quiet,dispatched_work:{running:2,executing:2,needs_you:0,delivered:0}}
  assert.equal(assistantBadge([overseeing],[source]).mood,"idle")
})

test("the icon's number is what the list marks: one per waiting row plus unread",async()=>{
  const source=fixtureSource(),signal=new AbortController().signal
  const {items}=await source.list({machine_id:source.machineID,cursor:"",query:"",page_size:100},signal)
  // Three open questions on one Bot show one "!" in the list, not three.
  const rows=[{...items[0],unread_count:2,pending_permissions:3,status:"needsInput",activity:"Asks: Ship today?"},{...items[1],unread_count:1,pending_permissions:0,status:"idle"},{...items[2],unread_count:0,pending_permissions:0,status:"idle"}]
  const w=words("en"),now=Date.now()
  const marks=rows.map(item=>render(BotRow,{item,selected:false,onSelect:()=>{},w,language:"en",now,showDispatched:true})).reduce((sum,html)=>sum+(html.match(/class="pa-attention"/g)||[]).length+[...html.matchAll(/<span class="pa-unread">(\d+)<\/span>/g)].reduce((n,m)=>n+Number(m[1]),0),0)
  const badge=assistantBadge(rows,[source],true)
  assert.equal(marks,4)
  assert.equal(badge.unread+badge.pendingPermissions,marks)
  const html=render(BotOrb,{onOpen:()=>{},language:"en",...badge})
  assert.match(html,/class="pa-dock-badge"[^>]*>4</)
})

test("server controls never carry the displayed executable text or environment",()=>{
  const key={machine_id:"source",bot_id:"bot"},server={id:"known",name:"watch",command:"synthetic-command",folder:"/synthetic/project",attempt:"attempt-one",revision:4,fingerprint:"f".repeat(64),state:"running",environment:{SECRET:"must-not-cross"},pid:123}
  const request=compiled.exports.serverControlRequest(key,server,"human-key")
  assert.deepEqual(request,{key,id:"known",fingerprint:server.fingerprint,attempt:"attempt-one",revision:4,idempotency_key:"human-key"})
  assert.doesNotMatch(JSON.stringify(request),/synthetic-command|synthetic\/project|SECRET|must-not-cross|pid/)
})
test("uncertain or stopping servers cannot start while terminal rows can start or be removed",()=>{
  const actions=compiled.exports.serverActions
  for(const state of ["stopping","unrecognized"]){assert.deepEqual(actions({state}),[])}
  // A lost owner can only be removed, never restarted; the menu states the risk.
  assert.deepEqual(actions({state:"unknown"}),["remove"])
  assert.equal(compiled.exports.serverState({state:"unrecognized"},words("en")),"Status unconfirmed")
  assert.deepEqual(actions({state:"accepted"}),["stop"])
  assert.deepEqual(actions({state:"running"}),["restart","stop"])
  for(const state of ["stopped","failed"]){assert.deepEqual(actions({state}),["start","remove"])}
})
test("sources without server support render no empty details section",()=>{
  const html=render(compiled.exports.DevServers,{source:{canDevServers:()=>false},bot:{key:{machine_id:"source",bot_id:"bot"}},enabled:false,w:words("en")})
  assert.equal(html,"")
})

test("server addresses use source candidates and default to remote-safe selection",()=>{
  const server={state:"running",ports_known:true,ports:[{port:43123,bind:"0.0.0.0",local:"http://127.0.0.1:43123",remote:["http://192.0.2.23:43123","http://192.0.2.23:43123"]},{port:43124,bind:"::1",local:"http://[::1]:43124",remote:[]}]}
  assert.deepEqual(compiled.exports.serverAddresses(server),["http://192.0.2.23:43123"])
  assert.deepEqual(compiled.exports.serverAddresses(server,true),["http://127.0.0.1:43123","http://192.0.2.23:43123","http://[::1]:43124"])
  assert.equal(compiled.exports.serverPortSummary(server),":43123 +1")
  for(const changed of [{ports_known:false},{state:"stopped"},{state:"unknown"},{ports:null},{ports:[null,{},"malformed"]}]){
    assert.deepEqual(compiled.exports.serverAddresses({...server,...changed},true),[])
    assert.equal(compiled.exports.serverPortSummary({...server,...changed}),"")
  }
})
test("server candidates never become script, credentials, DNS or remote loopback targets",()=>{
  const candidates=["javascript:alert(1)","https://192.0.2.23:43123","http://user:synthetic-fixture-password@192.0.2.23:43123","http://supplied.invalid:43123","http://192.0.2.23:43123/path","http://192.0.2.23:43123?secret=synthetic","http://192.0.2.23:43123#fragment","http://192.0.2.23:43124","http://127.0.0.1:43123","http://127.23.4.5:43123","http://[::1]:43123","http://[::ffff:127.0.0.1]:43123","http://0.0.0.0:43123","http://[::]:43123","http://[fe80::123]:43123"]
  for(const candidate of candidates){
    const server={state:"running",ports_known:true,ports:[{port:43123,local:candidate,remote:[candidate]}]}
    assert.deepEqual(compiled.exports.serverAddresses(server),[],candidate)
  }
  const noGuess={state:"running",ports_known:true,ports:[],command:"visit http://192.0.2.23:43123",log:"http://192.0.2.23:43123"}
  assert.deepEqual(compiled.exports.serverAddresses(noGuess,true),[])
})
test("server rows keep one quiet primary action and show the known port summary",()=>{
  const server={name:"Preview",command:"synthetic",state:"running",ports_known:true,ports:[{port:43123,local:"http://127.0.0.1:43123",remote:[]}]}
  for(const language of ["en","zh-Hant"]){
    const w=words(language),props={server,w,active:true,addressesAvailable:true,disabled:false,canRead:()=>true,onLogs:()=>assert.fail("render read logs"),onControl:()=>assert.fail("render mutated")}
    const local=render(compiled.exports.ServerRow,{...props,localSource:true}),remote=render(compiled.exports.ServerRow,{...props,localSource:false})
    assert.ok(local.includes(`title="${w.serverOpen}"`));assert.ok(remote.includes(`title="${w.serverLogs}"`))
    for(const html of [local,remote]){assert.match(html,/:43123/);assert.equal((html.match(/<button/g)||[]).length,2);assert.doesNotMatch(html,/http:\/\//)}
  }
})

test("local transport alone does not authorize loopback on a LAN or Cloud browser",()=>{
  for(const origin of ["http://127.0.0.1:7727/","http://localhost:7727/","http://[::1]:7727/"]){
    assert.equal(compiled.exports.localServerSource({browserRemote:false},origin),true)
    for(const source of [{browserRemote:true},{}])assert.equal(compiled.exports.localServerSource(source,origin),false)
  }
  for(const origin of ["http://192.0.2.23:7727/","https://app.clawdline.com/","https://source.invalid/","file:///synthetic/index.html","malformed"]){
    assert.equal(compiled.exports.localServerSource({browserRemote:false},origin),false)
  }
})

test("clipboard refusals retain their category without exposing arbitrary messages",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language),format=compiled.exports.serverCopyFailure
    assert.equal(format(new DOMException("synthetic sensitive detail","NotAllowedError"),w),w.serverCopyFailed+" (NotAllowedError)")
    assert.equal(format(new DOMException("synthetic unavailable detail","NotSupportedError"),w),w.serverCopyFailed+" (NotSupportedError)")
    assert.equal(format({code:"clipboard_denied",message:"synthetic sensitive detail"},w),w.serverCopyFailed+" (clipboard_denied)")
    for(const error of [null,{message:"synthetic sensitive detail"},{name:"unexpected words with details"}])assert.equal(format(error,w),w.serverCopyFailed)
  }
})

test("the title counts running servers and prefers a confirmed port over a watch name",()=>{
  const watch={id:"watch",name:"Watch build",state:"running",ports_known:true,ports:[]}
  const port={id:"port",name:"Web",state:"running",ports_known:true,ports:[{port:43123},{port:43124}]}
  const later={...watch,id:"later",name:"Another build"}
  for(const language of ["en","zh-Hant"]){
    const w=words(language),state={rows:[watch,port,later],pending:false,fresh:true,inspect:false,error:""},title=compiled.exports.serverTitle
    assert.equal(title(state,w),":43123 +2")
    assert.equal(title({...state,rows:[watch]},w),"Watch build")
    assert.equal(title({...state,rows:[{...port,ports_known:false}]},w),"Web")
    assert.equal(title({...state,rows:[{state:"accepted"}]},w),w.serverStarting)
    assert.equal(title({...state,rows:[{state:"unknown"}]},w),w.serverUnknown)
    assert.equal(title({...state,rows:[{state:"future-active"}]},w),w.serverUnknown)
    assert.equal(title({...state,rows:[{state:"failed"},{state:"stopped"}]},w),w.serverFailed)
    assert.equal(title({...state,rows:[{state:"stopped"}]},w),"")
    for(const mask of [{fresh:false},{inspect:true},{error:"pa_offline"}])assert.equal(title({...state,...mask},w),"")
    assert.equal(title({...state,pending:true},w),":43123 +2","a pending read does not flicker a previously fresh title")
  }
})
test("context usage label is short and keeps the full meaning in its title",()=>{
  const usage={used_tokens:70618,window_tokens:1000000,live:true}
  const cases=[["en","CTX","Context usage","Last CTX","Context usage from the last turn"],["zh-Hant","CTX","上下文用量","上回 CTX","上回的上下文用量"]]
  for(const [language,live,liveTitle,last,lastTitle] of cases){
    const now=render(ContextUsage,{usage,w:words(language),language:"en"})
    assert.match(now,new RegExp(`title="${liveTitle}"`));assert.match(now,new RegExp(`<span>${live}</span>`))
    assert.match(now,/>70\.6K \/ 1M</);assert.match(now,/role="meter"/);assert.match(now,/aria-valuenow="929382"/)
    const earlier=render(ContextUsage,{usage:{...usage,live:false},w:words(language),language:"en"})
    assert.match(earlier,new RegExp(`title="${lastTitle}"`));assert.match(earlier,new RegExp(`<span>${last}</span>`))
  }
})

test("a retry that the daemon answers with execution_effect_unknown shows this attempt's failure, time and next step",async()=>{
  const at=new Date(2026,10,23,15,21).getTime()
  const outcome=await retryOnce(async()=>{throw {contract_version:"project-assistants.v1",error:{code:"execution_effect_unknown",field:"",retry_after_seconds:0}}},()=>null,()=>at)
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const before=render(UnsentActions,{retrying:false,accepted:false,restore:false,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language})
    const after=render(UnsentActions,{retrying:false,accepted:false,failure:outcome.kind==="failed"?outcome.failure:undefined,restore:outcome.kind==="failed"&&outcome.editable,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language})
    assert.notEqual(after,before,"the row after a failed retry must differ from the row before it")
    assert.match(after,/15:21/)
    assert.match(after,language==="en"?/Retry failed/:/重試失敗/)
    assert.match(after,language==="en"?/try again/i:/再試/)
    assert.match(after,/role="alert"/)
    assert.match(after,new RegExp(w.retryUnsentSend),"the message can be retried again")
  }
})

test("a restart admission refusal explains that the Bot did not queue the message and offers no retry",async()=>{
  for(const [code,language] of [["pa_outcome_unknown","en"],["pa_stale_version","zh-Hant"]]){
    const w=words(language)
    const refusal={contract_version:"project-assistants.v1",error:{code,field:"inspect_interrupted_turn",retry_after_seconds:0}}
    const outcome=await retryOnce(async()=>{throw refusal},()=>null)
    assert.equal(outcome.kind,"failed")
    assert.equal(outcome.editable,false)
    const html=render(UnsentActions,{accepted:false,failure:outcome.failure,canRetry:true,onRetry(){},w,language})
    assert.match(html,new RegExp(w.sendInterrupted))
    assert.doesNotMatch(html,new RegExp(">"+w.retryUnsentSend+"<"),"retrying cannot pass a turn that still needs review")
    assert.doesNotMatch(html,new RegExp(w.retryReasonUnknown))
  }
})

test("a retry in flight shows a disabled sending button in place of the retry button",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const html=render(UnsentActions,{retrying:true,accepted:false,restore:false,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language})
    assert.match(html,/<button[^>]*disabled=""[^>]*aria-busy="true"[^>]*>/)
    assert.doesNotMatch(html,new RegExp(">"+w.retryUnsentSend+"<"))
  }
})

test("each kind of retry failure points to a different next step",async()=>{
  const w=words("en"),step=async(code,field="")=>{
    const outcome=await retryOnce(async()=>{throw {contract_version:"project-assistants.v1",error:{code,field,retry_after_seconds:0}}},()=>null,()=>0)
    return render(UnsentActions,{retrying:false,accepted:false,failure:outcome.failure,restore:outcome.editable,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language:"en"})
  }
  const unknown=await step("execution_effect_unknown"),offline=await step("pa_offline"),disabled=await step("pa_disabled")
  const cleanup=await step("pa_capacity_full","owned_cleanup"),full=await step("pa_capacity_full","active_bots")
  assert.notEqual(unknown,offline);assert.notEqual(offline,disabled);assert.notEqual(unknown,disabled)
  assert.match(disabled,/settings/i)
  assert.match(offline,new RegExp(w.retryReasonUnreachable))
  assert.match(offline,new RegExp(w.retryNextLater))
  assert.match(cleanup,new RegExp(w.retryReasonCleanupPending))
  assert.doesNotMatch(cleanup,new RegExp(w.retryReasonUnreachable))
  assert.match(full,new RegExp(w.retryReasonCapacityFull))
  assert.doesNotMatch(full,new RegExp(w.retryReasonUnreachable))
})

// Calls a component inside a real render so its hooks run, and keeps the element
// tree it returned; a test can then press a button by calling its onClick.
const renderTree=(component,props)=>{let tree=null;renderToStaticMarkup(React.createElement(function Probe(){tree=component(props);return tree}));return tree}
const findButton=(node,text)=>{
  if(node==null||typeof node!=="object")return null
  if(Array.isArray(node)){for(const child of node){const hit=findButton(child,text);if(hit)return hit}return null}
  const children=node.props?.children
  if(node.type==="button"&&[children].flat().includes(text))return node
  return findButton(children,text)
}
test("an unsent message can always be cleared: deleted when the source certainly has none, removed from this device when it may have arrived",()=>{
  const row=extra=>({intent:{command:{idempotency_key:"k"}},receipt:null,...extra})
  assert.equal(unsentDiscardKind(row({needsEdit:true}),{accepted:false,transporting:false}),"delete")
  assert.equal(unsentDiscardKind(row({}),{accepted:false,transporting:false}),"remove")
  assert.equal(unsentDiscardKind(row({receipt:{state:"unknown"}}),{accepted:false,transporting:false}),"remove")
  assert.equal(unsentDiscardKind(row({}),{accepted:true,transporting:false}),"hide","a retained admission status can be dismissed")
  assert.equal(unsentDiscardKind(row({needsEdit:true}),{accepted:false,transporting:true}),null,"nothing is removed while its request is open")
})
test("pressing Clear clears an unsent message at once, with no confirmation or explanation, whether or not it may have arrived",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language),base={retrying:false,accepted:false,restore:false,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language}
    assert.doesNotMatch(render(UnsentActions,base),new RegExp(">"+w.unsentClear+"<"),"nothing to clear without a discard")
    for(const discard of ["delete","remove"]){
      let cleared=0
      const props={...base,discard,onDiscard(){cleared++}}
      const html=render(UnsentActions,props)
      assert.match(html,new RegExp(">"+w.unsentClear+"<"),"the button is called Clear in every state")
      const clear=findButton(renderTree(UnsentActions,props),w.unsentClear)
      assert.ok(clear,"a Clear button")
      clear.props.onClick()
      assert.equal(cleared,1,discard+": one press clears the message")
      assert.doesNotMatch(html,/pa-unsent-confirm|may already have arrived|可能已經送達|Remove from this device|從這台裝置移除/,"no confirmation step or warning")
    }
    const failed=render(UnsentActions,{...base,discard:"remove",discardFailed:true,onDiscard(){}})
    assert.ok(failed.includes(w.unsentDiscardFailed.replaceAll("'","&#x27;")),"a clear this device cannot save keeps the row and says so")
  }
})
test("an unconfirmed message shows a small status icon instead of standing text, and the icon opens the explanation",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const html=render(UnsentActions,{retrying:false,accepted:false,restore:false,canRetry:true,disabled:false,onRetry(){},onRestore(){},discard:"remove",onDiscard(){},w,language})
    assert.doesNotMatch(html,new RegExp(">"+w.sendUnconfirmed+"<"),"no standing delivery text")
    const icon=/<button[^>]*class="pa-unsent-info"[^>]*>/.exec(html)?.[0]
    assert.ok(icon,"a status icon button")
    assert.match(icon,new RegExp('aria-label="'+w.sendUnconfirmed));assert.match(icon,/aria-expanded="false"/);assert.doesNotMatch(icon,/ title=/)
    const note=render(UnsentStatusNote,{id:"n",w})
    assert.match(note,new RegExp(w.sendUnconfirmed));assert.match(note,new RegExp(w.unsentStatusNext))
    assert.match(render(UnsentActions,{retrying:false,accepted:true,restore:false,canRetry:true,disabled:false,onRetry(){},onRestore(){},w,language}),new RegExp(">"+w.sendAccepted+"<"),"an accepted send still says so")
  }
})

const refusal=(code,field="")=>({contract_version:"project-assistants.v1",error:{code,field,retry_after_seconds:0}})
test("a held send offers Retry only where pressing it again can succeed",async()=>{
  const w=words("en")
  const row=async error=>{
    const outcome=await retryOnce(async()=>{throw error},()=>null,()=>0)
    return render(UnsentActions,{accepted:false,failure:outcome.failure,canRetry:true,onRetry(){},discard:"remove",onDiscard(){},w,language:"en"})
  }
  for(const [error,retry] of [[refusal("pa_outcome_unknown"),true],[refusal("pa_offline"),true],[refusal("pa_stale_generation"),true],
    [refusal("pa_context_stale","quote_memory_revision"),false],[refusal("pa_context_stale","forgotten_quote"),false],[refusal("pa_context_stale","quote_provenance"),false],
    [refusal("pa_disabled"),false],[refusal("pa_invalid","text"),false],[refusal("pa_stale_version","inspect_interrupted_turn"),false]]){
    const html=await row(error)
    assert.equal(html.includes(">"+w.retryUnsentSend+"<"),retry,error.error.code+"/"+error.error.field)
    assert.match(html,new RegExp(">"+w.unsentClear+"<"),"Clear stays available")
  }
  for(const language of ["en","zh-Hant"]){
    const lw=words(language)
    const outcome=await retryOnce(async()=>{throw refusal("pa_context_stale","quote_memory_revision")},()=>null,()=>0)
    const html=render(UnsentActions,{accepted:false,failure:outcome.failure,restore:true,canRestore:true,canRetry:true,onRestore(){},onRetry(){},discard:"delete",onDiscard(){},w:lw,language})
    assert.ok(html.includes(lw.retryReasonQuoteUnavailable),`${language}: explains the quote is unavailable`)
    assert.ok(html.includes(lw.retryNextRemoveQuote),`${language}: tells the person to restore without the quote`)
    assert.ok(html.includes(">"+lw.restoreUnsentDraft+"<"),`${language}: offers Restore to composer`)
    assert.ok(!html.includes(">"+lw.retryUnsentSend+"<"),`${language}: does not offer hopeless Retry`)
  }
  // Restoring a held send after a stale-quote refusal drops the stale quote
  // both before and after a full page reload, while non-quote refusals keep it.
  {
    const disk=new Map(),storage={getItem:k=>disk.get(k)??null,setItem:(k,v)=>disk.set(k,v),removeItem:k=>disk.delete(k)}
    const key={machine_id:"m1",bot_id:"b1"},scope={key,project:{machine_id:"m1",project_id:"p1",canonical_id:"/repo",kind:"repository"},conversation_id:"conv-1",binding_id:"bind-1",generation:1}
    const draftKey=draftIdentity("acct",key)
    const makeHeld=(id)=>({intent:{command:{key,operation:"send",idempotency_key:id,content_hash:"h"},fence:scope,text:"draft body",quote_message_id:"old-quote"},receipt:null})
    const staleOutcome=await retryOnce(async()=>{throw refusal("pa_context_stale","quote_memory_revision")},()=>null,()=>0)
    const settledStale=settledRetry(makeHeld("k-stale"),staleOutcome)
    assert.equal(settledStale.needsEdit,true)
    assert.equal(settledStale.quoteStaleField,"quote_memory_revision")
    const otherOutcome=await retryOnce(async()=>{throw refusal("pa_invalid","text")},()=>null,()=>0)
    const settledOther=settledRetry(makeHeld("k-other"),otherOutcome)
    assert.equal(settledOther.quoteStaleField,undefined)

    const restoreCheck=(held,view)=>{
      let text="",quote="unchanged"
      const ctx={
        assetKey:id=>id,
        attachments:{composerState:{current:{quote:"",images:[],files:[]}},pausedAssets:{current:null},skipMissing:false,rememberFiles(){},setFileError(){},setFiles(){},setFilesLost(){},setImages(){},setRecovery(){},setRecoveryNotice(){}},
        attachmentsFor:()=>"a",changeText:v=>{text=v},draftKey,flush(){},pausedKey:"paused",recoveryKey:"rec",scope,scroll:{current:null},
        sendState:{get:()=>({busy:false,paused:false,pendingAttachments:{},recoveringID:""}),setPaused(){},setQuote:v=>{quote=v},setDraftDurable(){}},
        valid:()=>true,view,
      }
      restoreSendDraft(ctx,held)
      return {text,quote,storedQuote:view.quotes.get(draftKey)}
    }

    const liveView=createViewState(storage)
    assert.deepEqual(restoreCheck(settledStale,liveView),{text:"draft body",quote:"",storedQuote:undefined},"live restore drops stale quote")
    assert.deepEqual(restoreCheck(settledOther,liveView),{text:"draft body",quote:"old-quote",storedQuote:"old-quote"},"live restore keeps quote for non-quote refusal")

    // Simulate a full reload (fresh ViewState; in-memory sendFailure WeakMap has no entry for the decoded row).
    liveView.heldOutcomes.set(draftKey,settledStale)
    const reloadedView=createViewState(storage)
    const reloaded=reloadedView.heldOutcomes.get(draftKey)
    const persisted=persistedHeldFailure(reloaded)
    assert.equal(persisted?.code,"pa_context_stale")
    assert.equal(persisted?.field,"quote_memory_revision")
    const reloadedHTML=render(UnsentActions,{accepted:false,failure:persisted,restore:true,canRestore:true,canRetry:true,onRestore(){},onRetry(){},discard:"delete",onDiscard(){},w,language:"en"})
    assert.ok(reloadedHTML.includes(w.retryReasonQuoteUnavailable),"reloaded row still shows stale-quote reason")
    assert.ok(!reloadedHTML.includes(">"+w.retryUnsentSend+"<"),"reloaded row does not offer Retry")
    assert.deepEqual(restoreCheck(reloaded,reloadedView),{text:"draft body",quote:"",storedQuote:undefined},"reloaded restore still drops stale quote")
  }
  assert.equal(retryAllowed(undefined),true,"an unconfirmed row with no failed retry can be retried")
})

test("a question card's failure says what happened, and offers Try again only where it can work",()=>{
  const cases=[
    [refusal("pa_outcome_unknown","inspect_interrupted_turn"),"interrupted",false],
    [refusal("pa_capacity_full","decision_answer_bytes"),"tooLong",false],
    [refusal("pa_stale_version","decision_answered"),"answered",false],
    [refusal("pa_expired","decision_expired"),"expired",false],
    [refusal("pa_scope_denied","decision_withdrawn"),"withdrawn",false],
    [refusal("pa_invalid","mac_preflight"),"format",false],
    [notSent(refusal("pa_offline","relay")),"offline",true],
    [refusal("pa_offline","decision_offer"),"offline",true],
    [refusal("pa_outcome_unknown"),"check",true],
    [refusal("pa_stale_generation"),"changed",true],
    [refusal("pa_revoked","source"),"refused",false],
  ]
  for(const language of ["en","zh-Hant"]){
    const w=words(language),seen=new Set()
    for(const [error,kind,retry] of cases){
      const f=decisionFailure(error)
      assert.equal(f.kind,kind,error.error.code+"/"+error.error.field)
      assert.equal(f.retry,retry,kind)
      const text=decisionFailureText(f,w,kind==="check",3000)
      assert.ok(text&&!text.includes(w.decisionSendFailed),kind+" no longer says to check the connection")
      seen.add(text)
    }
    assert.equal(seen.size,cases.length-1,"every kind reads differently (offline appears twice)")
    assert.match(decisionFailureText(decisionFailure(refusal("pa_capacity_full","decision_answer_bytes")),w,false,600000),new RegExp("600000/"+DECISION_ANSWER_BYTES))
    assert.notEqual(decisionFailureText(decisionFailure(refusal("pa_outcome_unknown")),w,true),decisionFailureText(decisionFailure(refusal("pa_outcome_unknown")),w,false),"checking, then unconfirmed")
  }
})

const decisionOffer=()=>{
  const key={machine_id:"one",bot_id:"b"},fence={key,project:{machine_id:"one",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"c",binding_id:"",generation:0}
  const offer={id:"d1",native_request_id:"",turn_id:"t",fence,state:"pending",expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",kind:"decision",options:[{id:"reply-1",kind:"allow_once",label:"Ship it",allow:true,read_only:true}],decision:{question:"Ship?"}}
  const summary={id:"d1",turn_id:"t",fence,state:"pending",expires_at:offer.expires_at,detail_cursor:"c1",tool_kind:"decision",title:"Ship?"}
  return {offer,summary}
}
test("a long typed reply has no 2000-character cap on the card",()=>{
  const {offer,summary}=decisionOffer(),w=words("zh-Hant")
  const html=render(DecisionCard,{summary,offer,enabled:true,onAnswer:async()=>{},askerName:"Beacon",w})
  assert.doesNotMatch(html,/maxlength=/i,"the card counts bytes itself instead of a UTF-16 cap")
  assert.ok(DECISION_ANSWER_BYTES>3*700*3,"about 700 Chinese characters fit with room to spare")
})

test("only a write that left and may have taken effect is unknown",()=>{
  assert.equal(uncertainAfterSend(refusal("execution_effect_unknown")),true)
  assert.equal(uncertainAfterSend(new TypeError("network lost after write")),true,"no envelope after the request left")
  assert.equal(uncertainAfterSend(Object.assign(new Error("Aborted"),{name:"AbortError"})),true)
  assert.equal(uncertainAfterSend(refusal("pa_revoked")),true,"this client's own recheck after the answer came back")
  assert.equal(uncertainAfterSend(refusal("pa_revoked","source")),false,"the source refused it before doing anything")
  assert.equal(uncertainAfterSend(refusal("pa_stale_version","inspect_interrupted_turn")),false)
  assert.equal(uncertainAfterSend(notSent(Object.assign(new Error("Aborted"),{name:"AbortError"}))),false)
})

test("a Cloud write the machine refused at its door stays a typed, not-sent refusal",async()=>{
  const grant={accountKey:"account",readerID:"reader",machineID:"one",authorizationRevision:"g",apiLevel:60,paired:true,online:true,writable:true}
  const status={contract_version:"project-assistants.v1",sources:[{machine_id:"one",access:"interactive",state:"online",fresh:true,readable:true,writable:true,observed_at:"",capabilities:[],dev_servers_supported:true}]}
  const key={machine_id:"one",bot_id:"b"}
  const answer=async thrown=>{
    const source=new ProjectAssistantSourceClient(grant,async path=>{if(path.endsWith("/status"))return Response.json(status);throw thrown},()=>grant)
    await source.status(new AbortController().signal)
    try{await source.answer({command:{key,operation:"answer",idempotency_key:"k",content_hash:""},fence:decisionOffer().offer.fence,offer_id:"d1",turn_id:"t",option_id:"reply-1"},new AbortController().signal);return null}
    catch(e){return e}
  }
  const door=await answer(Object.assign(new Error("old route"),{code:"malformed_command",layer:"mac_preflight",status:400}))
  assert.equal(errorCode(door),"pa_invalid");assert.equal(door.error.field,"mac_preflight");assert.equal(provablyNotSent(door),true)
  const off=await answer(Object.assign(new Error("off"),{code:"cloud_commands_disabled",layer:"mac_preflight",status:403}))
  assert.equal(errorCode(off),"pa_read_only");assert.equal(provablyNotSent(off),true)
  const offline=await answer(Object.assign(new Error("offline"),{code:"machine_offline",layer:"relay"}))
  assert.equal(errorCode(offline),"pa_offline");assert.equal(provablyNotSent(offline),true)
  const lost=await answer(new TypeError("socket closed after write"))
  assert.equal(errorCode(lost),"pa_outcome_unknown");assert.equal(provablyNotSent(lost),false)
})

test("Send now disappears for an agent that cannot steer, without blocking the composer",()=>{
  assert.equal(steeringRefused(refusal("pa_unsupported","steering")),true)
  assert.equal(steeringRefused(refusal("pa_unsupported","send_now")),false)
  assert.equal(steeringRefused(refusal("pa_offline","steering")),false)
})

test("large phone photos are downscaled before they are sent, small pictures keep their bytes",()=>{
  const phone=pictureTarget(4032,3024,6_400_000,"image/jpeg")
  assert.deepEqual(phone,{width:2048,height:1536,type:"image/jpeg"})
  assert.deepEqual(pictureTarget(3024,4032,9_000_000,"image/heic"),{width:1536,height:2048,type:"image/jpeg"},"portrait keeps its long edge")
  assert.equal(pictureTarget(1200,900,300_000,"image/png"),null)
  assert.deepEqual(pictureTarget(1600,1200,4_000_000,"image/png"),{width:1600,height:1200,type:"image/jpeg"},"a heavy picture is re-encoded at its own size")
  assert.deepEqual(pictureTarget(3000,2000,900_000,"image/png"),{width:2048,height:1365,type:"image/png"},"a light screenshot stays PNG")
  assert.equal(pictureTarget(4000,3000,8_000_000,"image/gif"),null,"an animation keeps its frames")
})

test("thread surfaces show request titles separately from their senders", () => {
  const source = fixtureSource()
  const [self, sender] = source.bots
  const w = words("zh-Hant")
  const active = {
    id:"peer", title:"核對裝置顯示", sender_name:sender.name, state:"active",
    activity:"git status", worker:self.key, origin_message_id:"msg",
    started_at:"2026-11-12T06:20:00Z",
  }
  const waiting = {id:"own", title:"整理查核紀錄", state:"waiting", origin_message_id:"msg-2"}
  const done = {...active,id:"finished", title:"比較手機版面", state:"succeeded", ended_at:"2026-11-12T06:22:07Z"}
  const props = {tasks:[active,waiting,done],open:()=>{},slots:3,w}
  const live = render(BackgroundList,{...props,section:"live"})
  assert.match(live, /<strong>核對裝置顯示<\/strong><small>Code review 派來・正在執行指令<\/small>/)
  assert.match(live, /<strong>整理查核紀錄<\/strong><small>正在從聊天接手<\/small>/)
  assert.doesNotMatch(live, /<small[^>]*>Project<\/small>/)
  const recent = render(BackgroundList,{...props,section:"recent"})
  assert.match(recent, /<strong>比較手機版面<\/strong><small>Code review 派來・完成<\/small>/)
  assert.match(recent, /<time dateTime="PT127S">2:07<\/time><span aria-hidden="true">›<\/span>/i)
  const actions = {open:()=>{},stop:()=>{},stopping:"",outcomes:{},writable:true,w}
  assert.match(render(BackgroundCapsule,{...actions,tasks:[active],appearance:self.appearance}), /<strong class="pa-background-title">核對裝置顯示<\/strong>/)
  for(const task of [active,done]){
    const handoff=render(BackgroundHandoff,{...actions,task,sender,senderName:sender.name,self})
    assert.ok(handoff.includes(`<strong>${task.title}</strong>`))
  }
})

test("the composer keeps its attach button where attaching is refused",()=>{
  for(const language of ["en","zh-Hant"]){
    const w=words(language),base={text:"",onText(){},onSend(){},disabled:false,busy:false,onClearQuote(){},w}
    const waiting=render(Composer,{...base,attachRefusal:w.attachNeedsUpdate})
    assert.match(waiting,/class="pa-attach"[^>]*aria-disabled="true"/)
    assert.ok(waiting.includes(`aria-label="${w.attachFiles}"`))
    assert.doesNotMatch(waiting,/type="file"/)
    const ready=render(Composer,{...base,onAttach(){}})
    assert.match(ready,/type="file"/)
    assert.doesNotMatch(ready,/data-unavailable/)
    assert.doesNotMatch(render(Composer,base),/pa-attach/)
  }
})

test("the Bot tower renders an interactive error HUD button and Project icons on nameplates",async()=>{
  const s=fixtureSource(),page=await s.list({machine_id:s.bots[0].key.machine_id,query:"",cursor:"",page_size:100},new AbortController().signal)
  const items=page.items.slice(0,2).map((item,i)=>i===0?{...item,status:"error",activity:"Build failed"}:{...item,status:"working",activity:"Running tests"})
  const icon={accent:"#5ac8fa",cells:[["#5ac8fa","#e39567"],["#e39567","#5ac8fa"]]}
  const html=render(BotTower,{items,w:words("zh-Hant"),language:"zh-Hant",projectName:()=>"clawdline",projectIcon:()=>icon,onSelect:()=>{}})
  assert.match(html,/<button type="button" class="pa-hud-chip" data-tone="error" aria-expanded="false" aria-controls="pa-tower-errorlist">/)
  assert.match(html,/class="pa-tower-tip-project"><svg class="pa-project-mark"[^>]*>.*?<\/svg><span>clawdline<\/span><\/span>/)
})

test("the tower error panel lists failed Bots with their Project icon and navigation actions",async()=>{
  const s=fixtureSource(),page=await s.list({machine_id:s.bots[0].key.machine_id,query:"",cursor:"",page_size:100},new AbortController().signal)
  const items=[{...page.items[0],status:"error",activity:"Command failed"}]
  const w=words("zh-Hant"),bots=towerBots(items,Date.parse(items[0].activity_at)+60_000,w),errors=errorList(bots)
  const icon={accent:"#5ac8fa",cells:[["#5ac8fa","#e39567"],["#e39567","#5ac8fa"]]}
  const base={errors,shownBots:bots,floorOf:new Map([[JSON.stringify([items[0].bot.key.machine_id,items[0].bot.project.project_id]),1]]),floors:[{label:"4F"},{label:"3F"}],now:Date.parse(items[0].activity_at)+60_000,language:"zh-Hant",w,projectName:()=>"clawdline",projectIcon:()=>icon,ago:()=>"1 分鐘前",onOpenChat:()=>{},onRide:()=>{},onShow:()=>{},onClose:()=>{}}
  const sameFloor=render(TowerErrorPanel,{...base,floor:1,building:false})
  assert.match(sameFloor,/id="pa-tower-errorlist"/)
  assert.match(sameFloor,/pa-project-mark/)
  assert.match(sameFloor,new RegExp(w.failed))
  assert.match(sameFloor,new RegExp(w.towerOpenChat))
  assert.match(sameFloor,new RegExp(w.towerHelpersShow))
  const otherFloor=render(TowerErrorPanel,{...base,floor:0,building:true})
  assert.match(otherFloor,/3F · clawdline/)
  assert.match(otherFloor,new RegExp(w.towerRide))
})

test("TurnInterruption shows provider failure_detail and offers New session on refusal or unknown turns",()=>{
  const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"/repo",kind:"repository"},conversation_id:"c",binding_id:"bind",generation:1}
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const refusal=render(TurnInterruption,{
      turn:{id:"t1",fence,message_id:"m1",state:"failed",failure_code:"pa_unsupported",failure_field:"prompt_refusal",failure_detail:"API Error: safeguards flagged this message",started_at:"2026-12-22T06:00:00Z"},
      agent:"claude",w,onNewSession:()=>{},
    })
    assert.match(refusal,new RegExp(w.failRefusal.replaceAll("'","&#x27;")))
    assert.match(refusal,/API Error: safeguards flagged this message/)
    assert.match(refusal,new RegExp(`>${w.compactNewSession}<`))

    const paused=render(RestartControls,{
      w,queuedCount:1,queuePaused:true,showResume:false,canResume:false,onResume:async()=>"unavailable",onNewSession:()=>{},
    })
    assert.ok(paused.includes(w.queuePausedUnknown.replace("{count}","1")))
    assert.match(paused,new RegExp(`>${w.compactNewSession}<`))

    const noUsage=render(ContextMenu,{w,compactBlock:null,compacting:false,onCompact:()=>{},onNewSession:()=>{}})
    assert.doesNotMatch(noUsage,/pa-context-button/,"no stale context button when usage is absent")
    assert.match(noUsage,new RegExp(`class="pa-new-session-button"[^>]*>${w.compactNewSession}<`))
    assert.equal(render(ContextMenu,{w,compactBlock:null,compacting:false,onCompact:()=>{}}),"")
  }
})

test("shared and attached HTML files decode for sandboxed report viewing within the 5 MiB UTF-8 bound",async()=>{
  const key={machine_id:"m",bot_id:"b"}
  const fence={key,project:{machine_id:"m",project_id:"p",canonical_id:"/repo",kind:"repository"},conversation_id:"c",binding_id:"bind",generation:1}
  const sha256=async(bytes)=>{
    const digest=await crypto.subtle.digest("SHA-256",bytes)
    return Array.from(new Uint8Array(digest),n=>n.toString(16).padStart(2,"0")).join("")
  }
  const runCase=async(kind,name,bytes,maxBytes=MAX_HTML_PREVIEW_BYTES)=>{
    const hash=await sha256(bytes)
    const output={id:"out-"+name,name,bytes:bytes.byteLength,sha256:hash,artifact_id:""}
    const file={id:crypto.randomUUID(),name,bytes:bytes.byteLength,sha256:hash}
    const message={id:"msg-"+name,seq:1,at:"2027-01-02T00:00:00Z",fence,role:"assistant",text:"",...(kind==="output"?{output}:{files:[file]})}
    let artifactViewCalled=false
    const source={
      machineID:key.machine_id,current:()=>true,
      canArtifactView:()=>true,
      async artifactView(){artifactViewCalled=true;throw new Error("non-artifact HTML must not call artifactView")},
      canRenameArtifact:()=>true,
      async renameArtifact(){throw new Error("non-artifact HTML must not rename")},
      async output(r){return{contract_version:"project-assistants.v1",key,conversation_id:"c",message_id:message.id,offset:r.offset,output,data:Buffer.from(bytes.subarray(r.offset,r.offset+384*1024)).toString("base64"),source:{machine_id:key.machine_id,state:"online",access:"interactive",readable:true,writable:true,fresh:true,observed_at:"",capabilities:[]}}},
      async input(r){return{contract_version:"project-assistants.v1",key,conversation_id:"c",message_id:message.id,offset:r.offset,file,data:Buffer.from(bytes.subarray(r.offset,r.offset+384*1024)).toString("base64"),source:{machine_id:key.machine_id,state:"online",access:"interactive",readable:true,writable:true,fresh:true,observed_at:"",capabilities:[]}}},
    }
    let received=null
    await loadViewerContent({
      source,kind,message,file:kind==="input"?file:null,attachment:null,name,
      artifact:false,pdf:false,markdownFile:false,markdownMaxBytes:2*1024*1024,
      htmlFile:true,htmlMaxBytes:maxBytes,attempt:0,
      signal:new AbortController().signal,hydrated:new Map(),hydrator:null,
      onProgress:()=>{},onValue:v=>{received=v},onPreviewURL:()=>{},onStaleVersion:()=>{},
    })
    assert.equal(artifactViewCalled,false,"non-artifact HTML must never call artifactView")
    return {received,message,output,file,source}
  }

  const reportBytes=new TextEncoder().encode("<!doctype html><h1>Quarterly Report</h1><p>Ready</p>")
  const shared=await runCase("output","report.html",reportBytes)
  assert.equal(shared.received.html,"<!doctype html><h1>Quarterly Report</h1><p>Ready</p>")
  assert.equal(shared.received.blob.size,reportBytes.byteLength)

  const attached=await runCase("input","summary.htm",reportBytes)
  assert.equal(attached.received.html,"<!doctype html><h1>Quarterly Report</h1><p>Ready</p>")

  const tooBig=await runCase("output","huge.html",reportBytes,16)
  assert.equal(tooBig.received.html,"")
  assert.equal(tooBig.received.blob.size,reportBytes.byteLength)

  const invalidUTF8=await runCase("output","broken.html",new Uint8Array([0xff,0xfe,0x3c,0x68,0x31,0x3e]))
  assert.equal(invalidUTF8.received.html,"")

  const pngDisguisedAsHTML=await runCase("output","disguised.html",new Uint8Array([0x89,0x50,0x4e,0x47,0x0d,0x0a,0x1a,0x0a]))
  assert.equal(pngDisguisedAsHTML.received.html,"")
  assert.equal(pngDisguisedAsHTML.received.pictureURL,"","disguised raster image named .html must not emit both image and preview-unavailable")

  const withNul=await runCase("output","nul.html",new Uint8Array([0x3c,0x70,0x3e,0x00,0x3c,0x2f,0x70,0x3e]))
  assert.equal(withNul.received.html,"")

  const empty=await runCase("output","empty.html",new Uint8Array())
  assert.equal(empty.received.html,"")

  const w=words("zh-Hant")
  const composer={blocked:false,read:()=>"",write:()=>{},send:async()=>({state:"refused"}),progress:()=>null}
  const sharedHTMLView=render(OutputViewer,{item:{kind:"output",key:shared.output.id,message:shared.message},source:shared.source,w,onClose:()=>{},artifactComposer:composer})
  assert.match(sharedHTMLView,/pa-artifact-bar/,"shared .html opens in the sandboxed report workspace")
  assert.doesNotMatch(sharedHTMLView,/pa-artifact-composer/,"non-artifact .html omits the artifact reply composer")
  assert.doesNotMatch(sharedHTMLView,/pa-artifact-rename/,"non-artifact .html omits artifact rename")

  const inputHTMLView=render(OutputViewer,{item:{kind:"input",key:attached.file.id,message:attached.message,file:attached.file},source:attached.source,w,onClose:()=>{}})
  assert.match(inputHTMLView,/pa-artifact-bar/,"attached .htm opens in the sandboxed report workspace without crashing when message.output is absent")

  const oversizedOutput={...shared.output,id:"oversized",name:"oversized.html",bytes:MAX_HTML_PREVIEW_BYTES+1}
  const oversizedView=render(OutputViewer,{item:{kind:"output",key:oversizedOutput.id,message:{...shared.message,output:oversizedOutput}},source:shared.source,w,onClose:()=>{}})
  assert.match(oversizedView,/pa-output-overlay/,"oversized .html falls back to the ordinary file overlay")
})
