// The queued-message list while a message is being steered into the running
// reply: it says so and holds edit, Send now and remove until the agent answers.
import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"

const {outputFiles}=await build({
  stdin:{contents:'export {ChatQueue} from "./chat-queue";export {words} from "./words";export {queueWords} from "./queue-words"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},
  bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"},
})
const compiled={exports:{}}
new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
const {ChatQueue,words,queueWords}=compiled.exports

const fence={key:{machine_id:"m",bot_id:"b"},project:{kind:"personal"},conversation_id:"c",binding_id:"x",generation:1}
const message={id:"later",seq:2,kind:"user",turn_id:"queued",text:"one more thing",fence}
const queue={action:null,editor:null,input:{current:null},editBusy:false,setEditor:()=>{}}
const actions={editorOpen:false,editQueued:()=>assert.fail("render edited"),actOnQueued:()=>assert.fail("render acted")}
const source={canEditQueue:()=>true,editQueue:()=>{},canSendNow:()=>true,canUnqueue:()=>true,canReplyInput:()=>true}
const running={id:"running",message_id:"first",fence,state:"running",failure_code:"",started_at:"2026-11-30T00:00:00Z"}
const render=(steering,language)=>renderToStaticMarkup(React.createElement(ChatQueue,{
  queued:[message],turns:[running,{id:"queued",message_id:"later",fence,state:"queued",failure_code:"",started_at:"",...(steering?{steering:true}:{})}],
  queue,actions,thread:false,source,view:{},steeringScope:"s",enabled:true,busy:false,mentions:[],activeTurn:running,paused:false,language,w:words(language),
}))
const buttons=html=>[...html.matchAll(/<button[^>]*>/g)].map(m=>m[0])

test("a message being steered says so and holds its edit, Send now and remove", () => {
  for (const language of ["en", "zh-Hant"]) {
    const html=render(true,language)
    assert.match(html,new RegExp(queueWords(language).steering))
    assert.match(html,/aria-busy="true"/)
    const all=buttons(html)
    assert.equal(all.length,3,html)
    for (const b of all) assert.match(b,/disabled=""/,b)
  }
})

test("a queued message that is not being steered keeps its actions", () => {
  const html=render(false,"en")
  assert.doesNotMatch(html,new RegExp(queueWords("en").steering))
  const all=buttons(html)
  assert.equal(all.length,3,html)
  for (const b of all) assert.doesNotMatch(b,/disabled=""/,b)
})
