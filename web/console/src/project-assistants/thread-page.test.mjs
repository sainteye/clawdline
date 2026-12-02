import assert from "node:assert/strict"
import { test } from "node:test"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"

const {outputFiles}=await build({stdin:{contents:'export {ThreadBrief} from "./ThreadBrief";export {ChatJump,followsAfterResize,unseenCount} from "./ChatJump";export {BackgroundStop,BackgroundList,RecentBackgroundPage,backgroundActivityLabel,HeaderThreads,headerThreadsLabel} from "./BackgroundTasks";export {WorkingIndicator} from "./WorkingIndicator";export {words} from "./words";export {ThreadProgress} from "./ThreadProgress";export {plainStep,threadProgressBounds} from "./thread-progress"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
const compiled={exports:{}}
// The Markdown renderer's legacy imports look up page elements once at load.
globalThis.document??={getElementById:()=>null,querySelector:()=>null,addEventListener(){}}
new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
const {ThreadBrief,ChatJump,followsAfterResize,unseenCount,BackgroundStop,BackgroundList,RecentBackgroundPage,backgroundActivityLabel,HeaderThreads,headerThreadsLabel,WorkingIndicator,words,ThreadProgress,plainStep,threadProgressBounds}=compiled.exports
const zh=words("zh-Hant"),en=words("en"),render=(c,p)=>renderToStaticMarkup(React.createElement(c,p))
const ref=value=>({current:value})

test("a thread's brief is a small card with a plain preview that opens a dialog", () => {
  const html=render(ThreadBrief,{text:"**需求**\n\n- `message_work` 只能送給還在跑的任務",w:zh})
  assert.match(html,/交辦內容/)
  assert.match(html,/需求 message_work 只能送給還在跑的任務/)
  assert.match(html,/aria-haspopup="dialog"/)
  assert.doesNotMatch(html,/\*\*|`/,"the preview drops the Markdown marks")
  assert.doesNotMatch(html,/<details|<dialog/,"no in-place expansion and no dialog until asked")
  const long=render(ThreadBrief,{text:"字".repeat(5000),w:en})
  assert.ok(long.length<2000,"a long brief is not copied whole into the card")
  assert.match(long,/Read the full brief/)
  // The button is named by its label; the preview only describes it.
  const label=html.match(/aria-labelledby="([^"]+)"/)?.[1],preview=html.match(/aria-describedby="([^"]+)"/)?.[1]
  assert.match(html,new RegExp(`id="${label}"[^>]*>交辦內容<`))
  assert.match(html,new RegExp(`id="${preview}"[^>]*>需求`))
})

test("a timeline that no longer overflows counts as read to the newest end", () => {
  assert.equal(followsAfterResize(false,{scrollHeight:600,clientHeight:600}),true)
  assert.equal(followsAfterResize(false,{scrollHeight:601,clientHeight:600}),true)
  assert.equal(followsAfterResize(false,{scrollHeight:1400,clientHeight:600}),false)
  assert.equal(followsAfterResize(true,{scrollHeight:1400,clientHeight:600}),true)
})

test("only messages after the reader left the end are counted as new", () => {
  assert.equal(unseenCount([1,2,3],null),0)
  assert.equal(unseenCount([1,2,3],3),0)
  assert.equal(unseenCount([1,2,3,4,5],3),2)
  // Earlier pages loaded above the reader are older, not new.
  assert.equal(unseenCount([-2,-1,0,1,2,3,4],3),1)
})

test("the jump control names how many new messages wait below", () => {
  const props=unseen=>({shown:true,working:false,unseen,scroll:ref(null),followingRef:ref(false),setFollowing(){},w:zh})
  assert.match(render(ChatJump,props(0)),/跳到最新訊息/)
  assert.match(render(ChatJump,props(0)),/data-fresh="off"/)
  const fresh=render(ChatJump,props(2))
  assert.match(fresh,/2 則新訊息/)
  assert.match(fresh,/data-fresh="on"/)
  assert.match(render(ChatJump,{...props(3),w:en}),/3 new/)
})

test("the thread header's stop button says what it does", () => {
  const labeled=render(BackgroundStop,{action(){},labeled:true,w:zh})
  assert.match(labeled,/>停止<\/span>/)
  assert.match(labeled,/aria-label="停止背景任務"/)
  assert.doesNotMatch(render(BackgroundStop,{action(){},w:zh}),/>停止<\/span>/)
})

test("inside a thread the working line leaves the elapsed time to the header", () => {
  const turn={id:"t",state:"executing",started_at:new Date(Date.now()-26_000).toISOString()}
  const props={turn,activity:"mcp__clawdline__dispatch_work",w:zh,animated:false}
  assert.match(render(WorkingIndicator,props),/pa-working-time/)
  assert.doesNotMatch(render(WorkingIndicator,{...props,showTime:false}),/pa-working-time/)
})

test("recent background work shows one page and offers to load more", () => {
  const finished=count=>Array.from({length:count},(_,index)=>({id:`t${index}`,state:"succeeded",title:`Task ${index}`,worker:{machine_id:"m",bot_id:`w${index}`},started_at:"2026-11-30T00:00:00Z",ended_at:"2026-11-30T00:01:00Z"}))
  const props=(tasks,w)=>({tasks,workspace:"clawdline",open(){},section:"recent",slots:3,w})
  const long=render(BackgroundList,props(finished(12),zh))
  assert.equal(long.match(/class="pa-background-row"/g).length,RecentBackgroundPage)
  assert.match(long,/>Task 4</)
  assert.doesNotMatch(long,/>Task 5</)
  assert.match(long,/class="pa-background-more"[^>]*>載入更多</)
  assert.match(render(BackgroundList,props(finished(12),en)),/>Load more</)
  const short=render(BackgroundList,props(finished(RecentBackgroundPage),zh))
  assert.equal(short.match(/class="pa-background-row"/g).length,RecentBackgroundPage)
  assert.doesNotMatch(short,/pa-background-more/)
})

test("a background card names a raw shell command instead of echoing it", () => {
  for (const command of [
    'git merge --no-ff -q lens/thread-back-returns -m "Merg…',
    "npm test",
    "go test ./internal/config",
    "tools/check.sh --quick ./web",
    "./run.sh",
    "ls -la web",
  ]) assert.equal(backgroundActivityLabel(command,zh),"正在執行指令",command)
  // A sentence the agent wrote about its work is still shown as written.
  for (const sentence of ["檢查返回鈕", "Reviewing the voice panel", "Re-reading the brief"])
    assert.equal(backgroundActivityLabel(sentence,en),sentence)
})

test("the chat header counts the threads holding a slot and is silent without them", () => {
  const task=(id,state,worker=true)=>({id,title:id,state,worker:worker?{session_id:id}:undefined})
  const tasks=[task("a","active"),task("b","waiting_permission"),task("c","waiting"),task("d","succeeded"),task("e","active",false)]
  const html=render(HeaderThreads,{tasks,openInfo(){}})
  assert.match(html,/>2<\/span>/)
  assert.match(html,/data-working="true"/)
  assert.match(html,/data-asking="true"/)
  assert.match(html,/aria-hidden="true"/)
  assert.equal(headerThreadsLabel(tasks,zh)," · 2 個執行緒執行中")
  assert.equal(headerThreadsLabel(tasks,en)," · Background threads running: 2")
  assert.equal(render(HeaderThreads,{tasks:[task("c","waiting"),task("d","failed")],openInfo(){}}),"")
  assert.equal(headerThreadsLabel([],en),"")
})

const progressNow=Date.parse("2026-11-30T10:10:00Z")
const step=(id,category,complete,started,updated)=>({id,turn_id:"t1",category,complete,detail_cursor:id+"@1",started_at:started,updated_at:updated})
const trace=(id,category,text,complete)=>({id,turn_id:"t1",category,text,complete})
const progressSteps=[
  step("s4","tool_call",false,"2026-11-30T10:08:30Z","2026-11-30T10:09:50Z"),
  step("s3","tool_call",true,"2026-11-30T10:07:00Z","2026-11-30T10:07:40Z"),
  step("s2","tool_call",true,"2026-11-30T10:05:00Z","2026-11-30T10:05:02Z"),
  step("s1","plan",true,"2026-11-30T10:04:00Z","2026-11-30T10:04:00Z"),
  step("s0","agent_message_chunk",true,"2026-11-30T10:03:00Z","2026-11-30T10:03:00Z"),
]
const progressDetails={
  s4:trace("s4","tool_call","`go test ./internal/app/...`\nin_progress",false),
  s3:trace("s3","tool_call","Edit `internal/app/run.go`\ncompleted\n+ added line",true),
  s2:trace("s2","tool_call","Read /repo/internal/app/run.go\ncompleted",true),
  s1:trace("s1","plan",JSON.stringify([{content:"Read the code",status:"completed"},{content:"Fix the stop path",status:"in_progress"}]),true),
  s0:trace("s0","agent_message_chunk","先說打算怎麼做：先讀程式再修。",true),
}

test("a running thread's progress card says what it does now in plain words and lists the recent steps", () => {
  const html=render(ThreadProgress,{steps:progressSteps,details:progressDetails,onDetail:async()=>true,now:progressNow,w:zh})
  assert.match(html,/<details[^>]*class="pa-working-steps pa-flow-disclosure pa-thread-progress"/)
  assert.doesNotMatch(html.match(/<details[^>]*>/)[0],/\sopen/,"the card starts collapsed, like the Bot chat's working row")
  assert.match(html.match(/<summary[\s\S]*?<\/summary>/)[0],/正在跑檢查 go test/,"the collapsed row names the current step")
  assert.match(html,/計畫 1\/2 · Fix the stop path/)
  assert.match(html,/已完成 4 步/)
  assert.match(html,/這一步已 1 分 30 秒/)
  assert.match(html,/最後動態 10 秒前/)
  assert.match(html,/改了 run\.go/)
  assert.match(html,/讀了 run\.go/)
  assert.match(html,/看全部（5）/)
  assert.doesNotMatch(html,/可能卡住/)
  assert.doesNotMatch(html,/\.\/internal\/app\/\.\.\./,"the raw command stays out of the card")
  assert.equal((html.match(/pa-thread-progress-step"/g)??[]).length,threadProgressBounds.recentSteps)
})

test("a thread quiet for more than five minutes is marked possibly stuck with a message and a stop", () => {
  const quiet=progressNow+threadProgressBounds.stuckSeconds*1000+1000
  const html=render(ThreadProgress,{steps:progressSteps,details:progressDetails,onDetail:async()=>true,now:quiet,onAddMessage(){},
    stop:React.createElement(BackgroundStop,{labeled:true,action(){},w:zh}),w:zh})
  assert.match(html,/data-stuck="true"/)
  assert.match(html.match(/<summary[\s\S]*?<\/summary>/)[0],/可能卡住/,"the badge stays on the collapsed row")
  assert.match(html,/超過 5 分鐘沒有新動態/)
  assert.match(html,/補充訊息/)
  assert.match(html,/停止/)
  const enHtml=render(ThreadProgress,{steps:progressSteps,details:progressDetails,onDetail:async()=>true,now:quiet,onAddMessage(){},w:en})
  assert.match(enHtml,/May be stuck/)
  assert.match(enHtml,/Add a message/)
})

test("undated steps never claim a time or call a thread stuck", () => {
  const undated=progressSteps.map(({started_at,updated_at,...row})=>row)
  const html=render(ThreadProgress,{steps:undated,details:progressDetails,onDetail:async()=>true,now:progressNow+3_600_000,w:en})
  assert.match(html,/No step times recorded/)
  assert.doesNotMatch(html,/May be stuck/)
})

test("each tool step is named by what it did, not by the command it ran", () => {
  const say=(text,complete=true)=>plainStep(trace("x","tool_call",text,complete),en).text
  assert.equal(say("Read /a/b/c.ts\ncompleted"),"Read c.ts")
  assert.equal(say("Write `web/x.css`\ncompleted"),"Changed x.css")
  assert.equal(say("`tools/check.sh --quick ./internal/x`\ncompleted\nok"),"Check check.sh passed")
  assert.equal(say("`npm run check -- --x`\nfailed\nFAIL"),"Check npm run check failed")
  assert.equal(say("`git status --short`\ncompleted"),"Ran git")
  assert.equal(say("grep -rn foo\ncompleted"),"Searched the files")
})
