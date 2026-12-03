// Run from the repository with an existing Chrome:
// COMPUTER_CHROME_TEST=1 node --test web/console/src/computer/computer-ui.test.mjs
// COMPUTER_ARTIFACTS and COMPUTER_BROWSER_WORK optionally keep screenshots and select the profile directory.
import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { createServer } from "node:http"
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises"
import { join } from "node:path"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import { tmpdir } from "node:os"

test("settings and live controls stay scoped to the machine, including late requests and keyboard use",
  { skip: process.env.COMPUTER_CHROME_TEST !== "1", timeout: 60_000 }, run)

async function run() {
  const consoleDir = fileURLToPath(new URL("../../", import.meta.url))
  const out = process.env.COMPUTER_ARTIFACTS
  if (out) await mkdir(out, { recursive: true })
  const capture = async (name) => {
    if (!out) return
    const { data } = await send("Page.captureScreenshot", { format: "png" }, tab)
    await writeFile(join(out, name + ".png"), Buffer.from(data, "base64"))
  }
  const page = `
import React, { useRef, useState } from "react"
import { createRoot } from "react-dom/client"
import { activateCatalog } from "./src/catalog.ts"
import zh from "./public/catalogs/zh-Hant.json"
import { readThroughRelay } from "./src/cloud/install.ts"
import { setTerminalHost } from "./src/cloud/terminal-host.ts"
import { ComputerSettingsBlock } from "./src/pages/settings/ComputerSettingsBlock.tsx"
import { SessionComputerPanel, SessionComputerMenuItem } from "./src/computer/SessionComputer.tsx"
import { ComputerGlobalOverlay } from "./src/computer/ComputerGlobalOverlay.tsx"
import { BotSidePanel } from "./src/project-assistants/BotSidePanel.tsx"
import { BotSettings } from "./src/project-assistants/BotSettings.tsx"
import { FallbackSourceScope } from "./src/project-assistants/FallbackSettings.tsx"
import { fixtureSource } from "./src/project-assistants/fixtures.ts"
import { words } from "./src/project-assistants/words.ts"
import "./src/legacy/tokens.css"
import "./src/project-assistants/styles.css"

const query = new URLSearchParams(location.search)
const lang = query.get("lang") || "en"
if (lang === "zh-Hant") activateCatalog(zh, lang)
const surface = query.get("surface")
const calls = [], held = new Map(), fail = new Set()
const common = { enabled: true, stopped: false, app_policy_mode: "allowlist", allow_foreground: false }
const machines = {
  A: { settings: { ...common, allowed_apps: ["fixture-a"] }, epoch: 0, human: undefined },
  B: { settings: { ...common, app_policy_mode: "all_apps", allowed_apps: [] }, epoch: 0, human: undefined },
}
const canvas = document.createElement("canvas")
canvas.width = 320
canvas.height = 180
const paint = canvas.getContext("2d")
paint.fillStyle = "#20334b"; paint.fillRect(0,0,320,180)
paint.fillStyle = "#eceeee"; paint.fillRect(48,28,224,124)
paint.fillStyle = "#32445a"; paint.font = "16px sans-serif"; paint.fillText("Synthetic desktop",83,94)
const image_base64 = canvas.toDataURL().split(",")[1]

async function request(machine, path, method, body) {
  const route = path.replace("/v1/computer/", "").split("?")[0]
  calls.push({ machine, route, method, body })
  const key = [machine, method, route, body?.action ?? ""].join("|")
  const gate = held.get(key)
  if (gate) {
    held.delete(key)
    await gate.promise
  }
  if (fail.has(key)) return { ok: false, code: route.endsWith("snapshot") ? "computer_timeout" : "computer_state_write_failed", error: "raw driver refusal" }
  const entry = machines[machine], settings = entry.settings
  switch (route) {
    case "settings":
      if (method === "POST") Object.assign(settings, body)
      return { ok: true, settings: { ...settings } }
    case "status":
      return { ok: true, ...settings, human: entry.human, holder: { kind: "bot", id: "busy", display_name: "Agent Ember" },
        platform: { supported: true, session_kind: machine, permissions: { accessibility: false, screen_recording: true } },
        driver: { state: "running" }, quarantined: !!entry.quarantined, allowed_apps: settings.allowed_apps.length,
        pending_approval: entry.pending ?? null, last_view: entry.view ?? null }
    case "approval":
      entry.decided = body.decision; entry.pending = undefined
      return { ok: true, decision: body.decision }
    case "preview":
      return entry.view ? { ok: true, available: true, ...entry.view, media_type: "image/png", image_base64 } : { ok: true, available: false }
    case "stop":
      settings.stopped = true; entry.human = undefined
      return { ok: true }
    case "resume":
      settings.stopped = false
      if (body?.clear_quarantine) entry.quarantined = false
      return { ok: true }
    case "audit":
      return { ok: true, audit_write_failed: false, rows: [
        { time: "2026-12-01T10:00:00Z", op: "stop", outcome: "stopped" },
        { time: "2026-12-01T10:01:00Z", person: true, op: "click", outcome: "completed" },
        { time: "2026-12-01T10:02:00Z", actor_kind: "session", actor_id: "abcdef1234", op: "click", outcome: "unknown" },
      ] }
    case "control":
      if (body.action === "takeover") {
        entry.human = { panel_id: body.panel_id, control_epoch: ++entry.epoch }
        return { ok: true, control: entry.human }
      }
      if (body.action === "handback") entry.human = undefined
      return { ok: true, control: entry.human }
    case "person/snapshot":
      return { ok: true, image_base64, width: 320, height: 180, snapshot_epoch: ++entry.epoch, media_type: "image/png" }
    case "person/input":
      return { ok: true }
    default:
      throw Error("Unexpected computer route: " + route)
  }
}
const readers = Object.fromEntries(["A","B"].map(machine => [machine, { machine,
  async fetch(path, init) {
    const result = await request(machine, path, init?.method ?? "GET", init?.body ? JSON.parse(init.body) : undefined)
    return Response.json(result, { status: result.ok ? 200 : 503 })
  },
}]))
const wordsToRoutes = {
  "computer-status": ["status","GET"], "computer-person-snapshot": ["person/snapshot","POST"],
  "computer-control": ["control","POST"], "computer-stop": ["stop","POST"], "computer-person-input": ["person/input","POST"],
  "computer-approval": ["approval","POST"], "computer-preview": ["preview","GET"],
}
const client = { deviceID: "fixture-reader", account: "fixture-account", ready: true, allowWrites: true,
  async _machineRequest(machine, word, fields) {
    const [route, method] = wordsToRoutes[word]
    return request(machine, "/v1/computer/" + route, method, fields.item ?? fields)
  },
}
function select(machine) {
  setTerminalHost({ machine, client })
  readThroughRelay(readers[machine])
}
select("A")
const api = fixtureSource("B")
const { bot: fixtureBot } = await api.get({ machine_id: "B", bot_id: "bot-0" }, new AbortController().signal)
const bot = { ...fixtureBot, computer_enabled: true }
Object.assign(api, { browserRemote: true, current: () => true })
function App() {
  const [panel, setPanel] = useState(true), [tab, setTab] = useState("settings")
  const opener = useRef(null)
  if (surface === "settings") return <ComputerSettingsBlock shown />
  if (surface === "overlay") return <main><h1>Board</h1><ComputerGlobalOverlay /></main>
  if (surface === "bot") return <main className="project-assistants">
    <button id="info-opener" ref={opener} onClick={() => setPanel(true)}>Bot info</button>
    <FallbackSourceScope source={api}><BotSidePanel open={panel} tab={tab} onTab={setTab} inactive={false} opener={opener}
      onClose={() => setPanel(false)} children={{}} bot={bot} projectName="Fixture project" w={words(lang)}
      editor={<BotSettings bot={bot} enabled embedded onSave={async () => {}} w={words(lang)} onClose={() => {}} />}
      detailsActions={null}/></FallbackSourceScope>
  </main>
  return <div>
    <button ref={opener} id="session-actions">Session actions</button>
    <SessionComputerMenuItem conversation="fixture" onPick={() => {}} />
    <SessionComputerPanel conversation="fixture" menuTrigger={opener} />
  </div>
}
createRoot(document.querySelector("#app")).render(<App />)
const releases = new Map()
window.fixture = {
  calls, select, machines, fail: (key, yes = true) => yes ? fail.add(key) : fail.delete(key),
  hold(key) {
    const promise = new Promise(resolve => releases.set(key, resolve))
    held.set(key, { promise })
  },
  release: key => releases.get(key)(),
}
  `

  const bundle = await build({ stdin: { contents: page, resolveDir: consoleDir, loader: "tsx" }, outfile: "fixture.js",
    bundle: true, write: false, format: "esm", platform: "browser", jsx: "automatic",
    define: { "process.env.NODE_ENV": '"development"' } })
  const files = new Map(bundle.outputFiles.map((file) => ["/" + file.path.split("/").at(-1), file.contents]))
  const server = createServer((req, res) => {
    if (req.url === "/fixture.js" || req.url === "/fixture.css") {
      res.setHeader("content-type", req.url.endsWith(".js") ? "text/javascript" : "text/css")
      res.end(files.get(req.url))
      return
    }
    res.setHeader("content-type", "text/html")
    res.end('<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/fixture.css"><style>body{color:var(--ink);background:var(--bg);font:15px/1.5 var(--ui);max-width:960px;margin:12px auto;padding-inline:12px}</style><div id="app"></div><div id="toast" hidden></div><script type="module" src="/fixture.js"></script>')
  })
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve))
  const origin = "http://127.0.0.1:" + server.address().port
  const profile = await mkdtemp(join(process.env.COMPUTER_BROWSER_WORK ?? tmpdir(), "computer-browser-"))
  const browser = spawn(process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", [
    "--disable-features=OmniboxEverywhere", "--headless=new", "--use-mock-keychain", "--remote-debugging-port=0", "--user-data-dir=" + profile, "about:blank",
  ], { stdio: ["ignore", "ignore", "pipe"] })
  let ws, tab, target
  let next = 0
  const pending = new Map()
  function send(method, params = {}, sessionId = undefined) {
    const id = ++next
    ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error(method + " did not answer")), 5000)
      pending.set(id, (message) => { clearTimeout(timer); message.error ? reject(Error(message.error.message)) : resolve(message.result) })
    })
  }
  async function evaluate(expression) {
    const value = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, tab)
    if (value.exceptionDetails) throw Error(value.exceptionDetails.exception?.description || value.exceptionDetails.text)
    return value.result.value
  }
  async function wait(expression) {
    for (let i = 0; i < 100; i++) {
      if (await evaluate(expression)) return
      await new Promise((done) => setTimeout(done, 50))
    }
    throw Error(expression + "\n" + await evaluate("document.body.innerText"))
  }
  async function open(surface, width, theme = "dark", lang = "en") {
    if (target) await send("Target.closeTarget", { targetId: target })
    target = (await send("Target.createTarget", { url: "about:blank" })).targetId
    tab = (await send("Target.attachToTarget", { targetId: target, flatten: true })).sessionId
    await send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: width === 390 }, tab)
    await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] }, tab)
    await send("Page.bringToFront", {}, tab)
    await send("Runtime.enable", {}, tab)
    await send("Page.navigate", { url: origin + "/?surface=" + surface + "&lang=" + lang }, tab)
    await wait("!!window.fixture")
  }
  const el = (selector) => "document.querySelector(" + JSON.stringify(selector) + ")"
  const includes = (selector, copy) => el(selector) + "?.innerText.includes(" + JSON.stringify(copy) + ")"
  async function click(selector) { await wait("!!" + el(selector)); await evaluate(el(selector) + ".click()") }
  async function fill(selector, value) {
    await evaluate(`(() => { const field = ${el(selector)}; field.focus();
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(field,${JSON.stringify(value)});
      field.dispatchEvent(new Event("input",{bubbles:true})); })()`)
  }
  async function key(key, code, keyCode) {
    const event = { key, code, windowsVirtualKeyCode: keyCode, nativeVirtualKeyCode: keyCode }
    const text = key === "Enter" ? "\r" : key === " " ? " " : undefined
    await send("Input.dispatchKeyEvent", { ...event, type: "keyDown", text }, tab)
    await send("Input.dispatchKeyEvent", { ...event, type: "keyUp" }, tab)
  }
  const count = (exp) => evaluate("fixture.calls.filter(c => " + exp + ").length")
  const panel = ".computer-panel"
  const setting = ".settings-computer"
  const draft = setting + " .computer-app-add input"

  try {
    const endpoint = await new Promise((resolve, reject) => {
      let log = ""
      const timeout = setTimeout(() => reject(Error(log || "Chrome did not start")), 15000)
      browser.once("error", reject)
      browser.stderr.on("data", (chunk) => {
        log += chunk
        const match = log.match(/DevTools listening on (ws:\/\/\S+)/u)
        if (match) { clearTimeout(timeout); resolve(match[1]) }
      })
    })
    ws = new WebSocket(endpoint)
    await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject })
    ws.onmessage = (event) => {
      const msg = JSON.parse(event.data)
      if (msg.method === "Runtime.exceptionThrown") console.error(msg.params.exceptionDetails.exception?.description)
      const reply = pending.get(msg.id)
      pending.delete(msg.id)
      reply?.(msg)
    }

    await open("settings", 390, "dark", "zh-Hant")
    await wait("!!" + el(draft))
    const notice = await evaluate(el("#computer-local-permissions") + ".getBoundingClientRect().bottom")
    assert.ok(notice < 844)
    await fill(draft, "fixture.failed")
    await evaluate('fixture.fail("A|POST|settings|")')
    await click(setting + " .computer-app-add button")
    await wait(includes(setting, "電腦無法儲存這項變更"))
    assert.equal(await evaluate(el(draft) + ".value"), "fixture.failed")
    await capture("01-settings-failed-draft-390-zh")
    await evaluate('fixture.fail("A|POST|settings|",false); fixture.hold("A|POST|settings|")')
    await click(setting + " .computer-app-add button")
    await wait('fixture.calls.filter(c=>c.machine==="A"&&c.route==="settings"&&c.method==="POST").length === 2')
    await evaluate(`(() => { const oldStop = ${el(setting + " .browser-stop")}; fixture.select("B"); oldStop.click(); })()`)
    assert.equal(await count('c.machine==="A" && c.route==="stop"'), 0)
    await wait(includes(setting, "這台電腦允許所有應用程式"))
    await evaluate('fixture.release("A|POST|settings|")')
    await wait('fixture.machines.A.settings.allowed_apps.includes("fixture.failed")')
    assert.equal(await evaluate(includes(setting, "還沒有允許任何應用程式")), false)
    assert.equal(await evaluate(includes(setting, "fixture-a")), false)
    await evaluate('fixture.hold("B|POST|settings|"); fixture.hold("B|POST|stop|")')
    await click(setting + " [role=switch]")
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.route==="settings"&&c.method==="POST")')
    assert.equal(await evaluate(el(setting + " .browser-stop") + ".disabled"), false)
    await click(setting + " .browser-stop")
    await wait(includes(setting, "正在送出緊急停止"))
    await evaluate('fixture.release("B|POST|stop|")')
    await wait(includes(setting, "電腦操作已停止"))
    await evaluate('fixture.release("B|POST|settings|")')
    await wait('!fixture.machines.B.settings.enabled')
    assert.equal(await evaluate(includes(setting, "電腦操作已停止")), true)
    // Resumed from another device: the next read shows it running again, with nothing left stuck at stopped.
    await evaluate("fixture.machines.B.settings.stopped = false")
    await click(setting + " [role=switch]")
    await wait("!!" + el(setting + " .browser-stop") + " && !" + includes(setting, "電腦操作已停止"))
    assert.equal(await evaluate(el(setting + " .browser-stop") + ".disabled"), false)
    // Stopped from a Session or another device: the next read shows it stopped.
    await evaluate("fixture.machines.B.settings.stopped = true")
    await click(setting + " [role=switch]")
    await wait(includes(setting, "電腦操作已停止"))
    await click(setting + " .browser-stopped button")
    // Resumed while off: nothing can run, so the stop gives way to the off line instead of reappearing.
    await wait("!" + includes(setting, "電腦操作已停止") + " && " + includes(setting, "關閉中"))
    assert.equal(await evaluate("!" + el(setting + " .browser-stop")), true, "an off computer shows no emergency stop")
    // A quarantined driver offers its own reset, which resumes with clear_quarantine.
    await evaluate("fixture.machines.B.quarantined = true; fixture.machines.B.settings.stopped = true")
    await click(setting + " [role=switch]")
    await wait(includes(setting, "解除隔離並重啟驅動") + " && " + includes(setting, "電腦操作已停止"))
    assert.equal(await evaluate(includes(setting, "安裝驅動")), false)
    // A plain Resume clears the stop but not the quarantine, even before the next read arrives.
    await evaluate('fixture.hold("B|GET|status|")')
    await click(setting + " .browser-stopped:not(.computer-quarantine) button")
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.route==="resume"&&!c.body?.clear_quarantine)')
    await wait("!" + includes(setting, "電腦操作已停止"))
    assert.equal(await evaluate("!!" + el(setting + " .computer-quarantine")), true, "a plain resume keeps the quarantine shown")
    await evaluate('fixture.release("B|GET|status|")')
    await capture("02b-settings-quarantine-390-zh")
    await click(setting + " .computer-quarantine button")
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.route==="resume"&&c.body?.clear_quarantine===true)')
    await wait("!" + el(setting + " .computer-quarantine"))
    // The record is on the page already: who holds the computer now, then the latest operations.
    assert.ok(await evaluate(includes(setting + " .computer-now", "Agent Ember 正在使用電腦")), "the holder is named")
    await wait(el(setting + " .computer-audit-list") + "?.children.length === 3")
    const record = await evaluate(el(setting + " .computer-audit-list") + ".innerText")
    for (const said of ["本人", "已停止", "完成", "無法確認", "Session abcdef12"]) assert.ok(record.includes(said), said)
    // Refresh reads it again.
    const auditReads = () => count('c.machine==="B"&&c.route==="audit"')
    const opened = await auditReads()
    await wait("!" + el(setting + " .computer-audit-head button") + ".disabled")
    assert.equal(await evaluate(el(setting + " .computer-audit-head button") + ".textContent"), "重新整理")
    await click(setting + " .computer-audit-head button")
    await wait('fixture.calls.filter(c=>c.machine==="B"&&c.route==="audit").length === ' + (opened + 1))
    await wait(el(setting + " .computer-audit-list") + "?.children.length === 3")
    assert.ok(!/\bstopped\b|\bunknown\b|\bcompleted\b/.test(record), record)
    // Switching the driver engine posts driver to /v1/computer/settings.
    await evaluate(`[...${el(setting + " .computer-driver-picker")}.querySelectorAll("input")][1].click()`)
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.route==="settings"&&c.body?.driver==="cua_driver")')
    await evaluate(`[...${el(setting + " .computer-driver-picker")}.querySelectorAll("input")][0].click()`)
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.route==="settings"&&c.body?.driver==="agent_desktop")')
    assert.equal(await evaluate("document.documentElement.scrollWidth <= innerWidth"), true)
    await capture("02-settings-stop-390-zh")
    console.log("Settings at 390px: permissions notice, failed draft, late A result, machine B, independent Stop, all-apps copy, reflow")

    await open("session", 1280, "light")
    await wait("!!" + el("#session-computer"))
    await evaluate(el("#session-computer") + ".focus()")
    await key("Enter", "Enter", 13)
    await wait(includes(panel, "Agent Ember is using the computer"))
    await wait("!!" + el(panel + " img"))
    assert.equal(await evaluate("document.activeElement === " + el(panel)), true)
    assert.equal(await count('c.route==="control"'), 0)
    await capture("03-session-watch-1280")
    await key("Tab", "Tab", 9)
    assert.equal(await evaluate("document.activeElement.textContent"), "Close")
    await key("Tab", "Tab", 9)
    assert.equal(await evaluate("document.activeElement.textContent"), "Take over")
    await key("Enter", "Enter", 13)
    const hit = panel + " .computer-hit"
    await wait("!!" + el(hit))
    await evaluate(el(hit) + ".focus()")
    await key("Enter", "Enter", 13)
    await key(" ", "Space", 32)
    await evaluate(el(hit) + ".click()")
    assert.equal(await count('c.route==="person/input"'), 0)
    await fill(panel + " .computer-input input", "keep this draft")
    await evaluate('fixture.fail("A|POST|person/input|")')
    await click(panel + " form button")
    await wait(includes(panel, "could not save the change"))
    assert.equal(await evaluate(el(panel + " .computer-input input") + ".value"), "keep this draft")
    await evaluate('fixture.fail("A|POST|person/snapshot|")')
    await wait(includes(panel, "This picture is out of date"))
    assert.equal(await evaluate("!!" + el(panel + " img")), true)
    assert.equal(await evaluate(el(panel + " form button") + ".disabled"), true)
    await capture("04-session-stale-1280")
    await evaluate('fixture.fail("A|POST|person/snapshot|",false); fixture.fail("A|POST|person/input|",false)')
    await wait("!!" + el(hit))
    await click(panel + " form button")
    await wait(el(panel + " form input") + '?.value === ""')
    // Every desktop input names the desktop scope and the driver's own argument names.
    const lastArgs = (tool) => evaluate(`fixture.calls.filter(c=>c.route==="person/input"&&c.body?.tool===${JSON.stringify(tool)}).at(-1)?.body?.args ?? null`)
    assert.deepEqual(await lastArgs("type_text"), { scope: "desktop", text: "keep this draft" })
    await wait("!!" + el(hit))
    await evaluate(`(()=>{const b=${el(hit)};const r=b.getBoundingClientRect();b.dispatchEvent(new MouseEvent("click",{bubbles:true,detail:1,clientX:r.left+r.width/2,clientY:r.top+r.height/2}))})()`)
    await wait('fixture.calls.some(c=>c.body?.tool==="click")')
    assert.deepEqual(await lastArgs("click"), { scope: "desktop", x: 160, y: 90 })
    const pressInput = async (label, tool, args) => {
      const before = await count(`c.route==="person/input"&&c.body?.tool===${JSON.stringify(tool)}`)
      await wait("!!" + el(hit))
      await evaluate(`[...${el(panel)}.querySelectorAll("button")].find(b=>b.textContent===${JSON.stringify(label)}).click()`)
      await wait(`fixture.calls.filter(c=>c.route==="person/input"&&c.body?.tool===${JSON.stringify(tool)}).length === ${before + 1}`)
      assert.deepEqual(await lastArgs(tool), args, label)
    }
    await pressInput("Scroll up", "scroll", { scope: "desktop", direction: "up", amount: 5, x: 160, y: 90 })
    await pressInput("Scroll down", "scroll", { scope: "desktop", direction: "down", amount: 5, x: 160, y: 90 })
    await pressInput("Tab", "press_key", { scope: "desktop", key: "tab" })
    await pressInput("Backspace", "press_key", { scope: "desktop", key: "delete" })
    await evaluate('fixture.hold("A|POST|person/input|"); fixture.hold("A|POST|stop|")')
    await wait("!!" + el(hit))
    await evaluate(`[...${el(panel)}.querySelectorAll("button")].find(b=>b.textContent==="Enter").click()`)
    await wait('fixture.calls.some(c=>c.body?.tool==="press_key"&&c.body.args?.key==="return")')
    assert.deepEqual(await lastArgs("press_key"), { scope: "desktop", key: "return" })
    assert.equal(await evaluate(el(panel + " .browser-stop") + ".disabled"), false)
    await click(panel + " .browser-stop")
    await wait(includes(panel, "Sending emergency stop"))
    await evaluate('fixture.release("A|POST|stop|")')
    await wait(includes(panel, "Computer control is stopped"))
    await evaluate('fixture.release("A|POST|person/input|")')
    assert.equal(await evaluate("!!" + el(panel + " .computer-input")), false)
    await capture("05-session-stopped-1280")
    await evaluate(el(panel + " header button") + ".focus()")
    await key("Escape", "Escape", 27)
    await wait("!" + el(panel))
    assert.equal(await evaluate("document.activeElement.id"), "session-actions")
    console.log("Session at 1280px: read-only watch, keyboard focus, zero-click keyboard activation, draft failure/recovery, stale picture, independent Stop, focus restoration")

    await open("bot", 390, "dark")
    const entry = '.pa-info-editor button[aria-expanded="false"]'
    await wait(`${el(".pa-info-editor")}?.innerText.includes("Computer")`)
    await evaluate(`[...${el(".pa-info-editor")}.querySelectorAll("button")].find(b=>b.textContent==="Computer").click()`)
    await wait("!!" + el(panel + " img"))
    assert.equal(await count('c.machine==="A" && (c.route==="status" || c.route==="person/snapshot")'), 0)
    assert.ok(await count('c.machine==="B" && c.route==="person/snapshot"'))
    await evaluate('fixture.hold("B|POST|control|takeover")')
    await evaluate(`[...${el(panel)}.querySelectorAll("button")].find(b=>b.textContent==="Take over").click()`)
    await wait('fixture.calls.some(c=>c.body?.action==="takeover")')
    await click('.pa-info-tabs [role="tab"]:first-child')
    await wait("!" + el(panel))
    await evaluate('fixture.release("B|POST|control|takeover")')
    await wait('fixture.calls.some(c=>c.machine==="B"&&c.body?.action==="handback")')
    assert.equal(await evaluate('fixture.machines.B.human'), undefined)
    await click('.pa-info-tabs [role="tab"]:last-child')
    await wait("!!" + el(entry))
    assert.equal(await evaluate("!!" + el(panel)), false)
    await evaluate(`[...${el(".pa-info-editor")}.querySelectorAll("button")].find(b=>b.textContent==="Computer").click()`)
    await wait("!!" + el(panel + " img"))
    assert.equal(await evaluate("document.documentElement.scrollWidth <= innerWidth"), true)
    await capture("06-bot-watching-390")
    console.log("Bot at 390px: activity only on source machine B while console points to A, tab switch releases late takeover, reopening starts closed")

    for (const decision of ["once", "15m", "deny"]) {
      await open("overlay", 1280)
      await evaluate(`fixture.machines.A.pending = { id: "ap-${decision}", actor_kind: "bot", actor_id: "bot-1", actor_name: "Agent Ember", tool: "click",
        app: "fixture-a", created_at: new Date().toISOString(), expires_at: new Date(Date.now() + 60000).toISOString() }`)
      await wait("!!" + el('[role="dialog"][aria-modal="true"]'))
      assert.equal(await evaluate(includes('[role="dialog"]', "Allow computer control?")), true)
      assert.equal(await evaluate(includes('[role="dialog"]', "Agent Ember (Bot)")), true)
      assert.equal(await evaluate(includes('[role="dialog"]', "fixture-a")), true)
      if (decision === "once") await capture("07-approval-modal-1280")
      const label = { once: "Allow this run", "15m": "Allow 15 min", deny: "Deny" }[decision]
      await evaluate(`[...${el('[role="dialog"]')}.querySelectorAll("button")].find(b=>b.textContent===${JSON.stringify(label)}).click()`)
      await wait(`fixture.calls.some(c=>c.route==="approval"&&c.body?.id==="ap-${decision}"&&c.body?.decision==="${decision}")`)
      await wait("!" + el('[role="dialog"][aria-modal="true"]'))
    }
    console.log("Approval modal: once, 15m and deny each send POST /v1/computer/approval with the request's id and close")

    await open("overlay", 1280)
    await wait("!!" + el(".computer-float"))
    assert.equal(await evaluate(includes(".computer-float", "Waiting for screen capture…")), true)
    await evaluate(`fixture.machines.A.view = { seq: 1, captured_at: new Date().toISOString(), width: 320, height: 180, op: "click", app: "fixture-a", actor_name: "Agent Ember" }`)
    await wait("!!" + el(".computer-float-frame img"))
    assert.equal(await evaluate(includes(".computer-float", "Agent Ember is using the computer")), true)
    assert.equal(await evaluate(includes(".computer-float-caption", "Click · fixture-a")), true)
    await wait(el(".computer-float-frame img") + ".naturalWidth > 0")
    await capture("08-floating-mini-screen-1280")
    const beforeWidth = await evaluate(el(".computer-float") + ".getBoundingClientRect().width")
    await evaluate(`(() => {
      const h = ${el(".computer-float-resize-nw")};
      const r = h.getBoundingClientRect();
      h.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0, pointerId: 1, clientX: r.left + 4, clientY: r.top + 4 }));
      h.dispatchEvent(new PointerEvent("pointermove", { bubbles: true, button: 0, pointerId: 1, clientX: r.left - 160, clientY: r.top - 80 }));
      h.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, button: 0, pointerId: 1, clientX: r.left - 160, clientY: r.top - 80 }));
    })()`)
    const afterWidth = await evaluate(el(".computer-float") + ".getBoundingClientRect().width")
    assert.ok(afterWidth >= beforeWidth + 120, `expected floating monitor to grow from ${beforeWidth}, got ${afterWidth}`)
    await evaluate(el(".computer-float-resize-nw") + '.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }))')
    const resetWidth = await evaluate(el(".computer-float") + ".getBoundingClientRect().width")
    assert.equal(Math.round(resetWidth), Math.round(beforeWidth), "double-clicking resize handle restores default width")
    await click(".computer-float-toggle")
    await wait("!" + el(".computer-float-frame"))
    await capture("09-floating-pill-1280")
    await click(".computer-float-toggle")
    await wait("!!" + el(".computer-float-frame img"))
    const previews = await count('c.route==="preview"')
    assert.ok(previews >= 1 && previews <= 2, "the picture is fetched once per sequence: " + previews)
    await click(".computer-float-stop")
    await wait('fixture.calls.some(c=>c.machine==="A"&&c.route==="stop"&&c.method==="POST")')
    await wait("!" + el(".computer-float-frame img"))
    console.log("Floating mini-screen: waiting copy, preview image and caption, collapse to pill and back, Emergency stop posts /v1/computer/stop")
    await open("overlay", 390)
    await wait("!!" + el(".computer-float"))
    assert.equal(await evaluate("getComputedStyle(" + el(".computer-float") + ").display"), "flex", "the floating monitor is visible on mobile")
    await evaluate(`fixture.machines.A.view = { seq: 2, captured_at: new Date().toISOString(), width: 320, height: 180, op: "get_window_state", app: "fixture-a", actor_name: "Agent Ember" }`)
    await wait("!!" + el(".computer-float-frame img"))
    assert.equal(await evaluate("document.documentElement.scrollWidth <= innerWidth"), true, "mobile floating monitor fits without horizontal overflow")
    await capture("10-floating-mobile-390")
    await click(".computer-float-toggle")
    await wait("!" + el(".computer-float-frame"))
    await capture("11-floating-mobile-pill-390")
    console.log("Floating monitor at 390px: visible on mobile, loads preview image without horizontal overflow, collapses to pill")
  } finally {
    if (target && ws?.readyState === WebSocket.OPEN) await send("Target.closeTarget", { targetId: target }).catch(() => {})
    ws?.close()
    browser.kill("SIGTERM")
    if (browser.exitCode === null && browser.signalCode === null) await once(browser, "exit")
    server.close()
    await rm(profile, { recursive: true, force: true })
  }
}
