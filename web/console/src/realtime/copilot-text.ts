/** Pure text helpers for the voice copilot's tools: terminal captures, spoken times, transcript excerpts and log lines. */


/** The tail of a screen the model is given: enough for a prompt and its last output. */
export const SCREEN_TAIL_LINES = 40

// CSI sequences (colour, cursor), OSC sequences (titles, links) and the lone
// two-byte escapes a terminal capture can carry.
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]/g

/** The words of a painted terminal capture. */
export function plainScreenText(text: string): string {
  return text
    .replace(ANSI, '')
    .replace(/\r/g, '')
    .split('\n')
    .map((line) => line.replace(/\s+$/, ''))
    .join('\n')
}

/** The last `n` lines of a screen, with the blank rows under the prompt dropped. */
export function screenTail(text: string, n = SCREEN_TAIL_LINES): string {
  const lines = plainScreenText(text).split('\n')
  while (lines.length && lines[lines.length - 1] === '') lines.pop()
  return lines.slice(-n).join('\n')
}

export function str(value: unknown): string {
  return typeof value === 'string' ? value : ''
}
export const LIST_LATEST_CHARS = 300
export const LIST_GOAL_CHARS = 200

/**
 * When something happened, as a person says it: 剛剛, 12 分鐘前, 3 小時前,
 * 昨天 18:20, 11/9 14:30. Prepared here so the copilot never reads out a
 * count of minutes (2026-11-12: "1440 分鐘").
 */
export function whenPhrase(at: number | undefined, now: number, zone?: string): string | undefined {
  if (!at || !now || at > now + 60) return undefined
  const seconds = Math.max(0, now - at)
  if (seconds < 90) return '剛剛'
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes} 分鐘前`
  const parts = (t: number) => {
    const f = new Intl.DateTimeFormat('en-CA', { timeZone: zone, year: 'numeric', month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    const o = Object.fromEntries(f.formatToParts(new Date(t * 1000)).map((p) => [p.type, p.value]))
    return { day: `${o.year}-${o.month}-${o.day}`, month: Number(o.month), date: Number(o.day), clock: `${o.hour}:${o.minute}` }
  }
  const then = parts(at), today = parts(now), yesterday = parts(now - 86400)
  if (then.day === today.day) return `${Math.round(minutes / 60)} 小時前`
  if (then.day === yesterday.day) return `昨天 ${then.clock}`
  return `${then.month}/${then.date} ${then.clock}`
}

/** How long something has gone on, as a person says it: 25 分鐘, 1 小時 20 分, 2 天 3 小時. */
export function durationPhrase(seconds: number): string {
  const minutes = Math.max(0, Math.round(seconds / 60))
  if (minutes < 60) return `${minutes} 分鐘`
  const hours = Math.floor(minutes / 60), rest = minutes % 60
  if (hours < 24) return rest ? `${hours} 小時 ${rest} 分` : `${hours} 小時`
  const days = Math.floor(hours / 24), h = hours % 24
  return h ? `${days} 天 ${h} 小時` : `${days} 天`
}

export function workingFor(since: number | undefined, now: number): string | undefined {
  return since && now && since <= now ? durationPhrase(now - since) : undefined
}


/** The newest thing the assistant said, as a status line. */
export function latestOf(entries: unknown, max = LIST_LATEST_CHARS): string {
  if (!Array.isArray(entries)) return ''
  for (let i = entries.length - 1; i >= 0; i--) {
    const e = entries[i] as Record<string, unknown> | null
    if (e && e.role === 'assistant' && str(e.text).trim()) return clip(plainScreenText(str(e.text)), max)
  }
  return ''
}

/** What a busy Session's row says about its work, from its newest transcript page. */
export interface Progress {
  latest: string
  goal?: string
  recent?: string[]
}

/** The goal (the person's newest ask), the last two delivery summaries and the newest reply of one page. */
export function progressOf(entries: unknown): Progress {
  const list = Array.isArray(entries) ? entries : []
  const out: Progress = { latest: latestOf(list) }
  const recent: string[] = []
  for (const raw of list) {
    const e = raw as Record<string, unknown> | null
    if (!e) continue
    if (e.role === 'user') {
      const words = personWords(str(e.text))
      if (words) out.goal = clip(plainScreenText(words), LIST_GOAL_CHARS)
    } else if (e.role === 'tool') {
      const m = REPORT_COMMAND.exec(str(e.text))
      const summary = m ? (m[1] ?? m[2] ?? '').replace(/\\(.)/g, '$1') : ''
      if (summary.trim()) recent.push(clip(summary, LIST_GOAL_CHARS))
    }
  }
  if (recent.length) out.recent = recent.slice(-2)
  return out
}

/** "4 個 Session：2 個工作中、2 個閒置": a kind with none is not said (2026-11-12). */
export function countSummary(total: number, kinds: [number, string][]): string {
  const said = kinds.filter(([n]) => n > 0).map(([n, words]) => `${n} ${words}`)
  return said.length ? `${total} 個 Session：${said.join('、')}` : `${total} 個 Session`
}

/** How much of a Session's transcript the model is given. */
export const ACTIVITY_ENTRIES = 60
export const ACTIVITY_TEXT_CHARS = 600
export const ACTIVITY_TOOL_CHARS = 160
export const ACTIVITY_TOTAL_CHARS = 9000

export interface ActivityEntry {
  role: string
  text: string
  tool?: string
}

/** Words over the budget lose their middle: a report's conclusion is at its end. */
export function clip(text: string, n: number): string {
  const t = text.replace(/\s+/g, ' ').trim()
  if (t.length <= n) return t
  const head = Math.ceil(n / 2)
  return t.slice(0, head) + ' … ' + t.slice(t.length - (n - head))
}

/**
 * The recent turns of a transcript, newest last, within a character budget.
 *
 * What a person says and what the assistant reports keep more of their words
 * than a tool line: a command is evidence of what was done, its full text is
 * not something to read aloud. The first user message that is still in the
 * window stays even when the budget runs out, because it is the goal.
 */
export function activityOf(entries: unknown): ActivityEntry[] {
  if (!Array.isArray(entries)) return []
  const rows: ActivityEntry[] = []
  for (const e of entries.slice(-ACTIVITY_ENTRIES)) {
    if (!e || typeof e !== 'object') continue
    const r = e as Record<string, unknown>
    const role = str(r.role)
    const text = plainScreenText(str(r.text))
    if (!role || !text.trim()) continue
    const tool = str(r.tool)
    rows.push({
      role,
      text: clip(text, role === 'tool' ? ACTIVITY_TOOL_CHARS : ACTIVITY_TEXT_CHARS),
      ...(tool ? { tool } : {}),
    })
  }
  const kept: ActivityEntry[] = []
  let used = 0
  for (let i = rows.length - 1; i >= 0; i--) {
    used += rows[i].text.length + 16
    if (used > ACTIVITY_TOTAL_CHARS) break
    kept.unshift(rows[i])
  }
  const firstUser = rows.find((r) => r.role === 'user')
  if (firstUser && !kept.includes(firstUser)) kept.unshift(firstUser)
  return kept
}

// The command a Session runs to record a delivery, with its summary quoted.
export const REPORT_COMMAND = /clawdline\s+session\s+report\b[^\n]*?--summary\s+(?:"((?:[^"\\]|\\.)*)"|'([^']*)')/

/** The words of a person's message, or "" for what Clawdline itself delivered into the conversation. */
export function personWords(text: string): string {
  const t = text.trim()
  if (!t) return ''
  // Notices, task briefs and system wrappers arrive as user turns but are not the person.
  if (/^<(clawdline-|system-reminder|task-notification|command-|local-command)/.test(t)) return ''
  return t
}

/** The console's language (`<html lang>`), or "" outside a page. */
export function pageLanguage(): string {
  return typeof document === 'undefined' ? '' : document.documentElement.lang || ''
}

/**
 * A tool log line as the call's screen shows it: Taiwan Traditional Chinese
 * for a console shown in it, English for every other (and outside a page),
 * as untranslated product copy falls back. These lines were Chinese only
 * until 2026-11-13.
 */
export function say(en: string, zh: string): string {
  return /^(?:zh|zh-hant|zh-tw|zh-hk)(?:-|$)/i.test(pageLanguage()) && !/^zh-hans/i.test(pageLanguage()) ? zh : en
}

/** Like `clip`, but a reply's line breaks are its structure, so they are kept. */
export function clipKeepingLines(text: string, n: number): string {
  if (text.length <= n) return text
  const head = Math.ceil(n / 2)
  return text.slice(0, head) + '\n…\n' + text.slice(text.length - (n - head))
}
