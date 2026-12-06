import {test} from "node:test"
import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"
import React from "react"
import {renderToStaticMarkup} from "react-dom/server"
import type * as W from "@clawdline/contract"

// A Bot handling another Bot's request may tell its own person something with
// notify_person. The note's text is only the Bot's words; the chat names the
// requester from the exchange, in the reader's language, above the text.
const project:W.ProjectAssistantProjectScope={machine_id:"machine",project_id:"project",canonical_id:"canonical",kind:"repository"}
const requester={machine_id:"machine",bot_id:"requester"},helper={machine_id:"machine",bot_id:"helper"}
const at="2026-11-30T00:00:00Z"
const fence=(key:W.ProjectAssistantBotKey):W.ProjectAssistantFence=>({key,project,conversation_id:`${key.bot_id}-chat`,binding_id:"",generation:0})
const bot=(key:W.ProjectAssistantBotKey,name:string):W.ProjectAssistantBot=>({key,project,conversation_id:`${key.bot_id}-chat`,name,agent:"claude",
  appearance:{shape:"blob",color:"#e39567"},permission_policy:"ask",tools:[],instructions:{revision:1,text:"",role_snapshot_ref:""},created_at:at,updated_at:at,version:1})
const exchange:W.ProjectAssistantExchange={id:"x1",project,source:{key:requester,conversation_id:"requester-chat"},target:{key:helper,conversation_id:"helper-chat"},
  source_turn_id:"s",request_turn_id:"r",request:"Clean up the inbox.",outcome:"sent",revision:1,hops:1}
const notice:W.ProjectAssistantMessage={id:"x1-request",seq:1,at,kind:"notice",text:"Clean up the inbox.",turn_id:"",quote_message_id:"",fence:fence(helper),exchange}
const note=(peer?:string):W.ProjectAssistantMessage=>({id:"peer-note-x1-1",seq:2,at,kind:"assistant",text:"Please confirm moving 40 mails to the trash.",turn_id:"",quote_message_id:"",fence:fence(helper),...(peer?{peer_exchange_id:peer}:{})})
const timeline=(...messages:W.ProjectAssistantMessage[]):W.ProjectAssistantReadViewItem[]=>messages.map(message=>({id:message.id,kind:"message",message,anchor_message_seq:message.seq,observed_event_seq:1}))

async function load() {
  globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}}),documentElement:{style:{},setAttribute(){},lang:"en"},body:{appendChild(){},classList:{add(){},remove(){},toggle(){},contains:()=>false}}} as never
  globalThis.location??=new URL("http://synthetic.invalid/") as never
  const {outputFiles}=await build({stdin:{contents:'export {ChatRows} from "./ChatRows";export {words} from "./words"',
    resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
  const compiled={exports:{} as {ChatRows:typeof import("./ChatRows").ChatRows;words:typeof import("./words").words}}
  new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
  return compiled.exports
}
const source={machineID:"machine",authorizationRevision:"grant",current:()=>true} as never
const roster=[bot(requester,"Clawdline"),bot(helper,"Helper")]

test("a note written while handling a request names the requester in the reader's language, outside the text",async()=>{
  const {ChatRows,words}=await load()
  for(const [language,label] of [["en","While handling Clawdline&#x27;s request"],["zh-TW","處理 Clawdline 的請求時"]] as const){
    const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(notice,note("x1")),w:words(language),language,source,botKey:helper,roster}))
    const at=html.indexOf('<button type="button" class="pa-peer-note-source'),body=html.indexOf("Please confirm moving 40 mails")
    assert.ok(at>=0&&body>at,`${language}: the source label opens the request and precedes the note's text`)
    assert.ok(html.slice(at,body).includes(label),`${language}: the label reads ${label}`)
    assert.doesNotMatch(html,language==="en"?/處理/:/While handling/,`${language}: only the reader's language is shown`)
  }
})

test("a note whose request is not in view still says it came from another Bot's request",async()=>{
  const {ChatRows,words}=await load()
  const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(note("x-missing")),w:words("en"),language:"en",source,botKey:helper,roster}))
  assert.match(html,/<small class="pa-peer-note-source[^"]*">(?:<[^>]+>)*While handling another Bot&#x27;s request(?:<\/[^>]+>)*<\/small>/)
})

test("an ordinary Bot message carries no source label",async()=>{
  const {ChatRows,words}=await load()
  const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(notice,note()),w:words("en"),language:"en",source,botKey:helper,roster}))
  assert.doesNotMatch(html,/pa-peer-note-source/)
})
