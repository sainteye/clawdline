import {test} from "node:test"
import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"
import React from "react"
import {renderToStaticMarkup} from "react-dom/server"
import type * as W from "@clawdline/contract"

// A work review turn starts from a notice the work card absorbs. Its steps
// must follow that card rather than float below the live working row.
const project:W.ProjectAssistantProjectScope={machine_id:"machine",project_id:"project",canonical_id:"canonical",kind:"repository"}
const key={machine_id:"machine",bot_id:"xavia"},at="2026-12-05T02:00:00Z"
const fence:W.ProjectAssistantFence={key,project,conversation_id:"chat",binding_id:"",generation:0}
const work={id:"w-card",task_id:"task-a",turn_id:"dispatching-turn",state:"landed",title:"Install dev"} as W.ProjectAssistantWorkLink
const later:W.ProjectAssistantMessage={id:"later",seq:7,at,kind:"user",text:"next question",turn_id:"t2",quote_message_id:"",fence}

async function load() {
  globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}}),documentElement:{style:{},setAttribute(){},lang:"en"},body:{appendChild(){},classList:{add(){},remove(){},toggle(){},contains:()=>false}}} as never
  globalThis.location??=new URL("http://synthetic.invalid/") as never
  const {outputFiles}=await build({stdin:{contents:'export {ChatRows} from "./ChatRows";export {words} from "./words"',
    resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
  const compiled={exports:{} as {ChatRows:typeof import("./ChatRows").ChatRows;words:typeof import("./words").words}}
  new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
  return compiled.exports
}

test("a work review's steps are drawn right after its work card",async()=>{
  const {ChatRows,words}=await load()
  const timeline:W.ProjectAssistantReadViewItem[]=[
    {id:"w-card",kind:"work",work,anchor_message_seq:1,observed_event_seq:2},
    {id:later.id,kind:"message",message:later,anchor_message_seq:7,observed_event_seq:3},
  ]
  const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline,w:words("en"),language:"en",botKey:key,
    afterWork:(link:W.ProjectAssistantWorkLink)=>React.createElement("i",{"data-steps-for":link.task_id})}))
  const steps=html.indexOf('data-steps-for="task-a"'),next=html.indexOf('data-message-id="later"')
  assert.ok(steps>0,"the card offers its review steps")
  assert.ok(steps<next,"the steps sit with the card, before anything said after it")
})
