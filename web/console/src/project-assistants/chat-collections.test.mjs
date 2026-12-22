// The Bot chat's collection and detail readers and its permission answer,
// driven with a stand-in read engine: no React, no browser.
import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const {outputFiles}=await build({
  stdin:{contents:'export {readCollection,readDetail,resetCollections,applyPermissionEvent,refreshChatCollections} from "./chat-collections";export {answerPermission} from "./chat-permission-answer";export {preflightWrite} from "./chat-preflight"',
    resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},
  bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"},
})
const compiled={exports:{}}
new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
const {readCollection,readDetail,resetCollections,applyPermissionEvent,refreshChatCollections,answerPermission,preflightWrite}=compiled.exports

const key={machine_id:"m",bot_id:"b"},project={kind:"personal"}
const fence=(generation=1)=>({key,project,conversation_id:"c",binding_id:"x",generation})
const head=(generation=1,extra={})=>({current_fence:fence(generation),event_frontier:5,bot_version:1,pending_permission_count:1,conversation:{active_turn_id:"t"},...extra})
const summary=(id,extra={})=>({id,fence:fence(),turn_id:"t",state:"pending",expires_at:"0001-01-01T00:00:00Z",tool_kind:"bash",title:id,detail_cursor:"d-"+id,...extra})
const page=(items,extra={})=>({head:head(),items,has_more:false,next_cursor:"",source:{readable:true,access:"interactive",writable:true,state:"online",fresh:true},...extra})

function engine(answers) {
  const asked=[]
  const reader={
    headRef:{current:head()},epoch:{current:"e1"},lastSeq:{current:5},recovery:{current:false},
    reads:{current:new Set()},collectionBusy:{current:new Map()},
    valid:()=>true,
    request:(mode,cursor="",size=100)=>({mode,cursor,page_size:size}),
    read:async q=>{asked.push(q);const next=answers.shift();if(next instanceof Error)throw next;return typeof next==="function"?next(q,reader):next},
    adoptHead:()=>{},readFailed:error=>{reader.failed=error},
  }
  return {reader,asked}
}
function rows() {
  const held={
    permissionRows:{current:[]},pendingEventApprovalRows:{current:[]},traceRows:{current:[]},detailRows:{current:{}},
    collectionCursors:{current:{permissions:new Set(),traces:new Set()}},pendingCollections:{current:new Set()},
    requestedTraceReferences:{current:new Map()},observed:{},
  }
  Object.assign(held,{
    setPermissions:v=>{held.permissions=v},setPermissionMore:v=>{held.permissionMore=v},setPermissionsRead:v=>{held.permissionsRead=v},
    setPermissionsFrontier:v=>{held.permissionsFrontier=v},setPermissionsFailed:v=>{held.permissionsFailed=v},
    setPendingEventApprovals:v=>{held.pendingEventApprovals=v},
    setTraceSummaries:v=>{held.traces=v},setTraceMore:v=>{held.traceMore=v},setDetails:v=>{held.details=v},
    setObservedBrowserTraces:update=>{held.observed=update(held.observed)},
  })
  return held
}
const item=s=>({permission_summary:s,anchor_message_seq:3})

test("a first permissions page replaces the rows and a later page extends them", async () => {
  const {reader,asked}=engine([page([item(summary("p1"))],{has_more:true,next_cursor:"k2"}),page([item(summary("p2"))])])
  const held=rows()
  assert.equal(await readCollection(reader,held,"permissions",""),true)
  assert.deepEqual(held.permissions.map(row=>row.id),["p1"])
  assert.equal(held.permissions[0].anchor_message_seq,3)
  assert.equal(held.permissionMore,"k2")
  assert.equal(held.permissionsRead,true)
  await readCollection(reader,held,"permissions","k2")
  assert.deepEqual(held.permissions.map(row=>row.id),["p1","p2"])
  assert.deepEqual(asked.map(q=>q.cursor),["","k2"])
  assert.equal(reader.collectionBusy.current.size,0,"the single-flight entry is released")
})

test("a page chain that repeats a cursor, or repeats a row, is refused", async () => {
  const repeat=engine([page([item(summary("p1"))],{has_more:true,next_cursor:"k2"}),page([item(summary("p2"))],{has_more:true,next_cursor:"k3"}),
    page([item(summary("p3"))],{has_more:true,next_cursor:"k2"})])
  const held=rows()
  await readCollection(repeat.reader,held,"permissions","")
  await readCollection(repeat.reader,held,"permissions","k2")
  await assert.rejects(readCollection(repeat.reader,held,"permissions","k3"),error=>error?.error?.code==="pa_invalid")
  assert.deepEqual(held.permissions.map(row=>row.id),["p1","p2"],"a refused page adds nothing")
  const twice=engine([page([item(summary("p1"))],{has_more:true,next_cursor:"k2"}),page([item(summary("p1"))])])
  const other=rows()
  await readCollection(twice.reader,other,"permissions","")
  await assert.rejects(readCollection(twice.reader,other,"permissions","k2"),error=>error?.error?.code==="pa_invalid")
})

test("an answer from another generation is refused, and one that lands after an epoch change is dropped", async () => {
  const moved=engine([page([item(summary("p1"))],{head:head(2)})])
  await assert.rejects(readCollection(moved.reader,rows(),"permissions",""),error=>error?.error?.code==="pa_stale_generation")
  const late=engine([(_,reader)=>{reader.epoch.current="e2";return page([item(summary("p1"))])}])
  const held=rows()
  assert.equal(await readCollection(late.reader,held,"permissions",""),undefined)
  assert.equal(held.permissions,undefined,"nothing from the old epoch is shown")
})

test("nothing is read while a rebuild is required or the same collection is in flight", async () => {
  const {reader,asked}=engine([])
  reader.recovery.current=true
  assert.equal(await readCollection(reader,rows(),"traces",""),undefined)
  reader.recovery.current=false
  reader.collectionBusy.current.set("traces",new AbortController())
  assert.equal(await readCollection(reader,rows(),"traces",""),undefined)
  assert.equal(asked.length,0)
})

test("a trace detail is kept only for the trace row it was asked for", async () => {
  const trace={id:"r1",turn_id:"t",category:"tool",text:"ran"}
  const {reader}=engine([page([{kind:"trace",id:"r1",trace}]),page([{kind:"trace",id:"r1",trace}])])
  const held=rows()
  held.traceRows.current=[{id:"r1",turn_id:"t",category:"tool",detail_cursor:"c1"}]
  assert.equal(await readDetail(reader,held,"trace","r1","c1",true),true)
  assert.deepEqual(held.details,{r1:trace})
  assert.equal(held.requestedTraceReferences.current.get("r1"),"c1")
  held.traceRows.current=[{id:"r1",turn_id:"t",category:"tool",detail_cursor:"c2"}]
  held.details=undefined
  assert.equal(await readDetail(reader,held,"trace","r1","c1",true),undefined,"a superseded reference is not shown")
  assert.equal(held.details,undefined)
})

test("expired trace detail prunes only read_view_detail and lets source_epoch expiry trigger recovery", async () => {
  const errOf=(field)=>({contract_version:"project-assistants.v1",error:{code:"pa_cursor_expired",field,retry_after_seconds:0}})
  const {reader:detailReader}=engine([()=>{throw errOf("read_view_detail")}])
  const held=rows()
  held.traceRows.current=[{id:"r1",turn_id:"t",category:"tool",detail_cursor:"c1"},{id:"r2",turn_id:"t",category:"tool",detail_cursor:"c2"}]
  assert.equal(await readDetail(detailReader,held,"trace","r1","c1",true),undefined)
  assert.deepEqual(held.traces.map(row=>row.id),["r2"],"only the missing row is pruned")
  assert.equal(detailReader.failed,undefined,"missing finished trace does not trigger full chat recovery")

  const {reader:epochReader}=engine([()=>{throw errOf("source_epoch")}])
  const heldEpoch=rows()
  heldEpoch.traceRows.current=[{id:"r1",turn_id:"t",category:"tool",detail_cursor:"c1"}]
  assert.equal(await readDetail(epochReader,heldEpoch,"trace","r1","c1",true),undefined)
  assert.deepEqual(heldEpoch.traceRows.current.map(row=>row.id),["r1"],"source_epoch expiry keeps rows for rebuild")
  assert.equal(epochReader.failed?.error?.field,"source_epoch","source_epoch expiry triggers readFailed recovery")
})

test("an answer is sent only for the card still shown, still pending, with an option it offered", async () => {
  const option={id:"allow",kind:"allow_once",label:"Allow"}
  const offer={...summary("p1"),options:[option],kind:"permission"}
  const sent=[]
  const context=(live)=>{
    const {reader}=engine([page([{kind:"permission",permission:live}])])
    const collections={detailRows:{current:{p1:offer}},permissionRows:{current:[summary("p1")]},setDetail:(id,value)=>{collections.detailRows.current[id]=value}}
    return {source:{answer:async(intent)=>{sent.push(intent);return {contract_version:"project-assistants.v1",receipt:{state:"accepted",resource_id:"t2",command:{key,operation:"answer",idempotency_key:intent.command.idempotency_key}}}}},
      botKey:key,reader,collections,teamCards:false,timelineRef:{current:[]},refresh:async()=>{},decided:()=>{},fence:()=>fence(),
      mutate:async run=>run({bot:{key},conversation:{id:"c"},source:{readable:true,access:"interactive",writable:true,state:"online",fresh:true}},new AbortController().signal,page([]))}
  }
  await answerPermission(context(offer),offer,option)
  assert.equal(sent.length,1)
  assert.equal(sent[0].option_id,"allow")
  assert.equal(sent[0].offer_id,"p1")

  await assert.rejects(answerPermission(context({...offer,state:"answered"}),offer,option),error=>error?.error?.code==="pa_stale_generation")
  await assert.rejects(answerPermission(context(offer),offer,{id:"never",kind:"reject_always",label:"Never"}),error=>error?.error?.code==="pa_scope_denied")
  const hidden=context(offer);hidden.collections.detailRows.current={}
  await assert.rejects(answerPermission(hidden,offer,option),error=>error?.error?.code==="pa_read_only")
  assert.equal(sent.length,1,"no refused answer reached the source")
})

test("a decision answer uses an independent lifetime signal and refreshes if recovery began mid-flight", async () => {
  const option={id:"reply-1",kind:"allow_once",label:"Ship it"}
  const decisionOffer={...summary("d1"),turn_id:"",options:[option],kind:"decision",decision:{question:"Ship?"}}
  const nativeOffer={...summary("p1"),options:[{id:"allow",kind:"allow_once",label:"Allow"}],kind:"permission"}
  const seenOptions=[],decided=[],refreshes=[]
  const makeContext=(offer,enterRecoveryDuringSend=false)=>{
    const {reader}=engine([page([{kind:"permission",permission:offer}])])
    const row={...summary(offer.id),turn_id:offer.turn_id,tool_kind:offer.kind==="decision"?"decision":"execute"}
    const collections={detailRows:{current:{[offer.id]:offer}},permissionRows:{current:[row]},setDetail:(id,value)=>{collections.detailRows.current[id]=value}}
    return {
      source:{answer:async(intent)=>{
        if(enterRecoveryDuringSend)reader.recovery.current=true
        return {contract_version:"project-assistants.v1",receipt:{state:"accepted",resource_id:"t9",command:{key,operation:"answer",idempotency_key:intent.command.idempotency_key}}}
      }},
      botKey:key,reader,collections,teamCards:false,timelineRef:{current:[]},
      refresh:async(manual=false)=>{refreshes.push(manual)},
      decided:(id,turnID)=>{decided.push([id,turnID])},
      fence:()=>fence(),
      mutate:async(run,options)=>{
        seenOptions.push(options)
        return run({bot:{key},conversation:{id:"c"},source:{readable:true,access:"interactive",writable:true,state:"online",fresh:true}},options?.lifetime??new AbortController().signal,page([]))
      },
    }
  }
  await answerPermission(makeContext(nativeOffer),nativeOffer,{id:"allow",kind:"allow_once",label:"Allow"})
  assert.equal(seenOptions[0]?.lifetime,undefined,"native permission answers stay bound to view mutations")
  await answerPermission(makeContext(decisionOffer,true),decisionOffer,option)
  assert.ok(seenOptions[1]?.lifetime instanceof AbortSignal,"decision answers pass an independent lifetime signal")
  assert.deepEqual(decided,[["d1","t9"]],"settled decision still records its turn when recovery began mid-flight")
  assert.deepEqual(refreshes,[false,true],"settled decision triggers a manual refresh if the view entered recovery mid-flight")
})

test("preflightWrite keeps an in-flight decision answer alive when activeMutations abort, while aborting native permissions", async () => {
  const f=fence()
  const sourceStatus={readable:true,access:"interactive",writable:true,state:"online",fresh:true}
  const makeSnapshotPage=()=>({
    contract_version:"project-assistants.v1",mode:"snapshot",source_epoch:"e1",source:sourceStatus,
    head:{current_fence:f,pending_permission_count:1,conversation:{id:"c",active_turn_id:"t"}},
    snapshot:{bot:{key,version:1},pending_turns:[],queued_messages:[]},items:[],has_more:false,next_cursor:"",next_seq:0,
  })
  const runCase=async(offer,option)=>{
    const activeMutations={current:new Set()}
    let releaseSend,sendStarted
    const sendReady=new Promise(r=>{sendStarted=r})
    const sendGate=new Promise(r=>{releaseSend=r})
    let abortedDuringSend=false
    const source={
      machineID:"m",authorizationRevision:"r1",
      answer:async(intent,signal)=>{
        sendStarted()
        signal.addEventListener("abort",()=>{abortedDuringSend=true},{once:true})
        await sendGate
        if(signal.aborted)throw new DOMException("Aborted","AbortError")
        return {contract_version:"project-assistants.v1",receipt:{state:"accepted",resource_id:"t-ans",command:{key,operation:"answer",idempotency_key:intent.command.idempotency_key}}}
      },
    }
    const {reader}=engine([makeSnapshotPage(),page([{kind:"permission",permission:offer}])])
    reader.adoptHead=()=>{}
    reader.readFailed=()=>{}
    const row={...summary(offer.id),turn_id:offer.turn_id,tool_kind:offer.kind==="decision"?"decision":"execute"}
    const collections={detailRows:{current:{[offer.id]:offer}},permissionRows:{current:[row]},setDetail:(id,value)=>{collections.detailRows.current[id]=value}}
    const currentData={current:{contract_version:"project-assistants.v1",bot:{key,version:1},conversation:{id:"c",active_turn_id:"t"},source:sourceStatus}}
    const mutate=(op,opts)=>preflightWrite({reader,currentData,activeMutations,source,current:()=>[source],fence:()=>f},op,opts)
    const pending=answerPermission({source,botKey:key,reader,collections,mutate,fence:()=>f,teamCards:false,timelineRef:{current:[]},refresh:async()=>{},decided:()=>{}},offer,option)
    await sendReady
    // Simulate a background snapshot refresh or chat switch aborting view mutations.
    activeMutations.current.forEach(control=>control.abort())
    releaseSend()
    return {pending,wasAborted:()=>abortedDuringSend}
  }

  const decisionOption={id:"reply-1",kind:"allow_once",label:"Ship it"}
  const decisionOffer={...summary("d1"),turn_id:"",options:[decisionOption],kind:"decision",decision:{question:"Ship?"}}
  const decisionRun=await runCase(decisionOffer,decisionOption)
  await decisionRun.pending
  assert.equal(decisionRun.wasAborted(),false,"in-flight decision answer must survive activeMutations abort")

  const nativeOption={id:"allow",kind:"allow_once",label:"Allow"}
  const nativeOffer={...summary("p1"),options:[nativeOption],kind:"permission"}
  const nativeRun=await runCase(nativeOffer,nativeOption)
  await assert.rejects(nativeRun.pending,error=>error?.error?.code==="pa_outcome_unknown")
  assert.equal(nativeRun.wasAborted(),true,"in-flight native permission answer still aborts with view mutations")
})

test("resetCollections clears permissions and marks them unread for the next snapshot rebuild", async () => {
  const {reader}=engine([page([item(summary("p1"))],{has_more:true,next_cursor:"k2"})])
  const held=rows()
  const background=new Map([["t1","ref1"]])
  held.requestedTraceReferences.current.set("t1","ref1")
  held.observed={t1:{turn_id:"t1"}}
  assert.equal(await readCollection(reader,held,"permissions",""),true)
  assert.equal(held.permissionsRead,true)
  assert.equal(held.permissionsFrontier,5)
  assert.equal(held.permissionsFailed,false)
  assert.equal(held.permissions.length,1)
  resetCollections(held,{current:background})
  assert.deepEqual(held.permissions,[])
  assert.deepEqual(held.permissionRows.current,[])
  assert.deepEqual(held.pendingEventApprovalRows.current,[])
  assert.equal(held.permissionsRead,false)
  assert.equal(held.permissionsFrontier,null)
  assert.equal(held.permissionsFailed,false)
  assert.equal(held.permissionMore,"")
  assert.equal(held.requestedTraceReferences.current.size,0)
  assert.equal(background.size,0)
  assert.deepEqual(held.observed,{})
})

test("applyPermissionEvent tracks non-memory offers, ignores memory offers, and settles loaded summaries", async () => {
  const held=rows()
  const existing={...summary("d1",{turn_id:""}),anchor_message_seq:1}
  held.permissionRows.current=[existing];held.permissions=[existing]
  const memOffer={id:"m1",fence:fence(),turn_id:"",state:"pending",kind:"decision",decision:{question:"Save?",memory:"fact"}}
  const questionOffer={id:"d2",fence:fence(),turn_id:"",state:"pending",kind:"decision",decision:{question:"Proceed?"}}

  applyPermissionEvent(held,memOffer)
  assert.deepEqual(held.pendingEventApprovalRows.current,[])

  applyPermissionEvent(held,questionOffer)
  assert.deepEqual(held.pendingEventApprovalRows.current.map(o=>o.id),["d2"])

  applyPermissionEvent(held,{...questionOffer,state:"answered"})
  assert.deepEqual(held.pendingEventApprovalRows.current,[])

  applyPermissionEvent(held,{id:"d1",fence:fence(),turn_id:"",state:"answered",selected_option_id:"yes"})
  assert.equal(held.permissionRows.current[0].state,"answered")
  assert.equal(held.permissionRows.current[0].selected_option_id,"yes")
})

test("refreshChatCollections reports failed permissions reads and retries on the next refresh", async () => {
  const pending=new Set(),busy=new Map(),errors=[]
  let attempts=0
  const run=async()=>{attempts++;if(attempts===1)throw new Error("boom")}
  refreshChatCollections(["permissions"],pending,busy,run,()=>true,mode=>errors.push(mode))
  await new Promise(r=>setTimeout(r,10))
  assert.deepEqual(errors,["permissions"])
  assert.equal(pending.has("permissions"),true)
  refreshChatCollections([],pending,busy,run,()=>true,mode=>errors.push(mode))
  await new Promise(r=>setTimeout(r,10))
  assert.equal(attempts,2)
  assert.equal(pending.has("permissions"),false)
})
