import type * as W from "@clawdline/contract"
import type {WordKey} from "./words"

const reasons = ["usage_limit", "out_of_credits", "signed_out", "rate_limited", "overloaded", "model_missing"] as const
const working = ["opening", "opened", "sending", "sent"]
export type FallbackOutcome = "working"|"answered"|"failed"|"interrupted"|"unknown"

function outcome(fact:W.ProjectAssistantAttemptFact):FallbackOutcome {
  if(fact.stage==="held_unknown")return "interrupted"
  if(fact.stage==="refused_before_send"||fact.reason)return "failed"
  if(fact.stage==="answered"||(fact.stage==="closed"&&fact.answer_observed))return "answered"
  if(fact.stage==="closed")return "failed"
  return working.includes(fact.stage)?"working":"unknown"
}

/** Only source facts determine this projection; text never turns unknown
 * effects into replay authority. Old readers may omit facts. A single attempt
 * by the configured Agent that answered or is still working is the ordinary
 * case and is not shown: the chat already says that. */
export function fallbackProgress(turn:W.ProjectAssistantReadTurnSummary|undefined, primary:W.ProjectAssistantAgent) {
  const latest = new Map<number,W.ProjectAssistantAttemptFact>()
  for(const fact of turn?.attempts??[])latest.set(fact.ordinal,fact)
  const attempts = [...latest.values()].map(fact=>({
    fact,
    outcome: outcome(fact),
    reason: (fact.reason?reasons.some(reason=>reason===fact.reason)?`fallbackReason_${fact.reason}`:"fallbackReason_unknown":null) as WordKey|null,
  }))
  const last = attempts.at(-1)
  const effective = last?.fact.agent??primary
  const switched = attempts.length>1||effective!==primary
  const notable = !!last&&(switched||last.outcome==="failed"||last.outcome==="interrupted")
  const firstReason = attempts.find(attempt=>attempt.reason)?.reason??null
  return {primary,effective,attempts,switched,notable,firstReason}
}
