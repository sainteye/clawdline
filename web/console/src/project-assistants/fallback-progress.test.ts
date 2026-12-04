import {test} from "node:test"
import assert from "node:assert/strict"
import type * as W from "@clawdline/contract"
import {fallbackProgress} from "./fallback-progress.ts"
import {turnSummary,validateAttempts} from "./read-views.ts"

const fence:W.ProjectAssistantFence={key:{machine_id:"machine",bot_id:"bot"},project:{machine_id:"machine",project_id:"project",canonical_id:"canonical",kind:"repository"},conversation_id:"chat",binding_id:"binding",generation:1}
const fact:W.ProjectAssistantAttemptFact={ordinal:1,agent:"codex",fence,stage:"sent",send_started:true,effect:"unknown",cleanup_confirmed:false,opened:true,send_returned:true,carry_kind:"catch_up",carry_after_seq:12,resume_binding_id:"historical-binding"}
const turn:W.ProjectAssistantReadTurnSummary={id:"turn",fence,message_id:"input",state:"running",failure_code:"",started_at:"",attempts:[fact]}

test("a switch to another Agent is shown while it is still working",()=>{
  const view=fallbackProgress(turn,"claude")
  assert.equal(view.primary,"claude");assert.equal(view.effective,"codex")
  assert.equal(view.switched,true);assert.equal(view.notable,true)
  assert.equal(view.attempts[0].outcome,"working")
})

test("an ordinary answer from the configured Agent is not shown",()=>{
  const answered={...fact,agent:"claude" as const,stage:"closed",answer_observed:true,cleanup_confirmed:true}
  for(const attempt of [answered,{...answered,stage:"sent",answer_observed:undefined}]) {
    const view=fallbackProgress({...turn,attempts:[attempt]},"claude")
    assert.equal(view.switched,false);assert.equal(view.notable,false)
  }
})

test("the latest fact per attempt decides its outcome; a refusal names its reason",()=>{
  const refused={...fact,agent:"claude" as const,stage:"closed",reason:"usage_limit"}
  const answered={...fact,ordinal:2,stage:"closed",answer_observed:true,cleanup_confirmed:true}
  const view=fallbackProgress({...turn,attempts:[{...refused,stage:"sent",reason:undefined},refused,answered]},"claude")
  assert.equal(view.attempts.length,2)
  assert.deepEqual(view.attempts.map(a=>a.outcome),["failed","answered"])
  assert.equal(view.firstReason,"fallbackReason_usage_limit")
  assert.equal(view.notable,true)
})

test("a single interrupted or refused attempt is shown without a switch",()=>{
  for(const stage of ["held_unknown","refused_before_send"]) {
    const view=fallbackProgress({...turn,attempts:[{...fact,agent:"claude",stage}]},"claude")
    assert.equal(view.switched,false);assert.equal(view.notable,true)
  }
})

test("old optional facts remain absent; unfamiliar stage and reason stay normalized",()=>{
  assert.deepEqual(fallbackProgress({...turn,attempts:undefined},"claude").attempts,[])
  assert.equal(fallbackProgress({...turn,attempts:undefined},"claude").notable,false)
  const view=fallbackProgress({...turn,attempts:[{...fact,stage:"provider says complete",reason:"repeat it",effect:"provider says safe",carry_kind:"future"}]},"claude")
  assert.equal(view.attempts[0].outcome,"failed")
  assert.equal(view.attempts[0].reason,"fallbackReason_unknown")
  assert.equal(fallbackProgress({...turn,attempts:[{...fact,stage:"provider says complete"}]},"claude").attempts[0].outcome,"unknown")
})

test("event-to-summary keeps progress; snapshot validator rejects malformed or foreign facts",()=>{
  const full={...turn,idempotency_key:"request",memory_revision:1,instructions:{text:"",revision:1,role_snapshot_ref:""}} as W.ProjectAssistantTurn
  assert.deepEqual(turnSummary(full).attempts,[fact])
  validateAttempts([fact],fence)
  for(const change of [{opened:"true"},{carry_after_seq:-1},{send_returned:1},{fence:{...fence,key:{...fence.key,bot_id:"foreign"}}}]) {
    assert.throws(()=>validateAttempts([{...fact,...change}] as W.ProjectAssistantAttemptFact[],fence))
  }
})
