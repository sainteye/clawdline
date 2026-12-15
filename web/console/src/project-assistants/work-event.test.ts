import {test} from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import {hashParts, workCloseAttention, workEventOf, workLinkTone} from "./work-event.ts"
import {words} from "./words.ts"

const w=words("zh-Hant")
const fence={key:{machine_id:"m",bot_id:"b"},project:{machine_id:"m",project_id:"p",canonical_id:"c",kind:"repository"},conversation_id:"chat",binding_id:"",generation:0} as W.ProjectAssistantFence
const message=(id:string,text:string,work?:W.ProjectAssistantWorkEvent):W.ProjectAssistantMessage=>({id,seq:1,at:"2026-12-06T00:00:00Z",kind:"work",text,turn_id:"t",quote_message_id:"",fence,work})
const link=(over:Partial<W.ProjectAssistantWorkLink>={}):W.ProjectAssistantWorkLink=>({id:"task",fence,turn_id:"t",task_id:"task",board_item_id:"",state:"awaiting_dispatcher",result_message_id:"",landing_commit:"",auto_close:true,title:"唯讀查詢",...over})

test("a round report shows its own outcome, title and evidence, not the Bot-facing notes", ()=>{
  const view=workEventOf(message("work-result-task-report-2","Both fixes pass.\n\nClose decision: keep / 關閉決策：保留\nfixing",
    {task_id:"task",kind:"report",round:2,status:"failure",title:"唯讀查詢",summary:"Both fixes pass.",commit:"58c4da47ebce9cb2a2c47c3b26d70b6a0012d924",
      report_files:[{name:"findings.md",bytes:1,sha256:"x"}],close:{decision:"keep",reason:"等驗收"}}),new Map(),w)!
  assert.deepEqual([view.tone,view.label,view.title,view.summary,view.commit,view.files,view.keep],
    ["failed","第 2 輪 · 沒過","唯讀查詢","Both fixes pass.","58c4da47ebce9cb2a2c47c3b26d70b6a0012d924",["findings.md"],"等驗收"])
})

test("an older report without an event is recovered from its id, and only the latest round borrows the link's outcome", ()=>{
  const links=new Map([["task",link({report_round:3,report_status:"success"})]])
  const latest=workEventOf(message("work-result-task-report-3","Done.\n\nClose decision: ready / 關閉決策：可關閉"),links,w)!
  assert.deepEqual([latest.tone,latest.label,latest.summary,latest.title],["done","第 3 輪 · 交回","Done.","唯讀查詢"])
  const older=workEventOf(message("work-result-task-report-2","Earlier."),links,w)!
  assert.deepEqual([older.tone,older.label],["neutral","第 2 輪 · 回報"])
})

test("reminders and refused closes read as what happened, not as the Bot's instructions", ()=>{
  const reminder=workEventOf(message("work-child-reminder-task-r1-1","請先以 work_status 查看…",{task_id:"task",kind:"reminder",round:1,reminder:"stuck"}),new Map([["task",link()]]),w)!
  assert.deepEqual([reminder.tone,reminder.label,reminder.summary],["reminder","看起來卡住了","Clawdline 已提醒 Bot 去查看。"])
})

test("only current actionable close state appears on the task card", ()=>{
  const legacy=message("work-close-blocked-x","old blocker")
  const structured=message("work-close-blocked-z","old blocker",{task_id:"task",kind:"close_blocked",close_blocker:"work_report_execution_unknown"})
  assert.equal(workEventOf(legacy,new Map(),w),undefined)
  assert.equal(workEventOf(structured,new Map(),w),undefined)
  assert.equal(workCloseAttention("cloud_viewer_present",w),"")
  assert.equal(workCloseAttention("work_checkout_dirty",w),"請開啟 Session，提交或備份尚未提交的變更，再關閉。")
  assert.equal(workCloseAttention("work_acceptance_pending",w),"請完成看板驗收，Clawdline 會再嘗試關閉 Session。")
  assert.equal(workCloseAttention(undefined,w),"")
})

test("a result that never started names why", ()=>{
  const view=workEventOf(message("work-result-task","failed",{task_id:"task",kind:"result",state:"failed",failure_reason:"briefing_not_submitted",summary:"failed"}),new Map(),w)!
  assert.deepEqual([view.tone,view.label,view.summary],["failed","沒能開始","工作說明停在輸入框裡，沒有送出。"])
})

test("live tones follow the task state", ()=>{
  assert.deepEqual(["accepted","executing","waiting_for_person","awaiting_dispatcher","landed","failed","unknown"].map(state=>workLinkTone(link({state:state as W.ProjectAssistantWorkState}))),
    ["queued","running","you","review","done","failed","unknown"])
  assert.equal(workLinkTone(link({state:"executing",delivery_unknown:true})),"unknown")
})

test("long commit ids split out of a sentence, ordinary numbers and words stay", ()=>{
  assert.deepEqual(hashParts("提交 1d2fd09f8e20be215b9231628b7f7b938f015ce8。共 20260101 筆 deadbeefdeadbeef"),
    [{text:"提交 "},{hash:"1d2fd09f8e20be215b9231628b7f7b938f015ce8"},{text:"。共 20260101 筆 deadbeefdeadbeef"}])
})
