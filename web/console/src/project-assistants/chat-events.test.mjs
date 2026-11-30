// What a page of Bot chat events changes beside the timeline: no React, no browser.
import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const {outputFiles}=await build({
  stdin:{contents:'export {applyActivity,eventPageEffects} from "./chat-events"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},
  bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"},
})
// The trace module's chain reads a few page globals when it loads.
globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}})}
const compiled={exports:{}}
new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
const {applyActivity,eventPageEffects}=compiled.exports

const key={machine_id:"m",bot_id:"b"},project={kind:"personal"}
const fence=(generation=1)=>({key,project,conversation_id:"c",binding_id:"x",generation})
const head=(extra={})=>({current_fence:fence(),event_frontier:9,pending_permission_count:0,trace_category_count:0,conversation:{active_turn_id:"t1"},...extra})
const turn=(id,state,generation=1)=>({id,fence:fence(generation),message_id:"m-"+id,state,started_at:""})
const page=(events,extra={})=>({head:head(extra),items:events.map((event,i)=>({id:"e"+i,kind:"event",event:{fence:fence(),...event}})),has_more:false,next_seq:9})

test("a queued turn is placed from any fence; other turns and facts count only for the current fence", () => {
  const effects=eventPageEffects(page([
    {kind:"turn",turn:turn("t1","running")},
    {kind:"turn",fence:fence(0),turn:turn("q","queued",0)},
    {kind:"turn",fence:fence(0),turn:turn("old","running",0)},
    {kind:"message",fence:fence(0),message:{kind:"assistant",turn_id:"old"}},
  ]),head(),false)
  assert.deepEqual(effects.turns.map(t=>t.id),["t1","q"])
  assert.deepEqual(effects.activity,[],"an earlier fence's reply does not touch the activity line")
})

test("a reply clears its turn's activity line and a visible trace sets it, in event order", () => {
  const effects=eventPageEffects(page([
    {kind:"trace",trace:{id:"r1",turn_id:"t1",category:"tool_call",text:"Bash ls"}},
    {kind:"message",message:{kind:"assistant",turn_id:"t1"}},
  ]),head(),true)
  assert.equal(effects.activity.length,2)
  assert.equal(effects.activity[0].turn,"t1")
  assert.equal(effects.activity[0].text,"Bash ls","the tool call sets the line")
  assert.equal(effects.activity[1].text,"","the reply comes last and clears")
  assert.deepEqual(effects.collections,["traces"],"a trace event rereads the trace summaries")
})

test("a permission event or a changed pending count rereads permissions; a changed trace count only when counts are not deferred", () => {
  assert.deepEqual(eventPageEffects(page([],{pending_permission_count:1}),head(),false).collections,["permissions"])
  assert.deepEqual(eventPageEffects(page([],{trace_category_count:2}),head(),false).collections,["traces"])
  assert.deepEqual(eventPageEffects(page([],{trace_category_count:2}),head(),true).collections,[])
  const permission={id:"p1",state:"answered"}
  const effects=eventPageEffects(page([{kind:"permission",permission}]),head(),false)
  assert.deepEqual(effects.permissions,[permission])
  assert.deepEqual(effects.collections,["permissions"])
})

test("a disabled feature or a source that stopped being writable stops writes in flight", () => {
  assert.equal(eventPageEffects(page([{kind:"feature_disabled"}]),head(),false).abortWrites,true)
  assert.equal(eventPageEffects(page([{kind:"source",source:{readable:true,access:"read",state:"online",fresh:true}}]),head(),false).abortWrites,true)
  assert.equal(eventPageEffects(page([{kind:"turn",turn:turn("t1","running")}]),head(),false).abortWrites,false)
})

test("activity changes apply in order and clearing an absent line keeps the same object", () => {
  const old={t1:"reading"}
  assert.equal(applyActivity(old,[{turn:"t2",text:""}]),old)
  assert.deepEqual(applyActivity(old,[{turn:"t1",text:"writing"},{turn:"t1",text:""}]),{t1:""})
  assert.deepEqual(applyActivity({},[{turn:"t1",text:""},{turn:"t1",text:"ls"}]),{t1:"ls"})
})
