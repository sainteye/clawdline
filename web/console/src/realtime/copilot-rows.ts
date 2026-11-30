/** The voice copilot's view of Session rows: the tool dependencies, reading and resolving which Session a call means, and its question and closeability. */
import type { CallOrigin } from './copilot-instructions.js'
import type { GitHubPreset } from './copilot-github-changes.js'
import type { HelpSection } from './copilot-help.js'
import type { Icon } from '@clawdline/contract'
import { LIST_GOAL_CHARS, clip, plainScreenText, say, str } from './copilot-text.ts'
import type { OperationObserver } from './copilot-history.js'
import type { SessionBoardTarget } from '../session/SessionBoards.js'
import { projectName, relativeSession, sameReference, sessionNamePosition, type SessionReference, type SpokenReference } from './copilot-reports.ts'
import { UNOPENED_MACHINE_HEADER, UNOPENED_READ_HEADER } from '../cloud/unopened-read.ts'
import { listSeparator } from '../punctuation.ts'
import { menuFingerprint } from '../session/fingerprint.ts'


/** Every content read names its Session on purpose: the copilot is opened inside another one. */
export const NAMED_READ: RequestInit = { headers: { [UNOPENED_READ_HEADER]: "1" } }

/** A row's id on its own machine: the copilot's id is that id with its machine beside it. */
export function sid(row: Pick<CopilotSessionRow, 'id' | 'session'>): string {
  return row.session ?? row.id
}

/** `deps.fetch`, addressed to the machine a row is on when the page shows every machine. */
export function rowFetch(deps: Pick<ToolDeps, 'fetch'>, row: Pick<CopilotSessionRow, 'machine'>): ToolDeps['fetch'] {
  if (!row.machine) return deps.fetch
  return (path, init) => deps.fetch(path, { ...init, headers: { ...(init?.headers as Record<string, string> | undefined), [UNOPENED_MACHINE_HEADER]: row.machine! } })
}

export type ToolLogLevel = 'info' | 'tool' | 'error'

export interface ToolLog {
  level: ToolLogLevel
  text: string
}

export interface ToolDeps {
  boardTargets?:()=>readonly SessionBoardTarget[]
  observe?:OperationObserver
  readFailed?:()=>void
  operationParent?:string
  operationSource?:'tool'|'background'
  operationSignal?:AbortSignal


  /**
   * The machine's dispatch records, read to tell dispatched children from
   * main Sessions (`dispatchedChildren`). Absent, every row is a Session.
   */
  tasks?: () => Promise<Response>
  /** Call-local read identity. It is never authority for a mutation. */
  spokenReference?: (text:string)=>SpokenReference|undefined
  onRead?: (ref:SessionReference)=>void
  /** Demand-only question analysis on the Session machine; undefined on older daemons. */
  analyzeQuestion?: (row: CopilotSessionRow, question: string, replies: number) => Promise<Record<string, unknown> | undefined>
  /** Exact identity selected in the call menu; a reused terminal must not redirect a read. */
  selectedReadTarget?:SessionReference & { analyze?: boolean; githubPeriod?: GitHubPreset }
  /** Only the application establishes the current and previous GitHub report targets. */
  githubReport?: { origin?: CallOrigin; previous?: SessionReference; remember: (ref: SessionReference) => void }
  summaryAttentionFirst?:boolean
  summaryLimit?:number
  summaryTargets?:readonly SessionReference[]
  summaryExclude?:readonly string[]
  /** A prepared group member can be narrated while other reads continue. */
  progress?: (value: string) => Promise<void>
  fetch: (input: string, init?: RequestInit) => Promise<Response>
  sleep: (ms: number) => Promise<void>
  /** A fresh key per send, so a retried POST is the same send to the machine. */
  newRequestID?: () => string
  /** Unix seconds; how long ago is said from this. */
  now?: () => number
  /** The machine's prepared briefing for this call, when it has one (`copilot-briefing`). */
  briefing?: () => Promise<string | null>
  /**
   * When the machine writes Session recaps (docs/session-recaps.md): "off",
   * "background" (written ahead, read from the rows) or "on_demand" (written
   * when a tool asks). Absent is off.
   */
  recapMode?: () => string
  /** Opens one Session on the page the call runs in; true once it is on screen. */
  openSession?: (id: string, machine?: string, reference?: string) => Promise<boolean>
  /** Shows a saved title on this page at once (`titleSavedOnThisPage`). */
  titleSaved?: (id: string, machine: string | undefined, title: string) => void
  /** The machines a new Session can be started on, as the page knows them. */
  machines?: () => Promise<{ id: string; name: string; online: boolean; current: boolean }[]>
  /** The Session this call is talking about: the one on screen, or the last one a tool read, opened or acted on. */
  focus?: { get(): string | undefined; set(id: string): void }
  /** The Session open on this page now: its address's ids, and the machine an every-machine address names. */
  screen?: () => { ids: readonly string[]; machine?: string } | undefined
  /** Where the copilot last reported each Session up to (`get_session_updates`); kept by this browser. */
  marks?: { get(key: string): UpdateMark | undefined; set(key: string, mark: UpdateMark): void }
  /** The user guide's sections a question is about (`copilot-help.ts`); loaded only when asked. */
  help?: () => Promise<HelpSection[]>
  /** Opens a Project's Dev Stack tab on this page (`copilot-open.ts`). */
  devstack?: (place: { id: string; label: string }) => Promise<boolean>
  /** Every machine's Session rows, on a page that shows them all; null elsewhere. */
  fleet?: () => Promise<CopilotFleetRow[] | {error:string} | null>
  /**
   * The Decision API: which Session the person's own words point at, judged
   * by a text model on the machine from the whole list. Asked only when a read
   * names no Session by its id or whole name (`resolveRead`).
   */
  /** `current` is the Session the copilot already chose by its exact id or name, if any. */
  decide?: (said: string, sessions: DecisionSession[], current?: string) => Promise<SessionDecision>
  /** The person's own words for the Session in the current tool call (`said`). */
  said?: string
  /** What the person last said in the call, as transcribed: the words the Decision API judges first. */
  heard?: () => string
  /**
   * Opens a Session on the page the call runs in and its Snippet / Playbook
   * sheet, optionally starting a Playbook there (`session/snippets-request.ts`).
   * Resolves with what the sheet made of it.
   */
  snippets?: (sessionID: string, request: { tab: 'snippet' | 'playbook'; playbook?: string; start?: boolean }, machine?: string) => Promise<string>
  /** This call's speed and answer length now, and a way to change them for this call and the next. */
  delivery?: () => { speed: string; brief: boolean }
  adjust?: (change: { speed?: string; brief?: boolean }) => Promise<{ saved: boolean }>
  /** This call's own state: how it is carried, how long it has lasted and what it has cost so far. */
  callStatus?: () => CallStatus
  /** Ends this call once the copilot has said goodbye (`end_call`). */
  endCall?: () => void
}

/** What `get_call_status` reads of the call in progress. */
export interface CallStatus {
  engine: 'realtime' | 'live'
  model: string
  /** Seconds since the call connected. */
  seconds: number
  /** What the call has cost so far, in US dollars, at the rates the cost line uses. */
  usd: number
  /** False when a response's model has no rate here: the dollars are then a floor. */
  priced: boolean
}

export interface ToolResult {
  output: string
  logs: ToolLog[]
}

/** The last transcript entry a report covered: its id when the record has one, and its time. */
export interface UpdateMark { id?: string; at?: number; text?: string; saved: number }

export interface CopilotSessionRow {
  id: string
  label: string
  assistant: string
  state: string
  work_state: string
  person_needed?: boolean
  execution?: string
  /** The Project's spoken name: its repository folder (`project_key`, else `cwd`). */
  project?: string
  icon?: Icon
  /** Unix seconds, when present. */
  working_since?: number
  last_activity_at?: number
  question?: string
  options?: string[]
  /**
   * The Session's own assistant's plain recap of its conversation, from a fork
   * of it (`recap`, docs/session-recaps.md); `current` when nothing was said since.
   */
  recap?: { text: string; detail?: string; at: number; current: boolean }
  /** The Session's own words for its last delivery (`clawdline session report --summary`). */
  delivered?: string
  delivered_at?: number
  /** The waiting question as the machine sent it, which a press must name (`fingerprint.ts`). */
  menu?: Record<string, unknown>
  /** The numbered options of that question. */
  choices?: { n: number; label: string }[]
  /** Unresolved notes the Session's agents left for the person (`attention_count`). */
  notes?: number
  /** Whether the machine says the Session can be closed now, and the reading that says so. */
  closeable?: string
  closeVersion?: string
  closeReasons?: string[]
  /** The conversation the notes belong to (`sessionId`). */
  conversation?: string
  /** On a page showing every machine: the Session's own id on its machine, and that machine. */
  session?: string
  machine?: string
  machineName?: string
  /**
   * A dispatched child's root: the Session that asked for it, as this list
   * names it. Reports leave children out and say how many there are.
   */
  parent?: string
}

/** One Session of a page that shows every machine (`CopilotFleetRow`, cloud/CloudGate.tsx). */
export interface CopilotFleetRow { machine: string; machineName: string; row: Record<string, unknown> }

/**
 * Every machine's rows as the copilot's own. Tool IDs encode the stable machine
 * and Session identities separately; display names can repeat or change.
 */
export function fleetRowsOf(fleet: readonly CopilotFleetRow[]): CopilotSessionRow[] {
  const machines = new Set(fleet.map((f) => f.machine))
  const many = machines.size > 1
  const out: CopilotSessionRow[] = []
  for (const f of fleet) {
    if (!f.machine.trim()) continue
    const [row] = rowsOf({ sessions: [f.row] })
    if (!row) continue
    const name = f.machineName || f.machine
    out.push({
      ...row,
      id: `fleet:${encodeURIComponent(f.machine)}:${encodeURIComponent(row.id)}`,
      session: row.id,
      ...(row.parent ? { parent: `fleet:${encodeURIComponent(f.machine)}:${encodeURIComponent(row.parent)}` } : {}),
      machine: f.machine,
      machineName: name,
      // The machine in full-width parentheses, written as escapes.
      ...(many ? { label: `${row.label}\uff08${name}\uff09` } : {}),
    })
  }
  return out
}

export function rowsOf(data: unknown): CopilotSessionRow[] {
  const raw = data && typeof data === 'object' ? (data as { sessions?: unknown }).sessions : null
  if (!Array.isArray(raw)) return []
  return raw
    .filter((s): s is Record<string, unknown> => !!s && typeof s === 'object' && !!str((s as Record<string, unknown>).id))
    .map((s) => {
      const row: CopilotSessionRow = {
        id: str(s.id),
        label: str(s.label) || str(s.title) || str(s.assistant) || str(s.id),
        assistant: str(s.assistant),
        state: str(s.state),
        work_state: str(s.work_state),
        ...(s.work_person_needed === true ? { person_needed: true } : {}),
        ...(str(s.execution_generation) ? { execution: str(s.execution_generation) } : {}),
        // A Cloud status projection names a child's root on the row itself.
        ...(str(s.parent_session_id) && str(s.parent_session_id) !== str(s.id) ? { parent: str(s.parent_session_id) } : {}),
      }
      const project = projectName(str(s.project_key) || str(s.cwd))
      if (project) row.project = project
      if (s.icon && typeof s.icon === 'object') row.icon = s.icon as Icon
      if (typeof s.working_since === 'number' && s.working_since > 0) row.working_since = s.working_since
      const activity = s.activity as { at?: unknown; known?: unknown } | undefined
      if (activity && activity.known === true && typeof activity.at === 'number') row.last_activity_at = activity.at
      const disposition = s.disposition as { title?: unknown; receiptAt?: unknown } | undefined
      if (disposition && str(disposition.title).trim()) {
        row.delivered = plainScreenText(str(disposition.title)).trim()
        if (typeof disposition.receiptAt === 'number') row.delivered_at = disposition.receiptAt
      }
      const recap = s.recap as { text?: unknown; detail?: unknown; at?: unknown; current?: unknown } | undefined
      if (recap && typeof recap === 'object' && str(recap.text).trim()) {
        row.recap = { text: str(recap.text).trim(), at: typeof recap.at === 'number' ? recap.at : 0, current: recap.current === true,
          ...(str(recap.detail).trim() ? { detail: str(recap.detail).trim() } : {}) }
      }
      if (typeof s.attention_count === 'number' && s.attention_count > 0) row.notes = s.attention_count
      const close = s.closeability as { state?: unknown; version?: unknown; reasons?: unknown } | undefined
      if (close && typeof close === 'object') {
        row.closeable = str(close.state)
        if (str(close.version)) row.closeVersion = str(close.version)
        row.closeReasons = closeReasonCodes(close.reasons)
      }
      if (str(s.sessionId)) row.conversation = str(s.sessionId)
      const menu = s.menu as { question?: unknown; options?: unknown } | undefined
      if (menu && typeof menu === 'object') {
        row.menu = menu as Record<string, unknown>
        if (Array.isArray(menu.options)) {
          row.choices = menu.options
            .filter((o): o is { n: number; label?: unknown } => !!o && typeof o === 'object' && typeof (o as { n?: unknown }).n === 'number' && (o as { can?: unknown }).can !== false)
            .map((o) => ({ n: o.n, label: plainScreenText(str(o.label)) }))
        }
        if (str(menu.question)) row.question = plainScreenText(str(menu.question))
        if (Array.isArray(menu.options)) {
          row.options = menu.options
            .map((o) => (o && typeof o === 'object' ? plainScreenText(str((o as { label?: unknown }).label)) : ''))
            .filter(Boolean)
            .slice(0, 6)
        }
      }
      return row
    })
}

export async function refusalText(res: Response): Promise<string> {
  try {
    const body = (await res.json()) as { error?: unknown; message?: unknown }
    const err = body?.error
    if (err && typeof err === 'object') {
      const e = err as { message?: unknown; code?: unknown }
      return str(e.message) || str(e.code)
    }
    return str(err) || str(body?.message)
  } catch {
    // refusal-ok: a refusal without a JSON body is still reported by its HTTP status.
    return ''
  }
}

export async function readRows(deps:ToolDeps):Promise<{rows:CopilotSessionRow[]}|{error:string}>{return observedRead(deps,'read_session_directory',undefined,nested=>readRowsValue(nested))}
async function readRowsValue(deps: ToolDeps): Promise<{ rows: CopilotSessionRow[] } | { error: string }> {
  // A page showing every machine hands its whole list over, each row with its
  // machine: on 2026-11-12 a phone on 所有機器 heard about one Linux Session
  // only, because /v1/sessions there is the one reading machine's list.
  const fleet = deps.fleet ? await deps.fleet().catch(() => null) : null
  if (fleet) return Array.isArray(fleet) ? { rows: fleetRowsOf(fleet) } : fleet
  const [res, tasks] = await Promise.all([deps.fetch('/v1/sessions'), dispatchedChildren(deps)])
  if (!res.ok) {
    const why = await refusalText(res)
    return { error: `查詢 Sessions 失敗 (HTTP ${res.status})${why ? `：${why}` : ''}` }
  }
  const rows = rowsOf(await res.json())
  // The local list does not name children; the dispatch records do, as the
  // console's own list nests them (`groupUnderRoots`, session/order.ts).
  const here = new Set(rows.map((r) => r.id))
  for (const row of rows) {
    const root = tasks.get(row.id)
    if (!row.parent && root && root !== row.id && here.has(root)) row.parent = root
  }
  return { rows }
}

/**
 * Each dispatched child's terminal and its root's, from the machine's task
 * records. Unreadable records leave every row a Session of its own.
 */
async function dispatchedChildren(deps: ToolDeps): Promise<Map<string, string>> {
  const out = new Map<string, string>()
  try {
    if (!deps.tasks) return out
    const res = await deps.tasks()
    if (!res.ok) return out
    const body = (await res.json()) as { tasks?: unknown }
    for (const t of Array.isArray(body?.tasks) ? body.tasks : []) {
      const task = (t ?? {}) as { child?: { terminalId?: unknown }; root?: { terminalId?: unknown } }
      const kid = str(task.child?.terminalId), root = str(task.root?.terminalId)
      if (kid && root) out.set(kid, root)
    }
  } catch {
    // refusal-ok: without the task records children are listed as ordinary Sessions, as before.
  }
  return out
}

/** A dispatched child whose root is in the same list. */
export function isChild(row: CopilotSessionRow, rows: readonly CopilotSessionRow[]): boolean {
  return !!row.parent && rows.some((r) => r.id === row.parent)
}

/** Even a model-selected ID must identify exactly one row. */
export function uniqueSessionID(rows: readonly CopilotSessionRow[], id: string): CopilotSessionRow | undefined {
  const matches = rows.filter((r) => r.id === id)
  return matches.length === 1 ? matches[0] : undefined
}

/** Resolve an ID, pane shorthand or whole label without guessing between rows. */
/**
 * The rows an id names: the tool id, a pane id without its sign ("2" for
 * "%2", never a position in the list), or the raw id on its own machine of
 * the Session under discussion. A call placed from a Session on 所有機器 was
 * told that Session's raw id ("%2") while the tools list it as
 * `fleet:<machine>:%252`; on 2026-11-13 three sends were refused for it
 * and the person was asked to confirm the same message three times. Only
 * the focused row is matched that way, so a raw id never picks a machine.
 */
function rowsByID(rows: readonly CopilotSessionRow[], w: string, focus?: string): CopilotSessionRow[] {
  let byId = rows.filter((r) => r.id === w)
  if (!byId.length && /^\d+$/.test(w)) byId = rows.filter((r) => r.id === `%${w}`)
  if (!byId.length && focus) {
    const raw = /^\d+$/.test(w) ? `%${w}` : w
    const focused = rows.filter((r) => r.id === focus)
    if (focused.length === 1 && focused[0].session && focused[0].session !== focused[0].id && focused[0].session === raw) byId = focused
  }
  return byId
}

export function resolveSession(
  rows: readonly CopilotSessionRow[],
  wanted: string,
  focus?: string,
): { row: CopilotSessionRow } | { error: string; candidates?: { id: string; label: string; state?: string }[] } {
  const w = wanted.trim()
  if (!w) return { error: '沒有指定要看哪一個 Session' }
  const byId = rowsByID(rows, w, focus)
  if (byId.length === 1) return { row: byId[0] }
  const lower = w.toLowerCase()
  const exact = rows.filter((r) => r.label.toLowerCase() === lower)
  if (!byId.length && exact.length === 1 && uniqueSessionID(rows, exact[0].id)) return { row: exact[0] }
  // Anything else is the copilot's to match, not this code's: it hears
  // "TimeTree 相關的" for "[Task] Foyer 每日 TimeTree 日程整理", which no
  // substring rule does. It gets every Session and picks an id itself.
  return {
    error: rows.length
      ? `沒有 id 或名稱剛好是「${w}」的 Session。從下面的 Sessions 依使用者的意思挑出 id 再查；真的沒有相符的才說找不到`
      : `目前沒有任何 Session`,
    candidates: rows.map((r) => ({ id: r.id, label: r.label, state: r.state })),
  }
}

/** Whether a sentence means the Session the person is in: 「我這個 Session」, 「現在所在的」, "this session". */
export function isHere(text: string): boolean {
  return /(?:這個|这个)\s*(?:session|工作階段|工作阶段)|我(?:現在|现在|目前)?(?:所在)?的?(?:這個|这个)|(?:現在|现在|目前)(?:所在|在)?的?(?:這個|这个)|(?:所在|開著|开着|正在看)的(?:這個|这个)?\s*session|\bthis session\b|\bthe (?:session|one) I(?:'m| am) (?:in|on|looking at)\b/i.test(text)
}

/**
 * Whether a sentence asks about what "he/it" said, found or suggested: the
 * Session already being talked about. A bare 「它」 next to a description
 * (「登入那個，它怎樣」) is still decided on; 「其他」, 「他們」 and a denial point elsewhere.
 */
export function pointsBack(text: string): boolean {
  if (/(?:不是|不要|別|别|\bnot\b)/i.test(text)) return false
  if (/^(?:[嗯好那，、,。\s]+)?(?:(?:好|查好|處理好|完成|找到)了[嗎吗沒没]|(?:有|出)結果了[嗎吗沒没])\p{P}*$/iu.test(text)) return true
  if (/^(?:那\s*)?(?:現在|现在|目前|最新|最近)(?:的)?(?:狀況|状况|進度|进度|訊息|消息|結果|结果)(?:呢|怎麼樣|怎么样|是什麼|是什么)?\p{P}*$/u.test(text)) return true
  if (/^(?:is it (?:ready|done)(?: yet)?|any updates?(?: yet)?|what(?:'s| is) the latest)\p{P}*$/iu.test(text)) return true
  if (/(?<![其吉])[他她它祂](?:的)?(?:最新|最近)(?:的)?(?:分析|結果|结果|數據|数据|進度|进度|狀況|状况|訊息|消息|回覆|回复|回答)|\b(?:its|his|her) (?:latest|most recent) (?:analysis|findings|results|numbers|update|status|message|reply|response)\b/i.test(text)) return true
  return /(?<![其吉])[他她它祂](?![們们])(?:剛剛|剛才|刚刚|刚才|最後|最后|之前|一開始|一开始)?(?:說|说|講|讲|提|建議|建议|發現|发现|找到|認為|认为|覺得|觉得|問|问|要我|推薦|推荐|的(?:結論|结论|建議|建议|原因|發現|发现|修正|修改|做法|方法|意思|說法|说法|回覆|回复|回答|問題|问题|計畫|计划|下一步))|\bwhat (?:did|does|is) (?:it|she|he) (?:say|said|suggest|find|found|recommend|mean|want|propose|saying|suggesting|asking)|\b(?:its|his|her) (?:conclusion|suggestion|fix|reason|answer|reply|plan|finding)/i.test(text)
}

/** One Session as the Decision API is shown it. */
export interface DecisionSession { id: string; label: string; state: string; assistant: string; delivered?: string; question?: string }

/** What the Decision API decided: one id, or the few it could not tell apart. */
export interface SessionDecision { id?: string; candidates?: string[]; many?: boolean }

/**
 * A read's Session. An id or a whole name is taken as it is; any other words
 * go to the Decision API with every Session, and only an id it names from the
 * list is used. Without a decision the copilot gets every Session to choose
 * from, as before (`resolveSession`). Writes never come here (`resolveForWrite`).
 */
export async function resolveRead(
  deps: Pick<ToolDeps, 'decide' | 'said' | 'heard' | 'spokenReference' | 'onRead' | 'focus' | 'screen' | 'selectedReadTarget' | 'observe' | 'operationParent'>,
  rows: readonly CopilotSessionRow[],
  wanted: string,
): Promise<ReturnType<typeof resolveSession>> {
  const finish=(result:ReturnType<typeof resolveSession>)=>{if('row' in result)deps.onRead?.({id:result.row.id,label:result.row.label,machine:result.row.machine,conversation:result.row.conversation});return result}
  if (deps.selectedReadTarget) {
    const target = deps.selectedReadTarget
    const row = uniqueSessionID(rows, target.id)
    if (!row || !sameReference(target, row)) return { error: 'voice_session_identity_changed' }
    if (!wanted || wanted === target.id || wanted === target.label || wanted === row.label) return finish({ row })
    return { error: 'voice_question_target_mismatch' }
  }
  const direct = resolveSession(rows, wanted, deps.focus?.get())
  // The person's words decide when there are any: measured live, the voice
  // model filled in a wrong id itself (「做衣服圖片的那個」 read as another
  // Session), and asked for the person's words it handed over its own pick
  // of a label instead. So the transcribed sentence comes first.
  const asked = (deps.heard?.() ?? '').trim() || (deps.said ?? '').trim() || ('row' in direct ? '' : wanted.trim())
  // A whole name actually spoken by the person is stronger than a new guess.
  const named=rows.filter(row=>sessionNamePosition(asked,row.label)>=0)
  if(!/(?:不是|不要|別|别|\bnot\b)/i.test(asked)&&named.length===1&&uniqueSessionID(rows,named[0].id))return finish({row:named[0]})
  const denied=/(?:不是|不要|別|别|\bnot\b)/i.test(asked)
  // Where the person is and what the call is about are the program's facts,
  // not a guess by the copilot or the Decision API (2026-11-13).
  const focused=()=>{const id=deps.focus?.get();return id?uniqueSessionID(rows,id):undefined}
  if(!denied&&isHere(asked)){
    const screen=deps.screen?.()
    // A row from this machine's own list names no machine.
    const shown=screen?rowOnScreen(screen.machine?rows.filter(r=>!r.machine||r.machine===screen.machine):rows,screen.ids):undefined
    const row=(shown?uniqueSessionID(rows,shown.id):undefined)??focused()
    if(row)return finish({row})
  }
  const spoken=deps.spokenReference?.(asked)
  if(spoken || relativeSession(asked)!==undefined){
    const row=spoken?.target?uniqueSessionID(rows,spoken.target.id):undefined
    if(row&&spoken?.target&&sameReference(spoken.target,row))return finish({row})
    return {error:'voice_session_reference_unresolved',candidates:(spoken?.candidates??[]).map(ref=>({id:ref.id,label:ref.label})),meaning:'The spoken position has no verified current Session. Ask which name the person means. Never replace it with a guessed Session.'} as ReturnType<typeof resolveSession>
  }
  // A follow-up that names its Session only by a pronoun (「請問他說的修正法」)
  // is about the Session the copilot is already reading. On 2026-11-13 the
  // Decision API matched that sentence's 「修正」 to another Session whose
  // delivery said 已修正, and the person heard a third Session's fix.
  if (pointsBack(asked)) {
    const row = focused() ?? ('row' in direct ? direct.row : undefined)
    if (row) return finish({ row })
  }
  if (!asked || !deps.decide || rows.length === 0) return finish(direct)
  let decided: SessionDecision
  const observation=deps.observe?.({name:'resolve_session_reference',source:'background',parent:deps.operationParent})
  try {
    decided = await deps.decide!(asked, rows.map((r) => ({
      id: r.id, label: r.label, state: r.state, assistant: r.assistant,
      ...(r.delivered ? { delivered: clip(r.delivered, LIST_GOAL_CHARS) } : {}),
      ...(r.question ? { question: clip(r.question, LIST_GOAL_CHARS) } : {}),
    })), focused()?.id ?? ('row' in direct ? direct.row.id : undefined))
    observation?.end({outcome:'done'})
  } catch {
    // refusal-ok: without a decision the copilot still gets every Session and chooses itself.
    observation?.end({outcome:'failed'})
    return finish(direct)
  }
  const near = (decided.candidates ?? []).map((id) => uniqueSessionID(rows, id)).filter((r): r is CopilotSessionRow => !!r)
  // A lone candidate is the decision: asking "is it this one?" about the only
  // match was said to the person as "not found".
  const row = (decided.id ? uniqueSessionID(rows, decided.id) : undefined) ?? (near.length === 1 ? near[0] : undefined)
  if (row) return finish({ row })
  // Words that point nowhere ("它") leave the copilot's own choice standing,
  // and so does a question about several Sessions read one at a time.
  if ('row' in direct && (near.length === 0 || near.includes(direct.row) || decided.many)) return finish(direct)
  if (near.length && decided.many) {
    // Asked about several at once (「他們做了什麼」): every one is read, not
    // put back to the person as a choice. On 2026-11-12 such a question was
    // answered with "which one do you mean?".
    return {
      error: `使用者問的是這幾個 Session：${near.map((r) => r.label).join('、')}。不要問他要哪一個：改呼叫 get_sessions_summary（選對應的範圍），或對每一個用它的 id 各呼叫一次這個工具，再一起回答`,
      candidates: near.map((r) => ({ id: r.id, label: r.label, state: r.state })),
      many: true,
    } as ReturnType<typeof resolveSession>
  }
  if (near.length) {
    return {
      error: `「${wanted}」可能是：${near.map((r) => r.label).join('、')}。唸出這幾個名稱，問使用者是哪一個`,
      candidates: near.map((r) => ({ id: r.id, label: r.label, state: r.state })),
    }
  }
  return finish(direct)
}

/**
 * Tells the call which Session the person now has open on screen, without
 * asking for a reply: "it" and "this one" mean that Session from now on.
 */
export function screenFocusEvent(row: Pick<CopilotSessionRow, 'id' | 'label'>): Record<string, unknown> {
  return { type: 'conversation.item.create', item: { type: 'message', role: 'system', content: [{ type: 'input_text',
    text: `使用者現在畫面上打開的是 Session「${row.label}」（session_id ${row.id}，原樣照填）。之後使用者說「它」「這個」「這個 Session」，指的就是它；問進展時用 get_session_updates 讀它。不用回應這則訊息。` }] } }
}

/** The Session a page's address names among `rows`: its own id, or its id on its machine. */
export function rowOnScreen(rows: readonly CopilotSessionRow[], wanted: readonly string[] | null): CopilotSessionRow | undefined {
  if (!wanted?.length) return undefined
  for (const id of wanted) {
    const row = rows.find((r) => r.id === id) ?? rows.find((r) => r.session === id)
    if (row) return row
  }
  return undefined
}

/**
 * The one Session a write names: its id (or a pane id without its sign) or
 * its whole name, never an assistant type or part of a name, which read
 * tools accept. A message once went to the wrong Session (2026-11-12).
 */
export function resolveForWrite(rows: readonly CopilotSessionRow[], wanted: string, focus?: string): { row: CopilotSessionRow } | { error: string; candidates: { id: string; label: string }[] } {
  const w = wanted.trim()
  const candidates = rows.map((r) => ({ id: r.id, label: r.label }))
  const byId = rowsByID(rows, w, focus)
  if (byId.length === 1) return { row: byId[0] }
  const byName = rows.filter((r) => r.label.trim().toLowerCase() === w.toLowerCase())
  if (!byId.length && byName.length === 1 && uniqueSessionID(rows, byName[0].id)) return { row: byName[0] }
  return { error: `「${w}」不是一個明確的 Session；送出、回答或關閉要用清單裡的 id 或完整名稱`, candidates }
}

/** A menu is answered by its fingerprint, never by pasting approval into it. */
export function questionRoute(row: CopilotSessionRow): Record<string, unknown> {
  const available = !!row.menu && !!row.choices?.length
  return {
    error: 'session_asking', session_id: row.id, session_label: row.label,
    message_delivered: false, answered: false,
    ...(available ? { next_tool: 'answer_session_question', question: row.question ?? '',
      options: row.choices!.map(c => `${c.n}. ${c.label}`),
      expected_question: menuFingerprint(row.menu as unknown as Parameters<typeof menuFingerprint>[0]),
    } : { next_tool: 'get_session_screen', question_unavailable: true }),
    meaning: say('Nothing was typed. Match the person’s explicit decision to one current option and use answer_session_question. If the intended option is ambiguous, ask once. Never retry the message under this dialog.', '沒有鍵入文字。請將使用者明確的決定對應到目前唯一的選項，再用 answer_session_question 回答；無法唯一對應時才問一次。不要在這個選單下重送文字。'),
  }
}

/** The fleet directory deliberately omits menu content. Ask only this Session's
 * machine for a current rich row; never fall back to another machine or execution. */
export async function readQuestionRow(deps:ToolDeps,row:CopilotSessionRow):Promise<CopilotSessionRow|{error:string}>{return observedRead(deps,'read_session_question',row,nested=>readQuestionRowValue(nested,row))}
async function readQuestionRowValue(deps: ToolDeps, row: CopilotSessionRow): Promise<CopilotSessionRow | { error: string }> {
  const fetchRow = rowFetch(deps, row)
  const response = await fetchRow(`/v1/sessions?look=${encodeURIComponent(sid(row))}`, NAMED_READ)
  if (!response.ok) return { error: `voice_question_unavailable: ${await refusalText(response)}` }
  const answer = await response.json() as { row?: { session?: unknown }; sessions?: unknown }
  // Cloud returns the rich row inside its receipt; the display list deliberately
  // omits menus for unopened Sessions. Re-reading that list cannot recover it.
  const carried = answer?.row?.session
  let rows = rowsOf(carried ? { sessions: [carried] } : answer)
  // An older Cloud machine acknowledges the read without carrying its row.
  // Read its published snapshot once; a completed missing menu is not pending.
  if (!carried && !rows.length && !Array.isArray(answer?.sessions)) {
    const fallback = await fetchRow('/v1/sessions', NAMED_READ)
    if (!fallback.ok) return { error: 'voice_question_unavailable' }
    rows = rowsOf(await fallback.json())
  }
  const current = uniqueSessionID(rows, sid(row))
  if (current) {
    if (row.conversation && current.conversation !== row.conversation || row.execution && current.execution !== row.execution)
      return { error: 'voice_session_identity_changed' }
    if (current.menu && current.choices?.length) return { ...current, id: row.id, label: row.label, session: row.session, machine: row.machine }
  }
  return { error: 'voice_question_unavailable' }
}

/** What the daemon's closeability reasons mean aloud. */
const CLOSE_REASONS: Record<string, [string, string]> = {
  terminal_working: ['it is still working', '它還在工作'],
  terminal_waiting_you: ['it is waiting for your answer', '它還在等你回答'],
  terminal_unreadable: ['the machine could not read its terminal state', '機器讀不到它的終端狀態'],
  session_identity_unbound: ['the machine could not identify its conversation', '機器還認不出它是哪個對話'],
  session_identity_ambiguous: ['the machine could not identify a unique Session execution', '機器無法核對唯一的 Session 執行身分'],
  session_inventory_missing: ['the machine has no Session inventory yet', '機器還沒有 Session 清單的掃描結果'],
  session_inventory_stale: ['the latest Session scan is stale or incomplete', '最新的 Session 清單掃描已過期或尚未完成'],
  obligation_list_unreadable: ['the machine could not read its outstanding obligations', '機器讀不到它尚未結清的責任'],
  session_work_unreadable: ['the machine could not read its Board items or to-dos', '機器讀不到它的看板項目或待辦'],
  own_records_unreadable: ['the machine could not read its task or coordination records', '機器讀不到它的任務或協調紀錄'],
  own_task_unfinished: ['its own task is unfinished', '它負責的任務尚未完成'],
  live_descendant_task: ['a child Session is still working', '有子 Session 還在工作'],
  task_without_result: ['a finished task has yet to return its result', '有已完成的任務尚未回傳成果'],
  pending_landing_owned: ['a delivery still needs to be landed or closed out', '有交付尚未落地或結案'],
  coordination_wait_owned: ['another Session is waiting for it to release work', '有其他 Session 在等它釋放工作'],
  coordination_wait_waiting: ['it is waiting for another Session to release work', '它在等其他 Session 釋放工作'],
  open_handoff: ['a handoff is still open', '有交接尚未完成'],
  completion_undelivered: ['a completion message has yet to be acknowledged', '有完成通知尚未確認'],
  owed_decision: ['a decision is still pending', '有決定尚未作出'],
  dirty_isolated_worktree: ['a task worktree has uncommitted changes', '有任務工作樹還有未提交的修改'],
  touched_claims_without_closure: ['changed files still need to be landed or closed out', '有修改的檔案尚未落地或結案'],
  board_item_unstarted: ['it owns a Board item that has yet to start', '它負責的看板項目尚未開始'],
  board_item_open: ['it owns an unfinished Board item', '它負責的看板項目尚未完成'],
  session_todo_open: ['it has an unfinished to-do', '它還有待辦未完成'],
  dispatch_todo_open: ['it has an unfinished dispatch to-do', '它還有派工待辦未完成'],
  wait: ['a coordination wait is still open', '有協調等待尚未結束'],
  landing: ['a delivery still needs to be landed', '有交付尚未落地'],
  handoff: ['a handoff is still open', '有交接尚未完成'],
  succession: ['a machine role handover is unfinished', '有機器角色交接尚未完成'],
  assignment: ['an assignment is still pending', '有指派尚未結案'],
  deadletter: ['a completion message has yet to be acknowledged', '有完成通知尚未確認'],
  review: ['a delivery is awaiting independent review', '有交付正在等待獨立審查'],
}

export function closeReasonCodes(reasons: unknown): string[] {
  if (!Array.isArray(reasons)) return []
  return reasons.map((r) => str(r && typeof r === 'object' ? (r as { code?: unknown }).code : r)).filter(Boolean)
}

export function closeReasonText(reasons: string[]): string {
  const messages = reasons.map(code => Object.hasOwn(CLOSE_REASONS, code)
    ? say(...CLOSE_REASONS[code]!)
    : say(`the machine reported an unfamiliar reason (${code})`, `機器回報了無法辨識的原因（${code}）`))
  return [...new Set(messages)].join(listSeparator())
}

/** Semantic child reads share the invocation parent and never repeat work to observe it. */
export async function observedRead<T>(deps:ToolDeps,name:string,row:CopilotSessionRow|undefined,run:(nested:ToolDeps)=>Promise<T>):Promise<T>{
 const span=deps.observe?.({name,source:'background',parent:deps.operationParent,...(row?{target:row.label}:{})})
 try{
  let failed=false,cancelled=false,httpStatus:number|undefined
  const result=await run({...deps,readFailed:()=>{failed=true;deps.readFailed?.()},operationParent:span?.id??deps.operationParent,fetch:async(path,init)=>{
   try{const response=await deps.fetch(path,init);if(!response.ok){failed=true;httpStatus=response.status}return response}
   catch(error){failed=true;cancelled=init?.signal?.aborted===true;throw error}
  }})
  const value=result as {error?:unknown;analysis_error?:unknown;source_fallback?:unknown;reused?:boolean}|undefined
  const fallback = value?.analysis_error && Array.isArray(value.source_fallback) && value.source_fallback.length > 0
  const interrupted = cancelled || deps.operationSignal?.aborted || value?.error === 'copilot_question_superseded'
  span?.end({outcome:interrupted?'cancelled':failed||value?.error?'failed':fallback?'fallback':value?.analysis_error?'failed':value?.reused?'cached':result===undefined?'unavailable':'done', ...(httpStatus ? {http_status:httpStatus} : {})})
  return result
 }catch(error){span?.end({outcome:error instanceof Error&&error.name==='AbortError'?'cancelled':'failed'});throw error}
}
