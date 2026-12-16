import {test} from "node:test"
import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"
import React from "react"
import {renderToStaticMarkup} from "react-dom/server"
import type * as W from "@clawdline/contract"

// A live Session can send a Bot a message. The chat draws it as a message to
// read: the sender above, the Session's own words as markdown, and a small
// mark that the text carries no new user authorization.
const project:W.ProjectAssistantProjectScope={machine_id:"machine",project_id:"project",canonical_id:"canonical",kind:"repository"}
const key={machine_id:"machine",bot_id:"helper"}
const at="2026-12-16T00:00:00Z"
const fence:W.ProjectAssistantFence={key,project,conversation_id:"helper-chat",binding_id:"",generation:0}
const body="Landed on main:\n\n- **Session cards** now render\n- `abc1234` fixes the header"
const relayed:W.ProjectAssistantMessage={id:"relay-1",seq:1,at,kind:"notice",text:body,turn_id:"t1",quote_message_id:"",fence,
  relay_sender:{label:"Synthetic review",assistant:"codex",conversation_id:"synthetic-conversation",terminal_id:"%8"}}
// Written before the sender was a record: the attribution starts the text.
const legacy:W.ProjectAssistantMessage={id:"relay-0",seq:2,at,kind:"notice",turn_id:"t0",quote_message_id:"",fence,
  text:'Message from Session "Synthetic \\"old\\" review" (antigravity) / 來自 Session "Synthetic \\"old\\" review" 的訊息\n\n'+
    "The following text is from that Session and carries no new user authorization. / 以下內容由該 Session 傳來，未附帶新的使用者授權。\n\n"+body}
const plainNotice:W.ProjectAssistantMessage={id:"n1",seq:3,at,kind:"notice",text:"Clawdline restarted the Agent.",turn_id:"t2",quote_message_id:"",fence}
const timeline=(...messages:W.ProjectAssistantMessage[]):W.ProjectAssistantReadViewItem[]=>messages.map(message=>({id:message.id,kind:"message",message,anchor_message_seq:message.seq,observed_event_seq:1}))

async function load() {
  globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}}),documentElement:{style:{},setAttribute(){},lang:"en"},body:{appendChild(){},classList:{add(){},remove(){},toggle(){},contains:()=>false}}} as never
  globalThis.location??=new URL("http://synthetic.invalid/") as never
  const {outputFiles}=await build({stdin:{contents:'export {ChatRows} from "./ChatRows";export {words} from "./words";export {sessionRelayOf,sessionRelayDestination} from "./session-relay"',
    resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
  const compiled={exports:{} as {ChatRows:typeof import("./ChatRows").ChatRows;words:typeof import("./words").words;
    sessionRelayOf:typeof import("./session-relay").sessionRelayOf;sessionRelayDestination:typeof import("./session-relay").sessionRelayDestination}}
  new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
  return compiled.exports
}
const source={machineID:"machine",authorizationRevision:"grant",current:()=>true} as never
const article=(html:string,id:string)=>html.match(new RegExp(`<article[^>]*data-message-id="${id}"[\\s\\S]*?</article>`))?.[0]??""

test("a Session's message is a card with its sender, markdown body and an authorization mark",async()=>{
  const {ChatRows,words}=await load()
  for(const [language,open,mark] of [["en","Open Session","No user authorization"],["zh-TW","開啟 Session","不含使用者授權"]] as const){
    const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(relayed,plainNotice),w:words(language),language,source,botKey:key,onOpenWork:()=>{}}))
    const card=article(html,"relay-1")
    assert.match(card,/class="pa-message +pa-session-relay /)
    assert.doesNotMatch(card,/pa-notice/)
    assert.match(card,/Synthetic review/)
    assert.match(card,/Codex/)
    assert.match(card,new RegExp(`<button[^>]*>[^<]*${open}`))
    assert.match(card,new RegExp(mark))
    assert.match(card,/<li><strong>Session cards<\/strong> now render<\/li>/)
    assert.match(card,/<code>abc1234<\/code>/)
    assert.doesNotMatch(card,/carries no new user authorization/)
    // An ordinary notice keeps its quiet style.
    assert.match(article(html,"n1"),/pa-notice/)
  }
})

test("a message written before the sender was a record still reads as a card",async()=>{
  const {ChatRows,words,sessionRelayOf}=await load()
  const parsed=sessionRelayOf(legacy)
  assert.deepEqual(parsed,{sender:{label:'Synthetic "old" review',assistant:"antigravity"},text:body})
  const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(legacy),w:words("en"),language:"en",source,botKey:key,onOpenWork:()=>{}}))
  const card=article(html,"relay-0")
  assert.match(card,/pa-session-relay/)
  assert.match(card,/Synthetic &quot;old&quot; review/)
  assert.match(card,/Gemini/)
  assert.match(card,/<li><strong>Session cards<\/strong> now render<\/li>/)
  assert.doesNotMatch(card,/The following text is from that Session/)
  // No Session to open: the old text never named one.
  assert.doesNotMatch(card,/Open Session/)
  assert.equal(sessionRelayOf(plainNotice),null)
  assert.equal(sessionRelayOf({...plainNotice,kind:"user",text:legacy.text}),null)
})

test("the sender link opens that Session on the Bot's machine",async()=>{
  const {sessionRelayDestination}=await load()
  assert.deepEqual(sessionRelayDestination(relayed.relay_sender!,key),{
    board_item_id:"",task_id:"",worker_terminal:"%8",worker_session:"synthetic-conversation",fence:{key,project:{machine_id:"machine",project_id:""}}})
  assert.equal(sessionRelayDestination({label:"x"},key),null)
})
