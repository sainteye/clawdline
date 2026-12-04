// Two blog posts' console pictures, photographed from the built console
// against a stand-in daemon with invented Sessions: three rows in three states
// for "What Clawdline is", and a Session whose heavy work is out with a
// callback for "Heavy work callback" — the row while it waits, and the
// conversation once the callback's completion notice is back.
// `tools/site-shots.sh` runs this once per language; docs/site-shots.md is the
// whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type Server } from "node:http"
import { existsSync } from "node:fs"
import { join } from "node:path"
import { SITE_LANG, takes } from "./site-shots.ts"
import { Chrome, capture, dist, json, serveConsole, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("blog")
const NOW = "2026-12-04T08:03:00+08:00"
const now = Math.floor(Date.parse(NOW) / 1000)

/** Each language's own words for the invented bookshelf app and its Go tests. */
const WORDS = SITE_LANG === "en" ? {
  waiting: "Late fee per day or per week", working: "Command-line tool for the shelf", delivered: "README lists the two modules",
  question: "Charge the late fee per day or per week?", options: [["Per day", "10 cents a day"], ["Per week", "50 cents a week"]],
  deliveredTitle: "README lists the two modules and how to run each",
  callback: "Demo: Go tests", reason: "Go tests", handed: "🏗️ Go tests handed to a callback; it calls me back.",
} : {
  waiting: "逾期費按天還是按週算", working: "書櫃的命令列工具", delivered: "README 列出兩個模組",
  question: "逾期費要按天算還是按週算？", options: [["按天", "每天 3 元"], ["按週", "每週 15 元"]],
  deliveredTitle: "README 列出兩個模組和各自的執行方式",
  callback: "示範：Go 測試", reason: "Go 測試", handed: "🏗️ Go 測試已交給 Callback，完成會叫我回來。",
}

const ICON = (c: string) => ({ accent: c, cells: [[null, c, c, null], [c, "#141416", "#141416", c], [c, c, c, c], [c, null, null, c]] })
const base = (id: string, label: string, color: string, minutesAgo: number, extra: object = {}) => ({
  id, label, backend: "tmux", state: "idle", work_state: "ready", evidence: "process", isClaude: true, assistant: "claude",
  sessionId: "conversation-" + id, cwd: "/home/you/code/demo-bookshelf", icon: ICON(color), activity: { known: true, at: now - minutesAgo * 60 },
  closeability: { activity_generation: 1, attestation_id: null, mover: null, obligation_generation: 1, observed_at: 1, provenance: [], reasons: [], session_generation: 1, source: "broker", state: "safe", version: "site" },
  ...extra,
})
const codex = { assistant: "codex", isClaude: false }
let scene: "states" | "callback-waiting" | "callback-finished" = "states"

const sessions = () => scene === "states" ? [
  base("site-late-fee", WORDS.waiting, "#e0664f", 3, { state: "waiting", work_state: "waiting_you",
    menu: { question: WORDS.question, options: WORDS.options.map(([label, detail], i) => ({ n: i + 1, label, detail, can: true, selected: false })) } }),
  base("site-shelf-cli", WORDS.working, "#c96fae", 1, { ...codex, state: "working", work_state: "working", line: "Working (1m 46s • esc to interrupt)" }),
  base("site-readme", WORDS.delivered, "#4fb3c9", 12, { ...codex, work_state: "milestone_complete", acceptance: { state: "none" }, disposition: { evidence: "authenticated_session_delivery", receiptAt: now - 600, scope: "session", title: WORDS.deliveredTitle } }),
] : [
  base("site-go-tests", WORDS.callback, "#5b7bd9", 1, scene === "callback-waiting" ? { heavy_work: { reason: WORDS.reason, task_id: "site-callback", started_at: now - 40 } } : {}),
]

const transcript = (id: string) => id !== "site-go-tests" ? [] : [
  { role: "assistant", text: WORDS.handed, at: now - 180, kind: "message" },
  ...(scene === "callback-finished" ? [{ role: "notice", text: "", at: now - 170, notice: { kind: "task_finished", state: "success", outstanding: 0,
    task: { id: "site-callback", title: WORDS.reason } } }] : []),
]

const snapshot = () => ({
  at: Date.now(),
  scan: { complete: true, completed: { complete: true, sequence: 1 }, emptyAuthoritative: true, epoch: 1, generation: 1, provenance: "fixture" },
  sessions: sessions(),
})

function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    if (path === "/v1/health") return json(res, 200, { ok: true })
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      return
    }
    if (path === "/v1/transcript") { const id = url.searchParams.get("session") ?? ""; return json(res, 200, { entries: transcript(id), evidence: "process", id, signature: "site-" + scene }) }
    const about = /^\/v1\/sessions\/([^/]+)\/(info|git)$/.exec(path)
    if (about) {
      const row = sessions().find((s) => s.id === decodeURIComponent(about[1])); if (!row) return json(res, 404, { error: "not_found" })
      if (about[2] === "git") return json(res, 200, { git: { ahead: 0, behind: 0, branch: "main", clean: true, head: "0123456789abcdef", files: [] } })
      return json(res, 200, { info: { session: { id: row.id, title: row.label, assistant: row.assistant, namingAssistant: row.assistant, sessionId: row.sessionId, cwd: row.cwd, model: "claude-opus-5-5" },
        models: [{ id: "claude-opus-5-5", name: "Opus 5.5" }], context: { usedPercent: 12 }, deploy: [], links: [] } })
    }
    if (path === "/v1/places") return json(res, 200, { places: [], assistants: [{ id: "claude", label: "Claude Code" }, { id: "codex", label: "Codex" }] })
    if (path === "/v1/personas") return json(res, 200, { license: "MIT", personas: [] })
    if (path === "/v1/provider-quotas") return json(res, 200, { at: now, updating: false, providers: [
      { id: "claude", label: "Claude", source: "cli", stale: false, observed_at: now - 40, windows: [{ name: "7d", used_percent: 18, resets_at: now + 4 * 86400 }] }] })
    if (path.startsWith("/v1/work/v2/human-interventions/")) return json(res, 200, { ok: true, rows: [], pruned_resolved: 0 })
    if (path.startsWith("/v1/work/v2/session-todos/")) return json(res, 200, { ok: true, assigned_items: [], recent_items: [], direct_todos: [], open_decisions: [], decisions_error: null, truncated: false })
    if (path === "/v1/work/v2/items") return json(res, 200, { ok: true, rows: [], counts: {}, truncated: false })
    if (path === "/v1/work/v2/proposals") return json(res, 200, { rows: [], truncated: false })
    if (path === "/v1/work/decisions") return json(res, 200, { counts: {}, rows: [], next_cursor: null })
    if (path === "/v1/orchestrator/tasks") return json(res, 200, { at: Date.now(), tasks: [] })
    if (path === "/v1/orchestrator/schedules") return json(res, 200, { at: Date.now(), schedules: [] })
    serveConsole(req, res, path)
  })
}

let server: Server, chrome: Chrome, origin: string
before(async () => {
  if (SKIP) return
  assert.ok(existsSync(join(dist, "index.html")), "build the console first")
  server = daemon(); await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start()
})
after(async () => {
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

async function open(address: string, width: number, height: number): Promise<Page> {
  const page = await chrome.open({ width, height, scale: 2, mobile: true, now: NOW,
    init: "try{localStorage.clear();localStorage.setItem('clawdline.first-session-tour','done');delete window.PushManager}catch{}" })
  await page.goto(origin + address)
  return page
}
/** The box around the given elements, in CSS pixels. */
const around = (page: Page, sel: string) => page.run(`(() => { const bs = [...document.querySelectorAll(${JSON.stringify(sel)})].filter((e) => e.offsetParent).map((e) => e.getBoundingClientRect());
  return { x: Math.min(...bs.map((b) => b.left)), y: Math.min(...bs.map((b) => b.top)), right: Math.max(...bs.map((b) => b.right)), bottom: Math.max(...bs.map((b) => b.bottom)) } })()`)

test("site shot: blog, three Sessions in three states", { skip: SKIP }, async () => {
  scene = "states"
  // 1032 × 616, as the post's picture: the three rows of a 516-pixel-wide list at 2×.
  const page = await open("/", 516, 900)
  try {
    await page.until(`[...document.querySelectorAll('li.row')].filter((e) => e.offsetParent).length >= 3`)
    await sleep(900)
    const box = await around(page, "li.row")
    await capture(page, "blog-session-states", { clip: { x: 0, y: box.y - 8, width: 516, height: 308 } })
  } finally { await page.close() }
})

/** "Heavy work callback" is written in Chinese only. */
const SKIP_ZH = SKIP || SITE_LANG === "en"

test("site shot: blog, heavy work waiting on its callback", { skip: SKIP_ZH }, async () => {
  scene = "callback-waiting"
  // 780 × 240: one row of a 390-pixel-wide phone list at 2×.
  const page = await open("/", 390, 844)
  try {
    await page.until(`!!document.querySelector('li.row .session-callback-active')`)
    await sleep(900)
    const box = await around(page, "li.row")
    await capture(page, "blog-callback-waiting", { clip: { x: 0, y: box.y - 10, width: 390, height: 120 } })
  } finally { await page.close() }
})

test("site shot: blog, the callback's completion notice", { skip: SKIP_ZH }, async () => {
  scene = "callback-finished"
  // 764 × 370: the Session's last two entries on a 382-pixel-wide phone at 2×.
  const page = await open("/#session=site-go-tests", 382, 844)
  try {
    await page.until(`!!document.querySelector('.entry[data-role="notice"], .entry .notice, .notice-card')`)
    await sleep(900)
    // The entries' own words and card, without the padding around them.
    const box = await around(page, ".entry > *")
    assert.ok(box.bottom - box.y + 16 <= 185, "both entries fit in the picture: " + JSON.stringify(box))
    await capture(page, "blog-callback-finished", { clip: { x: 0, y: box.y - 10, width: 382, height: 185 } })
  } finally { await page.close() }
})
