import { useRef, useState } from "react"
import type { ProjectAssistantAgent, ProjectAssistantReadTurnSummary } from "@clawdline/contract"
import { botFailureText, botTurnReason, engineLimitLabel } from "./source-errors"
import { setupFailureGuidance } from "./bot-setup-guidance"
import { SetupGuidanceActions } from "./BotPrerequisites"
import type { Words } from "./words"
import type { resumeInterruptedTurn } from "./chat-turn-controls"

export function TurnInterruption({turn,agent,w,onProgress,onNewSession,canNewSession=true}: {
  turn: ProjectAssistantReadTurnSummary
  agent?: ProjectAssistantAgent
  w: Words
  onProgress?: () => void
  onNewSession?: () => void
  canNewSession?: boolean
}) {
  const unknown=turn.state==="unknown"
  if(!turn.failure_code&&!unknown) return <p className="pa-turn">{w[turn.state]??w.failed}</p>

  if ((turn.failure_field==="restart"||turn.failure_field==="restart_confirmed") && unknown) return <div className="pa-restart-state">
    <span role="status">{w.restartReviewNeeded}</span>
    <details>
      <summary>{w.details}</summary>
      <p>{w.turnRepliesKept} {w.turnUnknownNext}</p>
      <code>{[turn.failure_code,turn.failure_field].filter(Boolean).join(" · ")}</code>
      {onProgress&&<button className="pa-pill" type="button" onClick={onProgress}>{w.restartReviewProgress}</button>}
    </details>
  </div>
  const limit=engineLimitLabel(turn.failure_code,w)
  const setup=limit?undefined:setupFailureGuidance({agent,code:turn.failure_code,field:turn.failure_field,w})
  const title=limit??setup?.message??botTurnReason(turn.failure_field,w,agent,turn.failure_code)??(unknown?w.turnUnconfirmed:botFailureText(turn.failure_code,w))
  const offerNewSession=canNewSession&&!!onNewSession&&(turn.failure_field==="prompt_refusal"||unknown)
  return <div className="pa-interruption">
    <div className="pa-interruption-copy" role="status">
      <span className="pa-interruption-icon" aria-hidden="true">!</span>
      <div>
        <strong>{title}</strong>
        {turn.failure_detail&&<p className="pa-interruption-detail">{turn.failure_detail}</p>}
        {setup&&<SetupGuidanceActions guidance={setup} w={w}/>}
        {unknown&&<p>{limit?w.engineLimitPartial:w.turnRepliesKept}</p>}
      </div>
    </div>
    {(turn.failure_code||offerNewSession)&&<div className="pa-interruption-actions">
      {offerNewSession&&<button type="button" className="pa-pill" onClick={onNewSession}>{w.compactNewSession}</button>}
      {turn.failure_code&&<details>
        <summary>{w.details}</summary>
        <code>{[turn.failure_code,turn.failure_field].filter(Boolean).join(" · ")}</code>
      </details>}
    </div>}
  </div>
}

export function RestartControls({w,queuedCount,queuePaused,resumeTurnID,showResume,canResume,onResume,onNewSession,canNewSession=true}: {
  w: Words
  queuedCount: number
  queuePaused: boolean
  resumeTurnID?: string
  showResume: boolean
  canResume: boolean
  onResume: (turnID: string) => ReturnType<typeof resumeInterruptedTurn>
  onNewSession?: () => void
  canNewSession?: boolean
}) {
  if (showResume && resumeTurnID) {
    return <TurnResumeAction key={resumeTurnID} w={w} canResume={canResume} onResume={()=>onResume(resumeTurnID)}/>
  }
  if (!queuePaused) return null
  return <div className="pa-turn pa-restart-state pa-restart-state-row" role="status">
    <span>{w.queuePausedUnknown.replace("{count}",String(queuedCount))}</span>
    {canNewSession&&onNewSession&&<button type="button" className="pa-pill" onClick={onNewSession}>{w.compactNewSession}</button>}
  </div>
}

function TurnResumeAction({w,canResume,onResume}: {
  w: Words
  canResume: boolean
  onResume: () => ReturnType<typeof resumeInterruptedTurn>
}) {
  type State = "starting" | Awaited<ReturnType<typeof onResume>>
  const [state,setState]=useState<State|null>(null)
  const starting=useRef(false)
  const resume=async()=>{
    if(starting.current||!canResume)return
    starting.current=true
    setState("starting")
    try{setState(await onResume())}finally{starting.current=false}
  }
  const status=state==="accepted"?w.turnResumeAccepted:state==="unavailable"?w.turnResumeUnavailable:
    state==="refused"?w.turnResumeRefused:state==="unknown"?w.turnResumeUnconfirmed:null
  return <div className="pa-turn-review">
    <button type="button" className="pa-pill" disabled={!canResume||state==="starting"||state==="accepted"}
      aria-busy={state==="starting"||undefined} onClick={()=>void resume()}>
      {state==="starting"?w.turnResumeSending:w.turnResumeAction}
    </button>
    {status&&<p role="status">{status}</p>}
  </div>
}
