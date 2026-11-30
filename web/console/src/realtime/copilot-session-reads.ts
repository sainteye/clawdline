/** The voice copilot's Session read tools: lists, summaries, screens, updates, replies, activity and notes. */
import { ACTIVITY_TEXT_CHARS, LIST_LATEST_CHARS, activityOf, clip, clipKeepingLines, countSummary, durationPhrase, latestOf, personWords, plainScreenText, progressOf, say, screenTail, str, whenPhrase, workingFor, type Progress } from './copilot-text.ts'
import { COPILOT_MACHINE_LACKS, copilotRefusal } from './copilot-outcomes.ts'
import { NAMED_READ, isChild, observedRead, questionRoute, readQuestionRow, readRows, refusalText, resolveRead, rowFetch, rowOnScreen, sid, uniqueSessionID, type CopilotSessionRow, type ToolDeps, type ToolLog } from './copilot-rows.ts'
import { GITHUB_CHANGES_PATH, githubReportRange } from './copilot-github-changes.ts'
import { RECAP_PAGES, boardProgress, forkedRecap, isMarked, machineRecap, markKey, markReported, recapFields, recapForRow, type SpokenRecap } from './copilot-recaps.ts'
import { RECENT_REPLIES } from './copilot-tool-defs.ts'
import { SESSION_REPORT_SESSIONS, groupByProject, projectBatchSize, sameReference, type SessionReference } from './copilot-reports.ts'
import { boardMembership, readBoardDirectory } from './copilot-board-queries.ts'
import { menuFingerprint } from '../session/fingerprint.ts'
import { snapshotSection } from './copilot-instructions.ts'


/** How many times a pending screen is read again, and how long apart. */
export const SCREEN_READ_ATTEMPTS = 8
export const SCREEN_READ_INTERVAL_MS = 400
/**
 * How much of a Session's last reply `explain_session_reply` hands over. A
 * diagnosis with its proposed fix and the question it ends on runs to a few
 * thousand characters; the 600 the other reads keep lose its reasoning.
 */
export const REPLY_CHARS = 8000
/** How far back get_session_updates pages to find where the last report ended. */
export const UPDATE_PAGES = 3

function countBy(rows: readonly CopilotSessionRow[]): Record<string, number> {
  const out: Record<string, number> = {}
  for (const r of rows) {
    const k = r.state || 'unknown'
    out[k] = (out[k] ?? 0) + 1
  }
  return out
}

/** Default non-call group-summary scope; directory listing never reads transcripts. */
export const LIST_LATEST_READS = 6

type UnreadableTranscript = {transcript_status:'unavailable'}
function readSessionTranscript(deps: ToolDeps, row: CopilotSessionRow): Promise<{entries:unknown[]} | UnreadableTranscript> {
  return observedRead(deps, 'read_session_transcript', row, async nested => {
    try {
      const res = await rowFetch(nested, row)(`/v1/transcript?session=${encodeURIComponent(sid(row))}`, NAMED_READ)
      if (res.ok) {
        const entries = ((await res.json()) as {entries?:unknown})?.entries
        if (Array.isArray(entries)) return {entries}
      }
    } catch {
      // refusal-ok: preserve available evidence from the other sources.
    }
    nested.readFailed?.()
    return {transcript_status:'unavailable'}
  })
}

function progressFields(p: Progress | UnreadableTranscript): Record<string, unknown> {
  if ('transcript_status' in p) return p
  return {
    ...(p.goal ? { goal: p.goal } : {}),
    ...(p.recent?.length ? { recent: p.recent } : {}),
    ...(p.latest ? { latest: p.latest } : {}),
  }
}

function waits(r: CopilotSessionRow): boolean {
  return r.state === 'waiting' || r.work_state === 'waiting' || r.work_state === 'waiting_you' || r.person_needed === true || !!r.notes || !!r.question
}

/** When a Session last did something, for the newest-first order of a group summary. */
export const RECENT_IDLE_SECONDS = 1800
export const IDLE_FALLBACK_SECONDS = 3600

function lastMoved(r: CopilotSessionRow): number {
  return Math.max(r.last_activity_at ?? 0, r.delivered_at ?? 0, r.working_since ?? 0)
}

/**
 * Each Session of a group, newest activity first, with what it set out to do,
 * what it finished lately and what it is doing now. The person asked for the
 * working ones, the idle and lately finished ones, or all, told in that order.
 * Non-call summaries read the newest LIST_LATEST_READS and count the rest.
 * Calls provide a smaller batch and captured identities for later pages.
 */
export async function sessionsSummary(deps: ToolDeps, logs: ToolLog[], which: 'working' | 'idle' | 'all',idleScope='recent',fresh=false): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const now = (deps.now ?? (() => Math.floor(Date.now() / 1000)))()
  const busy = (r: CopilotSessionRow) => waits(r) || r.state === 'working'
  // Children are left out of every group report; list_sessions counts them.
  let group = read.rows.filter((r) => !isChild(r, read.rows))
    .filter((r) => which === 'all' || (which === 'working' ? busy(r) : !busy(r)))
    .sort((a, b) => lastMoved(b) - lastMoved(a))
  let idleWindow=RECENT_IDLE_SECONDS,expanded=false,unknownIdle=0
  const idleAt=(row:CopilotSessionRow)=>Math.max(row.last_activity_at??0,row.delivered_at??0)
  if(which==='idle') {
    group=group.filter(row=>row.state==='idle')
    if(idleScope!=='all') {
      unknownIdle=group.filter(row=>!idleAt(row)||idleAt(row)>now).length
      const inWindow=(seconds:number)=>group.filter(row=>idleAt(row)>0&&idleAt(row)<=now&&now-idleAt(row)<=seconds)
      let recent=inWindow(RECENT_IDLE_SECONDS)
      if(!recent.length){idleWindow=IDLE_FALLBACK_SECONDS;expanded=true;recent=inWindow(idleWindow)}
      group=recent
    }
    group.sort((a,b)=>idleAt(b)-idleAt(a))
  }
  const changed:SessionReference[]=[]
  if(deps.summaryTargets)group=deps.summaryTargets.flatMap(ref=>{const row=uniqueSessionID(read.rows,ref.id);if(row&&sameReference(ref,row))return [row];changed.push(ref);return []})
  if(deps.summaryExclude)group=group.filter(row=>!deps.summaryExclude!.includes(row.id))
  if(!deps.summaryTargets)group=deps.summaryAttentionFirst
    ? [...groupByProject(group.filter(waits)), ...groupByProject(group.filter(row=>!waits(row)))]
    : groupByProject(group)
  const shown = group.slice(0, deps.summaryLimit?Math.min(deps.summaryLimit,projectBatchSize(group.slice(0,SESSION_REPORT_SESSIONS))):LIST_LATEST_READS)
  const ref=(r:CopilotSessionRow):SessionReference=>({id:r.id,label:r.label,machine:r.machine,conversation:r.conversation,execution:r.execution,...(r.project?{project:r.project}:{})})
  const remaining=deps.summaryLimit?group.slice(shown.length,SESSION_REPORT_SESSIONS).map(ref):[]
  const recaps = new Map<string, SpokenRecap | undefined>()
  const decisions = new Map<string, unknown>()
  const progress = await Promise.all(shown.map(async (r) => {
    const [transcript, recap]=await Promise.all([readSessionTranscript(deps,r), forkedRecap(deps,logs,r,fresh)])
    const words = 'entries' in transcript ? progressOf(transcript.entries) : transcript
    recaps.set(r.id, recap)
    if(deps.summaryAttentionFirst && waits(r)) {
      const [notes, question] = await Promise.all([
        r.notes ? r.conversation ? notesForRows(deps,logs,[r],true).catch(()=>({error:'voice_notes_unavailable'})) : Promise.resolve({error:'voice_notes_conversation_unavailable'}) : Promise.resolve(undefined),
        r.state==='waiting'&&!r.menu ? readQuestionRow(deps,r).catch(()=>({error:'voice_question_unavailable'})) : Promise.resolve(r),
      ])
      decisions.set(r.id,{
        ...(notes ? { notes } : {}),
        ...('error' in question ? {question_error:question.error} : question.menu&&question.choices?.length ? {
          question:question.question??'',options:question.choices.map(c=>`${c.n}. ${c.label}`),expected_question:menuFingerprint(question.menu as unknown as Parameters<typeof menuFingerprint>[0]),
        } : {}),
      })
    }
    if(deps.progress) await deps.progress(JSON.stringify({label:r.label,...progressFields(words)}))
    return words
  }))
  logs.push({ level: 'info', text: say(`Read the summaries of ${shown.length} Sessions (${group.length} in all)`, `讀了 ${shown.length} 個 Session 的摘要（共 ${group.length} 個）`) })
  return {
    which,
    count: group.length,
    ...(deps.summaryLimit?{remaining,more_pending:remaining.length,not_read:Math.max(0,group.length-SESSION_REPORT_SESSIONS),changed:changed.map(ref=>({session_id:ref.id,label:ref.label,error:'voice_session_identity_changed'}))}:{}),
    ...(which==='idle'?{idle_window_minutes:idleScope==='all'?null:idleWindow/60,expanded_from_minutes:expanded?RECENT_IDLE_SECONDS/60:undefined,unknown_idle_time:unknownIdle,idle_time_basis:'last_confirmed_activity_estimate',reporting_rule:'Report newest idle first. Say approximately how long each has been idle, based on last confirmed activity. Do not call unknown or working Sessions idle. Say when the 30-minute window was expanded to one hour.'}:{}),
    ...(deps.summaryLimit?{project:shown[0]?.project??''}:{}),
    sessions: shown.map((r, i) => {deps.onRead?.(ref(r));return ({
      session_id:r.id,
      ...(r.project?{project:r.project}:{}),
      ...(which==='idle'&&idleAt(r)>0&&idleAt(r)<=now?{idle_for_seconds:now-idleAt(r),idle_for:durationPhrase(now-idleAt(r))}:{}),
      label: r.label,
      state: waits(r) ? 'needs_you' : r.state,
      ...(whenPhrase(lastMoved(r) || undefined, now) ? { last_active: whenPhrase(lastMoved(r) || undefined, now) } : {}),
      ...recapFields(recaps.get(r.id), now, true),
      ...(r.delivered ? { delivered: clip(r.delivered, LIST_LATEST_CHARS) } : {}),
      ...(r.question ? { question: r.question } : {}),
      ...(decisions.has(r.id)?{needs_your_response:decisions.get(r.id)}:{}),
      ...progressFields(progress[i]),
    })}),
    ...(!deps.summaryLimit&&group.length > shown.length ? { not_read: group.length - shown.length } : {}),
  }
}

export async function listSessions(deps: ToolDeps, logs: ToolLog[]): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const boardDirectory=await readBoardDirectory(deps)
  const now = (deps.now ?? (() => Math.floor(Date.now() / 1000)))()
  // Dispatched children are their roots' helpers: counted once, never reported
  // one by one (asked for on 2026-11-15).
  const children = read.rows.filter((r) => isChild(r, read.rows))
  const rows = read.rows.filter((r) => !children.includes(r))
  const needs = rows.filter(waits)
  const working = rows.filter((r) => !waits(r) && r.state === 'working')
  const done = rows.filter((r) => !waits(r) && r.state !== 'working' && r.work_state === 'milestone_complete')
  const idle = rows.filter((r) => !needs.includes(r) && !working.includes(r) && !done.includes(r))
  const brief = (r: CopilotSessionRow) => ({
    id: r.id, label: r.label, assistant: r.assistant,
    ...(r.project ? { project: r.project } : {}),
    ...boardMembership(r,boardDirectory),
    ...recapFields(r.recap, now),
    ...(r.delivered ? { delivered: clip(r.delivered, LIST_LATEST_CHARS) } : {}),
    ...(r.notes ? { notes: r.notes } : {}),
  })
  const out = {
    summary: countSummary(rows.length, [[needs.length, '個等你回應'], [working.length, '個工作中'], [done.length, '個已完成'], [idle.length, '個閒置']]),
    needs_you: needs.map((r) => ({
      ...brief(r),
      ...(r.question ? { question: r.question } : {}),
      ...(r.state === 'waiting' && !r.choices?.length ? { question_unavailable: true, next_tool: 'get_session_screen' } : {}),
      ...(r.notes ? { notes_tool: 'get_session_notes' } : {}),
      ...(r.choices?.length ? { options: r.choices.map((c) => `${c.n}. ${c.label}`), expected_question: menuFingerprint(r.menu as unknown as Parameters<typeof menuFingerprint>[0]) } : r.options?.length ? { options: r.options } : {}),
    })),
    working: working.map((r) => ({
      ...brief(r),
      ...(workingFor(r.working_since, now) ? { working_for: workingFor(r.working_since, now) } : {}),
    })),
    done: done.map((r) => ({ ...brief(r), ...(whenPhrase(r.last_activity_at, now) ? { last_active: whenPhrase(r.last_activity_at, now) } : {}) })),
    idle: idle.map((r) => ({ ...brief(r), ...(whenPhrase(r.last_activity_at, now) ? { last_active: whenPhrase(r.last_activity_at, now) } : {}) })),
    // Read live with gpt-realtime-mini on 2026-11-12: asked what an idle
    // Session was doing, the copilot once invented its work from the name
    // alone. The warning sits beside the names it is about.
    ...(children.length ? { children: children.map((r) => ({ id: r.id, label: r.label, state: r.state, ...boardMembership(r,boardDirectory), for: read.rows.find((p) => p.id === r.parent)?.label ?? '' })), children_note: CHILDREN_NOTE } : {}),
    content_not_read: CONTENT_NOT_READ,
  }
  // `summary` is what the model reads; the screen's English line counts the same groups.
  const english = ([[out.needs_you.length, 'waiting for you'], [out.working.length, 'working'], [out.done.length, 'done'], [out.idle.length, 'idle']] as [number, string][])
    .filter(([n]) => n > 0).map(([n, words]) => `${n} ${words}`).join(', ')
  logs.push({ level: 'info', text: say(`Read the Session list: ${rows.length} Sessions${english ? `, ${english}` : ''}`, `成功讀取 Sessions 清單：${out.summary}`) })
  return out
}

/** How the copilot treats dispatched children: helpers of a main Session, not Sessions to report. */
export const CHILDREN_NOTE = 'children 是主 Session 派出去做子任務的 Child Session（for 是它在幫的主 Session）。不要逐一回報、不要讀它們的摘要；最多用一句話說有幾個 Child 在幫哪個主 Session 做事。使用者明確問到某個 Child 才讀它'

/** Every directory row is metadata; content requires an explicit read. */
export const CONTENT_NOT_READ = '清單只有狀態、名稱、時間、既有交付摘要，以及有 recap 的 Session 自己寫的白話摘要，未讀取逐字稿內容。有 recap 的可以直接照 recap 講它在做什麼、做到哪、輪到誰；沒有 recap 的被問到在做什麼、做到哪、結果如何，一定先呼叫 get_sessions_summary 或 get_session_summary，不可以從名稱猜'

/** A screen's text once its capture has arrived, or why it could not be had. */
async function readScreen(deps: ToolDeps, row: CopilotSessionRow): Promise<{ text: string; attempt: number } | { error: string }> {
  const path = `/v1/sessions/${encodeURIComponent(sid(row))}/screen`
  for (let attempt = 1; attempt <= SCREEN_READ_ATTEMPTS; attempt++) {
    const res = await rowFetch(deps, row)(path, NAMED_READ)
    if (!res.ok) {
      const why = await refusalText(res)
      return { error: `無法讀取「${row.label}」的畫面 (HTTP ${res.status})${why ? `：${why}` : ''}` }
    }
    const data = (await res.json()) as { screen?: { text?: unknown; pending?: unknown } }
    const screen = data?.screen ?? {}
    if (typeof screen.text === 'string') return { text: screen.text, attempt }
    if (screen.pending !== true) return { error: `「${row.label}」的終端畫面目前無法讀取` }
    if (attempt < SCREEN_READ_ATTEMPTS) await deps.sleep(SCREEN_READ_INTERVAL_MS)
  }
  return { error: `「${row.label}」的畫面擷取逾時，請稍後再試` }
}

export async function sessionScreen(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  const screen = await readScreen(deps, row)
  if ('error' in screen) {
    logs.push({ level: 'error', text: screen.error })
    return { error: screen.error }
  }
  const current = row.state === 'waiting' && !row.menu ? await readQuestionRow(deps, row) : row
  const question = 'error' in current ? { question_error: current.error } : current.menu && current.choices?.length ? questionRoute(current) : {}
  const { error: _routeError, message_delivered: _sent, answered: _answered, ...questionFields } = question
  const tail = screenTail(screen.text)
  logs.push({
    level: 'info',
    text: `成功讀取「${row.label}」畫面（第 ${screen.attempt} 次讀取，提供最後 ${tail ? tail.split('\n').length : 0} 行）`,
  })
  return {
    session_id: row.id,
    label: row.label,
    assistant: row.assistant,
    state: row.state,
    recent_screen_text: tail,
    ...questionFields,
    ...(tail ? {} : { note: '終端畫面目前是空白的' }),
  }
}

/** The rows of a waiting Session's screen that carry its question. */
export const WAITING_SCREEN_LINES = 15

export async function githubChanges(deps: ToolDeps, args: Record<string, unknown>): Promise<unknown> {
  const selected = deps.selectedReadTarget
  const previous = !selected && args.adjust_previous === true ? deps.githubReport?.previous : undefined
  const exact = selected ?? previous
  if (args.adjust_previous === true && !exact) return { error: 'copilot_github_no_previous_report', meaning: 'There is no previous GitHub report in this call. Ask for a GitHub report with the desired dates.' }
  const origin = deps.githubReport?.origin
  const current = deps.screen?.() ?? (origin ? { ids: [origin.id], machine: origin.machine } : undefined)
  if (!exact && !current) return { error: 'copilot_github_session_required', meaning: 'Open or choose the Session whose GitHub repository you want.' }
  const dates = githubReportRange(selected?.githubPeriod ? { period: selected.githubPeriod } : args, new Date((deps.now?.() ?? Date.now() / 1000) * 1000))
  if (!dates) return { error: 'copilot_github_invalid_dates', meaning: 'Ask for a clear, valid date range.' }
  const inventory = await readRows(deps)
  if ('error' in inventory) return inventory
  const currentRows = current?.machine ? inventory.rows.filter(row => !row.machine || row.machine === current.machine) : inventory.rows
  const row = exact
    ? uniqueSessionID(inventory.rows, exact.id)
    : rowOnScreen(currentRows, current?.ids ?? null)
  const ambiguous = row && !exact && !current?.ids.includes(row.id) && currentRows.filter(other => sid(other) === sid(row)).length !== 1
  if (!row || !row.conversation || ambiguous || !uniqueSessionID(inventory.rows, row.id) || (exact && !sameReference(exact, row))) {
    return { error: 'copilot_github_session_changed', meaning: 'The current Session could not be verified. Open or choose it again.' }
  }
  deps.githubReport?.remember({ id: row.id, label: row.label, machine: row.machine, conversation: row.conversation })
  const query = new URLSearchParams({ session: sid(row), conversation: row.conversation, range: dates.range })
  if (dates.range === 'dates') {
    query.set('since', dates.since)
    query.set('until', dates.until)
  }
  return observedRead(deps, 'read_github_changes', row, async nested => {
    const response = await rowFetch(nested, row)(`${GITHUB_CHANGES_PATH}?${query}`, { signal: nested.operationSignal })
    const body: Record<string, unknown> = await response.json().catch(() => ({}))
    if (!response.ok) {
      const refusal = copilotRefusal(body, response.status)
      return { error: refusal.code, meaning: refusal.message || (response.status === 501 || COPILOT_MACHINE_LACKS.has(refusal.code) ? 'Update Clawdline on the Session machine to use GitHub reports.' : 'GitHub history could not be read.'), label: row.label }
    }
    if (typeof body.repository !== 'string' || !Array.isArray(body.commits)) {
      return { error: 'copilot_github_unavailable', label: row.label }
    }
    return {
      ...body, session_id: row.id, label: row.label,
      ...(dates.range === 'dates' ? { local_dates: { from: dates.from, through: dates.through } } : {}),
    }
  })
}

export async function sessionUpdates(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const target = wanted.trim() || deps.focus?.get() || ''
  if (!target) return { error: '沒有正在討論的 Session：先問使用者是哪一個，或填 session_id', candidates: read.rows.map((r) => ({ id: r.id, label: r.label })) }
  const found = await resolveRead(deps, read.rows, target)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  const mark = deps.marks?.get(markKey(row))
  const fetchRow = rowFetch(deps, row)
  // Newest page first, then older ones, until the entry the last report ended on is found.
  let entries: Record<string, unknown>[] = []
  let before: number | undefined
  let found_ = false
  for (let pages = 0; pages < UPDATE_PAGES; pages++) {
    const res = await fetchRow(`/v1/transcript?session=${encodeURIComponent(sid(row))}${before ? `&before=${before}` : ''}`, NAMED_READ)
    if (!res.ok) {
      if (pages === 0) {
        const error = `無法讀取「${row.label}」的紀錄 (HTTP ${res.status})${(await refusalText(res)) ? `：${await refusalText(res)}` : ''}`
        logs.push({ level: 'error', text: error })
        return { error }
      }
      break
    }
    const page = (await res.json()) as { entries?: unknown; nextBefore?: unknown }
    const got = (Array.isArray(page.entries) ? page.entries : []).filter((e): e is Record<string, unknown> => !!e && typeof e === 'object')
    entries = [...got, ...entries]
    if (!mark) break
    const at = entries.findIndex((e) => isMarked(e, mark))
    if (at >= 0) {
      entries = entries.slice(at + 1)
      found_ = true
      break
    }
    // An entry older than the mark is past it: the marked entry itself is gone from the record.
    if (mark.at && got.length && (Number(got[0].at) || Infinity) < mark.at) {
      entries = entries.filter((e) => (Number(e.at) || 0) > (mark.at ?? 0))
      found_ = true
      break
    }
    const next = Number(page.nextBefore)
    if (!next) break
    before = next
  }
  const newest = entries.length ? entries[entries.length - 1] : undefined
  const updates = activityOf(entries)
  markReported(deps, row, newest)
  logs.push({ level: 'info', text: say(`Read ${updates.length} records of "${row.label}" since the last report`, `讀了「${row.label}」上次匯報之後的 ${updates.length} 筆紀錄`) })
  return {
    session_id: row.id,
    label: row.label,
    state: waits(row) ? 'needs_you' : row.state,
    ...(mark ? {} : { first_report: true }),
    ...(mark && !found_ ? { partial: true } : {}),
    ...(updates.length ? { updates } : { nothing_new: true }),
    ...(row.question ? { question: row.question } : {}),
    ...(row.options?.length ? { options: row.options } : {}),
    ...(row.notes ? { notes: row.notes } : {}),
  }
}

export async function sessionRecap(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  deps.focus?.set(found.row.id)
  const written = await machineRecap(deps, logs, found.row)
  if (written) return written
  return recapForRow(deps, logs, found.row)
}

/** The list as the call's opening context, so the first question needs no tool. */
export async function sessionsSnapshot(deps: ToolDeps): Promise<string> {
  const logs: ToolLog[] = []
  const list = await listSessions(deps, logs)
  if (!list || typeof list !== 'object' || 'error' in (list as object)) return ''
  return snapshotSection(list as Record<string, unknown>)
}

export async function sessionSummary(deps: ToolDeps, logs: ToolLog[], wanted: string, fresh = false): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  const now = (deps.now ?? (() => Math.floor(Date.now() / 1000)))()
  const [transcript, progress, recap] = await Promise.all([
    readSessionTranscript(deps, row), boardProgress(deps, row), forkedRecap(deps, logs, row, fresh),
  ])
  const lastReply = 'entries' in transcript ? latestOf(transcript.entries, ACTIVITY_TEXT_CHARS) : ''
  const out = {
    session_id: row.id,
    label: row.label,
    ...(row.project ? { project: row.project } : {}),
    assistant: row.assistant,
    state: row.state,
    work_state: row.work_state,
    ...recapFields(recap, now, true),
    ...(progress ? { progress } : {}),
    ...(row.delivered ? { delivered_summary: row.delivered } : {}),
    ...(whenPhrase(row.delivered_at, now) ? { delivered_when: whenPhrase(row.delivered_at, now) } : {}),
    ...(lastReply ? { last_reply: lastReply } : {}),
    ...('transcript_status' in transcript ? transcript : {}),
    ...(workingFor(row.working_since, now) && row.state === 'working' ? { working_for: workingFor(row.working_since, now) } : {}),
    ...(row.question ? { question: row.question } : {}),
    ...(row.choices?.length ? { options: row.choices.map((c) => `${c.n}. ${c.label}`), expected_question: menuFingerprint(row.menu as unknown as Parameters<typeof menuFingerprint>[0]) } : row.options?.length ? { options: row.options } : {}),
    ...(row.notes ? { notes: row.notes } : {}),
    ...(!row.delivered && !lastReply && !recap ? { note: '這個 Session 沒有交付摘要也讀不到回覆，可改用 get_session_screen 看畫面' } : {}),
  }
  logs.push({ level: 'info', text: say(`Read the summary of "${row.label}"${row.delivered ? ' (with its delivery summary)' : ''}`, `成功讀取「${row.label}」摘要${row.delivered ? '（含交付摘要）' : ''}`) })
  return out
}

function asksForLatestOriginal(text: string): boolean {
  const latest = /(?:最新|最近|最後|最后)(?:的)?(?:一[則则條条]|那[則则條条])?\s*(?:訊息|消息|回覆|回复|回答|原文|分析結果|分析结果)|\b(?:latest|most recent|last) (?:message|reply|response|analysis|findings|results)\b/i
  const synthesis = /比較|比较|對照|对照|核對|核对|綜合|综合|多[則则條条]|幾[則则條条]|審查者|审查者|\b(?:compare|cross-check|verify|synthesi[sz]e|reviewer|several|multiple)\b/i
  return latest.test(text) && !synthesis.test(text)
}

export async function explainReply(deps: ToolDeps, logs: ToolLog[], wanted: string, replyCount = 1, question = '', analyze = false): Promise<unknown> {
  if (!Number.isInteger(replyCount) || replyCount < 1 || replyCount > RECENT_REPLIES) return { error: 'voice_reply_count_invalid', maximum: RECENT_REPLIES }
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  const heard = deps.heard?.().trim()
  const requested = question.trim() || heard || 'Explain the conclusions, reasons, tradeoffs and decisions in these recent replies.'
  const latestOnly = !deps.selectedReadTarget && asksForLatestOriginal(heard || requested)
  const count = latestOnly ? 1 : replyCount
  let analysisError: string | undefined
  if (!latestOnly && (deps.selectedReadTarget?.analyze ?? analyze) && deps.analyzeQuestion) {
    const analysis = await observedRead(deps,'analyze_session_question',row,()=>deps.analyzeQuestion!(row,requested,count))
    if (analysis) {
      if (analysis.error === 'copilot_question_unusable' || analysis.error === 'copilot_question_failed') analysisError = analysis.error
      else return { session_id: row.id, label: row.label, state: row.state, user_question: requested, ...analysis }
    }
  }

  const res = await rowFetch(deps, row)(`/v1/transcript?session=${encodeURIComponent(sid(row))}`, NAMED_READ)
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `無法讀取「${row.label}」的回覆 (HTTP ${res.status})${why ? `：${why}` : ''}`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const page = (await res.json()) as { entries?: unknown; nextBefore?: number }
  let list = Array.isArray(page.entries) ? page.entries : []
  let before = Number(page.nextBefore) || 0
  let readFailed = false
  // Older pages are fetched only for an explicit detailed read, never at call start.
  const enough = () => list.filter(e => e && typeof e === 'object' && (e as Record<string, unknown>).role === 'assistant' && str((e as Record<string, unknown>).text).trim()).length >= count
  for (let n = 1; n < RECAP_PAGES && before > 0; n++) {
    if (enough() && list.slice(0, list.findIndex(e => e && typeof e === 'object' && (e as Record<string, unknown>).role === 'assistant')).some(e => e && typeof e === 'object' && (e as Record<string, unknown>).role === 'user')) break
    const older = await rowFetch(deps, row)(`/v1/transcript?session=${encodeURIComponent(sid(row))}&before=${before}`, NAMED_READ)
    if (!older.ok) { readFailed = true; break }
    const data = await older.json() as { entries?: unknown; nextBefore?: number }
    list = [...(Array.isArray(data.entries) ? data.entries : []), ...list]
    const next = Number(data.nextBefore) || 0
    if (next >= before) { readFailed = true; break }
    before = next
  }
  const replies: { reply: string; asked?: string; at?: number; truncated?: boolean }[] = []
  for (let i = 0; i < list.length; i++) {
    const e = list[i] as Record<string, unknown> | null
    if (!e || e.role !== 'assistant' || !str(e.text).trim()) continue
    const text = plainScreenText(str(e.text)).trim()
    let asked = ''
    for (let j = i - 1; j >= 0; j--) {
      const preceding = list[j] as Record<string, unknown> | null
      const words = preceding?.role === 'user' ? personWords(str(preceding.text)) : ''
      if (words) { asked = clipKeepingLines(plainScreenText(words), REPLY_CHARS); break }
    }
    replies.push({ reply: clipKeepingLines(text, REPLY_CHARS), ...(asked ? { asked } : {}), ...(Number(e.at) ? { at: Number(e.at) } : {}), ...(text.length > REPLY_CHARS ? { truncated: true } : {}) })
  }
  const refreshed = await readRows(deps)
  if ('error' in refreshed) return { error: 'voice_reply_identity_unavailable' }
  const current = uniqueSessionID(refreshed.rows, row.id)
  if (!current || !sameReference(row, current)) return { error: 'voice_session_identity_changed' }
  const selected = replies.slice(-count)
  const last = selected.at(-1)
  const reply = last?.reply ?? ''
  const asked = last?.asked ?? ''
  if (!reply) {
    logs.push({ level: 'error', text: say(`No reply of "${row.label}" could be read`, `「${row.label}」讀不到回覆`) })
    return { session_id: row.id, label: row.label, state: row.state, note: '這個 Session 讀不到最後一則回覆，可改用 get_session_screen 看畫面' }
  }
  const truncated = selected.some(entry => entry.truncated)
  logs.push({ level: 'info', text: say(`Read the last reply of "${row.label}" (${reply.length} characters)`, `成功讀取「${row.label}」最後一則回覆（${reply.length} 字）`) })
  return {
    session_id: row.id,
    label: row.label,
    assistant: row.assistant,
    state: row.state,
    ...(asked ? { asked } : {}),
    reply,
    replies: selected,
    user_question: clipKeepingLines(requested, REPLY_CHARS),
    ...(analysisError ? { analysis_error: analysisError } : {}),
    source: { machine: row.machine, session_id: row.id, conversation: row.conversation },
    requested_replies: count,
    read_replies: selected.length,
    coverage: { complete: selected.length === count && selected.every(entry => !!entry.asked) && !truncated && !readFailed, older_available: before > 0, read_failed: readFailed },
    ...(truncated ? { reply_truncated: true } : {}),
    ...(row.question ? { question: row.question } : {}),
    ...(row.options?.length ? { options: row.options } : {}),
    ...(row.delivered ? { delivered_summary: row.delivered } : {}),
  }
}

export async function sessionActivity(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  const found = await resolveRead(deps, read.rows, wanted)
  if ('error' in found) {
    logs.push({ level: 'error', text: found.error })
    return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
  }
  const { row } = found
  deps.focus?.set(row.id)
  const res = await rowFetch(deps, row)(`/v1/transcript?session=${encodeURIComponent(sid(row))}`, NAMED_READ)
  if (!res.ok) {
    const why = await refusalText(res)
    const error = `無法讀取「${row.label}」的工作紀錄 (HTTP ${res.status})${why ? `：${why}` : ''}`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  const data = (await res.json()) as { entries?: unknown }
  const activity = activityOf(data?.entries)
  const lastReport = (() => {
    const entries = Array.isArray(data?.entries) ? data.entries : []
    for (let i = entries.length - 1; i >= 0; i--) {
      const e = entries[i] as Record<string, unknown> | null
      if (e && e.role === 'assistant' && str(e.text).trim()) return clip(plainScreenText(str(e.text)), ACTIVITY_TEXT_CHARS)
    }
    return ''
  })()
  logs.push({ level: 'info', text: say(`Read the activity of "${row.label}" (${activity.length} records)`, `成功讀取「${row.label}」工作紀錄（${activity.length} 筆）`) })
  // A Session that waits on the person shows its question on the screen (an
  // approval menu, a choice), not in its transcript.
  let waiting: { waiting_screen_text?: string } = {}
  if (row.state === 'waiting' || row.work_state === 'waiting') {
    const screen = await readScreen(deps, row)
    if (!('error' in screen)) waiting = { waiting_screen_text: screenTail(screen.text, WAITING_SCREEN_LINES) }
  }
  return {
    session_id: row.id,
    label: row.label,
    assistant: row.assistant,
    state: row.state,
    work_state: row.work_state,
    ...(lastReport ? { last_report: lastReport } : {}),
    recent_activity: activity,
    ...waiting,
    ...(activity.length ? {} : { note: '這個 Session 目前沒有可讀的工作紀錄，可改用 get_session_screen 看終端畫面' }),
  }
}

/** How many Sessions' notes one ask reads when none is named. */
export const NOTES_SESSIONS = 6

export async function sessionNotes(deps: ToolDeps, logs: ToolLog[], wanted: string): Promise<unknown> {
  const read = await readRows(deps)
  if ('error' in read) {
    logs.push({ level: 'error', text: read.error })
    return { error: read.error }
  }
  let rows: CopilotSessionRow[]
  if (wanted.trim()) {
    const found = await resolveRead(deps, read.rows, wanted)
    if ('error' in found) {
      logs.push({ level: 'error', text: found.error })
      return { error: found.error, candidates: found.candidates ?? read.rows.map((r) => ({ id: r.id, label: r.label })), ...('many' in found ? { many: true } : {}) }
    }
    rows = [found.row]
  } else {
    rows = read.rows.filter((r) => r.notes).slice(0, NOTES_SESSIONS)
  }
  return notesForRows(deps, logs, rows, !!wanted.trim())
}

export async function notesForRows(deps:ToolDeps,logs:ToolLog[],rows:CopilotSessionRow[],specific=false):Promise<unknown>{return observedRead(deps,'read_session_notes',rows.length===1?rows[0]:undefined,nested=>notesForRowsValue(nested,logs,rows,specific))}
async function notesForRowsValue(deps: ToolDeps, logs: ToolLog[], rows: CopilotSessionRow[], specific = false): Promise<unknown> {
  const out: { session_id: string; label: string; notes: unknown[] }[] = []
  for (const row of rows) {
    if (!row.conversation) continue
    const res = await rowFetch(deps, row)(`/v1/work/v2/human-interventions/${encodeURIComponent(`conversation:${row.conversation}`)}`, NAMED_READ)
    if (!res.ok) return { error: `Unable to read Session notes (HTTP ${res.status}): ${await refusalText(res)}` }
    const body = (await res.json()) as { rows?: unknown }
    const notes = (Array.isArray(body.rows) ? body.rows : [])
      .filter((n): n is Record<string, unknown> => !!n && typeof n === 'object')
      .filter((n) => n.resolved_at == null && n.withdrawn !== true && n.kind !== 'secret')
      .map((n) => ({
        kind: str(n.kind),
        from: str(n.source_label),
        title: str(n.title),
        summary: str(n.summary),
        action: str(n.action),
        reason: str(n.reason),
        ...(str(n.detail) ? { detail: clip(plainScreenText(str(n.detail)), ACTIVITY_TEXT_CHARS) } : {}),
        ...(Array.isArray(n.options) && n.options.length
          ? { replies: n.options.map((o) => (o && typeof o === 'object' ? str((o as { label?: unknown }).label) : '')).filter(Boolean) } : {}),
      }))
    if (notes.length) out.push({ session_id: row.id, label: row.label, notes })
  }
  const count = out.reduce((n, s) => n + s.notes.length, 0)
  logs.push({ level: 'info', text: say(`Read ${count} open notes`, `讀到 ${count} 張還沒處理的便條`) })
  return count ? { sessions: out } : { note: specific ? '這個 Session 沒有還沒處理的便條' : '沒有 Session 留下還沒處理的便條' }
}
