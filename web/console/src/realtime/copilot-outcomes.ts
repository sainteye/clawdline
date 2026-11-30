/** What a voice copilot tool's output means afterwards: reply events, refusals, action notices, unbacked claims and traces. */
import { str } from './copilot-text.ts'


/** What answers a function call: its output, then a request for the spoken reply. */
export function toolReplyEvents(callID: string, output: string): Record<string, unknown>[] {
  return [
    { type: 'conversation.item.create', item: { type: 'function_call_output', call_id: callID, output } },
    { type: 'response.create' },
  ]
}

/**
 * The refusal in a `/v1/voice/copilot-session` answer, in either spelling the
 * route reaches a page with: the machine's own `{error:{code,message}}`, or
 * the Cloud seam's flat `{error:"code", detail}` (`spellingOf` in
 * cloud/relay-writer.ts names this word "flat"). Reading only the first
 * spelling showed a phone "HTTP 501" with the cause dropped.
 */
export function copilotRefusal(body: unknown, status: number): { code: string; message: string } {
  const answer = (body && typeof body === 'object' ? body : {}) as { error?: unknown; detail?: unknown }
  if (typeof answer.error === 'string' && answer.error) {
    return { code: answer.error, message: typeof answer.detail === 'string' && answer.detail !== answer.error ? answer.detail : '' }
  }
  const nested = (answer.error && typeof answer.error === 'object' ? answer.error : {}) as { code?: unknown; message?: unknown }
  const code = typeof nested.code === 'string' && nested.code ? nested.code : `HTTP ${status}`
  return { code, message: typeof nested.message === 'string' && nested.message !== code ? nested.message : '' }
}

/** Codes meaning the chosen machine's Clawdline has no copilot word yet (`MACHINE_LACKS_WORD`, cloud/relay-reader.ts). */
export const COPILOT_MACHINE_LACKS: ReadonlySet<string> = new Set(['unknown_command', 'cloud_feature_unavailable', 'cloud_machine_unsupported'])

/** A finished action the person should see and hear, as a string key and its words. */
export interface ActionNotice { key: 'copilotDidSend' | 'copilotDidAnswer' | 'copilotDidClose' | 'copilotDidRun' | 'copilotDidStart' | 'copilotDidRename'; params: Record<string, string> }

/**
 * What a write tool's answer did, when the machine says it was done: a send,
 * an answer, a close, a Snippet or Playbook, a new Session. Anything else, and
 * every refusal, is no notice. On 2026-11-12 a person watching only the
 * bubble could not tell the copilot had sent a message it said it sent.
 */
export function actionNotice(tool: string, output: string): ActionNotice | null {
  let o: Record<string, unknown>
  try { o = JSON.parse(output) as Record<string, unknown> } catch { return null }
  if (!o || typeof o !== 'object' || 'error' in o) return null
  if (tool === 'send_message_to_session' && o.success === true) return { key: 'copilotDidSend', params: { label: str(o.sent_to) } }
  if (tool === 'answer_session_question' && o.answered === true) return { key: 'copilotDidAnswer', params: { label: str(o.label), choice: str(o.chose) } }
  if (tool === 'close_session' && o.closed === true) return { key: 'copilotDidClose', params: { label: str(o.label) } }
  if (tool === 'run_snippet' && o.ran === true) return { key: 'copilotDidRun', params: { label: str(o.session), name: str(o.name) } }
  if (tool === 'start_session' && o.started === true) return { key: 'copilotDidStart', params: { project: str(o.project) } }
  if (tool === 'smart_rename_sessions' && Array.isArray(o.renamed) && o.renamed.length) return { key: 'copilotDidRename', params: { count: String(o.renamed.length) } }
  return null
}

/** The kinds of action the copilot can say it did. */
export type ActionKind = 'send' | 'answer' | 'close' | 'run' | 'start' | 'rename'

/** Which kind each notice is. */
export const NOTICE_KIND: Record<ActionNotice['key'], ActionKind> = {
  copilotDidSend: 'send', copilotDidAnswer: 'answer', copilotDidClose: 'close', copilotDidRun: 'run', copilotDidStart: 'start', copilotDidRename: 'rename',
}

/** Sentences that say an action is done, by kind; a question ("…對嗎？") never is one. */
const CLAIMS: [ActionKind, RegExp][] = [
  // The copilot's own doing ("幫你", "我", or the message itself), never a
  // Session's work reported in the third person ("它已經發布了…").
  ['send', /(幫你|替你|我)(已經|已)?(送|傳)|(訊息|指令|內容|這段|這句)[^，。]{0,6}(送|傳)(出去|過去|出|到)?了|送到「[^」]+」了/],
  ['answer', /(幫你|替你|我)(已經|已)?(回答|選|按)/],
  ['close', /(幫你|替你|我)(已經|已)?(關閉|關掉)/],
  ['run', /(幫你|替你|我)(已經|已)?(執行|啟動|開始跑)/],
  ['start', /(幫你|替你|我)(已經|已)?開(好|了)/],
  ['rename', /(幫你|替你|我)(已經|已)?(重新命名|改名|改了名)/],
]

/**
 * The actions `speech` says are done that the machine did not confirm since
 * the person last spoke (`done`). On 2026-11-12 the copilot told the person a
 * message was sent without calling the send; only the second ask sent it.
 */
export function unbackedClaims(speech: string, done: ReadonlySet<ActionKind>): ActionKind[] {
  const out: ActionKind[] = []
  // Split at the full stop, the exclamation and a line break, written as escapes.
  for (const sentence of speech.split(/[\u3002\uff01!\n]/)) {
    if (/[\u55ce\uff1f?]/.test(sentence)) continue
    for (const [kind, said] of CLAIMS) {
      if (said.test(sentence) && !done.has(kind) && !out.includes(kind)) out.push(kind)
    }
  }
  return out
}

/** What the copilot is told when it said it did something the machine did not do. */
export function unbackedClaimEvents(kinds: readonly ActionKind[]): Record<string, unknown>[] {
  return [
    { type: 'conversation.item.create', item: { type: 'message', role: 'system', content: [{ type: 'input_text',
      text: `你剛剛說已經${kinds.map((k) => ({ send: '送出', answer: '回答', close: '關閉', run: '執行', start: '開新 Session', rename: '重新命名' })[k]).join('、')}，但機器沒有收到這個動作，其實沒有做。用一句話照實跟使用者更正，再確認一次要不要現在做。` }] } },
    { type: 'response.create' },
  ]
}

/** One tool the copilot used in the current turn, as the call sheet shows it. */
export interface ToolTrace { name: string; target?: string; ok: boolean; ms: number; outcome: 'done' | 'queued' | 'asked' | 'many' | 'failed' | 'cancelled' }

/**
 * What a tool call was, for the sheet's tool line: its own name, the Session
 * or project its answer names, whether it answered without an error, and how
 * long it took. The person reads these to learn when the copilot reaches for
 * a tool and where it should do better.
 */
export function toolTrace(name: string, output: string, ms: number): ToolTrace {
  let o: Record<string, unknown> = {}
  try { o = (JSON.parse(output) ?? {}) as Record<string, unknown> } catch { /* refusal-ok: a reply that is not JSON is shown as a failed call. */ }
  const status = (o.status && typeof o.status === 'object' ? o.status : {}) as Record<string, unknown>
  const proposal=o.proposal&&typeof o.proposal==='object'?o.proposal as Record<string,unknown>:{}
  const target = str(proposal.target) || str(o.label) || str(o.sent_to) || str(o.session) || str(status.label) || str(o.project)
  const renameFailed = name === 'smart_rename_sessions' && Array.isArray(o.failed) && o.failed.length > 0
  const ok = !!o && typeof o === 'object' && !('error' in o) && !renameFailed && output.trim().startsWith('{')
  // A list of Sessions to choose from, or to read one by one, is no failure.
  const preparedMessage=o.prepared===true&&o.message_delivered===false&&typeof proposal.message==='string'
  const outcome = o.error === 'copilot_question_superseded' ? 'cancelled' : preparedMessage||ok && o.prepared===true ? 'asked' : ok && name==='queue_voice_work' && o.accepted===true ? 'queued' : ok ? 'done' : o.many === true ? 'many' : Array.isArray(o.candidates) && o.candidates.length > 0 ? 'asked' : 'failed'
  return { name, ...(target ? { target } : {}), ok, ms: Math.max(0, Math.round(ms)), outcome }
}

/** What the call says when the microphone cannot be opened, by the browser's error name. */
export type MicrophoneProblem = 'copilotMicDenied' | 'copilotMicMissing' | 'copilotMicBusy' | 'copilotMicUnavailable' | 'copilotMicFailed'

/**
 * The person's reason a microphone did not open (`getUserMedia`'s DOMException
 * name), instead of the browser's own sentence. iOS answers NotAllowedError
 * both for a refusal and for an ask made outside the tap that started the call.
 */
export function microphoneProblem(name: string): MicrophoneProblem {
  switch (name) {
    case 'NotAllowedError': return 'copilotMicDenied'
    case 'NotFoundError':
    case 'OverconstrainedError': return 'copilotMicMissing'
    case 'NotReadableError':
    case 'AbortError': return 'copilotMicBusy'
    case 'SecurityError':
    case 'NotSupportedError':
    case 'TypeError': return 'copilotMicUnavailable'
    default: return 'copilotMicFailed'
  }
}
