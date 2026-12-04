// The browser half of the website's pictures: one headless Chrome per run,
// pages at a given size, a check that no loading or error line is on screen,
// and writing each picture under the website's `public/` layout. The scenes
// are in the `site-shots*.e2e.ts` files; docs/site-shots.md is the whole of it.
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import type { IncomingMessage, ServerResponse } from "node:http"
import { tmpdir } from "node:os"
import { dirname, extname, join, normalize, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { SITE_LANG, SITE_SHOTS, badStateTexts, sitePath, type SceneName } from "./site-shots.ts"

export const dist = resolve(dirname(fileURLToPath(import.meta.url)), "../../dist")
const chromePath = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
export const sleep = (ms: number) => new Promise((ok) => setTimeout(ok, ms))

type Pending = { ok: (v: any) => void; fail: (e: Error) => void }

export type Viewport = { width: number; height: number; scale?: number; mobile?: boolean }
export type PageOptions = Viewport & {
  /** A fixed wall clock for the page, as an ISO time. */
  now?: string
  /** BCP 47 locale for dates and numbers. */
  locale?: string
  /** A script run before any of the page's own. */
  init?: string
}

export type Page = {
  run: (expression: string) => Promise<any>
  until: (expression: string, timeoutMs?: number) => Promise<void>
  send: (method: string, params?: object) => Promise<any>
  goto: (url: string) => Promise<void>
  /** Clicks the centre of the first element matching `sel`, as a mouse or a finger. */
  click: (sel: string) => Promise<void>
  close: () => Promise<void>
}

export type ShotOptions = {
  format?: "png" | "jpeg"
  quality?: number
  /** A region in CSS pixels; the picture is it at the page's scale. */
  clip?: { x: number; y: number; width: number; height: number }
  /** Extra words that must not be on screen, beyond the catalog's loading and error lines. */
  forbid?: string[]
  /** Selectors of elements whose words are allowed to contain a bad-state line (none by default). */
  allowWithin?: string[]
}

export class Chrome {
  private seq = 0
  private pending = new Map<number, Pending>()
  private loads: string[] = []
  private ws: WebSocket
  private proc: ChildProcess
  private profile: string
  private constructor(ws: WebSocket, proc: ChildProcess, profile: string) {
    this.ws = ws; this.proc = proc; this.profile = profile
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id === undefined) { if (msg.method === "Page.loadEventFired") this.loads.push(msg.sessionId); return }
      const p = this.pending.get(msg.id); this.pending.delete(msg.id)
      if (msg.error) p?.fail(new Error(msg.error.message)); else p?.ok(msg.result)
    })
  }

  /**
   * Starts headless Chrome in the picture's language, so its own controls (a time field) speak it too.
   * `autoplay` lets a page play sound without a gesture, as the voice copilot's scripted call needs.
   */
  static async start(options: { autoplay?: boolean } = {}): Promise<Chrome> {
    assert.ok(existsSync(chromePath), "Chrome is required at " + chromePath)
    const ui = SITE_LANG === "en" ? "en-US" : "zh-TW"
    const profile = mkdtempSync(join(tmpdir(), "clawdline-site-shots-"))
    const proc = spawn(chromePath, ["--headless=new", "--disable-features=OmniboxEverywhere", "--remote-debugging-port=0", "--use-mock-keychain",
      "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check", "--hide-scrollbars", "--force-color-profile=srgb",
      "--lang=" + ui, "--accept-lang=" + ui, ...(options.autoplay ? ["--autoplay-policy=no-user-gesture-required"] : []),
      // macOS Chrome draws its own controls (a time field) in the system's languages whatever
      // --lang says; Cocoa reads -AppleLanguages from the arguments. Chrome also takes the value
      // as its first page's address, so it stands in place of about:blank.
      ...(process.platform === "darwin" ? ["-AppleLanguages", `(${ui})`] : ["about:blank"])])
    const endpoint = await new Promise<string>((ok, fail) => {
      let said = ""; const timer = setTimeout(() => { proc.kill(); fail(new Error("Chrome did not start: " + said)) }, 20_000)
      proc.stderr?.on("data", (chunk) => { said += String(chunk); const match = /DevTools listening on (ws:\/\/\S+)/.exec(said); if (match) { clearTimeout(timer); ok(match[1]) } })
    })
    const ws = new WebSocket(endpoint)
    await new Promise<void>((ok, fail) => { ws.addEventListener("open", () => ok()); ws.addEventListener("error", () => fail(new Error("Chrome unreachable"))) })
    return new Chrome(ws, proc, profile)
  }

  send(method: string, params: object = {}, sessionId?: string): Promise<any> {
    const id = ++this.seq; this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((ok, fail) => {
      const timer = setTimeout(() => fail(new Error(method + " timed out")), 15_000)
      this.pending.set(id, { ok: (v) => { clearTimeout(timer); ok(v) }, fail: (e) => { clearTimeout(timer); fail(e) } })
    })
  }

  async open(options: PageOptions): Promise<Page> {
    const { targetId } = await this.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await this.send("Target.attachToTarget", { targetId, flatten: true })
    const send = (method: string, params: object = {}) => this.send(method, params, id)
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true, userGesture: true })
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    const until = async (expression: string, timeoutMs = 8000) => {
      const deadline = Date.now() + timeoutMs
      while (!(await run(expression))) { if (Date.now() > deadline) assert.fail("the page never reached " + expression); await sleep(50) }
    }
    await send("Page.enable"); await send("Runtime.enable")
    await send("Emulation.setDeviceMetricsOverride", { width: options.width, height: options.height, deviceScaleFactor: options.scale ?? 2, mobile: !!options.mobile })
    if (options.mobile) await send("Emulation.setTouchEmulationEnabled", { enabled: true })
    await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] })
    await send("Emulation.setTimezoneOverride", { timezoneId: "Asia/Taipei" })
    await send("Emulation.setLocaleOverride", { locale: options.locale ?? (SITE_LANG === "en" ? "en-US" : "zh-TW") }).catch(() => {})
    if (options.now) await send("Page.addScriptToEvaluateOnNewDocument", { source: `{const fixed=${Date.parse(options.now)},D=Date;class F extends D{constructor(...a){a.length?super(...a):super(fixed)}static now(){return fixed}};window.Date=F}` })
    if (options.init) await send("Page.addScriptToEvaluateOnNewDocument", { source: options.init })
    const goto = async (url: string) => {
      const mark = this.loads.length
      await send("Page.navigate", { url })
      const deadline = Date.now() + 10_000
      while (!this.loads.slice(mark).includes(id)) { if (Date.now() > deadline) throw new Error("page did not load: " + url); await sleep(50) }
    }
    const click = async (sel: string) => {
      await until(`!!document.querySelector(${JSON.stringify(sel)})`)
      const at = await run(`(() => { const e = document.querySelector(${JSON.stringify(sel)}); e.scrollIntoView({ block: "nearest" }); const r = e.getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2] })()`)
      if (options.mobile) {
        await send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: at[0], y: at[1] }] })
        await send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] })
      } else for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, x: at[0], y: at[1], button: "left", clickCount: 1 })
    }
    return { run, until, send, goto, click, close: async () => { await this.send("Target.closeTarget", { targetId }) } }
  }

  async stop() {
    this.ws.close()
    if (this.proc.exitCode === null) {
      const gone = new Promise((ok) => this.proc.once("exit", ok))
      this.proc.kill()
      await Promise.race([gone, sleep(5000)])
    }
    rmSync(this.profile, { recursive: true, force: true, maxRetries: 5 })
  }
}

/**
 * Fails when a loading or error line from the console's catalog, or one of
 * `forbid`, is anywhere in the page's visible words: a picture of "Quota could
 * not be read." or "Loading…" is a capture to fix, not a picture to publish.
 */
export async function assertClean(page: Page, scene: string, forbid: string[] = [], allowWithin: string[] = []) {
  const bad = [...badStateTexts(readFileSync(join(dist, "catalogs", SITE_LANG + ".json"), "utf8")), ...forbid]
  const found: string[] = await page.run(`(() => {
    const allow = ${JSON.stringify(allowWithin)}
    const words = []
    const visible = (el) => { for (let e = el; e; e = e.parentElement) { const s = getComputedStyle(e); if (s.display === "none" || s.visibility === "hidden" || s.opacity === "0") return false } const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0 && r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth }
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      const el = n.parentElement
      if (!el || !n.textContent.trim() || !visible(el) || allow.some((sel) => el.closest(sel))) continue
      words.push(n.textContent)
    }
    const text = words.join("\\n")
    return ${JSON.stringify(bad)}.filter((line) => text.includes(line))
  })()`)
  assert.deepEqual(found, [], `${scene}: a loading or error line is on screen`)
}

/** Waits for fonts, pictures and two frames, checks the screen and writes the scene's picture where the website keeps it. */
export async function capture(page: Page, scene: SceneName, options: ShotOptions = {}) {
  await page.run(`document.fonts.ready.then(() => Promise.all([...document.images].map((i) => i.complete ? 0 : new Promise((r) => { i.onload = i.onerror = r })))).then(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r(1)))))`)
  await assertClean(page, scene, options.forbid, options.allowWithin)
  assert.equal(await page.run(`document.documentElement.lang.startsWith(${JSON.stringify(SITE_LANG === "en" ? "en" : "zh")})`), true, scene + ": the page is in the picture's language")
  const format = options.format ?? "png"
  const { data } = await page.send("Page.captureScreenshot", { format, ...(format === "jpeg" ? { quality: options.quality ?? 82 } : {}),
    ...(options.clip ? { clip: { ...options.clip, scale: 1 } } : {}) })
  const path = sitePath(scene)
  assert.ok(path, scene + ": the website has no picture for this language")
  const file = join(SITE_SHOTS, path)
  mkdirSync(dirname(file), { recursive: true })
  writeFileSync(file, Buffer.from(data, "base64"))
}

/**
 * The four built-in roles the squad uses, as `GET /v1/personas` serves them:
 * names and summaries read from the catalog itself, icons copied from
 * `internal/domain/persona/icons.go`.
 */
const ICONS: Record<string, { accent: string; palette: Record<string, string>; rows: string[] }> = {
  architect: { accent: "B", palette: { B: "#6c7bd9", o: "#141416", Y: "#f2c14e", y: "#c9962a" },
    rows: ["..YYYY..", ".YYYYYY.", "yyyyyyyy", ".BoBBoB.", ".BBBBBB.", ".BBBBBB.", "..B..B.."] },
  backend: { accent: "B", palette: { B: "#3f8f86", o: "#141416", A: "#9be7c4", g: "#56e39a", d: "#24524c" },
    rows: ["...AA...", "...dd...", ".BBBBBB.", ".BoBBoB.", ".dddddd.", ".dgdgdg.", "..B..B.."] },
  "reality-checker": { accent: "B", palette: { B: "#e0664f", o: "#141416", c: "#2f9e5b", W: "#f4efe3", A: "#ffd166" },
    rows: ["...AA...", "...BB...", ".BBBBBB.", ".BoBBoB.", ".BWWWcB.", ".BcWcWB.", ".BWcWWB."] },
  "code-reviewer": { accent: "B", palette: { B: "#a371f7", o: "#141416", G: "#f0f0f0", A: "#f0f0f0" },
    rows: ["...AA...", "...BB...", ".BBBBBB.", "GGGGGGGG", ".GoBBoG.", ".BBBBBB.", "..B..B.."] },
}
const catalog = resolve(dirname(fileURLToPath(import.meta.url)), "../../../../internal/domain/persona/catalog")
export const personas = () => ({
  license: "MIT",
  personas: Object.entries(ICONS).map(([id, art]) => {
    const head = readFileSync(join(catalog, id + ".md"), "utf8").split("\n---")[0]
    const field = (key: string) => (new RegExp("^" + key + ": (.+)$", "m").exec(head)?.[1] ?? "").trim()
    return {
      id, name: { en: field("name_en"), "zh-Hant": field("name_zh") }, summary: { en: field("summary_en"), "zh-Hant": field("summary_zh") },
      suggested_kinds: [], icon: { accent: art.palette[art.accent], cells: art.rows.map((row) => [...row].map((c) => c === "." ? null : art.palette[c])) },
    }
  }),
})


const TYPES: Record<string, string> = { ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json", ".png": "image/png", ".webp": "image/webp", ".ico": "image/x-icon" }
export function json(res: ServerResponse, status: number, value: unknown) { res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(value)) }
function page(): string {
  const html = readFileSync(join(dist, "index.html"), "utf8")
  const words = JSON.parse(readFileSync(join(dist, "strings", "zh-Hant.json"), "utf8"))
  words.lang = "zh-Hant"; words.dir = "ltr"
  return html.replace("<!-- clawdline:strings -->", "<script>localStorage.setItem('ui_language'," + JSON.stringify(SITE_LANG) + ");window.__strings=" + JSON.stringify(words).replaceAll("</", "<\\/") + "</script>")
    .replace("<!-- clawdline:cloud -->", "")
}


/**
 * The stand-in daemon's tail: an unanswered /v1 route is a 404 the page shows
 * as it would against an older daemon, and anything else is the built console,
 * its page carrying the picture's language.
 */
export function serveConsole(req: IncomingMessage, res: ServerResponse, path: string) {
  if (path === "/v1/strings") {
    const url = new URL(req.url ?? "/", "http://fixture")
    const file = join(dist, "catalogs", (url.searchParams.get("lang") || SITE_LANG) + ".json")
    return existsSync(file) ? json(res, 200, JSON.parse(readFileSync(file, "utf8"))) : json(res, 404, { error: "not_found" })
  }
  if (path.startsWith("/v1/")) return json(res, 404, { error: "not_found", detail: path })
  if (path === "/") { res.writeHead(200, { "content-type": "text/html; charset=utf-8" }); return res.end(page()) }
  const file = normalize(join(dist, path))
  if (!file.startsWith(dist + "/") || !existsSync(file) || !statSync(file).isFile()) return json(res, 404, {})
  res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" }); res.end(readFileSync(file))
}
