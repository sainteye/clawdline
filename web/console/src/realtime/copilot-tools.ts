/**
 * What the voice copilot's tools do, without a microphone or a peer connection.
 *
 * The WebRTC client (`realtime-copilot.ts`) only moves events; everything the
 * model is told about this machine's Sessions comes out of here, so it can be
 * driven by `node --test` against the shapes the daemon and the Cloud reader
 * actually answer.
 *
 * Two facts about `GET /v1/sessions/{id}/screen` shape this file:
 *
 * - **The first read of a Session is `pending`.** Reading starts the capture
 *   (`internal/transport/http/screen.go`), so the first answer carries no
 *   `text` and the screen arrives a moment later. A single read told the model
 *   the terminal was empty.
 * - **`text` is painted.** It carries the terminal's SGR colour sequences;
 *   handed over as it is, the model reads escape codes aloud or loses the words
 *   between them.
 */
import { GITHUB_CHANGES_TOOL } from './copilot-github-changes.ts'
import { readRows, type ToolDeps, type ToolLog, type ToolResult } from './copilot-rows.ts'
import { answerQuestion, callStatusOf, clawdlineHelp, closeSession, devstackLinks, endCallTool, listMachines, listProjects, listSnippets, openSessionTool, openSnippets, runSnippet, sendMessage, setLength, setSpeed, smartRenameSessions, startSession, statusBriefing } from './copilot-actions.ts'
import { explainReply, githubChanges, listSessions, sessionActivity, sessionNotes, sessionRecap, sessionScreen, sessionSummary, sessionUpdates, sessionsSummary } from './copilot-session-reads.ts'
import { querySessionBoards } from './copilot-board-queries.ts'
import { say, str } from './copilot-text.ts'
import { toolTrace } from './copilot-outcomes.ts'

export { fleetRowsOf, readRows, resolveSession, isHere, pointsBack, resolveRead, screenFocusEvent, rowOnScreen, resolveForWrite, readQuestionRow } from './copilot-rows.ts'
export type { ToolLogLevel, ToolLog, ToolDeps, CallStatus, ToolResult, UpdateMark, CopilotSessionRow, CopilotFleetRow, DecisionSession, SessionDecision } from './copilot-rows.js'
export { VOICES, SPEEDS, DEFAULT_SPEED, EAGERNESS, COPILOT_INSTRUCTIONS, SESSION_DECISION_GUIDANCE, MANAGED_CALL_GUIDANCE, originSection, briefingSection, extraSection, BRIEF_RULE, LONG_RULE, CHINESE_RULE, spokenLanguage, languageRule, instructionsFor, sessionUpdateEvent, githubReportInstructions, snapshotSection, adjustEvent } from './copilot-instructions.ts'
export type { CallOptions, CallOrigin } from './copilot-instructions.js'
export { BRIEFING_TOOL_WAIT_MS, SMART_RENAME_SESSIONS, writeGuard, ASKS_A_RENAME, choiceOf, NEW_SESSION_READS, NEW_SESSION_INTERVAL_MS, readCallHandover, nextSpeed } from './copilot-actions.ts'
export { SCREEN_READ_ATTEMPTS, SCREEN_READ_INTERVAL_MS, REPLY_CHARS, UPDATE_PAGES, LIST_LATEST_READS, RECENT_IDLE_SECONDS, IDLE_FALLBACK_SECONDS, CHILDREN_NOTE, CONTENT_NOT_READ, WAITING_SCREEN_LINES, sessionsSnapshot, NOTES_SESSIONS } from './copilot-session-reads.ts'
export { SCREEN_TAIL_LINES, plainScreenText, screenTail, LIST_LATEST_CHARS, LIST_GOAL_CHARS, whenPhrase, durationPhrase, latestOf, progressOf, countSummary, ACTIVITY_ENTRIES, ACTIVITY_TEXT_CHARS, ACTIVITY_TOOL_CHARS, ACTIVITY_TOTAL_CHARS, activityOf } from './copilot-text.ts'
export type { Progress, ActivityEntry } from './copilot-text.js'
export { RECENT_REPLIES, COPILOT_TOOLS, immediateVoiceRead, immediateVoiceAction, CALL_WORK_TOOLS } from './copilot-tool-defs.ts'
export { RECAP_PAGES, RECAP_REQUESTS, RECAP_DELIVERIES, RECAP_TEXT_CHARS, readRecap, MACHINE_RECAP_MS, FORKED_RECAP_MS, KEPT_RECAP_SECONDS, FRESH_RECAP_SECONDS, forkedRecap, recapFields, spokenProgress, progressOfTodos } from './copilot-recaps.ts'
export type { RecapRead, SpokenRecap } from './copilot-recaps.js'
export { toolReplyEvents, copilotRefusal, COPILOT_MACHINE_LACKS, actionNotice, NOTICE_KIND, unbackedClaims, unbackedClaimEvents, toolTrace, microphoneProblem } from './copilot-outcomes.ts'
export type { ActionNotice, ActionKind, ToolTrace, MicrophoneProblem } from './copilot-outcomes.js'


/** Run one tool call; never throws, every failure is an `error` the model can say. */
export async function runCopilotTool(name:string,argsJson:string,deps:ToolDeps):Promise<ToolResult>{
 if(!deps.observe||deps.operationParent)return executeCopilotTool(name,argsJson,deps)
 const span=deps.observe({name,source:deps.operationSource??'tool'})
 try{const result=await executeCopilotTool(name,argsJson,{...deps,operationParent:span.id});const trace=toolTrace(name,result.output,0);span.end(deps.operationSignal?.aborted?{outcome:'cancelled'}:trace);return result}
 catch(error){span.end({outcome:'failed'});throw error}
}
async function executeCopilotTool(name: string, argsJson: string, deps: ToolDeps): Promise<ToolResult> {
  const logs: ToolLog[] = []
  let args: Record<string, unknown> = {}
  try {
    const parsed = JSON.parse(argsJson || '{}')
    if (parsed && typeof parsed === 'object') args = parsed
  } catch {
    // refusal-ok: malformed arguments are treated as none; each tool says what it is missing.
  }
  logs.push({ level: 'tool', text: say(`Ran the tool ${name} with ${JSON.stringify(args)}`, `執行工具【${name}】參數: ${JSON.stringify(args)}`) })
  // A read's Session is judged from the person's own words (`resolveRead`).
  deps = { ...deps, said: typeof args.said === 'string' ? args.said : undefined }
  let result: unknown
  try {
    if (name === 'get_status_briefing') result = await statusBriefing(deps, logs)
    else if (name === 'list_session_boards' || name === 'get_session_board') result = await querySessionBoards(name,args,deps,()=>readRows(deps))
    else if (name === 'list_sessions') result = await listSessions(deps, logs)
    else if (name === 'clawdline_help') result = await clawdlineHelp(deps, logs, str(args.question), Array.isArray(args.sections) ? args.sections.map(str) : [])
    else if (name === 'get_devstack_links') result = await devstackLinks(deps, logs, str(args.project), args.open === true)
    else if (name === 'get_sessions_summary') result = await sessionsSummary(deps, logs, args.which === 'working' || args.which === 'idle' ? args.which : 'all',args.idle_scope==='all'?'all':'recent',args.fresh===true)
    else if (name === 'get_session_recap') result = await sessionRecap(deps, logs, str(args.session_id))
    else if (name === 'get_session_summary') result = await sessionSummary(deps, logs, str(args.session_id), args.fresh === true)
    else if (name === 'get_session_activity') result = await sessionActivity(deps, logs, str(args.session_id))
    else if (name === 'explain_session_reply') result = await explainReply(deps, logs, str(args.session_id), args.replies === undefined ? 1 : Number(args.replies), str(args.question), args.analyze === true)
    else if (name === 'get_session_screen') result = await sessionScreen(deps, logs, str(args.session_id))
    else if (name === 'open_session') result = await openSessionTool(deps, logs, str(args.session_id))
    else if (name === 'answer_session_question') result = await answerQuestion(deps, logs, str(args.session_id), str(args.choice), str(args.session_label), args.switch_confirmed === true, str(args.expected_question))
    else if (name === GITHUB_CHANGES_TOOL.name) result = await githubChanges(deps, args)
    else if (name === 'get_session_updates') result = await sessionUpdates(deps, logs, str(args.session_id))
    else if (name === 'get_session_notes') result = await sessionNotes(deps, logs, str(args.session_id))
    else if (name === 'list_snippets') result = await listSnippets(deps, logs, str(args.session_id))
    else if (name === 'open_snippets') result = await openSnippets(deps, logs, str(args.session_id), args.kind === 'playbook' ? 'playbook' : 'snippet')
    else if (name === 'run_snippet') result = await runSnippet(deps, logs, str(args.session_id), str(args.name), str(args.session_label), args.switch_confirmed === true)
    else if (name === 'set_speaking_speed') result = await setSpeed(deps, logs, str(args.speed))
    else if (name === 'set_answer_length') result = await setLength(deps, logs, args.brief)
    else if (name === 'get_call_status') result = callStatusOf(deps, logs)
    else if (name === 'end_call') result = endCallTool(deps, logs)
    else if (name === 'smart_rename_sessions') result = await smartRenameSessions(deps, logs, Array.isArray(args.sessions) ? args.sessions.map(str) : [], args.confirmed === true)
    else if (name === 'close_session') result = await closeSession(deps, logs, str(args.session_id), str(args.session_label), args.switch_confirmed === true, args.force_confirmed === true, str(args.closeability_version))
    else if (name === 'list_machines') result = await listMachines(deps, logs)
    else if (name === 'list_projects') result = await listProjects(deps, logs, str(args.machine_id))
    else if (name === 'start_session') result = await startSession(deps, logs, args)
    else if (name === 'send_message_to_session') result = await sendMessage(deps, logs, str(args.session_id), str(args.message), str(args.session_label), args.switch_confirmed === true)
    else {
      result = { error: `未知的工具：${name}` }
      logs.push({ level: 'error', text: say(`Unknown tool request: ${name}`, `未知的工具請求：${name}`) })
    }
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    result = { error: msg }
    logs.push({ level: 'error', text: say(`The tool failed: ${msg}`, `工具執行異常: ${msg}`) })
  }
  return { output: JSON.stringify(result), logs }
}
