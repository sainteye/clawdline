import type * as W from "@clawdline/contract"
import type {WordKey, Words} from "./words"
import {agentName} from "./fallback-settings"
import {fallbackProgress, type FallbackOutcome} from "./fallback-progress"

const outcomeWords:Record<FallbackOutcome,WordKey> = {
  working:"fallbackOutcomeWorking", answered:"fallbackOutcomeAnswered", failed:"fallbackOutcomeFailed",
  interrupted:"fallbackOutcomeInterrupted", unknown:"fallbackStageUnknown",
}

function fill(text:string, values:Record<string,string>) {
  return text.replace(/\{(\w+)\}/g,(hole,name:string)=>values[name]??hole)
}

/** Shown only when this turn changed Agent, failed or stopped part way, in
 * words a person reads without knowing how a native session works. */
export function FallbackProgress({primary,turn,w}:{primary:W.ProjectAssistantAgent;turn?:W.ProjectAssistantReadTurnSummary;w:Words}) {
  const progress=fallbackProgress(turn,primary)
  if(!progress.notable)return null
  const last=progress.attempts[progress.attempts.length-1]
  const values={primary:agentName(primary),agent:agentName(progress.effective),reason:progress.firstReason?w[progress.firstReason]:w.fallbackReason_unknown}
  const headline=last.outcome==="interrupted"?w.fallbackHeadlineInterrupted
    :!progress.switched?w.fallbackHeadlineFailed
    :last.outcome==="answered"?w.fallbackHeadlineSwitched
    :last.outcome==="failed"?w.fallbackHeadlineAllFailed
    :w.fallbackHeadlineSwitching
  return <details className="pa-turn" data-fallback-progress={turn?.id}>
    <summary>{fill(headline,values)}</summary>
    <ol>{progress.attempts.map(({fact,outcome,reason})=><li key={fact.ordinal}>
      {fill(w.fallbackAttemptLine,{agent:agentName(fact.agent),status:reason&&outcome==="failed"?w[reason]:w[outcomeWords[outcome]]})}
      {fact.carry_kind&&<> · {fill(w.fallbackCarried,{agent:agentName(fact.agent)})}</>}
    </li>)}</ol>
    {last.outcome==="interrupted"&&<p>{w.fallbackCheckBeforeRetry}</p>}
  </details>
}
