// The sign-in guide over a Session whose assistant lost its sign-in, in the
// built console:
//
//   (cd web && npm run build)
//   CLAWDLINE_SHOTS=<dir> node --test web/console/src/session/sign-in-guide.e2e.ts
//
// A stand-in daemon and headless Chrome, the harness of `resume-role.e2e.ts`.
// The stand-in plays Claude Code's own /login screens (Claude Code 2.1.345's
// sentences) through the native terminal route, so nothing signs anybody in.
//
// Named `.e2e.ts` rather than `.test.ts` so the unit run does not start a browser.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type Server, type ServerResponse } from "node:http"
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, extname, join, normalize, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const here = dirname(fileURLToPath(import.meta.url))
const dist = resolve(process.env.CLAWDLINE_DIST || resolve(here, "../../dist"))
const shots = process.env.CLAWDLINE_SHOTS || ""
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"


const now = () => Math.floor(Date.now() / 1000)
// The pane is 72 columns: rules span it and a long address wraps at it, as in tmux.
const WIDTH = 72
const RULE = "─".repeat(WIDTH)
const FAILURE = "Please run /login · API Error: 401 OAuth access token is invalid."
const LINK = "https://claude.ai/oauth/authorize?code=true&client_id=00000000-0000-4000-8000-000000000000&response_type=code&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&state=fixture"

// ---- what the stand-in daemon says

let assistant = "claude"
let blocked = true
let prompt = ""
let screen: "prompt" | "typed" | "choose" | "link" | "done" = "prompt"
let revision = 1
let inputs: { key?: string; text?: string }[] = []
let sends: string[] = []
let typedText = ""
// Review cases: an older screen above the CLI, and a /login the daemon refuses as moved.
let above = ""
let refuseLogin = false
let plainDraft = false

function reset(who = "claude", draft = "") {
  above = ""; refuseLogin = false; plainDraft = false
  assistant = who; blocked = true; prompt = draft; screen = "prompt"; revision = 1; inputs = []; sends = []; typedText = ""
}

function terminalText(): string {
  const head = ["╭─── Claude Code ───╮", "", "> 幫我看一下這個錯誤", "⎿  " + FAILURE, "", "> 幫我看一下這個錯誤", "⎿  " + FAILURE, ""]
  // Claude Code 2.1.346 dims "Once fixed, resend your message" into an empty prompt after a failure.
  if (screen === "prompt") return [...head, RULE, "❯\u00a0" + (prompt || "Once fixed, resend your message"), RULE, "  ? for shortcuts"].join("\n")
  if (screen === "typed") return [...head, RULE, "❯ " + typedText, RULE].join("\n")
  // Claude Code 2.1.346's /login dialog replaces the input line under the line that typed it.
  const dialog = [...head, "❯ /login", RULE, "  Login"]
  if (screen === "choose") return [...dialog, "  Select login method:", "", "  ❯ 1. Claude account with subscription · Individual, Team, or Enterprise", "    2. Anthropic Console account · API usage billing", "    3. 3rd-party platform · Bedrock, Microsoft Foundry, Google Vertex AI", "", "  esc to cancel"].join("\n")
  if (screen === "link") return [...dialog, "  Browser didn't open? Use the URL below to sign in (c to copy)", "", LINK.slice(0, WIDTH), LINK.slice(WIDTH, 2 * WIDTH), LINK.slice(2 * WIDTH), "", "  Paste code here if prompted", "  > " + typedText, "", "  esc to cancel"].join("\n")
  return [...dialog, "  Login successful. Press Enter to continue…"].join("\n")
}

function snapshot() {
  return {
    at: Date.now(),
    scan: {
      complete: true, completed: { complete: true, sequence: 1 }, emptyAuthoritative: true, epoch: 1, generation: 1,
      provenance: "fixture", source: { freshness: "current", observed_at: now(), provenance: "fixture" },
    },
    sessions: [{ id: "fixture-current", backend: "tmux", assistant, label: "Sign-in fixture", sessionId: "fixture-conversation",
      cwd: "/work/api", state: "idle", evidence: "process", isClaude: assistant === "claude", execution_generation: "g1",
      work_state: blocked ? "waiting_you" : "ready", work_person_needed: blocked || undefined,
      ...(blocked ? { provider_block: "sign_in_required" } : {}),
      activity: { known: true, at: now() } }],
  }
}

const TYPES: Record<string, string> = {
  ".js": "text/javascript", ".css": "text/css", ".json": "application/json", ".png": "image/png",
  ".webp": "image/webp", ".ico": "image/x-icon", ".svg": "image/svg+xml", ".webmanifest": "application/manifest+json",
}

function json(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { "content-type": "application/json" })
  res.end(JSON.stringify(body))
}

function document(): string {
  const html = readFileSync(join(dist, "index.html"), "utf8")
  const words = JSON.parse(readFileSync(join(dist, "strings", "zh-Hant.json"), "utf8"))
  words.lang = "zh-Hant"
  words.dir = "ltr"
  const slot = "<script>localStorage.setItem('ui_language','zh-Hant');window.__strings=" + JSON.stringify(words).replaceAll("</", "<\\/") + "</script>"
  return html.replace("<!-- clawdline:strings -->", slot).replace("<!-- clawdline:cloud -->", "")
}


function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/health") return json(res, 200, { ok: true, api_level: 40 })
    if (path === "/v1/strings" && url.searchParams.get("lang") === "zh-Hant") {
      return json(res, 200, JSON.parse(readFileSync(join(dist, "catalogs", "zh-Hant.json"), "utf8")))
    }
    if (path === "/v1/orchestrator/tasks") return json(res, 200, { at: Date.now(), tasks: [] })
    if (path === "/v1/places") return json(res, 200, { places: [{ id: "place-api", label: "api", path: "/work/api", at: now() }], assistants: [] })
    if (path === "/v1/transcript") return json(res, 200, { id: "fixture-current", evidence: "transcript", signature: "fixture-" + sends.length, entries: [
      { role: "user", text: "幫我看一下這個錯誤", at: now() - 60 }, { role: "assistant", text: FAILURE, at: now() - 59 },
      { role: "user", text: "幫我看一下這個錯誤", at: now() - 30 }, { role: "assistant", text: FAILURE, at: now() - 29 },
      ...sends.map((text) => ({ role: "user", text, at: now() }))] })
    if (path.startsWith("/v1/work/v2/session-todos/")) return json(res, 200, {ok:true,done:0,active:0,waiting:0,assigned_items:[],recent_items:[],direct_todos:[],open_decisions:[],truncated:false})
    if (path.startsWith("/v1/work/v2/human-interventions/")) return json(res, 200, {ok:true,rows:[],pruned_resolved:0})
    if (path === "/v1/sessions/fixture-current/native-terminal") {
      if (req.method === "GET") {
        const text = above + terminalText()
        // tmux's coloured capture: the cursor cell inverted, a placeholder dimmed, a draft plain.
        const styled = plainDraft ? text : text.replace("❯\u00a0Once fixed", "❯\u00a0\x1b[7mO\x1b[0;2mnce fixed").replace("resend your message", "resend your message\x1b[0m")
        return json(res, 200, { text, styled, expect: revision.toString(16).padStart(64, "0") })
      }
      let raw = ""; req.on("data", (chunk) => raw += String(chunk)); req.on("end", () => {
        const input = JSON.parse(raw)
        if (refuseLogin && input.text === "/login") return json(res, 409, { error: "input_moved", detail: "input_moved" })
        if (input.expect !== revision.toString(16).padStart(64, "0")) return json(res, 409, { error: "input_moved", detail: "input_moved" })
        inputs.push(input.key ? { key: input.key } : { text: input.text })
        revision++
        if (input.text) { typedText = input.text; if (screen === "prompt") screen = "typed" }
        else if (input.key === "enter") {
          if (screen === "typed" && typedText === "/login") screen = "choose"
          else if (screen === "choose") { screen = "link"; typedText = "" }
          else if (screen === "link" && typedText) screen = "done"
          else if (screen === "done") { screen = "prompt"; prompt = "" }
          typedText = screen === "link" ? typedText : ""
        } else if (input.key === "escape" && (screen === "choose" || screen === "link")) {
          screen = "prompt"; prompt = ""; typedText = ""
        }
        json(res, 200, { ok: true, id: "fixture-current", action: "keyed" })
      }); return
    }
    if (req.method === "POST" && path === "/v1/sessions/fixture-current/send") {
      let body = ""; req.on("data", (chunk) => body += String(chunk))
      req.on("end", () => { sends.push(JSON.parse(body).text); json(res, 200, { ok: true }) })
      return
    }
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      return
    }
    if (path.startsWith("/v1/")) return json(res, 404, { error: { code: "not_found", message: path } })
    if (path === "/") {
      res.writeHead(200, { "content-type": "text/html; charset=utf-8" })
      return res.end(document())
    }
    const file = normalize(join(dist, path))
    if (!file.startsWith(dist + "/") || !existsSync(file) || !statSync(file).isFile()) {
      return json(res, 404, { error: { code: "not_found", message: path } })
    }
    res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" })
    res.end(readFileSync(file))
  })
}

// ---- the browser, over the DevTools protocol

type Pending = { resolve: (v: any) => void; reject: (e: Error) => void }

class Browser {
  private seq = 0
  private pending = new Map<number, Pending>()
  private events: { method: string; sessionId?: string }[] = []
  private ws: WebSocket

  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.method === "Runtime.exceptionThrown") console.error("Browser exception:", msg.params?.exceptionDetails?.exception?.description ?? msg.params?.exceptionDetails?.text)
      if (msg.id !== undefined) {
        const p = this.pending.get(msg.id)
        this.pending.delete(msg.id)
        if (msg.error) p?.reject(new Error(msg.error.message))
        else p?.resolve(msg.result)
        return
      }
      this.events.push(msg)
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
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => (this.pending.delete(id), reject(new Error(method + " had no answer"))), 15_000)
      this.pending.set(id, {
        resolve: (v) => (clearTimeout(timer), resolve(v)),
        reject: (e) => (clearTimeout(timer), reject(e)),
      })
    })
  }

  async loaded(sessionId: string, mark: number): Promise<void> {
    const deadline = Date.now() + 10_000
    while (!this.events.slice(mark).some((e) => e.sessionId === sessionId && e.method === "Page.loadEventFired")) {
      if (Date.now() > deadline) throw new Error("the page did not load")
      await new Promise((r) => setTimeout(r, 50))
    }
  }

  mark(): number {
    return this.events.length
  }

  close() {
    this.ws.close()
  }
}

class Tab {
  private b: Browser
  private session: string
  private target: string

  constructor(b: Browser, session: string, target: string) {
    this.b = b
    this.session = session
    this.target = target
  }

  static async open(b: Browser, width: number, height: number, mobile: boolean): Promise<Tab> {
    const { targetId } = await b.send("Target.createTarget", { url: "about:blank" })
    const { sessionId } = await b.send("Target.attachToTarget", { targetId, flatten: true })
    await b.send("Page.enable", {}, sessionId)
    await b.send("Runtime.enable", {}, sessionId)
    await b.send("Emulation.setDeviceMetricsOverride", { width, height, mobile, deviceScaleFactor: 2 }, sessionId)
    return new Tab(b, sessionId, targetId)
  }

  close(): Promise<void> {
    return this.b.send("Target.closeTarget", { targetId: this.target }).then(() => undefined, () => undefined)
  }

  async go(address: string): Promise<void> {
    const mark = this.b.mark()
    await this.b.send("Page.navigate", { url: origin + address }, this.session)
    await this.b.loaded(this.session, mark)
  }

  async run(expression: string): Promise<any> {
    const { result, exceptionDetails } = await this.b.send(
      "Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, this.session)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }

  async wait(what: string, expression: string, ms = 8_000): Promise<any> {
    const deadline = Date.now() + ms
    for (;;) {
      let value: any = null
      try { value = await this.run(expression) } catch { /* between documents */ }
      if (value) return value
      if (Date.now() > deadline) assert.fail(what)
      await new Promise((r) => setTimeout(r, 50))
    }
  }

  click(selector: string): Promise<void> {
    return this.run(`(async () => {
      const selector = ${JSON.stringify(selector)}
      for (let i = 0; i < 100 && (!document.querySelector(selector) || document.querySelector(selector).disabled); i++) await new Promise((r) => setTimeout(r, 50))
      const button = document.querySelector(selector)
      if (!button) throw new Error('missing control: ' + selector)
      if (button.disabled) throw new Error('disabled control: ' + selector)
      button.click()
    })()`)
  }

  async shot(name: string): Promise<void> {
    if (!shots) return
    await new Promise((r) => setTimeout(r, 250))
    const { data } = await this.b.send("Page.captureScreenshot", { format: "png" }, this.session)
    writeFileSync(join(shots, name + ".png"), Buffer.from(data, "base64"))
  }
}
let server: Server
let browserProcess: ChildProcess
let browser: Browser
let profile: string
let origin: string

before(async () => {
  assert.ok(existsSync(join(dist, "index.html")), "no built console at " + dist + "; run `npm run build` in web first")
  assert.ok(existsSync(chrome), "no Chrome at " + chrome + "; set CHROME")
  server = daemon()
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address()
  origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  profile = mkdtempSync(join(tmpdir(), "clawdline-sign-in-guide-"))
  browserProcess = spawn(chrome, [
    "--headless=new", "--disable-features=OmniboxEverywhere", "--remote-debugging-port=0", "--use-mock-keychain", "--user-data-dir=" + profile,
    "--no-first-run", "--no-default-browser-check", "about:blank",
  ])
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
})

after(async () => {
  console.error("fixture cleanup: browser")
  browser?.close()
  if (browserProcess && browserProcess.exitCode === null && browserProcess.signalCode === null) {
    const gone = new Promise((ok) => browserProcess.once("exit", ok))
    browserProcess.kill()
    await gone
  }
  console.error("fixture cleanup: server")
  server?.closeAllConnections()
  await new Promise<void>((ok) => (server ? server.close(() => ok()) : ok()))
  console.error("fixture cleanup: profile")
  if (profile) rmSync(profile, { recursive: true, force: true, maxRetries: 5 })
  console.error("fixture cleanup: done")
})
const OPEN = `!!document.querySelector("dialog.sign-in-guide[open]")`
const typedLogin = () => inputs.filter((i) => i.text === "/login").length

for (const [name, width, height, mobile] of [["phone", 390, 844, true], ["desktop", 1280, 860, false]] as const) {
  test(`claude on a ${name}: the guide types /login once, offers the sign-in page and closes when signed in`, async () => {
    reset()
    const tab = await Tab.open(browser, width, height, mobile)
    try {
      await tab.go("/")
      await tab.run("localStorage.clear()")
      await tab.go("/?open=1#session=fixture-current")
      await tab.wait("the guide opens by itself", OPEN)
      await tab.wait("/login is typed and the CLI asks how to sign in", `document.querySelector(".sign-in-guide-screen")?.textContent.includes("Select login method")`)
      assert.deepEqual(inputs, [{ text: "/login" }, { key: "enter" }])
      await tab.shot(`sign-in-guide-${name}-choose`)
      await tab.click(".sign-in-guide .native-terminal-keys button:nth-child(3)")
      const href = await tab.wait("the sign-in page button appears", `document.querySelector(".sign-in-guide a.chip.primary")?.href`)
      assert.equal(href, LINK, "the wrapped address is joined")
      assert.ok(await tab.run(`document.documentElement.scrollWidth`) <= width, "nothing runs off the side")
      await tab.shot(`sign-in-guide-${name}-link`)
      await tab.run(`(()=>{const field=document.querySelector('.sign-in-guide-code input');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(field,'fixture-code#state');field.dispatchEvent(new Event('input',{bubbles:true}))})()`)
      await tab.click(".sign-in-guide-code button[type=submit]")
      await tab.wait("the guide closes when the CLI says it signed in", `!document.querySelector("dialog.sign-in-guide")`)
      assert.deepEqual(inputs.slice(3), [{ text: "fixture-code#state" }, { key: "enter" }, { key: "enter" }])
      assert.equal(typedLogin(), 1)
      // Claude Code answers the failed message itself once signed in, so nothing is sent from here.
      await tab.wait("the Session says Claude Code carries on", `!!document.querySelector(".sign-in-hint") && !document.querySelector(".sign-in-hint .chip.primary")`)
      await tab.shot(`sign-in-guide-${name}-signed-in`)
      await settle()
      assert.deepEqual(sends, [], "no second copy of the message")
    } finally {
      await tab.close()
    }
  })
}

test("a closed guide stays closed for the same failure, leaves a line, and never types /login twice", async () => {
  reset()
  const tab = await Tab.open(browser, 390, 844, true)
  try {
    await tab.go("/")
    await tab.run("localStorage.clear()")
    await tab.go("/?open=1#session=fixture-current")
    await tab.wait("the guide opens", OPEN)
    await tab.wait("/login was typed", `document.querySelector(".sign-in-guide-screen")?.textContent.includes("Select login method")`)
    await tab.click(".sign-in-guide-close")
    await tab.wait("a line stays in the Session", `!!document.querySelector(".sign-in-hint")`)
    await tab.shot("sign-in-guide-hint")
    await tab.go("/?again=1#session=fixture-current")
    await tab.wait("the line is back after a reload", `!!document.querySelector(".sign-in-hint")`)
    await new Promise((r) => setTimeout(r, 1500))
    assert.equal(await tab.run(OPEN), false, "the same failure does not open the guide again")
    await tab.click(".sign-in-hint .chip")
    await tab.wait("the line reopens the guide", OPEN)
    await new Promise((r) => setTimeout(r, 1500))
    assert.equal(typedLogin(), 1, "/login is not typed into the same failure twice")
    await tab.click(".sign-in-guide-close")
    blocked = false
    await tab.go("/?recovered=1#session=fixture-current")
    await new Promise((r) => setTimeout(r, 1500))
    assert.equal(await tab.run(`!!document.querySelector(".sign-in-hint") || ${OPEN}`), false, "a recovered Session shows nothing")
    blocked = true; screen = "prompt"
    await tab.go("/?again=2#session=fixture-current")
    await tab.wait("a new failure opens the guide again", OPEN)
  } finally {
    await tab.close()
  }
})

test("a draft in the prompt is never joined by /login", async () => {
  reset("claude", "an unfinished thought")
  const tab = await Tab.open(browser, 390, 844, true)
  try {
    await tab.go("/")
    await tab.run("localStorage.clear()")
    await tab.go("/?open=1#session=fixture-current")
    await tab.wait("the guide opens", OPEN)
    await tab.wait("it says why it did not type", `!!document.querySelector(".sign-in-guide-actions .sign-in-guide-note")`)
    await new Promise((r) => setTimeout(r, 1500))
    assert.deepEqual(inputs, [])
    await tab.shot("sign-in-guide-draft")
  } finally {
    await tab.close()
  }
})

test("codex: the guide offers a terminal in the project and gives the one command", async () => {
  reset("codex")
  const tab = await Tab.open(browser, 390, 844, true)
  try {
    await tab.go("/")
    await tab.run("localStorage.clear()")
    await tab.go("/?open=1#session=fixture-current")
    await tab.wait("the guide opens", OPEN)
    assert.equal(await tab.run(`document.querySelector(".sign-in-guide-command").textContent`), "codex login --device-auth")
    assert.equal(await tab.run(`!!document.querySelector(".sign-in-guide-screen")`), false, "Codex has no /login to type")
    assert.deepEqual(inputs, [])
    await tab.shot("sign-in-guide-codex")
  } finally {
    await tab.close()
  }
})

async function guideTab(width: number): Promise<Tab> {
  const tab = await Tab.open(browser, width, 844, width === 390)
  await tab.go("/")
  await tab.run("localStorage.clear()")
  await tab.go("/?open=1#session=fixture-current")
  await tab.wait("the guide opens", OPEN)
  return tab
}
const CHOOSE = `document.querySelector(".sign-in-guide-screen")?.textContent.includes("Select login method")`
const settle = () => new Promise((r) => setTimeout(r, 1500))

// The cases below come from the independent review of e5d4b552f: each reproduced there.
test("the placeholder's words typed as a plain draft are a draft", async () => {
  reset("claude", "Once fixed, resend your message")
  plainDraft = true
  const tab = await guideTab(390)
  try {
    await tab.wait("it says why it did not type", `!!document.querySelector(".sign-in-guide-actions .sign-in-guide-note")`)
    await settle()
    assert.deepEqual(inputs, [])
    assert.equal(await tab.run(`!!document.querySelector(".sign-in-guide-actions button")`), false, "no button types into a draft")
  } finally { await tab.close() }
})

test("an old success above the prompt neither stalls nor closes the sign-in", async () => {
  reset()
  above = " Login successful. Press Enter to continue…\n"
  const tab = await guideTab(1280)
  try {
    await tab.wait("/login is typed past the old success", CHOOSE)
    assert.deepEqual(inputs, [{ text: "/login" }, { key: "enter" }])
    await tab.click(".sign-in-guide .native-terminal-keys button:nth-child(4)")
    await tab.wait("back at the prompt", `!document.querySelector(".sign-in-guide-screen")?.textContent.includes("Select login method")`)
    await settle()
    assert.equal(await tab.run(OPEN), true, "the guide stays open")
    assert.deepEqual(inputs.slice(2), [{ key: "escape" }], "no Enter for an old success")
    await tab.wait("the person can type /login again", `!!document.querySelector(".sign-in-guide-actions button")`)
  } finally { await tab.close() }
})

test("a /login the screen refused is typed again once the screen is read again", async () => {
  reset()
  refuseLogin = true
  const tab = await guideTab(1280)
  try {
    await tab.wait("the refusal is shown", `document.querySelector(".sign-in-guide [role=alert]")?.textContent.includes("input_moved")`)
    assert.deepEqual(inputs, [])
    refuseLogin = false
    await tab.click(".sign-in-guide [role=alert] button")
    await tab.wait("the CLI asks how to sign in", CHOOSE)
    assert.deepEqual(inputs, [{ text: "/login" }, { key: "enter" }], "typed once, after nothing had been written")
  } finally { await tab.close() }
})

test("over a prompt whose /login may have been written, only the person's press types it again", async () => {
  reset()
  const tab = await guideTab(1280)
  try {
    await tab.wait("choose", CHOOSE)
    await tab.click(".sign-in-guide .native-terminal-keys button:nth-child(4)")
    await tab.wait("a button types /login again", `!!document.querySelector(".sign-in-guide-actions button")`)
    await settle()
    assert.equal(typedLogin(), 1, "not by itself")
    assert.equal(await tab.run(`!!document.querySelector(".sign-in-guide-actions .sign-in-guide-note")`), false, "an empty prompt is not called a draft")
    await tab.click(".sign-in-guide-actions button")
    await tab.wait("the CLI asks again", CHOOSE)
    assert.equal(typedLogin(), 2)
  } finally { await tab.close() }
})

test("a code is taken only when the CLI asks for it", async () => {
  reset()
  const tab = await guideTab(1280)
  try {
    await tab.wait("choose", CHOOSE)
    assert.equal(await tab.run(`document.querySelector(".sign-in-guide-code input").disabled && document.querySelector(".sign-in-guide-code button").disabled`), true)
  } finally { await tab.close() }
})

test("where the CLI does not carry on, the last message is sent again once per failure, across a reload", async () => {
  reset("antigravity")
  const tab = await guideTab(390)
  try {
    await tab.wait("choose", CHOOSE)
    await tab.click(".sign-in-guide .native-terminal-keys button:nth-child(3)")
    await tab.wait("link", `!!document.querySelector(".sign-in-guide a.chip.primary")`)
    await tab.run(`(()=>{const field=document.querySelector('.sign-in-guide-code input');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(field,'fixture-code');field.dispatchEvent(new Event('input',{bubbles:true}))})()`)
    await tab.click(".sign-in-guide-code button[type=submit]")
    await tab.wait("resend button", `!!document.querySelector(".sign-in-hint .chip.primary")`)
    await tab.shot("sign-in-guide-resend")
    await tab.click(".sign-in-hint .chip.primary")
    for (const deadline = Date.now() + 8_000; sends.length < 1 && Date.now() < deadline;) await new Promise((r) => setTimeout(r, 100))
    assert.equal(sends.length, 1)
    await tab.go("/?reload=1#session=fixture-current")
    await settle()
    assert.equal(await tab.run(`!!document.querySelector(".sign-in-hint .chip.primary")`), false, "no second resend for the same failure")
    assert.equal(sends.length, 1)
  } finally { await tab.close() }
})
