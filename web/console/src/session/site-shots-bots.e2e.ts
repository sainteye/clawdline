// The Bots pages' pictures, photographed from the Bots window's own synthetic
// fixture (`src/project-assistants/fixtures.ts`, bundled here as the fixture
// page loads it) with the story in `BOTS_STORY`. Nothing reaches a daemon:
// every /v1 request is refused. `tools/site-shots.sh` runs this once per
// language; docs/site-shots.md is the whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type Server } from "node:http"
import { readFileSync, readdirSync } from "node:fs"
import { basename, dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import { BOTS_STORY, SITE_LANG, takes } from "./site-shots.ts"
import { Chrome, capture, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("bots")
const consoleRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../..")
const bots = join(consoleRoot, "src/project-assistants")
// The fixture's clock, so "Next" dates and message times stay the same between runs.
const NOW = "2026-11-12T06:23:56Z"
const AT = "2026-11-16T06:12:00Z"

/**
 * Runs in the fixture page before the Bots window opens. It gives the first
 * Bot ("Project assistant", bot-0) an invented conversation and routines,
 * and lets the source report routine events with a hook, which is what puts
 * the routine dialog's Webhook choice beside Schedule. Product components and
 * styles are untouched.
 */
const arrange = (story: typeof BOTS_STORY) => `(() => {
  const story = ${JSON.stringify(story)}
  const F = window.botsFixture
  const msgs = [
    { kind: "user", text: story.asked },
    { kind: "notice", text: story.request, exchange: { request: story.request, reply: story.reply } },
    { kind: "assistant", text: story.done },
  ]
  const routines = [
    { name: story.routine, instruction: story.instruction, enabled: true, next_due: "2026-11-13T01:00:00Z", trigger: { type: "cron", expression: "0 9 * * 1-5", timeZone: "Asia/Taipei", at: 0, seconds: 0 } },
    { name: story.weekly, instruction: story.weekly, enabled: true, next_due: "2026-11-16T02:00:00Z", trigger: { type: "cron", expression: "0 10 * * 1", timeZone: "Asia/Taipei", at: 0, seconds: 0 } },
    { name: story.sweep, instruction: story.sweep, enabled: false, next_due: "", trigger: { type: "interval", expression: "", timeZone: "", at: 0, seconds: 21600 } },
  ]
  for (const s of [F.a, F.b]) {
    s.headerFixture(false, false)
    const view = s.view.bind(s), list = s.list.bind(s)
    s.view = async (r, sig) => {
      const answer = await view(r, sig)
      if (r.key.bot_id !== "bot-0") return answer
      const f = answer.head.current_fence, peer = { machine_id: r.key.machine_id, bot_id: "bot-1" }
      if (r.mode === "snapshot" || r.mode === "history") {
        answer.items = msgs.map((m, i) => {
          const message = { id: "site-" + i, seq: i + 1, at: ${JSON.stringify(AT)}, fence: f, kind: m.kind, text: m.text, turn_id: "site-turn", quote_message_id: "" }
          if (m.exchange) message.exchange = { id: "site-exchange", project: f.project, source: { key: f.key, conversation_id: f.conversation_id }, target: { key: peer, conversation_id: "chat-1" },
            source_turn_id: "site-turn", request_turn_id: "site-request", request: m.exchange.request, reply: m.exchange.reply, outcome: "completed", delivery: "delivered",
            request_at: message.at, reply_at: message.at, revision: 3, hops: 1 }
          return { id: message.id, kind: "message", anchor_message_seq: i + 1, observed_event_seq: answer.head.event_frontier, message }
        })
        answer.has_more = false; answer.next_cursor = ""
        answer.head.conversation.last_message_seq = msgs.length
        if (answer.snapshot) { answer.snapshot.pending_turns = []; answer.snapshot.queued_messages = []; delete answer.snapshot.last_turn }
      } else if (r.mode === "events" || r.mode === "traces" || r.mode === "progress") answer.items = []
      answer.head.trace_category_count = 0
      return answer
    }
    s.list = async (r, sig) => {
      const answer = await list(r, sig)
      for (const item of answer.items) if (item.bot.key.bot_id === "bot-0") {
        Object.assign(item, { latest_message: msgs.at(-1).text, latest_message_kind: "assistant", unread_count: msgs.length })
        item.read_cursor.message_seq = 0
      }
      return answer
    }
    const bot = s.bots[0]
    s.canRoutines = () => true
    s.canRoutineEvents = () => true
    // The dialog offers Webhook only to a source that can create a hook; the picture never sends one.
    s.routineHook = async () => { throw new Error("the website's picture does not create hooks") }
    const read = s.routines.bind(s)
    s.routines = async (r, sig) => {
      const answer = await read(r, sig)
      answer.definitions = routines.map((d, i) => ({ id: "routine-" + i, key: bot.key, project: bot.project, conversation_id: bot.conversation_id, deleted: false,
        enabled: d.enabled, name: d.name, instruction: d.instruction, next_due: d.next_due, next_runs: d.next_due ? [d.next_due] : [], timeout_seconds: 3600, version: 1, triggers: [d.trigger] }))
      return answer
    }
  }
  return true
})()`

// The fixture page has no console shell sheet: the roster's pull-to-refresh pad
// (hidden by the shell's `.ptr` rule) would show, and so would the fixture's own
// "Voice stop" stand-in button.
const FIXTURE_ONLY_CSS = ".ptr{height:0;overflow:hidden}#voice-owner{display:none!important}"

let server: Server, chrome: Chrome, origin: string
before(async () => {
  if (SKIP) return
  const bundle = await build({ entryPoints: [join(bots, "fixtures.ts")], outfile: "project-assistants-fixture.js", bundle: true, write: false, format: "esm",
    platform: "browser", jsx: "automatic", loader: { ".webp": "file" }, define: { "process.env.NODE_ENV": '"production"' }, logLevel: "silent" })
  const files = new Map<string, [Uint8Array | string, string]>(bundle.outputFiles.map((f) => ["/" + basename(f.path), [f.contents, f.path.endsWith(".css") ? "text/css" : f.path.endsWith(".webp") ? "image/webp" : "text/javascript"]]))
  files.set("/", [readFileSync(join(consoleRoot, "tools/fixtures/project-assistants.html")), "text/html; charset=utf-8"])
  for (const name of readdirSync(join(bots, "tower"))) if (name.endsWith(".webp")) files.set("/" + name, [readFileSync(join(bots, "tower", name)), "image/webp"])
  for (const tag of ["en", "zh-Hant"]) files.set(`/catalog/${tag}.json`, [readFileSync(join(consoleRoot, `public/catalogs/${tag}.json`)), "application/json"])
  server = createServer((req, res) => {
    const path = new URL(req.url ?? "/", "http://fixture").pathname
    const file = path.startsWith("/v1") ? undefined : files.get(path)
    if (!file) { res.writeHead(path.startsWith("/v1") ? 500 : 404).end(); return }
    res.writeHead(200, { "content-type": file[1], "cache-control": "no-store" }).end(file[0])
  })
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start()
})
after(async () => {
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

/** Opens the Bots window on a desktop or a phone, with the story arranged, the list fully loaded. */
async function openBots(phone: boolean): Promise<Page> {
  const page = await chrome.open({ width: phone ? 390 : 1440, height: phone ? 844 : 900, scale: 2, mobile: phone, now: NOW,
    init: `try{localStorage.clear();sessionStorage.clear()}catch{};document.addEventListener("DOMContentLoaded",()=>{document.documentElement.lang=${JSON.stringify(SITE_LANG)}})` })
  await page.goto(`${origin}/?lang=${SITE_LANG}&header`)
  await page.until("!!window.botsFixture")
  await page.run(`(() => { const s = document.createElement("style"); s.textContent = ${JSON.stringify(FIXTURE_ONLY_CSS)}; document.head.append(s); return true })()`)
  await page.run(arrange(BOTS_STORY))
  await page.run("window.botsFixture.open()")
  await page.until("!!document.querySelector('.pa-bot-row')")
  if (!phone && await page.run(`document.querySelector('.pa-view-toggle')?.getAttribute('aria-pressed') === 'true'`)) {
    await page.click(".pa-view-toggle"); await page.until("!!document.querySelector('.pa-search')")
  }
  for (let i = 0; i < 8; i++) {
    if (!await page.run(`(() => { const b = document.querySelector('.pa-roster-scroll > .pa-pill'); if (!b) return false; b.click(); return true })()`)) break
    await sleep(250)
  }
  await page.run(`document.querySelector('.pa-roster-scroll').scrollTop = 0`)
  return page
}

/** Opens the project assistant's routine from its details, as a person does. */
async function openRoutine(page: Page) {
  await page.click(`.pa-bot-row[data-bot-key='["studio","bot-0"]']`)
  await page.until("!!document.querySelector('.pa-chat .pa-chat-scroll')")
  await sleep(1300)
  await page.run(`(() => { const r = document.querySelector('.pa-roster-scroll'); if (r) r.scrollTop = 0; return true })()`)
  await page.click(".pa-chat-header .pa-chat-heading button")
  await sleep(1200)
  await page.until(`[...document.querySelectorAll("button, [role=button]")].some((e) => e.textContent.trim().includes(${JSON.stringify(BOTS_STORY.routine)}))`)
  await page.run(`[...document.querySelectorAll("button, [role=button]")].find((e) => e.textContent.trim().includes(${JSON.stringify(BOTS_STORY.routine)})).click()`)
  await page.until(`(() => { const d = [...document.querySelectorAll("dialog[open], [role=dialog]")].find((e) => e.querySelector("[aria-pressed]"));
    return !!d && [...d.querySelectorAll("button[aria-pressed]")].length >= 2 && d.textContent.includes("@") })()`)
  await sleep(1500)
  // The Webhook choice is what this picture exists to show.
  assert.ok(await page.run(`[...document.querySelectorAll("button[aria-pressed]")].length >= 2`), "the routine dialog offers Schedule and Webhook")
  await page.run(`document.activeElement?.blur?.()`)
}

test("site shot: a routine that mentions another Bot, on a desktop", { skip: SKIP }, async () => {
  const page = await openBots(false)
  try {
    await openRoutine(page)
    await page.send("Input.dispatchMouseEvent", { type: "mouseMoved", x: 1430, y: 890 })
    await capture(page, "bots-mention-routine", { format: "jpeg", quality: 82 })
  } finally { await page.close() }
})

test("site shot: a routine that mentions another Bot, on a phone", { skip: SKIP }, async () => {
  const page = await openBots(true)
  try {
    await openRoutine(page)
    await capture(page, "bots-phone-mention-routine", { format: "jpeg", quality: 82, clip: { x: 0, y: 0, width: 390, height: 750 } })
  } finally { await page.close() }
})
