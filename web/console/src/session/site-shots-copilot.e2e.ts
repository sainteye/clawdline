// The Cloud guide's three voice copilot pictures, photographed from the built
// console in the middle of a scripted call: the call sheet after the overview,
// the bubble while Search rebuild is told, and Release 2.4 just after the
// copilot sent it the person's decision. The story, the voices and the
// stand-in for OpenAI's Realtime peer are the voice film's own
// (`tools/copilot-demo`, docs/copilot-demo.md); nothing reaches OpenAI.
// `tools/site-shots.sh` runs this once per language; docs/site-shots.md is
// the whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type IncomingMessage, type Server } from "node:http"
import { existsSync, readFileSync } from "node:fs"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { SITE_LANG, takes } from "./site-shots.ts"
import { menuFingerprint } from "./fingerprint.ts"
import { Chrome, capture, dist, json, serveConsole, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("cloud")
const demo = resolve(dirname(fileURLToPath(import.meta.url)), "../../../../tools/copilot-demo")
const voices = join(demo, "voices", SITE_LANG)

// The film's story module is plain JavaScript; it is loaded by path so the
// console's type check does not follow it.
type Story = {
  sessions: () => any[]; latest: (id: string) => string; transcript: (id: string) => any[]; state: { releaseSent: boolean; sentText: string }
  places: unknown; lines: Record<string, [string, string]>; briefing: string; send: string; words: { names: Record<string, string> }
}
/**
 * The film's call, except its decision: a Session waiting on its own menu is
 * answered with `answer_session_question` now (a message to it is refused as
 * `session_asking`), so the copilot presses "Fix first" instead of typing.
 */
let chosen = ""
/** The tool history's word for a read that found nothing: in a picture it reads as a failure. */
const NO_DATA = JSON.parse(readFileSync(join(dist, "catalogs", SITE_LANG + ".json"), "utf8"))["next.copilotHistoryUnavailable"]
function call(): unknown[] {
  const release = S.sessions().find((row) => row.id === IDS.release)
  chosen = release.menu.options[1].label
  return steps(S.send, S.words.names.release).map((step: any) => step.tool !== "send_message_to_session" ? step : {
    tool: "answer_session_question",
    args: { session_id: IDS.release, session_label: S.words.names.release, choice: "2", expected_question: menuFingerprint(release.menu) },
  })
}
let S: Story, IDS: Record<string, string>, steps: (send: string, label: string) => unknown[]

const snapshot = () => ({
  at: Date.now(),
  scan: { complete: true, completed: { complete: true, sequence: 1 }, emptyAuthoritative: true, epoch: 1, generation: 1, provenance: "fixture" },
  sessions: rows(),
})
/**
 * The film's rows, each with the summary its Session last wrote: its last
 * reply, twenty minutes ago. Without one the call's tool history shows the
 * read as "No data available".
 */
const rows = () => S.sessions().map((row) => row.recap ? row : { ...row,
  recap: { text: S.transcript(row.id).filter((e) => e.role === "assistant").at(-1)?.text ?? row.label, at: Math.floor(Date.now() / 1000) - 1200, current: false } })
const streams = new Set<import("node:http").ServerResponse>()
const push = () => { for (const s of streams) s.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n") }
const body = (req: IncomingMessage) => new Promise<any>((ok) => { let s = ""; req.on("data", (c) => s += c); req.on("end", () => { try { ok(JSON.parse(s || "{}")) } catch { ok({}) } }) })

function daemon(): Server {
  return createServer(async (req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    if (path.startsWith("/demo-voices/")) { res.writeHead(200, { "content-type": "audio/ogg" }); return res.end(readFileSync(join(voices, path.slice(13).replace(/[^\w.-]/g, "")))) }
    if (path === "/v1/health") return json(res, 200, { ok: true })
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n"); streams.add(res); req.on("close", () => streams.delete(res)); return
    }
    if (path === "/v1/transcript") { const id = url.searchParams.get("session") ?? ""; return json(res, 200, { entries: S.transcript(id), evidence: "process", id, signature: "site-" + S.state.releaseSent }) }
    const send = /^\/v1\/sessions\/([^/]+)\/send$/.exec(path)
    if (send && req.method === "POST") {
      const b = await body(req)
      if (decodeURIComponent(send[1]) !== IDS.release) return json(res, 404, { error: { code: "not_found" } })
      S.state.releaseSent = true; S.state.sentText = String(b.text || ""); push()
      return json(res, 200, { ok: true, action: "typed", id: IDS.release })
    }
    // Answering Release 2.4's question: the copilot presses the option's number.
    const key = /^\/v1\/sessions\/([^/]+)\/key$/.exec(path)
    if (key && req.method === "POST") {
      const b = await body(req), row = S.sessions().find((s) => s.id === decodeURIComponent(key[1]))
      const option = row?.menu?.options.find((o: { n: number }) => String(o.n) === String(b.key))
      if (!option) return json(res, 404, { error: { code: "not_found" } })
      S.state.releaseSent = true; S.state.sentText = option.label; push()
      return json(res, 200, { ok: true })
    }
    const about = /^\/v1\/sessions\/([^/]+)\/(info|git)$/.exec(path)
    if (about) {
      const row = S.sessions().find((s) => s.id === decodeURIComponent(about[1])); if (!row) return json(res, 404, { error: "not_found" })
      if (about[2] === "git") return json(res, 200, { git: { ahead: 0, behind: 0, branch: row.id === IDS.release ? "release/2.4" : "main", clean: true, head: "0123456789abcdef", files: [] } })
      return json(res, 200, { info: { session: { id: row.id, title: row.label, assistant: row.assistant, namingAssistant: row.assistant, sessionId: row.sessionId, cwd: row.cwd, model: row.assistant === "codex" ? "gpt-5.5" : "claude-opus-5-5" },
        models: [{ id: "claude-opus-5-5", name: "Opus 5.5" }], context: { usedPercent: 22 }, deploy: [], links: [] } })
    }
    if (path === "/v1/settings/copilot") return json(res, 200, { key_set: true, key_hint: "demo", model: "gpt-realtime-mini", eagerness: "low", voice: "marin", speed: "1.0",
      extra_instructions: "", briefing: true, brief: true, session_recaps: "on_demand", engine: "realtime", work_enabled: false })
    // The latest summary a Session writes of itself, when the call asks for it.
    if (path === "/v1/voice/copilot-recap" && req.method === "POST") {
      // A Session the film wrote no summary for sums itself up in its last reply.
      const asked = await body(req)
      const id = String(asked.session ?? "")
      const text = S.latest(id) || (S.transcript(id).filter((e) => e.role === "assistant").at(-1)?.text ?? "")
      push()
      return text ? json(res, 200, { recap: text, at: Math.floor(Date.now() / 1000), current: true }) : json(res, 404, { error: { code: "not_found" } })
    }
    if (path === "/v1/voice/copilot-journal") return json(res, 200, { ok: true })
    if (path === "/v1/voice/copilot-session") return json(res, 200, { client_secret: "ek_demo", model: "gpt-realtime-mini", eagerness: "low", voice: "marin", speed: "1.0", brief: true, briefing: true })
    if (path === "/v1/voice/copilot-briefing") return json(res, 200, { briefing: S.briefing })
    if (path === "/v1/personas") return json(res, 200, { license: "MIT", personas: [] })
    if (path === "/v1/places") return json(res, 200, { places: S.places, assistants: [{ id: "claude", label: "Claude" }, { id: "codex", label: "Codex" }] })
    if (path === "/v1/provider-quotas") return json(res, 200, { at: Math.floor(Date.now() / 1000), updating: false, providers: [
      { id: "claude", label: "Claude", source: "cli", stale: false, observed_at: Math.floor(Date.now() / 1000) - 40, windows: [{ name: "7d", used_percent: 31, resets_at: Math.floor(Date.now() / 1000) + 3 * 86400 }] }] })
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
  const film = await import(join(demo, "story.mjs"))
  S = film.story(SITE_LANG); IDS = film.IDS; steps = film.steps
  for (const id of Object.keys(S.lines)) assert.ok(existsSync(join(voices, id + ".ogg")), "the film's voice " + SITE_LANG + "/" + id + ".ogg is missing")
  server = daemon(); await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start({ autoplay: true })
})
after(async () => {
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

/**
 * The film's Realtime stand-in answers `session.updated` with twelve unnamed
 * tools; the console now waits for the tools it asked for, by name, before the
 * call is ready. This echoes the names from the client's own `session.update`
 * on the stand-in's channel, and changes nothing else it says.
 */
const ECHO_TOOLS = `(() => {
  const Peer = window.RTCPeerConnection
  window.RTCPeerConnection = class extends Peer {
    createDataChannel(...a) {
      const dc = super.createDataChannel(...a)
      let asked = [], handler = null
      const send = dc.send.bind(dc)
      dc.send = (text) => { try { const ev = JSON.parse(text); if (ev.type === 'session.update' && Array.isArray(ev.session?.tools)) asked = ev.session.tools } catch {} return send(text) }
      Object.defineProperty(dc, 'onmessage', { get: () => handler, set: (fn) => { handler = fn && ((m) => {
        const ev = JSON.parse(m.data)
        if (ev.type === 'session.updated') return fn({ data: JSON.stringify({ ...ev, session: { ...ev.session, tools: asked } }) })
        return fn(m)
      }) } })
      return dc
    }
  }
})()`

// No Web Push in this browser, so the sidebar's offer to set it up stays hidden, as in the films.
const NO_PUSH = "try { delete window.PushManager; delete ServiceWorkerRegistration.prototype.pushManager } catch {}"

test("site shot: the voice copilot's call, its bubble, and a decision it sent", { skip: SKIP }, async () => {
  // The guide's desktop pictures are 1600 × 900: a 1600 × 900 window at 1×.
  const page: Page = await chrome.open({ width: 1600, height: 900, scale: 1,
    init: "try{localStorage.clear();localStorage.setItem('clawdline.first-session-tour','done')}catch{};" + NO_PUSH + ";window.__DEMO_LINES=" + JSON.stringify(S.lines) + ";" + readFileSync(join(demo, "call-stand-in.js"), "utf8") + ";" + ECHO_TOOLS })
  try {
    await page.goto(origin + "/")
    await page.until(`!!document.querySelector('#copilot-call') && document.querySelectorAll('li.row').length >= 6`)
    await sleep(1200)
    await page.run(`void window.__demo.run(${JSON.stringify(call())}).catch((e) => { window.__demoFailed = String(e) }), 1`)
    await page.click("#copilot-call")
    // 1. The sheet after the overview: the person's question and the copilot's answer.
    await page.until(`window.__demo.stage === 'hold:minimize'`, 40_000).catch(async (e) => {
      throw new Error(e.message + "\n" + await page.run(`JSON.stringify({ stage: window.__demo?.stage, failed: window.__demoFailed, logs: [...document.querySelectorAll('.realtime-log li, [class*=log] li')].map((e) => e.textContent).slice(-12), sheet: document.querySelector('.realtime-modal-sheet')?.textContent?.slice(0, 600) ?? null, clips: window.__demo?.clips?.length })`))
    })
    await sleep(900)
    const sheet = await page.run(`(() => { const r = document.querySelector('.realtime-modal-sheet').getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)
    // The guide's picture is the sheet alone at 2×.
    await page.send("Emulation.setDeviceMetricsOverride", { width: 1600, height: 900, deviceScaleFactor: 2, mobile: false })
    await sleep(500)
    await capture(page, "cloud-copilot-call", { clip: sheet, forbid: [NO_DATA] })
    await page.send("Emulation.setDeviceMetricsOverride", { width: 1600, height: 900, deviceScaleFactor: 1, mobile: false })
    await sleep(300)
    // 2. Shrunk to its bubble while the copilot tells what Search rebuild did.
    await page.click(".realtime-minimize-btn")
    await page.run(`window.__demo.release = 'minimize'`)
    await page.until(`window.__demo.tools.length >= 2 && !!document.querySelector('.copilot-bubble') && decodeURIComponent(location.hash).includes(${JSON.stringify(IDS.search)})`, 60_000)
    // While it speaks, not while it is still preparing the answer.
    await page.until(`!!document.querySelector('.copilot-bubble-body.state-speaking') && !document.querySelector('.copilot-bubble-notice')?.textContent?.trim()`, 30_000)
    await sleep(700)
    await capture(page, "cloud-copilot-bubble")
    // 3. Release 2.4 with the person's decision in it, sent by the copilot.
    await page.until(`window.__demo.tools.length >= 4`, 90_000)
    await page.until(`[...document.querySelectorAll('.entry[data-role="user"]')].some((e) => e.textContent.includes(${JSON.stringify(chosen)}))`, 15_000).catch(async (e) => {
      throw new Error(e.message + "\n" + await page.run(`JSON.stringify({ hash: location.hash, tools: window.__demo.tools.map((t) => t.name + " " + String(t.output).slice(0, 300)), sent: ${JSON.stringify("")} })`) + " sent=" + S.state.releaseSent + " " + S.state.sentText)
    })
    await sleep(1500)
    await capture(page, "cloud-copilot-send")
  } finally { await page.close() }
})
