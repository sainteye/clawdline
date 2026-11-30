import assert from "node:assert/strict"
import { test } from "node:test"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React from "react"
import { renderToStaticMarkup } from "react-dom/server"

const {outputFiles}=await build({stdin:{contents:'export {ThreadBrief} from "./ThreadBrief";export {ChatJump,followsAfterResize,unseenCount} from "./ChatJump";export {BackgroundStop,BackgroundList,RecentBackgroundPage,backgroundActivityLabel,HeaderThreads,headerThreadsLabel} from "./BackgroundTasks";export {WorkingIndicator} from "./WorkingIndicator";export {words} from "./words"',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,platform:"node",format:"cjs",packages:"external",write:false,jsx:"automatic",loader:{".css":"empty"}})
const compiled={exports:{}}
// The Markdown renderer's legacy imports look up page elements once at load.
globalThis.document??={getElementById:()=>null,querySelector:()=>null,addEventListener(){}}
new Function("require","module","exports",outputFiles[0].text)(createRequire(import.meta.url),compiled,compiled.exports)
const {ThreadBrief,ChatJump,followsAfterResize,unseenCount,BackgroundStop,BackgroundList,RecentBackgroundPage,backgroundActivityLabel,HeaderThreads,headerThreadsLabel,WorkingIndicator,words}=compiled.exports
const zh=words("zh-Hant"),en=words("en"),render=(c,p)=>renderToStaticMarkup(React.createElement(c,p))
const ref=value=>({current:value})

test("a thread's brief renders its Markdown instead of showing the markup", () => {
  const html=render(ThreadBrief,{text:"**需求**\n\n- `message_work` 只能送給還在跑的任務",w:zh})
  assert.match(html,/交辦內容/)
  assert.match(html,/<strong>需求<\/strong>/)
  assert.match(html,/<li>/)
  assert.match(html,/<code>message_work<\/code>/)
  assert.doesNotMatch(html,/\*\*/)
  assert.doesNotMatch(html,/<details/)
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
