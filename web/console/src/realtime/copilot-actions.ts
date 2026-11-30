/** The voice copilot's action and call tools: sending, answering, snippets, opening, closing, renaming, starting and call settings. */
import { DEFAULT_SPEED, SPEEDS, type CallOrigin } from './copilot-instructions.ts'
import { NAMED_READ, closeReasonCodes, closeReasonText, questionRoute, readQuestionRow, readRows, refusalText, resolveForWrite, resolveRead, rowFetch, rowsOf, sid, type CopilotSessionRow, type ToolDeps, type ToolLog, type ToolResult, type UpdateMark } from './copilot-rows.ts'
import { LIST_GOAL_CHARS, say, str } from './copilot-text.ts'
import { UNOPENED_READ_HEADER } from '../cloud/unopened-read.ts'
import { copilotRefusal } from './copilot-outcomes.ts'
import { helpContents, helpRead } from './copilot-help.ts'
import { machineCatalogSource } from '../model-catalog/machine.ts'
import { menuFingerprint } from '../session/fingerprint.ts'
import { notesForRows, sessionRecap } from './copilot-session-reads.ts'
import { recapForRow } from './copilot-recaps.ts'


/** How long the briefing tool waits for a briefing still being prepared. */
export const BRIEFING_TOOL_WAIT_MS = 25000
/**
 * How many Sessions one smart_rename_sessions call names. Each one spends a
 * small model turn on the machine, one after another, so a longer list would
 * keep the person waiting in silence.
 */
export const SMART_RENAME_SESSIONS = 6

function sameName(a: string, b: string): boolean {
  // Spaces, quotes and the corner brackets 「」『』 a name may be said with.
  const n = (x: string) => x.replace(/[\s\u300c-\u300f"'`]/g, '').toLowerCase()
  const x = n(a), y = n(b)
  return !!x && !!y && (x === y || (Math.min(x.length, y.length) >= 4 && (x.includes(y) || y.includes(x))))
}

/**
 * Whether a write may go to `row`: the name the copilot said must be this
 * Session's, and a Session other than the one under discussion needs the
 * person to have confirmed the switch.
 */
export function writeGuard(deps: ToolDeps, row: CopilotSessionRow, said: string, switchConfirmed: boolean): string | null {
  if (!said.trim()) return '沒有說要送到哪個 Session：session_label 要填你跟使用者講的那個名稱'
  if (!sameName(said, row.label)) return `你說的是「${said}」，但 id 對到的是「${row.label}」，兩者不一致；沒有執行。請用清單確認正確的 id`
  const focus = deps.focus?.get()
  if (focus && focus !== row.id && !switchConfirmed) {
    return `目前在討論的不是「${row.label}」。先跟使用者確認要改到「${row.label}」，確認後再呼叫並把 switch_confirmed 設為 true`
  }
  return null
}

/** A message that asks a Session to rename itself, which smart naming does instead. */
export const ASKS_A_RENAME = /智慧命名|smart[\s-]?(?:naming|title)|(?:重新命名|改名|rename)[^。\n]{0,12}(?:session|名稱|名字)|session[^。\n]{0,8}(?:重新命名|改名|名稱)/i

export async function sendMessage(deps: ToolDeps, logs: ToolLog[], wanted: string, message: string, said = '', switchConfirmed = false): Promise<unknown> {
  if (!message.trim()) return { error: '沒有要送出的內容' }
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = resolveForWrite(read.rows, wanted, deps.focus?.get())
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates, ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  const refused = writeGuard(deps, row, said, switchConfirmed)
  if (refused) {
    logs.push({ level: 'error', text: refused })
    return { error: refused }
  }
  if (row.menu && row.choices?.length) return questionRoute(row)
  // On 2026-11-13, asked to smart-name a Session, the copilot typed "please
  // use smart naming to rename this Session" into it instead; the Session
  // then tried to drive the app's window. The machine renames, not a message.
  if (ASKS_A_RENAME.test(message)) {
    const error = '這是要 Session 改名：改名要用 smart_rename_sessions 由機器直接智慧命名，不要傳訊息請 Session 自己改。先問使用者「要用智慧命名重新命名某某嗎？」，他說好再呼叫 smart_rename_sessions'
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const request=(deps.newRequestID??(()=>crypto.randomUUID()))()
  const res = await rowFetch(deps, row)(`/v1/sessions/${encodeURIComponent(sid(row))}/send`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': request,
      [UNOPENED_READ_HEADER]: '1',
    },
    body: JSON.stringify({ text: message }),
  })
  if (!res.ok) {
    const body = await res.clone().json().catch(() => null)
    if (res.status === 409 && copilotRefusal(body, res.status).code === 'session_asking') {
      const current = await readQuestionRow(deps, row)
      return { ...questionRoute('error' in current ? row : current), ...('error' in current ? { question_error: current.error } : {}) }
    }
    const why = await refusalText(res)
    const error = `送到「${row.label}」失敗 (HTTP ${res.status})${why ? `：${why}` : ''}`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const answer=await res.json().catch(()=>null) as {ok?:boolean;action?:string;id?:string}|null
  if(answer?.ok!==true||!['typed','accepted'].includes(answer.action??''))return {error:'voice_work_send_receipt_missing',outcome_unknown:true,target:row.label,meaning:'The send request returned without a usable receipt. Delivery is unknown. Do not retry automatically.'}
  deps.focus?.set(row.id)
  const receipt={request,id:answer.id??sid(row),action:answer.action}
  if(answer.action==='accepted')return {accepted:true,delivery:'accepted',target:row.label,receipt,meaning:'The recipient service accepted the request; delivery into the Session is not confirmed.'}
  logs.push({ level: 'info', text: say(`Sent the message to "${row.label}"`, `已送出訊息至「${row.label}」`) })
  return { success: true, delivery:'typed', sent_to: row.label, receipt }
}

/** One reusable text as the copilot is told of it. */
interface ReusableText { id: string; name: string; kind: 'snippet' | 'playbook'; body: string }

// previews are cut at LIST_GOAL_CHARS, the bound a list's goal line already has

/**
 * The Snippets and Playbooks a Session's sheet offers, read as the sheet reads
 * them (`GET /v1/snippets?session=`, `session/snippets-api.ts`). Clawdfather's
 * own actions are not offered.
 */
async function readReusable(deps: ToolDeps, row: CopilotSessionRow): Promise<ReusableText[] | { error: string }> {
  const res = await rowFetch(deps, row)(`/v1/snippets?session=${encodeURIComponent(sid(row))}`, { headers: { [UNOPENED_READ_HEADER]: '1' } })
  if (!res.ok) {
    const why = await refusalText(res)
    return { error: `讀不到「${row.label}」的 Snippet 與 Playbook（HTTP ${res.status}）${why ? `：${why}` : ''}` }
  }
  const body = (await res.json().catch(() => null)) as { snippets?: unknown } | null
  if (!body || !Array.isArray(body.snippets)) return { error: `「${row.label}」的 Snippet 與 Playbook 回應無法解讀` }
  const out: ReusableText[] = []
  for (const item of body.snippets as Record<string, unknown>[]) {
    const scope = str(item?.scope)
    if (scope !== 'global' && scope !== 'project' && scope !== 'playbook') continue
    const id = str(item.id)
    const name = str(item.title)
    if (!id || !name) continue
    out.push({ id, name, kind: scope === 'playbook' ? 'playbook' : 'snippet', body: str(item.body) })
  }
  return out
}

async function sessionForReusable(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<{ row: CopilotSessionRow } | { error: string; candidates?: unknown }> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates, ...('many' in found ? { many: true } : {}) }
  }
  return found
}

export async function listSnippets(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const found = await sessionForReusable(deps, logs, wanted)
  if ('error' in found) return found
  const texts = await readReusable(deps, found.row)
  if ('error' in texts) {
    logs.push({ level: 'error', text: texts.error })
    return texts
  }
  logs.push({ level: 'info', text: say(`Read ${texts.length} Snippets and Playbooks of "${found.row.label}"`, `讀到「${found.row.label}」的 ${texts.length} 個 Snippet 與 Playbook`) })
  const shown = (kind: ReusableText['kind']) => texts.filter((t) => t.kind === kind)
    .map((t) => ({ name: t.name, preview: t.body.slice(0, LIST_GOAL_CHARS) }))
  return { session: found.row.label, snippets: shown('snippet'), playbooks: shown('playbook') }
}

export async function openSnippets(deps: ToolDeps, logs: ToolLog[], wanted: string, kind: 'snippet' | 'playbook'): Promise<unknown> {
  const found = await sessionForReusable(deps, logs, wanted)
  if ('error' in found) return found
  if (!deps.snippets) return { error: '這個畫面不能由副駕駛打開 Snippet 列表' }
  const outcome = await deps.snippets(sid(found.row), { tab: kind }, found.row.machine)
  if (outcome !== 'opened') {
    const error = `沒有打開「${found.row.label}」的 ${kind === 'playbook' ? 'Playbook' : 'Snippet'} 列表（${outcome}）`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  deps.focus?.set(found.row.id)
  logs.push({ level: 'info', text: say(`Opened the ${kind === 'playbook' ? 'Playbook' : 'Snippet'} list of "${found.row.label}"`, `已打開「${found.row.label}」的 ${kind === 'playbook' ? 'Playbook' : 'Snippet'} 列表`) })
  return { opened: true, session: found.row.label, kind }
}

/** What a Playbook start that did not start means to a person (`SnippetsOutcome`). */
const PLAYBOOK_REFUSALS: Record<string, string> = {
  already_running: '這個 Session 已經有一個 Playbook 在跑',
  source_unavailable: '讀不到這個 Playbook 來源的專案檔案',
  source_changed: '它來源的專案檔案改過了，要先在畫面上看過新內容再開始',
  source_scope_conflict: '這個 Playbook 的來源屬於某個專案，但它沒有綁定專案',
  playbook_not_found: '畫面上的列表裡沒有這個 Playbook',
  not_ready: '列表還沒準備好',
  start_unknown: '不確定有沒有開始；它的待辦已經建立，請在畫面上看一下',
  timeout: '畫面沒有回應',
}

export async function runSnippet(deps: ToolDeps, logs: ToolLog[], wanted: string, name: string, said = '', switchConfirmed = false): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = resolveForWrite(read.rows, wanted, deps.focus?.get())
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates, ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  const refused = writeGuard(deps, row, said, switchConfirmed)
  if (refused) {
    logs.push({ level: 'error', text: refused })
    return { error: refused }
  }
  const texts = await readReusable(deps, row)
  if ('error' in texts) {
    logs.push({ level: 'error', text: texts.error })
    return texts
  }
  // Only a whole name runs anything; which one the person meant is the
  // copilot's to choose from the list it is handed back.
  const wantedName = name.trim().toLowerCase()
  const named = texts.filter((t) => t.name.trim().toLowerCase() === wantedName)
  if (named.length !== 1) {
    const error = named.length
      ? `「${row.label}」有 ${named.length} 個都叫「${name}」，沒有執行；請使用者在畫面上選`
      : `「${row.label}」沒有名稱剛好是「${name}」的 Snippet 或 Playbook，沒有執行。從下面的名稱依使用者的意思挑一個，確認後再執行`
    logs.push({ level: 'error', text: error })
    return { error, names: texts.map((t) => ({ name: t.name, kind: t.kind })) }
  }
  const text = named[0]
  if (text.kind === 'snippet') {
    // A Snippet is words to send: the same send, guards and receipt as a message.
    const sent = await sendMessage(deps, logs, row.id, text.body, row.label, true) as { success?: boolean; error?: string }
    return sent.success ? { ran: true, kind: 'snippet', name: text.name, session: row.label } : sent
  }
  if (!deps.snippets) return { error: '這個畫面不能由副駕駛開始 Playbook' }
  const outcome = await deps.snippets(sid(row), { tab: 'playbook', playbook: text.id, start: true }, row.machine)
  if (outcome !== 'started') {
    const error = `「${text.name}」沒有在「${row.label}」開始：${PLAYBOOK_REFUSALS[outcome] ?? outcome}`
    logs.push({ level: 'error', text: error })
    return { error, outcome }
  }
  deps.focus?.set(row.id)
  logs.push({ level: 'info', text: say(`Started the Playbook "${text.name}" in "${row.label}"`, `已在「${row.label}」開始 Playbook「${text.name}」`) })
  return { ran: true, kind: 'playbook', name: text.name, session: row.label }
}

export async function openSessionTool(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  let found = await resolveRead(deps, read.rows, wanted)
  // A Session the copilot just started reaches the list a moment later.
  for (let tries = 0; 'error' in found && /^(%\d+|owned:|fleet:)/.test(wanted.trim()) && tries < NEW_SESSION_READS; tries++) {
    await deps.sleep(NEW_SESSION_INTERVAL_MS)
    const again = await readRows(deps)
    if ('error' in again) break
    read.rows = again.rows
    found = await resolveRead(deps, read.rows, wanted)
  }
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  if (!deps.openSession) return { error: '這個畫面不能由副駕駛切換 Session' }
  const opened = await deps.openSession(sid(row), row.machine, row.id)
  if (!opened) {
    const error = `「${row.label}」沒有在這個畫面上打開（這個畫面目前讀不到它）`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  logs.push({ level: 'info', text: say(`Opened "${row.label}" on the screen`, `已在畫面上打開「${row.label}」`) })
  // Opened at the person's ask, it is told at once: what it did and what is
  // left, from the same record get_session_recap reads.
  const status = await sessionRecap(deps, logs, row.id)
  return { opened: true, label: row.label, status }
}

/** The option a spoken choice names: its number, or its label. */
export function choiceOf(choices: { n: number; label: string }[], spoken: string): { n: number; label: string } | { error: string } {
  const w = spoken.trim().replace(/^第\s*/, '').replace(/\s*個$/, '')
  const digits = /^\d+$/.test(w) ? Number(w) : ({ '一': 1, '二': 2, '三': 3, '四': 4, '五': 5 } as Record<string, number>)[w]
  if (digits) {
    const byNumber = choices.find((c) => c.n === digits)
    if (byNumber) return byNumber
  }
  // "2. Fix first", as the options are listed to the copilot (a GPT-Live call
  // on 2026-11-16 chose it so and was told it matched nothing).
  const listed = /^(\d+)\s*[.\u3001\uff0e)]\s*(.+)$/.exec(w)
  if (listed) {
    const byListing = choices.find((c) => c.n === Number(listed[1]) && c.label.toLowerCase() === listed[2].trim().toLowerCase())
    if (byListing) return byListing
  }
  const lower = w.toLowerCase()
  const exact = choices.filter((c) => c.label.toLowerCase() === lower)
  if (exact.length === 1) return exact[0]
  const partial = choices.filter((c) => lower && c.label.toLowerCase().includes(lower))
  if (partial.length === 1) return partial[0]
  return { error: `「${spoken}」對不到唯一的選項；選項是：${choices.map((c) => `${c.n}. ${c.label}`).join('、')}` }
}

export async function answerQuestion(deps: ToolDeps, logs: ToolLog[], wanted: string, spoken: string, said = '', switchConfirmed = false, expectedQuestion = ''): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = resolveForWrite(read.rows, wanted, deps.focus?.get())
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates, ...('many' in found ? { many: true } : {}) }
  }
  let { row } = found
  const refused = writeGuard(deps, row, said, switchConfirmed)
  if (refused) {
    logs.push({ level: 'error', text: refused })
    return { error: refused }
  }
  if ((!row.menu || !row.choices?.length) && (row.state === 'waiting' || row.machine)) {
    const current = await readQuestionRow(deps, row)
    if ('error' in current) return { ...questionRoute(row), question_error: current.error }
    row = current
  }
  if (!row.menu || !row.choices?.length) {
    logs.push({ level: 'error', text: say(`"${row.label}" is not waiting for an answer now`, `「${row.label}」現在沒有在等問題的答案`) })
    return { error: `「${row.label}」現在沒有在等問題的答案` }
  }
  const choice = choiceOf(row.choices, spoken)
  if ('error' in choice) {
    logs.push({ level: 'error', text: choice.error })
    return { error: choice.error }
  }
  // The press names the question it answers; the machine refuses it if the
  // screen now asks something else.
  const currentQuestion = menuFingerprint(row.menu as unknown as Parameters<typeof menuFingerprint>[0])
  if(!expectedQuestion) return questionRoute(row)
  if(expectedQuestion && expectedQuestion !== currentQuestion) return {error: 'voice_work_question_changed'}
  const expect = expectedQuestion || currentQuestion
  const res = await rowFetch(deps, row)(`/v1/sessions/${encodeURIComponent(sid(row))}/key`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))(), [UNOPENED_READ_HEADER]: '1' },
    body: JSON.stringify({ key: String(choice.n), expect }),
  })
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `沒有替「${row.label}」選「${choice.label}」（HTTP ${res.status}${why ? `：${why}` : ''}）；它的問題可能已經變了，請重新查看`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  deps.focus?.set(row.id)
  logs.push({ level: 'info', text: say(`Chose ${choice.n}. ${choice.label} for "${row.label}"`, `已替「${row.label}」選了 ${choice.n}. ${choice.label}`) })
  return { answered: true, label: row.label, question: row.question ?? '', chose: `${choice.n}. ${choice.label}` }
}

/** How long open_session waits for a just-started Session to reach the list. */
export const NEW_SESSION_READS = 5
export const NEW_SESSION_INTERVAL_MS = 1000

/** A clicked Session is already an exact target. Opening reads are GET-only,
 * share one directory, and never ask a model to choose or plan the target. */
export async function readCallHandover(origin: CallOrigin, deps: ToolDeps): Promise<ToolResult & { reported?: () => void; targetID?: string }> {
  const logs: ToolLog[] = []
  const read = await readRows(deps)
  if ('error' in read) return { output: JSON.stringify({ error: read.error }), logs }
  const matches = read.rows.filter(row => origin.machine
    ? row.machine === origin.machine && (row.id === origin.id || row.session === origin.id)
    : row.id === origin.id)
  if (matches.length !== 1) return { output: JSON.stringify({ error: 'opening_session_unavailable' }), logs }
  const row = matches[0]
  let reported: (() => void) | undefined
  const reading = { ...deps, marks: { get: (key: string) => deps.marks?.get(key),
    set: (key: string, mark: UpdateMark) => { reported = () => deps.marks?.set(key, mark) } } }
  const results = await Promise.allSettled([
    recapForRow(reading, logs, row),
    row.conversation ? notesForRows(deps, logs, [row], true) : Promise.resolve({ unavailable: 'conversation_not_identified' }),
  ])
  const value = (result: PromiseSettledResult<unknown>) => result.status === 'fulfilled'
    ? result.value : { error: 'opening_read_failed', detail: String(result.reason) }
  return { output: JSON.stringify({ session_id: row.id, label: row.label,
    recap: (()=>{const v=value(results[0]) as Record<string,unknown>;const {requests,...current}=v;return current})(), notes: value(results[1]), decision_sources:['current_question','unresolved_notes','latest_reply'], historical_deliveries_are_not_pending:true }), logs, reported, targetID: row.id }
}

/** The speed a spoken ask lands on: one step slower or faster, normal, or a named rate. */
export function nextSpeed(current: string, ask: string): string {
  const i = Math.max(0, SPEEDS.indexOf(current))
  if (ask === 'slower') return SPEEDS[Math.max(0, i - 1)]
  if (ask === 'faster') return SPEEDS[Math.min(SPEEDS.length - 1, i + 1)]
  if (ask === 'normal') return '1.0'
  return SPEEDS.includes(ask) ? ask : current
}

export async function setSpeed(deps: ToolDeps, logs: ToolLog[], ask: string): Promise<unknown> {
  if (!deps.adjust || !deps.delivery) return { error: '這通電話不能調整語速' }
  const now = deps.delivery()
  const speed = nextSpeed(SPEEDS.includes(now.speed) ? now.speed : String(DEFAULT_SPEED), ask)
  if (speed === now.speed) {
    const edge = ask === 'slower' ? '已經是最慢的速度了' : ask === 'faster' ? '已經是最快的速度了' : '速度沒有變'
    return { speed, changed: false, note: edge }
  }
  const { saved } = await deps.adjust({ speed })
  if (deps.callStatus?.().engine === 'live') {
    logs.push({ level: 'info', text: say(`Live speaking pace requested (setting ${speed})${saved ? ', and saved for the next call' : ' (this call only)'}`, `已送出 Live 語速指示（設定 ${speed}）${saved ? '，並存成下次通話的設定' : '（只在這通電話）'}`) })
    return { speed, changed: true, saved_for_next_calls: saved, note: 'Live uses pacing instructions, not an exact playback multiplier. The instruction was sent; actual speaking pace requires listening.' }
  }
  logs.push({ level: 'info', text: say(`Speech speed set to ${speed}×${saved ? ', and saved for the next call' : ' (this call only)'}`, `語速調成 ${speed} 倍${saved ? '，並存成下次通話的設定' : '（只在這通電話）'}`) })
  return { speed, changed: true, saved_for_next_calls: saved }
}

export async function setLength(deps: ToolDeps, logs: ToolLog[], brief: unknown): Promise<unknown> {
  if (!deps.adjust) return { error: '這通電話不能調整回答長度' }
  if (typeof brief !== 'boolean') return { error: '要說簡短（true）還是詳細（false）' }
  const { saved } = await deps.adjust({ brief })
  logs.push({ level: 'info', text: say(`${brief ? 'Switched to short answers' : 'Switched to detailed answers'}${saved ? ', and saved for the next call' : ' (this call only)'}`, `${brief ? '改成簡短回答' : '改成詳細回答'}${saved ? '，並存成下次通話的設定' : '（只在這通電話）'}`) })
  return { brief, saved_for_next_calls: saved }
}

export function callStatusOf(deps: ToolDeps, logs: ToolLog[]): unknown {
  if (!deps.callStatus) return { error: '這個畫面讀不到通話的狀況' }
  const s = deps.callStatus()
  const seconds = Math.max(0, Math.round(s.seconds))
  logs.push({ level: 'info', text: say(`Read the call's own status: ${seconds} s, US$${s.usd.toFixed(4)}`, `讀了這通電話的狀況：${seconds} 秒、US$${s.usd.toFixed(4)}`) })
  return {
    engine: s.engine === 'live' ? 'GPT-Live' : 'Realtime API', model: s.model,
    duration_seconds: seconds, minutes: Math.floor(seconds / 60), and_seconds: seconds % 60,
    cost_usd: Math.round(s.usd * 10000) / 10000,
    ...(s.priced ? {} : { cost_is_a_floor: true }),
    billing: s.engine === 'live' ? "GPT-Live is billed by the second, plus its backend model's tokens." : 'Realtime is billed by the tokens each answer uses.',
  }
}

export function endCallTool(deps: ToolDeps, logs: ToolLog[]): unknown {
  if (!deps.endCall) return { error: '這個畫面不能由副駕駛掛斷通話' }
  deps.endCall()
  logs.push({ level: 'info', text: say('Ending the call after the goodbye', '說完道別就掛斷通話') })
  return { ending: true, next: "Say one short goodbye in the person's language now. The call hangs up by itself when you finish; do not ask anything else." }
}

async function readFleetCloseability(deps: ToolDeps, row: CopilotSessionRow): Promise<CopilotSessionRow | { error: string }> {
  const res = await rowFetch(deps, row)(`/v1/sessions?look=${encodeURIComponent(sid(row))}`, NAMED_READ).catch(() => null)
  if (!res) return { error: say('the target machine did not answer the read', '指定的機器沒有回應查詢') }
  const body: unknown = await res.json().catch(() => null)
  if (!res.ok) {
    const { code, message } = copilotRefusal(body, res.status)
    return { error: message || code }
  }
  // Cloud sessions.row wraps the full Session in its signed rich-row payload.
  const answer = body as { row?: { session?: unknown } } | null
  const [fresh] = rowsOf({ sessions: [answer?.row?.session] })
  if (!fresh) return { error: say('the machine returned no current Session row', '機器沒有回傳目前的 Session 資料') }
  if (!row.execution || fresh.execution !== row.execution || fresh.id !== sid(row)) {
    return { error: say('the Session execution changed or could not be verified', 'Session 執行身分已變更或無法核對') }
  }
  return fresh
}

export async function closeSession(deps: ToolDeps, logs: ToolLog[], wanted: string, said: string, switchConfirmed: boolean,
  forceConfirmed: boolean, confirmedVersion: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = resolveForWrite(read.rows, wanted, deps.focus?.get())
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates, ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  const refused = writeGuard(deps, row, said, switchConfirmed)
  if (refused) {
    logs.push({ level: 'error', text: refused })
    return { error: refused }
  }
  const failure = (why: string, reasons: string[] = [], code?: string) => {
    const error = say(`Could not close "${row.label}". ${why}`, `沒有關閉「${row.label}」。${why}`)
    logs.push({ level: 'error', text: error })
    return { error, label: row.label, reasons, ...(code ? { code } : {}) }
  }
  // Fleet presentations deliberately omit closeability. Read the named
  // execution's full row before judging whether the user needs to confirm.
  const reading = row.machine && (!row.closeVersion || row.closeable !== 'safe' && !row.closeReasons?.length)
    ? await readFleetCloseability(deps, row) : row
  if ('error' in reading) {
    return failure(say(`Could not read its closeability because ${reading.error}`, `讀不到關閉判定，原因是${reading.error}`))
  }
  const { closeable, closeVersion, closeReasons: reasons = [] } = reading
  const why = closeReasonText(reasons)
  if (closeable !== 'safe') {
    if (!why) return failure(say('The machine returned no closeability reasons for this Session.', '機器沒有回傳這個 Session 的關閉判定原因。'))
    if (!closeVersion || reasons.includes('session_inventory_stale') || reasons.includes('session_inventory_missing') ||
        (closeable !== 'blocked' && closeable !== 'unknown')) {
      return failure(why, reasons)
    }
    // The confirmation covers this execution and the reasons the user heard.
    if (!forceConfirmed || confirmedVersion !== closeVersion) {
      const error = say(`"${row.label}" cannot be closed safely yet because ${why}. Do you want to close it anyway?`,
        `「${row.label}」現在還不能安全關閉，原因是${why}。還是要關閉嗎？`)
      logs.push({ level: 'info', text: error })
      return { error, label: row.label, needs_confirmation: true, closeability_version: closeVersion, reasons }
    }
  }
  if (!closeVersion) return failure(say('The machine did not provide a closeability version.', '機器沒有回傳可核對的關閉判定版本。'))

  const force = closeable !== 'safe'
  const res = await rowFetch(deps, row)(`/v1/sessions/${encodeURIComponent(sid(row))}/close`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))(), [UNOPENED_READ_HEADER]: '1' },
    body: JSON.stringify({ force, expected_closeability_version: closeVersion }),
  })
  if (!res.ok) {
    const body = await res.json().catch(() => null) as { reasons?: unknown; error?: { reasons?: unknown } } | null
    const { code, message } = copilotRefusal(body, res.status)
    const returned = closeReasonCodes(body?.reasons ?? body?.error?.reasons)
    return failure(closeReasonText(returned) || message || code, returned, code)
  }
  logs.push({ level: 'info', text: force ? say(`Force-closed "${row.label}" as the person confirmed`, `已照使用者確認強制關閉「${row.label}」`) : say(`Closed "${row.label}"`, `已關閉「${row.label}」`) })
  return { closed: true, label: row.label, ...(force ? { forced: true } : {}) }
}

/** What a smart-title refusal means aloud, by its code. */
const SMART_TITLE_REFUSALS: Record<string, string | [string, string]> = {
  conversation_empty: '它還沒有第一則交代，沒有內容可以取名',
  conversation_unreadable: '讀不到它的對話',
  no_namer: '設定裡選的命名助理沒有安裝在這台機器上',
  namer_out_of_quota: '命名助理的帳號額度用完了',
  naming_failed: '命名助理沒有給出能用的名稱',
  busy: '機器正忙著另一個命名，稍後再試',
  execution_generation_changed: ['The selected Session execution changed. Select it again and confirm.', '選取的 Session 執行世代已變更，請重新選取並確認。'],
}

export async function smartRenameSessions(deps: ToolDeps, logs: ToolLog[], wanted: string[], confirmed: boolean): Promise<unknown> {
  const names = [...new Set(wanted.map((w) => w.trim()).filter(Boolean))]
  if (!names.length) return { error: '沒有說要重新命名哪些 Session' }
  if (!confirmed) return { error: '還沒有得到使用者同意：先用名稱唸出要改哪幾個，問「要用智慧命名重新命名這幾個嗎？」，他說好才帶 confirmed: true 呼叫' }
  if (names.length > SMART_RENAME_SESSIONS) return { error: `一次最多 ${SMART_RENAME_SESSIONS} 個；先跟使用者說要分批，挑最需要改的 ${SMART_RENAME_SESSIONS} 個` }
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const renamed: { before: string; after: string }[] = []
  const failed: { session: string; error: string; code?: string }[] = []
  // One after another: the machine runs one naming turn at a time.
  for (const name of names) {
    const found = resolveForWrite(read.rows, name, deps.focus?.get())
    if ('error' in found) {
      failed.push({ session: name, error: '找不到這個名稱的 Session，或有好幾個同名的' })
      continue
    }
    const { row } = found
    const recordFailure = (why: string, code?: string) => {
      failed.push({ session: row.label, error: why, ...(code ? { code } : {}) })
      logs.push({ level: 'error', text: `${row.label} · ${why}` })
    }
    const res = await rowFetch(deps, row)(`/v1/sessions/${encodeURIComponent(sid(row))}/smart-title`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))(), [UNOPENED_READ_HEADER]: '1' },
      body: JSON.stringify(row.machine && row.execution ? { execution_generation: row.execution } : {}),
    }).catch(() => undefined)
    const unknown = () => recordFailure(say('The rename result could not be confirmed.', '無法確認是否已改名。'), 'request_outcome_unknown')
    if (!res) {
      unknown()
      continue
    }
    if (!res.ok) {
      let code = ''
      try {
        const body = (await res.clone().json()) as { error?: unknown }
        code = typeof body.error === 'string' ? body.error : str((body.error as { code?: unknown } | undefined)?.code)
      } catch {
        // refusal-ok: a refusal without a code is said by its HTTP status and message.
      }
      const known = SMART_TITLE_REFUSALS[code]
      const why = Array.isArray(known) ? say(...known) : known ?? (await refusalText(res) || `HTTP ${res.status}`)
      recordFailure(why, code)
      continue
    }
    const answer = (await res.json().catch(() => null)) as { ok?: boolean; title?: unknown; display_title?: unknown } | null
    const after = str(answer?.display_title).trim() || str(answer?.title).trim()
    if (!after || answer?.ok === false) {
      unknown()
      continue
    }
    renamed.push({ before: row.label, after })
    deps.titleSaved?.(sid(row), row.machine, after)
    logs.push({ level: 'info', text: say(`Renamed "${row.label}" to "${after}"`, `已把「${row.label}」重新命名為「${after}」`) })
  }
  return { ...(renamed.length ? { renamed } : {}), ...(failed.length ? { failed } : {}) }
}

/**
 * The user guide in two steps: its contents, from which the copilot picks the
 * sections a question means (most of the guide is English, so a Chinese
 * question matched no words of it), then those sections' text.
 */
export async function clawdlineHelp(deps: ToolDeps, logs: ToolLog[], question: string, ids: string[]): Promise<unknown> {
  if (!question.trim() && !ids.length) return { error: '沒有說要問什麼' }
  if (!deps.help) return { error: '這個畫面讀不到 Clawdline 使用說明' }
  const guide = await deps.help()
  if (ids.length) {
    const sections = helpRead(guide, ids)
    logs.push({ level: 'info', text: say(`Read ${sections.length} sections of the user guide`, `讀了使用說明 ${sections.length} 段`) })
    // Asked "how do I archive a Session", the copilot answered from the to-do
    // sections it had picked: the guide has no archive section at all.
    return sections.length
      ? { sections, check: '先確認這幾段真的回答了使用者的問題：有，就只照內容講步驟與位置；沒有，就說「使用說明沒有寫到這個」，可以再說最接近的是哪一段，絕對不要拿不相關的內容湊答案' }
      : { error: '這些 id 不在目錄裡；從 contents 重新挑' }
  }
  // Only the contents: a word match listed beside them, which a Chinese question
  // made against an English guide, was picked every time over the right section.
  logs.push({ level: 'info', text: say(`Gave the user guide's contents (${guide.length} sections)`, `給了使用說明目錄（${guide.length} 段）`) })
  return {
    contents: helpContents(guide),
    next: '依問題的意思從 contents 挑最多三個 id，再呼叫一次 clawdline_help 並填 sections；目錄裡沒有相關的，就照實說說明文件沒有寫到，不要猜',
  }
}

/** What a Dev Stack link's state means aloud. */
const LINK_STATE_WORDS: Record<string, string> = { ok: '正常', fail: '失敗', down: '沒有回應', running: '執行中' }

export async function devstackLinks(deps: ToolDeps, logs: ToolLog[], wanted: string, open: boolean): Promise<unknown> {
  const listed = await deps.fetch('/v1/places')
  if (!listed.ok) return { error: `讀不到專案清單（HTTP ${listed.status}）` }
  const places = (((await listed.json()) as { places?: { id?: unknown; label?: unknown; path?: unknown }[] }).places ?? [])
    .map((p) => ({ id: str(p.id), label: str(p.label) || str(p.id), path: str(p.path) })).filter((p) => p.id)
  const w = wanted.trim().toLowerCase()
  const place = places.find((p) => p.id.toLowerCase() === w || p.label.toLowerCase() === w)
  // Only a whole name or id is a Project; which one was meant is the copilot's to choose.
  if (!place) return { error: `沒有名稱剛好是「${wanted}」的專案。從下面的專案依使用者的意思挑一個再查`, projects: places.map((p) => p.label) }
  const res = await deps.fetch(`/v1/projects/${encodeURIComponent(place.id)}/devstack`)
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `讀不到「${place.label}」的 Dev Stack（HTTP ${res.status}）${why ? `：${why}` : ''}`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const body = (await res.json()) as { links?: { kind?: unknown; label?: unknown; state?: unknown; url?: unknown; local?: unknown }[]; serverCount?: unknown }
  const links = (body.links ?? []).map((l) => ({
    name: str(l.label), kind: str(l.kind),
    ...(LINK_STATE_WORDS[str(l.state)] ? { state: LINK_STATE_WORDS[str(l.state)] } : {}),
    ...(str(l.url) ? { url: str(l.url) } : {}),
    ...(l.local === true ? { local: true } : {}),
  }))
  let opened: boolean | undefined
  if (open) opened = deps.devstack ? await deps.devstack({ id: place.id, label: place.label }) : false
  logs.push({ level: 'info', text: say(`Read ${links.length} Dev Stack links of "${place.label}"${opened ? ', opened on the screen' : ''}`, `讀到「${place.label}」的 ${links.length} 個 Dev Stack 連結${opened ? '，已在畫面上打開' : ''}`) })
  return { project: place.label, links, ...(open ? { opened: !!opened } : {}) }
}

export async function listMachines(deps: ToolDeps, logs: ToolLog[]): Promise<unknown> {
  const machines = deps.machines ? await deps.machines() : []
  logs.push({ level: 'info', text: say(`Machines that can start a Session: ${machines.length || 1}`, `可以開 Session 的機器：${machines.length || 1} 台`) })
  const list = machines.length ? machines : [{ id: '', name: '這台機器', online: true, current: true }]
  // The current machine's projects come with the list, so the first question
  // names real projects (a bare list once led to "專案A 還是專案B").
  const here = await listProjects(deps, logs, '')
  return { machines: list, current_machine: here }
}

interface PlacesAnswer {
  places?: { id?: unknown; label?: unknown; repo?: unknown }[]
  assistants?: { id?: unknown; label?: unknown; installed?: unknown; availability?: unknown }[]
}

export async function listProjects(deps: ToolDeps, logs: ToolLog[], machine: string): Promise<unknown> {
  const q = machine ? `?machine=${encodeURIComponent(machine)}` : ''
  const res = await deps.fetch(`/v1/places${q}`)
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `讀不到專案清單（HTTP ${res.status}${why ? `：${why}` : ''}）`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const body = (await res.json()) as PlacesAnswer
  const projects = (body.places ?? []).filter((p) => str(p.id)).map((p) => ({ id: str(p.id), label: str(p.label) || str(p.id) }))
  // An assistant this machine says is not installed is not offered.
  const assistants = (body.assistants ?? []).filter((a) => str(a.id) && a.installed !== false)
    .map((a) => ({ id: str(a.id), label: str(a.label) || str(a.id) }))
  let models: Record<string, { default?: string; choices: string[] }> = {}
  if (!machine) {
    try {
      // The choices are the machine's one model catalog (docs/model-catalog.md);
      // the saved per-assistant defaults are the default-models settings.
      const catalog = await machineCatalogSource(undefined, deps.fetch).modelCatalog!(undefined, new AbortController().signal)
      {
        const saved: Record<string, unknown> = await deps.fetch('/v1/settings/default-models').then(r => r.ok ? r.json() as Promise<Record<string, unknown>> : {}, () => ({}))
        for (const a of assistants) {
          const entry = (catalog.agents ?? []).find(x => x.agent === a.id)
          const list = Array.isArray(entry?.models) ? entry.models : []
          models[a.id] = {
            ...(str(saved[`${a.id}_default_model`]) ? { default: str(saved[`${a.id}_default_model`]) } : {}),
            choices: list.map((x) => str(x.value)).filter(Boolean).slice(0, 12),
          }
        }
      }
    } catch {
      // refusal-ok: without the model list a Session still starts on the assistant's own default.
      models = {}
    }
  }
  logs.push({ level: 'info', text: say(`Read ${projects.length} Projects and ${assistants.length} assistants`, `讀到 ${projects.length} 個專案、${assistants.length} 種助理`) })
  return { projects, assistants, ...(Object.keys(models).length ? { models } : { note: '這台機器的模型清單讀不到；不填 model 就用預設' }) }
}

export async function startSession(deps: ToolDeps, logs: ToolLog[], args: Record<string, unknown>): Promise<unknown> {
  const project = str(args.project_id), said = str(args.project_label), assistant = str(args.assistant)
  const model = str(args.model), machine = str(args.machine_id)
  if (!project || !assistant) return { error: '還不知道要開在哪個專案或用哪個助理' }
  const q = machine ? `?machine=${encodeURIComponent(machine)}` : ''
  const listed = await deps.fetch(`/v1/places${q}`)
  if (!listed.ok) return { error: `讀不到專案清單（HTTP ${listed.status}）` }
  const place = ((await listed.json()) as PlacesAnswer).places?.find((p) => str(p.id) === project)
  if (!place) return { error: `這台機器沒有 id 為「${project}」的專案；請用 list_projects 確認` }
  if (!sameName(said, str(place.label))) return { error: `你說的是「${said}」，但這個 id 是「${str(place.label)}」專案；沒有開。請確認專案` }
  let path = `/v1/places/${encodeURIComponent(project)}/start/${encodeURIComponent(assistant)}`
  if (model) path += `/${encodeURIComponent(model)}`
  const res = await deps.fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))() },
    body: '{}',
  })
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `沒有開成新的 Session（HTTP ${res.status}${why ? `：${why}` : ''}）`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const answer = (await res.json().catch(() => ({}))) as { id?: unknown }
  const id = str(answer.id)
  if (id) deps.focus?.set(id)
  logs.push({ level: 'info', text: say(`Started a new ${assistant} Session in "${str(place.label)}"`, `已在「${str(place.label)}」開了新的 ${assistant} Session`) })
  return { started: true, project: str(place.label), assistant, ...(model ? { model } : { model: '預設' }), ...(id ? { session_id: id } : {}) }
}

export async function statusBriefing(deps: ToolDeps, logs: ToolLog[]): Promise<unknown> {
  if (!deps.briefing) {
    logs.push({ level: 'error', text: say('This call has no briefing prepared by the machine', '這通電話沒有機器整理的匯報') })
    return { error: '這通電話沒有機器整理的匯報，請改用 list_sessions 自己整理' }
  }
  const text = await Promise.race([deps.briefing(),
    new Promise<null>((resolve) => setTimeout(() => resolve(null), BRIEFING_TOOL_WAIT_MS))])
  if (!text) {
    logs.push({ level: 'error', text: say('The machine has not finished its briefing', '機器的匯報還沒整理好') })
    return { error: '機器的匯報還沒整理好或整理失敗，請改用 list_sessions 自己整理' }
  }
  logs.push({ level: 'info', text: say('Got the briefing the machine prepared', '已取得機器整理好的匯報') })
  return { briefing: text }
}
