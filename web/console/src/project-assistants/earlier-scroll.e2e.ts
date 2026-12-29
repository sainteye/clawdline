// Real Headless Chrome CDP check for Bots automatic load-earlier on scroll,
// centered load control, reading-anchor stability, and wheel-fling guard:
//
//   node --test --experimental-strip-types web/console/src/project-assistants/earlier-scroll.e2e.ts
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type Server } from "node:http"
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync, mkdirSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, join, basename } from "node:path"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const here = dirname(fileURLToPath(import.meta.url))
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
const shotsDir = process.env.EARLIER_SCROLL_SHOTS || ""

class Browser {
  private seq = 0
  private pending = new Map<number, { ok: (v: any) => void; fail: (e: Error) => void }>()
  private loads: string[] = []
  private ws: WebSocket
  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id === undefined) {
        if (msg.method === "Page.loadEventFired") this.loads.push(msg.sessionId)
        return
      }
      const p = this.pending.get(msg.id)
      this.pending.delete(msg.id)
      if (msg.error) p?.fail(new Error(msg.error.message))
      else p?.ok(msg.result)
    })
  }
  static async connect(url: string): Promise<Browser> {
    const ws = new WebSocket(url)
    await new Promise<void>((ok, fail) => {
      ws.addEventListener("open", () => ok())
      ws.addEventListener("error", () => fail(new Error("could not reach browser at " + url)))
    })
    return new Browser(ws)
  }
  send(method: string, params: object = {}, sessionId?: string): Promise<any> {
    const id = ++this.seq
    this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((ok, fail) => {
      const timer = setTimeout(() => fail(new Error(method + " timed out")), 15_000)
      this.pending.set(id, { ok: (v) => (clearTimeout(timer), ok(v)), fail: (e) => (clearTimeout(timer), fail(e)) })
    })
  }
  async loaded(sessionId: string, beforeCount: number): Promise<void> {
    const deadline = Date.now() + 10_000
    while (!this.loads.slice(beforeCount).includes(sessionId)) {
      if (Date.now() > deadline) throw new Error("page load timed out")
      await new Promise((r) => setTimeout(r, 40))
    }
  }
  get loadCount() { return this.loads.length }
  close() { this.ws.close() }
}

let server: Server
let browserProcess: ChildProcess
let browser: Browser
let profile: string
let origin: string

before(async () => {
  assert.ok(existsSync(chrome), "no Chrome at " + chrome + "; set CHROME")
  if (shotsDir) mkdirSync(shotsDir, { recursive: true })
  const bundle = await build({
    entryPoints: [join(here, "fixtures.ts")],
    outfile: "project-assistants-fixture.js",
    write: false,
    bundle: true,
    format: "esm",
    platform: "browser",
    jsx: "automatic",
    define: { "process.env.NODE_ENV": '"development"' },
  })
  const files = new Map<string, [string, Uint8Array | Buffer]>(
    bundle.outputFiles.map((file) => [
      "/" + basename(file.path),
      [file.path.endsWith(".css") ? "text/css" : "text/javascript", file.contents],
    ]),
  )
  files.set("/", ["text/html; charset=utf-8", readFileSync(join(here, "../../tools/fixtures/project-assistants.html"))])
  for (const tag of ["en", "zh-Hant"]) {
    files.set(`/catalog/${tag}.json`, ["application/json", readFileSync(join(here, `../../public/catalogs/${tag}.json`))])
  }
  server = createServer((req, res) => {
    const pathname = new URL(req.url || "/", "http://fixture").pathname
    const entry = files.get(pathname)
    if (!entry) { res.writeHead(404).end(); return }
    res.writeHead(200, { "Content-Type": entry[0] }).end(entry[1])
  })
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const addr = server.address()
  origin = `http://127.0.0.1:${typeof addr === "object" && addr ? addr.port : 0}`

  profile = mkdtempSync(join(tmpdir(), "clawdline-bots-earlier-"))
  browserProcess = spawn(chrome, [
    "--headless=new",
    "--disable-features=OmniboxEverywhere",
    "--remote-debugging-port=0",
    "--use-mock-keychain",
    "--user-data-dir=" + profile,
    "--no-first-run",
    "--no-default-browser-check",
    "about:blank",
  ])
  const endpoint = await new Promise<string>((ok, fail) => {
    let said = ""
    const timer = setTimeout(() => fail(new Error("Chrome did not start: " + said)), 20_000)
    browserProcess.stderr?.on("data", (chunk) => {
      said += String(chunk)
      const match = said.match(/DevTools listening on (ws:\/\/\S+)/)
      if (match) { clearTimeout(timer); ok(match[1]) }
    })
    browserProcess.once("exit", (code) => { clearTimeout(timer); fail(new Error("Chrome exited " + code + ": " + said)) })
  })
  browser = await Browser.connect(endpoint)
})

after(async () => {
  browser?.close()
  if (browserProcess && browserProcess.exitCode === null) {
    const exited = new Promise<void>((resolve) => browserProcess.once("exit", () => resolve()))
    browserProcess.kill()
    await Promise.race([exited, new Promise<void>((r) => setTimeout(r, 3000))])
  }
  server?.close()
  if (profile) rmSync(profile, { recursive: true, force: true })
})

const HISTORY_CALLS = `window.botsFixture.log.filter(r => r.method === "view" && r.request?.mode === "history").length`
const BOT_ROW = `.pa-bot-row[data-bot-key='["studio","bot-0"]']`

async function openFixturePage(viewport: { width: number; height: number; mobile: boolean }) {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: s } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async <T = any>(expression: string): Promise<T> => {
    const { result, exceptionDetails } = await browser.send(
      "Runtime.evaluate",
      { expression, returnByValue: true, awaitPromise: true },
      s,
    )
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  const waitFor = async (expr: string, label: string, timeoutMs = 8000) => {
    const deadline = Date.now() + timeoutMs
    while (!(await run<boolean>(expr))) {
      if (Date.now() > deadline) assert.fail("timed out waiting for: " + label)
      await new Promise((r) => setTimeout(r, 30))
    }
  }
  const wheel = (x: number, y: number, deltaY: number) =>
    browser.send("Input.dispatchMouseEvent", { type: "mouseWheel", x, y, deltaX: 0, deltaY }, s)
  const shot = async (name: string) => {
    if (!shotsDir) return
    const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, s)
    writeFileSync(join(shotsDir, `${name}.png`), Buffer.from(data, "base64"))
  }

  await browser.send("Page.enable", {}, s)
  await browser.send("Runtime.enable", {}, s)
  await browser.send("Page.addScriptToEvaluateOnNewDocument", { source: `localStorage.setItem("ui_language", "zh-Hant")` }, s)
  await browser.send("Emulation.setDeviceMetricsOverride", { ...viewport, deviceScaleFactor: viewport.mobile ? 2 : 1 }, s)
  const beforeLoad = browser.loadCount
  await browser.send("Page.navigate", { url: `${origin}/?lang=zh-Hant&header=1` }, s)
  await browser.loaded(s, beforeLoad)
  await waitFor("!!window.botsFixture", "botsFixture ready")

  const openBotWithHistory = async (count: number) => {
    await run(`(() => { window.botsFixture.a.seedHistory(${count}); window.botsFixture.open() })()`)
    await waitFor(`!!document.querySelector(${JSON.stringify(BOT_ROW)})`, "bot row ready")
    await run(`document.querySelector(${JSON.stringify(BOT_ROW)}).click()`)
    await waitFor(`document.querySelector(".pa-chat-scroll")?.textContent.includes("History message ${count}")`, "initial history rendered")
  }

  return {
    targetId,
    s,
    run,
    waitFor,
    wheel,
    shot,
    openBotWithHistory,
    close: () => browser.send("Target.closeTarget", { targetId }).catch(() => undefined),
  }
}

test("desk: earlier button is centered, scrolling near top auto-loads, preserves exact reading anchor during pending scroll and last page", async () => {
  const p = await openFixturePage({ width: 1280, height: 800, mobile: false })
  try {
    await p.openBotWithHistory(150)
    await p.waitFor(`!!document.querySelector(".pa-earlier-bar button")`, "earlier button mounted")

    // Programmatic scroll to top does not auto-load, and lets us inspect button centering.
    await p.run(`(() => { const el = document.querySelector(".pa-chat-scroll"); el.scrollTop = 0 })()`)
    await new Promise((r) => setTimeout(r, 80))
    const alignment = await p.run<{ contentCenter: number; buttonCenter: number; historyCalls: number }>(`(() => {
      const content = document.querySelector(".pa-chat-content").getBoundingClientRect()
      const btn = document.querySelector(".pa-earlier-bar button").getBoundingClientRect()
      return {
        contentCenter: content.left + content.width / 2,
        buttonCenter: btn.left + btn.width / 2,
        historyCalls: ${HISTORY_CALLS},
      }
    })()`)
    assert.equal(alignment.historyCalls, 0, "programmatic scrollTop=0 must not auto-load history")
    assert.ok(
      Math.abs(alignment.buttonCenter - alignment.contentCenter) <= 2,
      `earlier button should be centered inside chat content (btn=${alignment.buttonCenter}, content=${alignment.contentCenter})`,
    )
    await p.shot("desk-centered-earlier-button")

    // Move away from top, then scroll downward inside the lookahead band -> must not auto-load.
    const box = await p.run<{ x: number; y: number }>(`(() => {
      const el = document.querySelector(".pa-chat-scroll")
      el.scrollTop = 180
      const r = el.getBoundingClientRect()
      return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) }
    })()`)
    await p.wheel(box.x, box.y, 160)
    await new Promise((r) => setTimeout(r, 120))
    assert.equal(
      await p.run<number>(HISTORY_CALLS),
      0,
      "scrolling downward near the top must not trigger earlier history",
    )

    // Hold history read so we can keep scrolling while it is in flight, then verify anchor holds the CURRENT row.
    await p.run(`(() => {
      const el = document.querySelector(".pa-chat-scroll")
      el.scrollTop = 900
      window.botsFixture.a.holdHistory()
    })()`)
    for (let i = 0; i < 6; i++) {
      await p.wheel(box.x, box.y, -120)
      await new Promise((r) => setTimeout(r, 20))
    }
    await p.waitFor(`${HISTORY_CALLS} === 1`, "auto history read started")
    await p.waitFor(`document.querySelector(".pa-earlier-bar button")?.textContent === "正在載入較早的訊息…"`, "loading label shown")

    // Keep scrolling while the history request is still pending!
    await p.run(`(() => { document.querySelector(".pa-chat-scroll").scrollTop = 140 })()`)
    await new Promise((r) => setTimeout(r, 30))
    const beforeFirstPage = await p.run<{ id: string; top: number }>(`(() => {
      const scroller = document.querySelector(".pa-chat-scroll")
      const vTop = scroller.getBoundingClientRect().top
      const row = [...scroller.querySelectorAll("[data-message-id]")].find(n => n.getBoundingClientRect().bottom > vTop)
      return { id: row.getAttribute("data-message-id"), top: row.getBoundingClientRect().top }
    })()`)

    await p.run(`window.botsFixture.a.releaseHistory()`)
    await p.waitFor(`document.querySelector(".pa-chat-scroll")?.textContent.includes("History message 31")`, "second page rendered")
    const afterFirstPageTop = await p.run<number>(
      `document.querySelector('[data-message-id="${beforeFirstPage.id}"]').getBoundingClientRect().top`,
    )
    assert.ok(
      Math.abs(afterFirstPageTop - beforeFirstPage.top) <= 2,
      `reading anchor ${beforeFirstPage.id} jumped from ${beforeFirstPage.top} to ${afterFirstPageTop}`,
    )

    // Pause past FLING_GAP_MS before starting a new upward scroll for the final page (1..30).
    await new Promise((r) => setTimeout(r, 200))
    await p.run(`(() => {
      const el = document.querySelector(".pa-chat-scroll")
      el.scrollTop = 700
      window.botsFixture.a.holdHistory()
    })()`)
    for (let i = 0; i < 6; i++) {
      await p.wheel(box.x, box.y, -120)
      await new Promise((r) => setTimeout(r, 20))
    }
    await p.waitFor(`${HISTORY_CALLS} === 2`, "final auto history read started")
    const beforeLastPage = await p.run<{ id: string; top: number }>(`(() => {
      const scroller = document.querySelector(".pa-chat-scroll")
      const vTop = scroller.getBoundingClientRect().top
      const row = [...scroller.querySelectorAll("[data-message-id]")].find(n => n.getBoundingClientRect().bottom > vTop)
      return { id: row.getAttribute("data-message-id"), top: row.getBoundingClientRect().top }
    })()`)
    await p.run(`window.botsFixture.a.releaseHistory()`)
    await p.waitFor(`document.querySelector(".pa-chat-scroll")?.textContent.includes("History message 1")`, "oldest page rendered")
    assert.equal(await p.run<boolean>(`document.querySelector(".pa-earlier-bar") === null`), true, "earlier bar disappears when no more history")
    const afterLastPageTop = await p.run<number>(
      `document.querySelector('[data-message-id="${beforeLastPage.id}"]').getBoundingClientRect().top`,
    )
    assert.ok(
      Math.abs(afterLastPageTop - beforeLastPage.top) <= 2,
      `reading anchor ${beforeLastPage.id} drifted when top bar disappeared (${beforeLastPage.top} -> ${afterLastPageTop})`,
    )
  } finally {
    await p.close()
  }
})

test("desk: wheel fling to top auto-loads and does not carry the reader into the older page", async () => {
  const p = await openFixturePage({ width: 1280, height: 800, mobile: false })
  try {
    await p.openBotWithHistory(150)

    const box = await p.run<{ x: number; y: number }>(`(() => {
      const el = document.querySelector(".pa-chat-scroll")
      el.scrollTop = 1400
      window.botsFixture.a.holdHistory()
      const r = el.getBoundingClientRect()
      return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) }
    })()`)
    await new Promise((r) => setTimeout(r, 100))

    let released = false
    let releaseAt = Infinity
    let landed: { id: string; top: number } | null = null
    for (let i = 0; i < 45; i++) {
      await p.wheel(box.x, box.y, -Math.max(10, Math.round(120 * 0.95 ** i)))
      await new Promise((r) => setTimeout(r, 16))
      if (!released && await p.run<boolean>(`${HISTORY_CALLS} === 1`)) {
        released = true
        releaseAt = i + 8
      }
      if (i === releaseAt) await p.run(`window.botsFixture.a.releaseHistory()`)
      if (landed === null && await p.run<boolean>(`document.querySelector(".pa-chat-scroll")?.textContent.includes("History message 31")`)) {
        landed = await p.run<{ id: string; top: number }>(`(() => {
          const scroller = document.querySelector(".pa-chat-scroll")
          const vTop = scroller.getBoundingClientRect().top
          const row = [...scroller.querySelectorAll("[data-message-id]")].find(n => n.getBoundingClientRect().bottom > vTop)
          return { id: row.getAttribute("data-message-id"), top: row.getBoundingClientRect().top }
        })()`)
      }
    }
    assert.ok(landed !== null, "wheel fling did not auto-load the older page")
    const afterFlingTop = await p.run<number>(
      `document.querySelector('[data-message-id="${landed.id}"]').getBoundingClientRect().top`,
    )
    const drift = afterFlingTop - landed.top
    assert.ok(Math.abs(drift) <= 40, `remaining wheel fling carried the reader ${Math.round(drift)}px into the older page`)

    // After the fling pauses, a new upward wheel scrolls normally.
    await new Promise((r) => setTimeout(r, 300))
    const heldTop = await p.run<number>(`document.querySelector(".pa-chat-scroll").scrollTop`)
    await p.wheel(box.x, box.y, -120)
    await new Promise((r) => setTimeout(r, 200))
    const movedTop = await p.run<number>(`document.querySelector(".pa-chat-scroll").scrollTop`)
    assert.ok(movedTop < heldTop - 20, `scroll after fling pause was swallowed (before=${heldTop}, after=${movedTop})`)
  } finally {
    await p.close()
  }
})

test("phone: earlier button is centered and touch-scroll preserves anchor", async () => {
  const p = await openFixturePage({ width: 390, height: 844, mobile: true })
  try {
    await p.openBotWithHistory(150)
    await p.waitFor(`!!document.querySelector(".pa-earlier-bar button")`, "mobile earlier button mounted")

    await p.run(`(() => { document.querySelector(".pa-chat-scroll").scrollTop = 0 })()`)
    await new Promise((r) => setTimeout(r, 60))
    const alignment = await p.run<{ contentCenter: number; buttonCenter: number }>(`(() => {
      const content = document.querySelector(".pa-chat-content").getBoundingClientRect()
      const btn = document.querySelector(".pa-earlier-bar button").getBoundingClientRect()
      return { contentCenter: content.left + content.width / 2, buttonCenter: btn.left + btn.width / 2 }
    })()`)
    assert.ok(
      Math.abs(alignment.buttonCenter - alignment.contentCenter) <= 2,
      `mobile earlier button should be centered (btn=${alignment.buttonCenter}, content=${alignment.contentCenter})`,
    )
    await p.shot("phone-centered-earlier-button")

    // Simulate touch gesture + scroll near top -> auto-load triggers and keeps reading place + restores overflowY.
    const before = await p.run<{ id: string; top: number }>(`(() => {
      const scroller = document.querySelector(".pa-chat-scroll")
      scroller.scrollTop = 260
      scroller.dispatchEvent(new PointerEvent("pointerdown", { pointerType: "touch", bubbles: true }))
      scroller.scrollTop = 120
      scroller.dispatchEvent(new Event("scroll"))
      const vTop = scroller.getBoundingClientRect().top
      const row = [...scroller.querySelectorAll("[data-message-id]")].find(n => n.getBoundingClientRect().bottom > vTop)
      return { id: row.getAttribute("data-message-id"), top: row.getBoundingClientRect().top }
    })()`)
    await p.waitFor(`document.querySelector(".pa-chat-scroll")?.textContent.includes("History message 31")`, "mobile older page loaded")
    await p.run(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))`)
    const after = await p.run<{ top: number; overflowY: string }>(`(() => ({
      top: document.querySelector('[data-message-id="${before.id}"]').getBoundingClientRect().top,
      overflowY: document.querySelector(".pa-chat-scroll").style.overflowY,
    }))()`)
    assert.equal(after.overflowY, "", "touch fling guard restored overflowY")
    assert.ok(Math.abs(after.top - before.top) <= 2, `mobile anchor drifted from ${before.top} to ${after.top}`)
  } finally {
    await p.close()
  }
})
