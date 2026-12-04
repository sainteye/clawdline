// The install guide's five first-Session pictures, photographed from the built
// console against a stand-in daemon: an empty machine, adding the Project's
// folder, starting a Session in it, the new Session, and its first reply.
// `tools/site-shots.sh` runs this once per language; docs/site-shots.md is
// the whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type Server } from "node:http"
import { existsSync } from "node:fs"
import { join } from "node:path"
import { SITE_LANG, takes } from "./site-shots.ts"
import { Chrome, capture, dist, json, personas, serveConsole, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("first-session")
const now = Math.floor(Date.now() / 1000)
// An invented home folder; the console shortens it as it does a real one.
const HOME = "/home/you"
const FOLDER = HOME + "/code/demo-app"
const SESSION = "site-first"
const PROJECT = { id: "site-demo-app", label: "demo-app", path: FOLDER, icon: { accent: "#b5d98a", cells: [["#b5d98a", "#141416"], ["#b5d98a", "#b5d98a"]] } }
const WORDS = SITE_LANG === "en"
  ? { asked: "Reply with the word connected.", answered: "connected" }
  : { asked: "請只回覆「已連上」三個字。", answered: "已連上" }

/** What the machine has so far: nothing, a Project, a Session in it, its first exchange. */
let stage: "empty" | "project" | "session" | "replied" = "empty"

const sessions = () => stage === "empty" || stage === "project" ? [] : [{
  id: SESSION, label: "Claude · demo-app", backend: "tmux", tty: "ttys008", state: "idle", work_state: "ready", evidence: "process",
  isClaude: true, assistant: "claude", sessionId: "conversation-" + SESSION, cwd: FOLDER,
  activity: { known: true, at: now - (stage === "replied" ? 180 : 20) },
  ...(stage === "session" ? { never_sent: true } : {}),
  closeability: { activity_generation: 1, attestation_id: null, mover: null, obligation_generation: 1, observed_at: 1,
    provenance: [], reasons: [], session_generation: 1, source: "broker", state: "safe", version: "site" },
}]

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
    if (path === "/v1/places") return json(res, 200, { places: stage === "empty" ? [] : [PROJECT],
      assistants: [{ id: "claude", label: "Claude Code" }, { id: "codex", label: "Codex" }] })
    if (path === "/v1/project-folders" && req.method === "GET") return json(res, 200, { path: FOLDER, parent: HOME + "/code", folders: [], truncated: false })
    if (path === "/v1/personas") return json(res, 200, personas())
    if (path === "/v1/transcript") {
      const id = url.searchParams.get("session") ?? ""
      const entries = stage === "replied" && id === SESSION ? [
        { role: "user", text: WORDS.asked, at: now - 200, kind: "message" },
        { role: "assistant", text: WORDS.answered, at: now - 190, kind: "message" },
      ] : []
      return json(res, 200, { entries, evidence: "process", id, signature: "site" })
    }
    const about = /^\/v1\/sessions\/([^/]+)\/(info|git)$/.exec(path)
    if (about && decodeURIComponent(about[1]) === SESSION && stage !== "empty") {
      if (about[2] === "git") return json(res, 200, { git: { ahead: 0, behind: 0, branch: "main", clean: true, head: "0123456789abcdef", files: [] } })
      return json(res, 200, { info: {
        session: { id: SESSION, title: "Claude · demo-app", assistant: "claude", namingAssistant: "claude", sessionId: "conversation-" + SESSION, cwd: FOLDER, model: "claude-opus-5-5" },
        models: [{ id: "claude-opus-5-5", name: "Opus 5.5" }], context: { usedPercent: 4 }, deploy: [], links: [],
      } })
    }
    if (path === "/v1/provider-quotas") return json(res, 200, { at: now, updating: false, providers: [
      { id: "claude", label: "Claude", source: "cli", stale: false, observed_at: now - 40, windows: [{ name: "7d", used_percent: 9, resets_at: now + 5 * 86400 }] }] })
    if (path.startsWith("/v1/work/v2/human-interventions/")) return json(res, 200, { ok: true, rows: [], pruned_resolved: 0 })
    if (/^\/v1\/work\/v2\/session-todos\//.test(path)) return json(res, 200, { ok: true, assigned_items: [], recent_items: [], direct_todos: [], open_decisions: [], decisions_error: null, truncated: false })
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

/** The guide's desktop pictures are 1600 × 1025: a 1600 × 1025 window at 1×. */
const DESKTOP = { width: 1600, height: 1025, scale: 1 }

async function at(address: string, viewport: { width: number; height: number; scale: number }): Promise<Page> {
  // The guide walks the steps itself, so the console's own first-run tour is marked as seen.
  const page = await chrome.open({ ...viewport, init: "try{localStorage.clear();localStorage.setItem('clawdline.first-session-tour','done')}catch{}" })
  await page.goto(origin + address)
  return page
}

test("site shot: first Session, step 1 — a machine with nothing on it yet", { skip: SKIP }, async () => {
  stage = "empty"
  const page = await at("/", DESKTOP)
  try {
    await page.until(`!!document.querySelector('#list-empty:not([hidden]) .chip')`)
    await sleep(600)
    await capture(page, "first-session-1")
  } finally { await page.close() }
})

test("site shot: first Session, step 2 — adding the Project's folder", { skip: SKIP }, async () => {
  stage = "empty"
  const page = await at("/", DESKTOP)
  try {
    await page.until(`!!document.querySelector('#list-empty:not([hidden]) .chip')`)
    await page.run(`document.querySelector('#list-empty .chip').click()`)
    await page.until(`[...document.querySelectorAll('dialog[open] input')].some((i) => i.value === ${JSON.stringify(FOLDER)})`)
    await sleep(700)
    await page.run(`document.activeElement?.blur?.()`)
    await capture(page, "first-session-2")
  } finally { await page.close() }
})

test("site shot: first Session, step 3 — starting a Session in it", { skip: SKIP }, async () => {
  stage = "project"
  const page = await at("/", DESKTOP)
  try {
    await page.until(`!!document.querySelector('#list-empty:not([hidden]) .chip')`)
    await page.run(`document.querySelector('#list-empty .chip').click()`)
    await page.until(`[...document.querySelectorAll('dialog[open], .modal, [role=dialog]')].some((d) => d.textContent.includes("demo-app"))`)
    await sleep(900)
    await page.run(`document.activeElement?.blur?.()`)
    await capture(page, "first-session-3")
  } finally { await page.close() }
})

test("site shot: first Session, step 4 — the new Session, waiting for its first message", { skip: SKIP }, async () => {
  stage = "session"
  const page = await at("/#session=" + SESSION, DESKTOP)
  try {
    await page.until(`!!document.querySelector('li.row[data-id="${SESSION}"]') && !!document.querySelector('.composer textarea, #composer textarea, textarea')`)
    await sleep(900)
    await page.run(`document.activeElement?.blur?.()`)
    await capture(page, "first-session-4")
  } finally { await page.close() }
})

test("site shot: first Session, step 5 — the first reply", { skip: SKIP }, async () => {
  stage = "replied"
  // The guide shows the conversation alone, 800 CSS pixels wide at 2×: 1600 × 1336.
  const page = await at("/#session=" + SESSION, { width: 1250, height: 668, scale: 2 })
  try {
    await page.until(`[...document.querySelectorAll('.entry[data-role="assistant"]')].some((e) => e.textContent.includes(${JSON.stringify(WORDS.answered)}))`)
    await sleep(900)
    await page.run(`document.activeElement?.blur?.()`)
    const pane = () => page.run(`(() => { const r = document.querySelector('#pane-detail').getBoundingClientRect(); return [r.left, r.width] })()`)
    // Narrow the window until the conversation pane is exactly 800 CSS pixels wide.
    const [, first] = await pane()
    await page.send("Emulation.setDeviceMetricsOverride", { width: Math.round(1250 - (first - 800)), height: 668, deviceScaleFactor: 2, mobile: false })
    await sleep(600)
    const [left, width] = await pane()
    assert.ok(Math.abs(width - 800) <= 1, "the conversation pane is 800 CSS pixels wide, not " + width)
    await capture(page, "first-session-5", { clip: { x: left, y: 0, width: 800, height: 668 } })
  } finally { await page.close() }
})

