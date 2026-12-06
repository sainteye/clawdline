import type * as W from "@clawdline/contract"
import { rosterActivity, rosterShownState } from "../working.ts"
import { botIdentity } from "../view-state.ts"

/** Where a Bot stands in the tower and why. The daemon's `status` decides the
 * busy states (via rosterActivity, which also covers older daemons); `activity`
 * is a running caption such as a tool title and never decides placement. */
/** Unread replies do not move a Bot: they accumulate for days, and would park
 * nearly every Bot in one spot. They appear on a badge (`unread`). */
export type TowerMood = "wait" | "work" | "oversee" | "error" | "recent" | "idle" | "sleep"
export type TowerZone = "queue" | "desk" | "repair" | "lounge" | "bed"

/** Presentation thresholds for an idle Bot's last activity, not capacity bounds. */
export const TowerRecentMs = 30 * 60_000
export const TowerSleepMs = 24 * 60 * 60_000

export interface TowerBot {
  key: string
  item: W.ProjectAssistantBotSummary
  mood: TowerMood
  zone: TowerZone
  caption: string
  unread: boolean
  /** False when the source is not fresh: the pose is a cached guess. */
  live: boolean
  seed: number
  /** Unfinished work handed elsewhere (work links and background tasks); 0 on older sources. */
  work: number
  /** The machine's lead Bot: it keeps its own spot on the top floor. */
  lead: boolean
}

export const zoneOf: Record<TowerMood, TowerZone> = {
  wait: "queue", work: "desk", oversee: "desk", error: "repair", recent: "lounge", idle: "lounge", sleep: "bed",
}

/** A stable small integer per Bot, so routes and blinks repeat across reloads. */
export function seedOf(key: string): number {
  let h = 2166136261
  for (let i = 0; i < key.length; i++) h = Math.imul(h ^ key.charCodeAt(i), 16777619)
  return h >>> 0
}

/** Zero, unparsable or pre-epoch timestamps read as long asleep; a timestamp
 * ahead of this clock reads as just finished. */
export function idleMood(activityAt: string, now: number): "recent" | "idle" | "sleep" {
  const at = Date.parse(activityAt)
  if (!Number.isFinite(at) || at <= 0) return "sleep"
  const age = now - at
  return age < TowerRecentMs ? "recent" : age < TowerSleepMs ? "idle" : "sleep"
}

export function towerMood(item: W.ProjectAssistantBotSummary, now: number, w: Record<string, string>, showDispatched = false): { mood: TowerMood, caption: string, live: boolean } {
  const shown = rosterActivity(item, w) as { state: string, caption: string, live: boolean }
  // A Bot otherwise idle while its dispatched Sessions run stands at its desk
  // overseeing them, waiting on the portal where its helpers are drawn.
  if (showDispatched && shown.state === "idle" && rosterShownState(item, true) === "waitingOnWork") {
    const running = item.dispatched_work?.running ?? 0
    return { mood: "oversee", caption: (w.rosterWaitingOnWork ?? "").replace("{count}", String(running)), live: shown.live }
  }
  // Background threads are this Bot's own work, whatever the dispatched-work
  // setting: with its chat quiet it oversees them too, rather than standing
  // still beside a card that says they are running.
  const background = item.background_work
  const threads = background ? Math.max(0, background.working) + Math.max(0, background.waiting) : 0
  if (shown.state === "idle" && shown.live && threads > 0) {
    const counts = [
      background!.working > 0 ? (w.rosterBackgroundWorking ?? "").replace("{count}", String(background!.working)) : "",
      background!.waiting > 0 ? (w.rosterBackgroundWaiting ?? "").replace("{count}", String(background!.waiting)) : "",
    ].filter(Boolean)
    return { mood: "oversee", caption: counts.join(" · "), live: true }
  }
  if (shown.state === "needsInput") return { mood: "wait", caption: shown.caption, live: shown.live }
  if (shown.state === "working") return { mood: "work", caption: shown.caption, live: shown.live }
  if (shown.state === "error") return { mood: "error", caption: shown.caption, live: shown.live }
  // An unknown status is idle, as the roster shows it.
  return { mood: idleMood(item.activity_at, now), caption: item.latest_message, live: shown.live }
}

export function towerBots(items: readonly W.ProjectAssistantBotSummary[], now: number, w: Record<string, string>, showDispatched = false): TowerBot[] {
  return items.map(item => {
    const key = botIdentity(item.bot.key) as string, m = towerMood(item, now, w, showDispatched)
    return { key, item, mood: m.mood, zone: zoneOf[m.mood], caption: m.caption, unread: item.unread_count > 0, live: m.live, seed: seedOf(key), work: activeWork(item), lead: item.bot.lead === true }
  }).sort((a, b) => a.key < b.key ? -1 : a.key > b.key ? 1 : 0)
}

/** How a Bot overseeing its helpers waits: a slow breath, a glance toward the
 * portal now and then, and three dots filling in beside its head on the
 * portal side. A pure
 * function of time, and nothing at all while it walks or motion is still. */
export function oversight(mood: TowerMood, moving: boolean, now: number, still: boolean, seed: number, toward = 0): { breath: number, glance: number, dots: number } | undefined {
  if (mood !== "oversee" || still || moving) return undefined
  const breath = (Math.sin(now / 650 + seed) + 1) / 2
  // Out of every 4.8 s, about 1.6 s looking toward the portal, eased in and out.
  const f = ((now + seed * 53) % 4800) / 4800, look = f < .34 ? Math.sin(f / .34 * Math.PI) : 0
  return { breath, glance: Math.sign(toward) * Math.min(1, look * 1.6), dots: Math.floor(((now + seed * 31) % 2400) / 600) }
}

/** Which way a Bot at `at` faces to see the portal: -1 left, 1 right, 0 none on this floor. */
export function towardPortal(portal: readonly [number, number] | undefined, at: readonly [number, number]): number {
  return portal ? Math.sign(portal[0] - at[0]) : 0
}

/** A count the source may omit (older daemons) or garble; only a whole number counts. */
export function activeWork(item: W.ProjectAssistantBotSummary): number {
  const n = item.active_work
  return typeof n === "number" && Number.isSafeInteger(n) && n > 0 ? n : 0
}

/** Helpers drawn on a portal, each Bot's in turn, at most `cap` in all; the
 * rest are only counted. A presentation limit, not a capacity bound. */
export function portalHelpers(bots: readonly TowerBot[], cap: number): { bot: TowerBot, index: number }[] {
  const out: { bot: TowerBot, index: number }[] = []
  const busy = bots.filter(b => b.work > 0)
  for (let round = 0; out.length < cap; round++) {
    let added = false
    for (const bot of busy) {
      if (round < bot.work && out.length < cap) { out.push({ bot, index: round }); added = true }
    }
    if (!added) break
  }
  return out
}

export interface TowerSummary {
  total: number
  wait: number
  work: number
  error: number
  unread: number
  /** Unfinished work handed elsewhere, across all Bots. */
  helpers: number
  stale: boolean
  /** The Bot with the most recent valid activity. */
  latest?: TowerBot
}

export function towerSummary(bots: readonly TowerBot[]): TowerSummary {
  const count = (m: TowerMood) => bots.filter(b => b.mood === m).length
  let latest: TowerBot | undefined, best = -Infinity
  for (const b of bots) {
    const at = Date.parse(b.item.activity_at)
    if (Number.isFinite(at) && at > 0 && at > best) { best = at; latest = b }
  }
  return { total: bots.length, wait: count("wait"), work: count("work"), error: count("error"), unread: bots.filter(b => b.unread).length, helpers: bots.reduce((n, b) => n + b.work, 0), stale: bots.some(b => !b.live), latest }
}

type Point = readonly [number, number]
/** The n-th Bot of a zone takes the n-th spot; extra Bots line up beside it. */
export function slotPoint(spots: readonly Point[], index: number): Point {
  const base = spots[index % spots.length], ring = Math.floor(index / spots.length)
  return [base[0] + ring * 44, base[1] + ring * 14]
}

/** Idle Bots stroll between lounge spots on a fixed timetable derived from the
 * seed, so a frame is a pure function of time: no state, no timers. */
export function strollPoint(spots: readonly Point[], seed: number, now: number, still: boolean): { at: Point, moving: boolean } {
  const n = spots.length, start = seed % n, step = 1 + (seed >>> 4) % Math.max(1, n - 1)
  const jitter: Point = [((seed >>> 8) % 61) - 30, ((seed >>> 14) % 25) - 12]
  const place = (i: number): Point => { const p = spots[(start + i * step) % n]; return [p[0] + jitter[0], p[1] + jitter[1]] }
  if (still) return { at: place(0), moving: false }
  const period = 9000 + (seed >>> 20) % 7000, t = now + (seed % period), leg = Math.floor(t / period), f = (t % period) / period
  const from = place(leg), to = place(leg + 1)
  if (f < 0.72) return { at: from, moving: false }
  const k = (f - 0.72) / 0.28
  return { at: [from[0] + (to[0] - from[0]) * k, from[1] + (to[1] - from[1]) * k], moving: true }
}

/** Project identity across machines, as the roster groups it. */
export const projectOf = (item: W.ProjectAssistantBotSummary) => JSON.stringify([item.bot.key.machine_id, item.bot.project.project_id])

/** Each Project's floor index. A Project the person placed keeps its floor;
 * the others follow a sort of the Projects themselves, so every device showing
 * the same Bots picks the same floors and nothing depends on a particular
 * person's Project names. Beyond `floors`, Projects share from the top. */
export function assignFloors(items: readonly W.ProjectAssistantBotSummary[], floors: number, placed: ReadonlyMap<string, number> = new Map()): Map<string, number> {
  const projects = [...new Set(items.map(projectOf))].sort()
  const fixed = (p: string) => { const f = placed.get(p); return f !== undefined && Number.isInteger(f) && f >= 0 && f < floors ? f : undefined }
  const free = projects.filter(p => fixed(p) === undefined)
  return new Map(projects.map(p => [p, fixed(p) ?? free.indexOf(p) % floors]))
}

/** The floor a Bot stands on: a lead Bot is always on the top floor, whatever
 * floor its Project has. */
export function floorOfBot(b: TowerBot, floorOf: ReadonlyMap<string, number>): number {
  return b.lead ? 0 : floorOf.get(projectOf(b.item)) ?? 0
}

/** Where the n-th lead Bot on a floor stands: its scene's spot, then side by
 * side for a second machine's lead. Presentation spacing, not a bound. */
export function leadPoint(spot: Point, n: number): Point {
  const step = Math.ceil(n / 2) * 84 * (n % 2 ? -1 : 1)
  return [spot[0] + step, spot[1]]
}

/** Where a lead Bot is now: patrolling its beat before the screen, or, when it
 * waits, fails, sleeps or motion is reduced, standing at the beat's middle so
 * its tag and ring can be read. A pure function of time, like strollPoint. */
export function leadPlace(beat: readonly Point[], b: TowerBot, index: number, now: number, still: boolean): { at: Point, moving: boolean } {
  if (still || b.mood === "wait" || b.mood === "error" || b.mood === "sleep") return { at: leadPoint(beat[Math.floor(beat.length / 2)], index), moving: false }
  return strollPoint(beat, b.seed + index * 977, now, false)
}

/** Bots drawn in one zone (one floor's desks, queue, lounge…) before the rest
 * are counted as "+N". Must equal internal/domain/projectassistant.MaxTowerZoneShown. */
export const TowerZoneShown = 3

/** Who keeps a drawn place when a zone is crowded: the person's attention first. */
const crowdRank: Record<TowerMood, number> = { wait: 0, error: 1, work: 2, oversee: 2, recent: 3, idle: 4, sleep: 5 }

/**
 * Split Bots into those drawn and, per crowd, those only counted. `group`
 * names a Bot's crowd; undefined is never capped (the lead's own spot). Within
 * a crowd, waiting and failing Bots stay drawn first, then the most recently
 * active; the drawn ones keep the input order so nothing reshuffles on screen.
 */
export function crowd(bots: readonly TowerBot[], group: (b: TowerBot) => string | undefined, cap = TowerZoneShown): { shown: TowerBot[], extra: Map<string, TowerBot[]> } {
  const groups = new Map<string, TowerBot[]>()
  for (const b of bots) { const g = group(b); if (g !== undefined) groups.set(g, [...(groups.get(g) ?? []), b]) }
  const at = (b: TowerBot) => { const t = Date.parse(b.item.activity_at); return Number.isFinite(t) ? t : -Infinity }
  const hidden = new Set<string>(), extra = new Map<string, TowerBot[]>()
  for (const [g, members] of groups) {
    if (members.length <= cap) continue
    const ranked = [...members].sort((a, z) => crowdRank[a.mood] - crowdRank[z.mood] || at(z) - at(a) || (a.key < z.key ? -1 : 1))
    const over = ranked.slice(cap)
    for (const b of over) hidden.add(b.key)
    extra.set(g, over)
  }
  return { shown: bots.filter(b => !hidden.has(b.key)), extra }
}

/** Bots waiting for the person, longest quiet first. A summary carries no
 * time the wait began, so the last activity stands in for it; a Bot whose
 * time cannot be read goes last, and ties keep the tower's key order. */
export function waitingList(bots: readonly TowerBot[]): TowerBot[] {
  const at = (b: TowerBot) => { const t = Date.parse(b.item.activity_at); return Number.isFinite(t) && t > 0 ? t : Infinity }
  return bots.filter(b => b.mood === "wait").sort((a, z) => at(a) - at(z) || (a.key < z.key ? -1 : a.key > z.key ? 1 : 0))
}

/** Bots in error state, most recently active first; unreadable timestamps go
 * last and ties keep the tower's key order. */
export function errorList(bots: readonly TowerBot[]): TowerBot[] {
  const at = (b: TowerBot) => { const t = Date.parse(b.item.activity_at); return Number.isFinite(t) && t > 0 ? t : -Infinity }
  return bots.filter(b => b.mood === "error").sort((a, z) => at(z) - at(a) || (a.key < z.key ? -1 : a.key > z.key ? 1 : 0))
}
