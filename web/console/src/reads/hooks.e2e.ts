// The shared read and clock hooks in a real browser with the real React:
//
//   node --test --experimental-strip-types web/console/src/reads/hooks.e2e.ts
//
// A page bundled from `reads/hooks.ts` with esbuild is served on a loopback
// port and headless Chrome (CHROME, else the usual macOS install) loads it.
// The page counts the intervals it has running by wrapping `setInterval`, and
// says it is hidden the way a browser does, through `document.hidden` and a
// `visibilitychange` event; headless Chrome never hides a tab of its own.
//
// Named `.e2e.ts` so the unit run over `*.test.ts` does not start a browser.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type Server } from "node:http"
import { existsSync, mkdtempSync, rmSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"

const here = dirname(fileURLToPath(import.meta.url))
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

const PAGE = `
import { createElement as h, useEffect, useState } from "react"
import { createRoot } from "react-dom/client"
import { flushSync } from "react-dom"
import { useNow, useRead } from "./hooks.ts"

const live = new Set()
const set = window.setInterval.bind(window), clear = window.clearInterval.bind(window)
window.setInterval = (fn, ms) => { const id = set(fn, ms); live.add(id); return id }
window.clearInterval = (id) => { live.delete(id); clear(id) }
let hidden = false
Object.defineProperty(document, "hidden", { get: () => hidden })
Object.defineProperty(document, "visibilityState", { get: () => hidden ? "hidden" : "visible" })

function Ago({ ms, i }) { const now = useNow(ms); return h("span", { "data-ago": ms, "data-i": i }, String(now)) }
const answers = {}
function Reader({ id }) {
  const r = useRead(id, () => new Promise((ok) => { answers[id] = ok }))
  return h("output", { id: "read" }, r.status + ":" + (r.data ?? ""))
}
// A component that keeps the functions its first render was handed, as a
// useCallback with no dependencies or a listener added at mount does.
let early = null
let earlyReads = 0
function Early() {
  const r = useRead("early", () => Promise.resolve("read " + ++earlyReads))
  if (!early) early = { refresh: r.refresh, replace: r.replace }
  return h("output", { id: "early" }, r.status + ":" + (r.data ?? ""))
}
// An effect of the mount commit replaces before the first read answers.
function AtMount() {
  const r = useRead("at-mount", () => new Promise(() => {}))
  useEffect(() => { r.replace("at mount") }, [])
  return h("output", { id: "at-mount" }, r.status + ":" + (r.data ?? ""))
}
let pick = null
function App() {
  const [id, setId] = useState("a")
  pick = (next) => flushSync(() => setId(next))
  return h("div", null,
    Array.from({ length: 40 }, (_, i) => h(Ago, { key: "m" + i, ms: 60000, i })),
    Array.from({ length: 3 }, (_, i) => h(Ago, { key: "s" + i, ms: 250, i })),
    h(Reader, { id }), h(Early), h(AtMount))
}
const root = createRoot(document.getElementById("root"))
flushSync(() => root.render(h(App)))
window.probe = {
  live: () => live.size,
  hide(v) { hidden = v; document.dispatchEvent(new Event("visibilitychange")) },
  seconds: () => Number(document.querySelector('[data-ago="250"]').textContent),
  pick: (id) => pick(id),
  answer: (id, value) => answers[id](value),
  read: () => document.getElementById("read").textContent,
  early: () => document.getElementById("early").textContent,
  earlyReplace: (value) => early.replace(value),
  earlyRefresh: () => early.refresh(),
  atMount: () => document.getElementById("at-mount").textContent,
}
`

class Browser {
  private seq = 0
  private pending = new Map<number, { ok: (v: any) => void; fail: (e: Error) => void }>()
  private ws: WebSocket
  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id === undefined) return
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
      ws.addEventListener("error", () => fail(new Error("could not reach the browser at " + url)))
    })
    return new Browser(ws)
  }
  send(method: string, params: object = {}, sessionId?: string): Promise<any> {
    const id = ++this.seq
    this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((ok, fail) => {
      const timer = setTimeout(() => fail(new Error(method + " had no answer")), 15_000)
      this.pending.set(id, { ok: (v) => (clearTimeout(timer), ok(v)), fail: (e) => (clearTimeout(timer), fail(e)) })
    })
  }
  close() {
    this.ws.close()
  }
}

let server: Server
let browserProcess: ChildProcess
let browser: Browser
let profile: string
let session: string

async function evaluate<T>(expression: string): Promise<T> {
  const r = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, session)
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text)
  return r.result.value as T
}

const pause = (ms: number) => new Promise((r) => setTimeout(r, ms))

before(async () => {
  assert.ok(existsSync(chrome), "no Chrome at " + chrome + "; set CHROME")
  const bundle = await build({
    stdin: { contents: PAGE, resolveDir: here, loader: "js" },
    bundle: true, write: false, format: "esm", define: { "process.env.NODE_ENV": '"development"' },
  })
  const script = bundle.outputFiles[0].text
  server = createServer((req, res) => {
    if (req.url === "/page.js") {
      res.writeHead(200, { "content-type": "text/javascript" })
      res.end(script)
      return
    }
    res.writeHead(200, { "content-type": "text/html" })
    res.end('<!doctype html><div id="root"></div><script type="module" src="/page.js"></script>')
  })
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address()
  const origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  profile = mkdtempSync(join(tmpdir(), "clawdline-reads-"))
  browserProcess = spawn(chrome, ["--headless=new", "--disable-features=OmniboxEverywhere", "--remote-debugging-port=0", "--use-mock-keychain", "--user-data-dir=" + profile,
    "--no-first-run", "--no-default-browser-check", "about:blank"])
  const endpoint = await new Promise<string>((ok, fail) => {
    let said = ""
    const timer = setTimeout(() => fail(new Error("Chrome did not start: " + said)), 20_000)
    browserProcess.stderr?.on("data", (chunk) => {
      said += String(chunk)
      const found = /DevTools listening on (ws:\/\/\S+)/.exec(said)
      if (found) {
        clearTimeout(timer)
        ok(found[1])
      }
    })
  })
  browser = await Browser.connect(endpoint)
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  ;({ sessionId: session } = await browser.send("Target.attachToTarget", { targetId, flatten: true }))
  await browser.send("Runtime.enable", {}, session)
  await browser.send("Page.navigate", { url: origin + "/" }, session)
  const deadline = Date.now() + 10_000
  while (!(await evaluate<boolean>("!!window.probe").catch(() => false))) {
    if (Date.now() > deadline) throw new Error("the page did not start")
    await pause(50)
  }
})

after(async () => {
  browser?.close()
  if (browserProcess && browserProcess.exitCode === null) {
    const gone = new Promise((ok) => browserProcess.once("exit", ok))
    browserProcess.kill()
    await gone
  }
  server?.closeAllConnections()
  await new Promise<void>((ok) => (server ? server.close(() => ok()) : ok()))
  if (profile) rmSync(profile, { recursive: true, force: true, maxRetries: 5 })
})

test("forty-three clocks on two paces run two timers, none while hidden, and catch up when seen", async () => {
  assert.equal(await evaluate("probe.live()"), 2, "one timer per interval, not one per component")
  const before = await evaluate<number>("probe.seconds()")
  await pause(600)
  const ticking = await evaluate<number>("probe.seconds()")
  assert.ok(ticking > before, "the 250 ms clock moves")
  await evaluate("probe.hide(true)")
  assert.equal(await evaluate("probe.live()"), 0, "a hidden page runs no clock")
  const frozen = await evaluate<number>("probe.seconds()")
  await pause(600)
  assert.equal(await evaluate("probe.seconds()"), frozen, "and draws nothing new")
  await evaluate("probe.hide(false)")
  assert.equal(await evaluate("probe.live()"), 2)
  assert.ok((await evaluate<number>("probe.seconds()")) >= frozen + 500, "seen again, the time jumps to now at once")
})

test("an answer for the previous key never replaces the current one", async () => {
  assert.equal(await evaluate("probe.read()"), "loading:")
  await evaluate("probe.pick('b')")
  assert.equal(await evaluate("probe.read()"), "loading:", "the new key is loading, not showing a")
  await evaluate("probe.answer('b', 'for b')")
  await pause(50)
  await evaluate("probe.answer('a', 'for a, late')")
  await pause(50)
  assert.equal(await evaluate("probe.read()"), "ready:for b")
})

test("the refresh and replace a first render was handed still work later", async () => {
  await pause(50)
  assert.equal(await evaluate("probe.early()"), "ready:read 1")
  await evaluate("probe.earlyReplace('written')")
  await pause(50)
  assert.equal(await evaluate("probe.early()"), "ready:written", "a replace kept from the first render is not a no-op")
  await evaluate("probe.earlyRefresh()")
  await pause(50)
  assert.equal(await evaluate("probe.early()"), "ready:read 2", "nor is a refresh")
})

test("a replace made by an effect of the mounting commit is kept", async () => {
  assert.equal(await evaluate("probe.atMount()"), "ready:at mount")
})
