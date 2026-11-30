/** Session recaps for the voice copilot: the transcript story, the machine's recap and Board progress. */
import { ACTIVITY_TEXT_CHARS, REPORT_COMMAND, clip, pageLanguage, personWords, plainScreenText, say, str, whenPhrase } from './copilot-text.ts'
import { NAMED_READ, observedRead, refusalText, rowFetch, sid, type CopilotSessionRow, type ToolDeps, type ToolLog, type UpdateMark } from './copilot-rows.ts'
import { UNOPENED_READ_HEADER } from '../cloud/unopened-read.ts'


/** How far back a recap reads: pages of the transcript, and what it keeps of them. */
export const RECAP_PAGES = 5
export const RECAP_REQUESTS = 12
export const RECAP_DELIVERIES = 12
export const RECAP_TEXT_CHARS = 280

export interface RecapRead {
  requests: { text: string; at?: number }[]
  deliveries: { text: string; at?: number }[]
  lastReply: string
  /** Unix seconds of the last reply, when the record says. */
  lastReplyAt?: number
  pages: number
  complete: boolean
  /** The newest entry read, where a report of this recap ends. */
  newest?: Record<string, unknown>
}

/**
 * Reads a Session's conversation from its newest page back, at most
 * RECAP_PAGES pages, and keeps what the person asked for and what the
 * Session reported delivering, oldest first.
 */
export async function readRecap(deps: ToolDeps, at: string | Pick<CopilotSessionRow, 'id' | 'session' | 'machine'>): Promise<RecapRead | { error: string; status: number }> {
  const id = typeof at === 'string' ? at : sid(at)
  const fetchRow = typeof at === 'string' ? deps.fetch : rowFetch(deps, at)
  const requests: RecapRead['requests'] = []
  const deliveries: RecapRead['deliveries'] = []
  let lastReply = ''
  let lastReplyAt: number | undefined
  let before: number | undefined
  let pages = 0
  let complete = false
  let newest: Record<string, unknown> | undefined
  while (pages < RECAP_PAGES) {
    const path = `/v1/transcript?session=${encodeURIComponent(id)}${before ? `&before=${before}` : ''}`
    const res = await fetchRow(path, NAMED_READ)
    if (!res.ok) {
      if (pages === 0) return { error: (await refusalText(res)) || `HTTP ${res.status}`, status: res.status }
      break
    }
    const page = (await res.json()) as { entries?: unknown; nextBefore?: unknown }
    pages++
    const entries = Array.isArray(page.entries) ? page.entries : []
    if (pages === 1 && entries.length && entries[entries.length - 1] && typeof entries[entries.length - 1] === 'object') newest = entries[entries.length - 1] as Record<string, unknown>
    const pageRequests: RecapRead['requests'] = []
    const pageDeliveries: RecapRead['deliveries'] = []
    for (const raw of entries) {
      const e = raw as Record<string, unknown> | null
      if (!e) continue
      const text = str(e.text)
      const at = Number(e.at) || undefined
      if (e.role === 'user') {
        const words = personWords(text)
        if (words) pageRequests.push({ text: clip(plainScreenText(words), RECAP_TEXT_CHARS), ...(at ? { at } : {}) })
      } else if (e.role === 'tool') {
        const m = REPORT_COMMAND.exec(text)
        const summary = m ? (m[1] ?? m[2] ?? '').replace(/\\(.)/g, '$1') : ''
        if (summary.trim()) pageDeliveries.push({ text: clip(summary, RECAP_TEXT_CHARS), ...(at ? { at } : {}) })
      }
    }
    if (pages === 1) {
      for (let i = entries.length - 1; i >= 0; i--) {
        const e = entries[i] as Record<string, unknown> | null
        if (e && e.role === 'assistant' && str(e.text).trim()) { lastReply = clip(plainScreenText(str(e.text)), ACTIVITY_TEXT_CHARS); lastReplyAt = Number(e.at) || undefined; break }
      }
    }
    // Pages arrive newest first; each page's own entries are oldest first.
    requests.unshift(...pageRequests)
    deliveries.unshift(...pageDeliveries)
    const next = Number(page.nextBefore)
    if (!next || (before !== undefined && next >= before)) { complete = true; break }
    before = next
  }
  // The newest are the ones worth keeping when there are too many; the first request is the goal.
  const keptRequests = requests.length > RECAP_REQUESTS ? [requests[0], ...requests.slice(-(RECAP_REQUESTS - 1))] : requests
  return { requests: keptRequests, deliveries: deliveries.slice(-RECAP_DELIVERIES), lastReply, ...(lastReplyAt ? { lastReplyAt } : {}), pages, complete, ...(newest ? { newest } : {}) }
}

/** Which Session a report mark belongs to: its conversation when known, so a reused pane is a new one. */
export function markKey(row: CopilotSessionRow): string {
  return `${row.machine ?? ''}|${row.conversation || sid(row)}`
}

function markOf(e: Record<string, unknown>): UpdateMark {
  const id = str(e.id)
  const at = Number(e.at) || undefined
  return { ...(id ? { id } : {}), ...(at ? { at } : {}), ...(!id ? { text: str(e.text).slice(0, 80) } : {}), saved: Date.now() }
}

/** Whether entry `e` is the one the mark names. */
export function isMarked(e: Record<string, unknown>, mark: UpdateMark): boolean {
  if (mark.id) return str(e.id) === mark.id
  return (Number(e.at) || undefined) === mark.at && str(e.text).slice(0, 80) === (mark.text ?? '')
}

/** Records that the copilot reported `row` up to its newest entry. */
export function markReported(deps: ToolDeps, row: CopilotSessionRow, newest: Record<string, unknown> | undefined) {
  if (newest) deps.marks?.set(markKey(row), markOf(newest))
}

/** How long the machine may take to read a whole Session and write its recap. */
export const MACHINE_RECAP_MS = 30_000

/** A Session recap as a tool hands it on: its words and when they were written. */
export interface SpokenRecap { reused?:boolean; text: string; detail?: string; at: number; current: boolean }

/** How long the copilot waits for a recap the machine writes now (`maxSessionRecapWait`). */
export const FORKED_RECAP_MS = 50_000

/**
 * How old a recap the machine already wrote in the background may be and
 * still be read as it is. On 2026-11-15 a call's report of four working
 * Sessions took 20-22 s, every one waiting for a fresh fork that the
 * machine wrote one after another, while the Session list already carried
 * recaps a few minutes old (the background refreshes working ones every 10
 * minutes). An older or missing one is still written now.
 */
export const KEPT_RECAP_SECONDS = 1800

/**
 * How old a recap may be when the person asks for the latest one ("最新",
 * "強制更新"): the person set five minutes on 2026-11-15. Older ones are
 * written now.
 */
export const FRESH_RECAP_SECONDS = 300

/**
 * A Session's recap for a tool (docs/session-recaps.md). A current one on the
 * row is used as it is. Otherwise, when the machine writes recaps, it is asked
 * for one: it forks the Session's conversation now, or answers with the one it
 * kept when nothing was said since. A stale recap on the row is better than
 * none when the machine cannot write a new one in time.
 */
export async function forkedRecap(deps:ToolDeps,logs:ToolLog[],row:CopilotSessionRow,fresh=false):Promise<SpokenRecap|undefined>{return observedRead(deps,'read_session_summary',row,nested=>forkedRecapValue(nested,logs,row,fresh))}
async function forkedRecapValue(deps: ToolDeps, logs: ToolLog[], row: CopilotSessionRow, fresh = false): Promise<SpokenRecap | undefined> {
  if (row.recap?.current) return deps.observe?{...row.recap,reused:true}:row.recap
  const mode = deps.recapMode?.() ?? 'off'
  if (mode !== 'on_demand' && mode !== 'background') return deps.observe&&row.recap?{...row.recap,reused:true}:row.recap
  // A recent background recap is read at once; its age goes with it (`recapFields`).
  // Asked for the latest, only one at most FRESH_RECAP_SECONDS old is.
  const now = (deps.now ?? (() => Math.floor(Date.now() / 1000)))()
  const keep = fresh ? FRESH_RECAP_SECONDS : mode === 'background' ? KEPT_RECAP_SECONDS : 0
  if (row.recap && row.recap.at > 0 && now - row.recap.at <= keep) return deps.observe?{...row.recap,reused:true}:row.recap
  let res: Response
  try {
    res = await rowFetch(deps, row)('/v1/voice/copilot-recap', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))(), [UNOPENED_READ_HEADER]: '1' },
      body: JSON.stringify({ session: sid(row), fork: true }),
      signal: AbortSignal.timeout(FORKED_RECAP_MS),
    })
  } catch {
    // refusal-ok: without a new recap the tool still answers from the row and the record.
    logs.push({ level: 'info', text: say(`"${row.label}" did not write a recap in time`, `「${row.label}」沒有及時寫好摘要`) })
    return row.recap
  }
  if (!res.ok) {
    const why = await refusalText(res)
    logs.push({ level: 'info', text: say(`"${row.label}" did not write a recap (HTTP ${res.status}${why ? `: ${why}` : ''})`, `「${row.label}」沒有寫摘要（HTTP ${res.status}${why ? `：${why}` : ''}）`) })
    return row.recap
  }
  const body = (await res.json().catch(() => null)) as { recap?: unknown; detail?: unknown; at?: unknown; current?: unknown; model?:unknown } | null
  const text = str(body?.recap).trim()
  if (!text) {deps.readFailed?.();return row.recap}
  logs.push({ level: 'info', text: say(`Read the recap "${row.label}" wrote of itself`, `讀了「${row.label}」自己寫的摘要`) })
  return { text, ...(deps.observe?{reused:body?.model==='kept'}:{}), at: typeof body?.at === 'number' ? body.at : 0, current: body?.current === true, ...(str(body?.detail).trim() ? { detail: str(body?.detail).trim() } : {}) }
}

/**
 * A recap's fields in a tool result: its words, how long ago they were written
 * when that is not now, and — for a tool about one Session or a report — the
 * fuller account (`recap_detail`) that answers "what has it finished, what do
 * I need to decide".
 */
export function recapFields(recap: SpokenRecap | undefined, now: number, detail = false): Record<string, unknown> {
  if (!recap) return {}
  const written = recap.at > 0 && recap.at <= now ? whenPhrase(recap.at, now) : ''
  return { recap: recap.text, ...(detail && recap.detail ? { recap_detail: recap.detail } : {}), ...(!recap.current && written ? { recap_written: written } : {}) }
}

/**
 * The machine's own recap of a Session (`POST /v1/voice/copilot-recap`): it
 * reads every request, reply and report with when it happened, and the
 * Session's Board steps as they are now, and a text model on its key writes
 * what to say. Undefined when the machine cannot (no key, an older daemon, a
 * slow answer), and the call reads the record itself.
 */
export async function machineRecap(deps:ToolDeps,logs:ToolLog[],row:CopilotSessionRow):Promise<Record<string,unknown>|undefined>{return observedRead(deps,'read_session_history',row,nested=>machineRecapValue(nested,logs,row))}
async function machineRecapValue(deps: ToolDeps, logs: ToolLog[], row: CopilotSessionRow): Promise<Record<string, unknown> | undefined> {
  let res: Response
  try {
    res = await rowFetch(deps, row)('/v1/voice/copilot-recap', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': (deps.newRequestID ?? (() => crypto.randomUUID()))(), [UNOPENED_READ_HEADER]: '1' },
      // The recap is spoken in the console's language, as the call is.
      body: JSON.stringify({ session: sid(row), ...(row.conversation ? { conversation: row.conversation } : {}), ...(pageLanguage() ? { language: pageLanguage() } : {}) }),
      signal: AbortSignal.timeout(MACHINE_RECAP_MS),
    })
  } catch {
    // refusal-ok: a slow or unreachable recap leaves the call's own read of the record.
    logs.push({ level: 'info', text: say(`The machine did not recap "${row.label}" in time; the copilot reads it itself`, `機器沒有及時整理「${row.label}」的經過，改由副駕駛自己讀`) })
    return undefined
  }
  if (!res.ok) {
    logs.push({ level: 'info', text: say(`The machine did not recap "${row.label}" (HTTP ${res.status}${(await refusalText(res)) ? `: ${await refusalText(res)}` : ''}); the copilot reads it itself`, `機器沒有整理「${row.label}」的經過（HTTP ${res.status}${(await refusalText(res)) ? `：${await refusalText(res)}` : ''}），改由副駕駛自己讀`) })
    return undefined
  }
  const body = (await res.json().catch(() => null)) as { recap?: unknown; progress?: unknown; complete?: unknown } | null
  const recap = str(body?.recap).trim()
  if (!recap) return undefined
  const progress = spokenProgress(body?.progress)
  logs.push({ level: 'info', text: say(`The machine recapped "${row.label}"`, `機器整理好「${row.label}」的經過`) })
  return {
    session_id: row.id,
    label: row.label,
    assistant: row.assistant,
    state: row.state,
    recap,
    ...(progress ? { progress } : {}),
    ...(row.question ? { question: row.question } : {}),
    ...(body?.complete === false ? { note: '更早的經過沒有讀到' } : {}),
  }
}

/** Board progress as the call is shown it: counts read just now, or undefined when there is none. */
export function spokenProgress(raw: unknown): Record<string, unknown> | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const p = raw as Record<string, unknown>
  const total = Number(p.total_steps) || 0
  const done = Number(p.done_steps) || 0
  const todosDone = Number(p.todos_done) || 0
  const todosOpen = Number(p.todos_open) || 0
  if (!total && !todosDone && !todosOpen) return undefined
  const cards = Array.isArray(p.cards) ? p.cards.filter((c): c is Record<string, unknown> => !!c && typeof c === 'object') : []
  return {
    read: '剛剛從看板讀到的現況',
    ...(total ? { done_steps: done, total_steps: total, remaining_steps: Math.max(0, total - done) } : {}),
    ...(todosDone || todosOpen ? { todos_done: todosDone, todos_open: todosOpen } : {}),
    ...(cards.length ? { cards: cards.map((c) => ({ title: str(c.title), done_steps: Number(c.done_steps) || 0, total_steps: Number(c.total_steps) || 0 })) } : {}),
  }
}

/**
 * Board progress read in the browser from the Session's to-dos, counted as
 * the Board counts: cancelled steps are not steps. Undefined when the read
 * fails or the Session has nothing on the Board.
 */
export async function boardProgress(deps:ToolDeps,row:CopilotSessionRow):Promise<Record<string,unknown>|undefined>{return observedRead(deps,'read_session_progress',row,nested=>boardProgressValue(nested,row))}
async function boardProgressValue(deps: ToolDeps, row: CopilotSessionRow): Promise<Record<string, unknown> | undefined> {
  const target = row.conversation ? `conversation:${row.conversation}` : sid(row)
  try {
    const res = await rowFetch(deps, row)(`/v1/work/v2/session-todos/${encodeURIComponent(target)}`, NAMED_READ)
    if (!res.ok) return undefined
    return spokenProgress(progressOfTodos(await res.json()))
  } catch {
    // refusal-ok: a Session's summary still says what its record says without the Board's count.
    deps.readFailed?.()
    return undefined
  }
}

/** The Board's step and to-do counts in one Session's to-do page. */
export function progressOfTodos(page: unknown): Record<string, unknown> {
  const p = (page && typeof page === 'object' ? page : {}) as Record<string, unknown>
  const items = Array.isArray(p.assigned_items) ? p.assigned_items : []
  const todos = Array.isArray(p.direct_todos) ? p.direct_todos : []
  let done = 0
  let total = 0
  const cards = items.map((raw) => {
    const item = (raw ?? {}) as Record<string, unknown>
    const steps = Array.isArray(item.steps) ? item.steps as Record<string, unknown>[] : []
    let d = 0
    let t = 0
    for (const s of steps) {
      if (s?.status === 'cancelled' || s?.cancelled_at) continue
      t++
      if (s?.status === 'done' || s?.done === true) d++
    }
    done += d
    total += t
    return { title: str(item.title), done_steps: d, total_steps: t }
  })
  let todosDone = 0
  for (const td of todos) if ((td as Record<string, unknown> | null)?.completed_at) todosDone++
  return { cards, done_steps: done, total_steps: total, todos_done: todosDone, todos_open: todos.length - todosDone }
}

export async function recapForRow(deps: ToolDeps, logs: ToolLog[], row: CopilotSessionRow): Promise<unknown> {
  const recap = await readRecap(deps, row)
  if ('error' in recap) {
    const error = `無法讀取「${row.label}」的工作紀錄 (HTTP ${recap.status})：${recap.error}`
    logs.push({ level: 'error', text: error })
    return { error }
  }
  // A recap told to the person is a report: "what happened since" starts after it.
  markReported(deps, row, recap.newest)
  const now = (deps.now ?? (() => Math.floor(Date.now() / 1000)))()
  const progress = await boardProgress(deps, row)
  // A delivery's own count may be hours old: each one says when it was written.
  const dated = (d: { text: string; at?: number }) => (whenPhrase(d.at, now) ? { when: whenPhrase(d.at, now), text: d.text } : { text: d.text })
  logs.push({ level: 'info', text: say(`Read the story of "${row.label}": ${recap.requests.length} requests, ${recap.deliveries.length} deliveries (${recap.pages} pages read)`, `成功讀取「${row.label}」經過：${recap.requests.length} 個交代、${recap.deliveries.length} 次交付（讀了 ${recap.pages} 頁）`) })
  return {
    session_id: row.id,
    label: row.label,
    assistant: row.assistant,
    state: row.state,
    requests: recap.requests.map((r) => r.text),
    deliveries: recap.deliveries.map(dated),
    ...(row.delivered && !recap.deliveries.some((d) => d.text === row.delivered) ? { latest_delivery: row.delivered } : {}),
    ...(recap.lastReply ? { last_reply: recap.lastReply } : {}),
    ...(whenPhrase(recap.lastReplyAt, now) ? { last_reply_when: whenPhrase(recap.lastReplyAt, now) } : {}),
    ...(progress ? { progress } : {}),
    ...(row.question ? { question: row.question } : {}),
    ...(recap.complete ? {} : { note: '這個 Session 很長，只讀了最近的部分；更早的經過沒有包含在內' }),
  }
}
