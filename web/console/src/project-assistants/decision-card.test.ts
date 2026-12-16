import {test} from "node:test"
import assert from "node:assert/strict"
import {createRequire} from "node:module"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"
import React from "react"
import {renderToStaticMarkup} from "react-dom/server"
import type * as W from "@clawdline/contract"
import {answeredMemoryRows,memoryCardsInSection} from "./chat-items.ts"

// A Bot asked by another Bot to get the person's decision: the asked Bot (Beacon)
// shows the question under the exchange's capsule, and the asking Bot (Atlas)
// points at Beacon until the person answers. Click behaviour runs in a real
// browser in tools/project-assistants-decision-card.e2e.mjs.
const project:W.ProjectAssistantProjectScope={machine_id:"machine",project_id:"project",canonical_id:"canonical",kind:"repository"}
const atlas={machine_id:"machine",bot_id:"atlas"},beacon={machine_id:"machine",bot_id:"beacon"}
const at="2026-11-23T00:00:00Z"
const fence=(key:W.ProjectAssistantBotKey):W.ProjectAssistantFence=>({key,project,conversation_id:`${key.bot_id}-chat`,binding_id:"",generation:0})
const bot=(key:W.ProjectAssistantBotKey,name:string):W.ProjectAssistantBot=>({key,project,conversation_id:`${key.bot_id}-chat`,name,agent:"claude",
  appearance:{shape:"blob",color:"#e39567"},permission_policy:"ask",tools:[],instructions:{revision:1,text:"",role_snapshot_ref:""},created_at:at,updated_at:at,version:1})
const exchange=(outcome:W.ProjectAssistantExchange["outcome"]):W.ProjectAssistantExchange=>({id:"x1",project,
  source:{key:atlas,conversation_id:"atlas-chat"},target:{key:beacon,conversation_id:"beacon-chat"},
  source_turn_id:"s",request_turn_id:"r",request:"Ship the release?",outcome,revision:1,hops:1})
const notice=(owner:W.ProjectAssistantBotKey,x:W.ProjectAssistantExchange):W.ProjectAssistantMessage=>
  ({id:`notice-${owner.bot_id}`,seq:1,at,kind:"notice",text:"",turn_id:"t",quote_message_id:"",fence:fence(owner),exchange:x})
const timeline=(...messages:W.ProjectAssistantMessage[]):W.ProjectAssistantReadViewItem[]=>messages.map(message=>({id:message.id,kind:"message",message,anchor_message_seq:message.seq,observed_event_seq:1}))
const summary=(state:W.ProjectAssistantPermissionState="pending"):W.ProjectAssistantReadPermissionSummary=>
  ({id:"d1",turn_id:"t",fence:fence(beacon),state,expires_at:"2099-01-01T00:00:00Z",detail_cursor:"c1",tool_kind:"decision",title:"Ship the release?"})
const offer=(state:W.ProjectAssistantPermissionState="pending",answer=""):W.ProjectAssistantPermissionOffer=>({id:"d1",native_request_id:"",turn_id:"t",fence:fence(beacon),state,
  expires_at:"2099-01-01T00:00:00Z",selected_option_id:"",kind:"decision",
  options:[{id:"ship",kind:"allow_once",label:"Ship it today",allow:true,read_only:true},{id:"wait",kind:"reject_once",label:"Wait for QA",allow:false,read_only:true}],
  decision:{question:"Ship the release?",exchange_id:"x1",source_bot_id:"atlas",request:"Atlas asks whether to ship",...(answer?{answer_text:answer}:{})}} as W.ProjectAssistantPermissionOffer)

async function load() {
  globalThis.document??={getElementById:()=>null,querySelector:()=>null,querySelectorAll:()=>[],addEventListener:()=>{},createElement:()=>({style:{},setAttribute(){},appendChild(){},addEventListener(){}}),documentElement:{style:{},setAttribute(){},lang:"en"},body:{appendChild(){},classList:{add(){},remove(){},toggle(){},contains:()=>false}}} as never
  globalThis.location??=new URL("http://synthetic.invalid/") as never
  const {outputFiles}=await build({stdin:{contents:'export {ChatRows} from "./ChatRows";export {DecisionCard,DecisionPointer,decisionsUnderCapsules,isMemoryProposal,MemoryProposalReceipt,memorySuggestionInChat} from "./DecisionCard";export {SecretHandoffCard} from "./SecretHandoffCard";export {words} from "./words"',
    resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
  const compiled={exports:{} as {ChatRows:typeof import("./ChatRows").ChatRows;DecisionCard:typeof import("./DecisionCard").DecisionCard;
    SecretHandoffCard:typeof import("./SecretHandoffCard").SecretHandoffCard;
    isMemoryProposal:typeof import("./DecisionCard").isMemoryProposal;MemoryProposalReceipt:typeof import("./DecisionCard").MemoryProposalReceipt;
    memorySuggestionInChat:typeof import("./DecisionCard").memorySuggestionInChat;DecisionPointer:typeof import("./DecisionCard").DecisionPointer;decisionsUnderCapsules:typeof import("./DecisionCard").decisionsUnderCapsules;words:typeof import("./words").words}}
  new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
  return compiled.exports
}
const source={machineID:"machine",authorizationRevision:"grant",current:()=>true} as never

test("the asked Bot's chat shows the decision directly under the exchange capsule it came from",async()=>{
  const {ChatRows,DecisionCard,words}=await load(),w=words("en")
  const html=renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(notice(beacon,exchange("needs_person"))),w,language:"en",source,botKey:beacon,
    roster:[bot(atlas,"Atlas"),bot(beacon,"Beacon")],
    renderExchangeDecision:(id:string)=>id==="x1"?React.createElement(DecisionCard,{summary:summary(),offer:offer(),enabled:true,onAnswer:async()=>{},askerName:"Beacon",requesterName:"Atlas",w}):null}))
  const capsule=html.indexOf('class="pa-exchange-attribution"'),entry=html.indexOf("pa-exchange-entry"),card=html.indexOf("pa-decision")
  assert.ok(capsule>=0&&entry>capsule&&card>entry,"the card follows the capsule button")
  assert.ok(html.slice(capsule,card).includes("Atlas"),"the capsule names the asking Bot")
  assert.match(html,/Needs your decision/)
  assert.match(html,/Ship it today/);assert.match(html,/Wait for QA/);assert.match(html,/Reply yourself/)
  assert.doesNotMatch(html,/You replied/)
})

test("the asking Bot shows a waiting pointer, not a finished exchange, until the person decides",async()=>{
  const {ChatRows,words}=await load()
  for(const [language,waiting,go] of [["en","Beacon is waiting for your decision","Go to Beacon"],["zh-Hant","Beacon 在等你決定","前往 Beacon"]] as const){
    const render=(outcome:W.ProjectAssistantExchange["outcome"])=>renderToStaticMarkup(React.createElement(ChatRows,{timeline:timeline(notice(atlas,exchange(outcome))),
      w:words(language),language,source,botKey:atlas,roster:[bot(atlas,"Atlas"),bot(beacon,"Beacon")],onOpenBot:()=>{}}))
    const html=render("needs_person")
    assert.ok(html.includes(waiting),language);assert.ok(html.includes(go),language)
    assert.ok(html.indexOf("pa-decision-pointer")>html.indexOf("pa-exchange-entry"),"pointer under the capsule")
    const done=render("completed")
    assert.equal(done.includes(waiting),false,"a completed exchange no longer points at the person")
  }
})

test("the go-to shortcut opens the Bot the question is waiting in",async()=>{
  const {DecisionPointer,words}=await load()
  const opened:string[]=[]
  // DecisionPointer holds no state, so its element tree can be read directly and its button pressed.
  const tree=DecisionPointer({name:"Beacon",w:words("en"),onOpen:()=>opened.push("beacon")}) as React.ReactElement<{children:React.ReactNode}>
  const button=React.Children.toArray(tree.props.children).find((child):child is React.ReactElement<{onClick:()=>void}>=>React.isValidElement(child)&&child.type==="button")
  assert.ok(button);button.props.onClick()
  assert.deepEqual(opened,["beacon"])
  const none=DecisionPointer({name:"Beacon",w:words("en")}) as React.ReactElement<{children:React.ReactNode}>
  assert.equal(React.Children.toArray(none.props.children).some(child=>React.isValidElement(child)&&child.type==="button"),false,"no shortcut when the Bot cannot be opened")
})

const settled=(state:W.ProjectAssistantPermissionState,extra:Partial<W.ProjectAssistantPermissionOffer>={},answer="")=>({...offer(state,answer),...extra}) as W.ProjectAssistantPermissionOffer
const choiceOf=(html:string,label:string)=>html.match(new RegExp(`<button[^>]*data-choice="(chosen|other)"[^>]*>(?:(?!</button>).)*${label}`))?.[1]

test("an answered decision keeps its question and every option, and marks the one the person chose",async()=>{
  const {DecisionCard,words}=await load()
  const html=renderToStaticMarkup(React.createElement(DecisionCard,{summary:summary("answered"),offer:settled("answered",{selected_option_id:"wait",answered_at:"2026-12-16T09:30:00Z"},"Wait for QA"),
    enabled:true,onAnswer:async()=>assert.fail("rendering answered"),askerName:"Beacon",language:"en",w:words("en")}))
  assert.match(html,/Ship the release\?/)
  assert.match(html,/Atlas asks whether to ship/)
  assert.equal(choiceOf(html,"Wait for QA"),"chosen")
  assert.equal(choiceOf(html,"Ship it today"),"other")
  assert.doesNotMatch(html,/<button(?![^>]*disabled)[^>]*data-option-kind/,"an answered card cannot be pressed again")
  assert.doesNotMatch(html,/Reply yourself|No need/)
  assert.match(html,/<time[^>]*dateTime="2026-12-16T09:30:00Z"/)
  assert.match(html,/Answered/)
})

test("a typed answer is shown as the chosen reply while the suggestions stay visible",async()=>{
  const {DecisionCard,words}=await load(),w=words("zh-Hant")
  const html=renderToStaticMarkup(React.createElement(DecisionCard,{summary:summary("answered"),offer:settled("answered",{answered_at:"2026-12-16T09:30:00Z"},"Let us wait until Friday"),
    enabled:true,onAnswer:async()=>assert.fail("rendering answered"),askerName:"Beacon",language:"zh-Hant",w}))
  assert.equal(choiceOf(html,"Ship it today"),"other")
  assert.equal(choiceOf(html,"Wait for QA"),"other")
  assert.match(html,/data-choice="chosen"[^>]*>(?:(?!<\/div>).)*Let us wait until Friday/)
  assert.match(html,new RegExp(w.decisionYourReply))
})

test("a withdrawn or expired decision keeps its question and options and says why it closed",async()=>{
  const {DecisionCard,words}=await load(),w=words("en")
  for(const [state,extra,text] of [["cancelled",{decision:{...offer().decision!,withdrawn_reason:""}},w.decisionWithdrawn],["expired",{},w.decisionExpired]] as const){
    const html=renderToStaticMarkup(React.createElement(DecisionCard,{summary:summary(state),offer:settled(state,extra),enabled:true,onAnswer:async()=>assert.fail("rendering closed"),askerName:"Beacon",language:"en",w}))
    assert.match(html,/Ship the release\?/,state)
    assert.match(html,/Ship it today/,state);assert.match(html,/Wait for QA/,state)
    assert.doesNotMatch(html,/<button(?![^>]*disabled)[^>]*data-option-kind/,state)
    assert.ok(html.includes(text),state)
    assert.doesNotMatch(html,/data-choice="chosen"/,state)
  }
})

test("memory proposals use localized controls and show the confirmed detail while the summary catches up",async()=>{
  const {DecisionCard,isMemoryProposal,MemoryProposalReceipt,words}=await load()
  const fact="The maintenance window starts on Wednesday."
  const memorySummary={...summary(),title:"Save this to memory?",decision_kind:"memory_save"}
  assert.equal(isMemoryProposal(memorySummary),true)
  assert.equal(isMemoryProposal({...memorySummary,decision_kind:undefined}),true,"older sources")
  assert.equal(isMemoryProposal({...memorySummary,decision_kind:"question"}),false,"a question may use the same words")
  const memoryOffer={...offer(),decision:{question:memorySummary.title,memory:fact,source_bot_id:"atlas",request:"Use the usual template."},
    options:[{...offer().options[0],id:"reply-memory-save",label:"Save"},{...offer().options[1],id:"reply-memory-skip",label:"Don't save"}]}
  const saved={...memoryOffer,state:"answered" as const,selected_option_id:"reply-memory-save"}
  const skipped={...saved,selected_option_id:"reply-memory-skip"}
  for(const [language,title,save,skip,stored,declined] of [
    ["zh-Hant","記憶提案","存到 Beacon 的記憶","略過","已存到 Beacon 的記憶","已略過記憶提案"],
    ["en","Memory suggestion","Save to Beacon’s memory","Skip","Saved to Beacon’s memory","Memory suggestion skipped"],
  ]){
    const w=words(language)
    const render=(s:W.ProjectAssistantReadPermissionSummary,o?:W.ProjectAssistantPermissionOffer)=>
      renderToStaticMarkup(React.createElement(DecisionCard,{summary:s,offer:o,enabled:true,onAnswer:async()=>assert.fail("rendering only"),askerName:"Beacon",requesterName:"Atlas",w}))
    const loading=render(memorySummary)
    assert.ok(loading.includes(title),"the pending section names the suggestion while its detail loads")
    assert.ok(!loading.includes(memorySummary.title))
    assert.doesNotMatch(loading,/<button/)
    const pending=render(memorySummary,memoryOffer)
    for(const value of [title,fact,"Atlas","Use the usual template.",`<span>${save}</span>`,`<span>${skip}</span>`])assert.ok(pending.includes(value),value)
    assert.doesNotMatch(pending,/pa-decision-own|pa-decision-dismiss/)
    const answeredSummary={...memorySummary,state:"answered" as const}
    assert.ok(!render(answeredSummary,memoryOffer).includes(declined),"a stale detail does not imply a skip")
    const expiredSummary={...memorySummary,state:"expired" as const}
    for(const cardSummary of [memorySummary,answeredSummary,expiredSummary]){
      for(const [answer,label] of [[saved,stored],[skipped,declined]] as const){
        const answered=render(cardSummary,answer)
        assert.ok(answered.includes(label),`${label} with a ${cardSummary.state} summary`)
        assert.ok(answered.includes(fact))
        assert.doesNotMatch(answered,/<button|aria-busy|pa-decision-spinner/)
        const receipt=renderToStaticMarkup(React.createElement(MemoryProposalReceipt,{summary:cardSummary,offer:answer,name:"Beacon",w}))
        assert.equal(receipt,answer===saved?`<p class="pa-memory-proposal-receipt">${label}</p>`:"")
      }
    }
  }
})

test("skipped memory proposals disappear from the chat, including older sources",async()=>{
  const {MemoryProposalReceipt,words}=await load()
  const question="Save this to memory?"
  const message:W.ProjectAssistantMessage={id:"original",seq:1,at,kind:"user",text:"Original message",turn_id:"t",quote_message_id:"",fence:fence(beacon)}
  const skipped:W.ProjectAssistantPermissionOffer={...offer("answered"),selected_option_id:"reply-memory-skip",decision:{question,memory:"The meeting starts at nine."}}
  const legacy={...summary("answered"),title:question,anchor_message_seq:1}
  const current={...legacy,decision_kind:"memory_save" as const,selected_option_id:skipped.selected_option_id}
  const messages=timeline(message)
  assert.deepEqual(answeredMemoryRows([{summary:current,offer:undefined}],messages,false),[],"a freshly opened chat omits the skipped row")
  assert.deepEqual(answeredMemoryRows([{summary:{...legacy,state:"pending"},offer:skipped}],messages,false),[],"the row stays hidden while the summary catches up")
  const receipt=renderToStaticMarkup(React.createElement(MemoryProposalReceipt,{summary:legacy,offer:skipped,name:"Beacon",w:words("zh-Hant")}))
  assert.equal(receipt,"","an older source's answered detail produces no receipt")
})

test("a memory shortcut appears only next to the exchange in the person's current turn",async()=>{
  const {memorySuggestionInChat}=await load()
  const current=exchange("completed")
  const proposals=new Set([current.id])
  assert.equal(memorySuggestionInChat(current,"s",proposals),true)
  assert.equal(memorySuggestionInChat(current,"a newer user turn",proposals),false)
  assert.equal(memorySuggestionInChat(current,undefined,proposals),false)
  assert.equal(memorySuggestionInChat({...current,id:"unrelated"},"s",proposals),false)
})

test("answered memory cards leave the pending section while pending memory stays there",()=>{
  const card=(id:string,state:W.ProjectAssistantPermissionState,title:string,tool_kind="decision",decision_kind?:W.ProjectAssistantReadPermissionSummary["decision_kind"])=>
    ({summary:{...summary(state),id,title,tool_kind,decision_kind,turn_id:"",anchor_message_seq:1},identity:id,offer:undefined})
  const saved=card("saved","answered","Save this to memory?")
  const pending=card("pending","pending","A localized title","decision","memory_save")
  const approval=card("approval","pending","Approve a tool","execute")
  const ordinary=card("question","pending","Save this to memory?","decision","question")
  const cards=[saved,pending,approval,ordinary]
  assert.deepEqual(memoryCardsInSection(cards).map(card=>card.summary.id),[pending.summary.id])
})

test("memory replies render at their proposal anchor alongside newer messages",async()=>{
  const {ChatRows,MemoryProposalReceipt,words}=await load(),w=words("en")
  const question="Save this to memory?"
  const old:W.ProjectAssistantMessage={id:"old",seq:1,at,kind:"user",text:"Original message",turn_id:"t",quote_message_id:"",fence:fence(beacon)}
  const newer:W.ProjectAssistantMessage={...old,id:"new",seq:2,at:"2026-11-23T00:02:00Z",text:"Newer message"}
  const messages=timeline(old,newer)
  const memoryOffer={...offer("answered"),turn_id:"",selected_option_id:"reply-memory-save",decision:{question,memory:"The meeting starts at nine."}}
  const card={summary:{...summary(),turn_id:"",title:question,anchor_message_seq:1},offer:memoryOffer}
  const rendered=renderToStaticMarkup(React.createElement(ChatRows,{w,language:"en",timeline:[...messages,...answeredMemoryRows([card],messages,false)],
    renderMemoryCard:(id:string)=>id===card.summary.id?React.createElement(MemoryProposalReceipt,{summary:card.summary,offer:card.offer,name:"Beacon",w}):null}))
  const before=rendered.indexOf(old.text),memory=rendered.indexOf("Saved to Beacon’s memory"),after=rendered.indexOf(newer.text)
  assert.ok(before>=0&&before<memory&&memory<after,rendered)
  assert.doesNotMatch(rendered,/Reply yourself|Don't save/)
  assert.deepEqual(answeredMemoryRows([card],timeline(newer),true),[],"an older card waits for history")

  const legacy={summary:{...card.summary,state:"answered" as const,anchor_message_seq:0,expires_at:"2026-11-24T00:01:00Z"},offer:undefined}
  assert.equal(answeredMemoryRows([legacy],messages,false)[0]?.anchor_message_seq,old.seq,"older sources use the proposal time")
})

test("only a decision whose exchange capsule is loaded moves under it; others stay in the permission section",async()=>{
  const {decisionsUnderCapsules}=await load()
  const loaded={summary:summary(),offer:offer()},unread={summary:{...summary(),id:"d2"}},native={summary:{...summary(),id:"p1",tool_kind:"execute"},offer:{...offer(),id:"p1"}}
  const capsule=notice(beacon,exchange("needs_person"))
  assert.deepEqual([...decisionsUnderCapsules([loaded,unread,native],[capsule],new Set()).entries()].map(([id,card])=>[id,card.summary.id]),[["x1","d1"]])
  assert.equal(decisionsUnderCapsules([loaded],[],new Set()).size,0,"no capsule in the loaded page")
  assert.equal(decisionsUnderCapsules([loaded],[capsule],new Set(["d1"])).size,0,"an inline team card keeps its own place")
})

test("a pending question offers No need, which the person can press to close it",async()=>{
  const {DecisionCard,words}=await load()
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const html=renderToStaticMarkup(React.createElement(DecisionCard,{summary:summary(),offer:offer(),enabled:true,onAnswer:async()=>{},askerName:"Beacon",w}))
    assert.match(html,new RegExp(`<button type="button" class="pa-decision-own pa-decision-dismiss" title="${w.decisionDismissText}"><span>${w.decisionDismiss}</span></button>`))
    const answered=renderToStaticMarkup(React.createElement(DecisionCard,{summary:summary("answered"),offer:offer("answered",w.decisionDismissText),enabled:true,onAnswer:async()=>{},askerName:"Beacon",w}))
    assert.ok(!answered.includes("pa-decision-dismiss"),"an answered question has nothing to close")
  }
})

test("SecretHandoffCard renders dedicated input while pending and status text once resolved",async()=>{
  const {SecretHandoffCard,words}=await load()
  const baseSummary=(state:W.ProjectAssistantPermissionState="pending"):W.ProjectAssistantReadPermissionSummary=>({
    ...summary(state),id:"10000000-0000-5000-8000-000000000001",title:"Cloud token",tool_kind:"secret_handoff",decision_kind:undefined,
  })
  const baseOffer=(state:W.ProjectAssistantPermissionState="pending",status=""):W.ProjectAssistantPermissionOffer=>({
    ...offer(state),id:"10000000-0000-5000-8000-000000000001",kind:"secret_handoff",decision:undefined,options:[],
    secret_handoff:{title:"Cloud token",label:"Provider API Token",reason:"Required to create the VM.",status},
  })
  for(const language of ["en","zh-Hant"]){
    const w=words(language)
    const pendingHtml=renderToStaticMarkup(React.createElement(SecretHandoffCard,{
      summary:baseSummary("pending"),offer:baseOffer("pending"),enabled:true,supported:true,onSubmit:async()=>{},botName:"Beacon",w,
    }))
    assert.ok(pendingHtml.includes("Provider API Token"),"shows credential label")
    assert.ok(pendingHtml.includes(w.secretHandoffSubmit),"shows submit button")
    assert.ok(pendingHtml.includes(w.secretHandoffDecline),"shows decline button")
    assert.ok(pendingHtml.includes("<textarea"),"renders dedicated secret textarea")

    const receivedHtml=renderToStaticMarkup(React.createElement(SecretHandoffCard,{
      summary:baseSummary("answered"),offer:baseOffer("answered","received"),enabled:true,supported:true,onSubmit:async()=>{},botName:"Beacon",w,
    }))
    assert.ok(receivedHtml.includes(w.secretHandoffReceived.replace("{name}","Beacon")),"shows received state")
    assert.ok(!receivedHtml.includes("<textarea"),"hides textarea after submission")

    const usedHtml=renderToStaticMarkup(React.createElement(SecretHandoffCard,{
      summary:baseSummary("answered"),offer:baseOffer("answered","used"),enabled:true,supported:true,onSubmit:async()=>{},botName:"Beacon",w,
    }))
    assert.ok(usedHtml.includes(w.secretHandoffUsed),"shows used state")

    const unsupportedHtml=renderToStaticMarkup(React.createElement(SecretHandoffCard,{
      summary:baseSummary("pending"),offer:baseOffer("pending"),enabled:true,supported:false,onSubmit:async()=>{},botName:"Beacon",w,
    }))
    assert.ok(unsupportedHtml.includes(w.secretHandoffUnsupported),"explains upgrade requirement for older machines")
    assert.ok(!unsupportedHtml.includes("<textarea"),"disables form when source does not support secret handoff")
  }
})
