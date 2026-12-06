/**
 * Uncertain Bot send recovery in a real browser with a synthetic source.
 *
 * The page mounts the production Chat with the production
 * ProjectAssistantSourceClient. Only its transport is synthetic: an in-page
 * source that records receipts and turns the way the Go source does
 * (receipt.resource_id is the admitted turn, whose idempotency_key is the
 * send's). Nothing reaches a daemon, Cloud, provider or model.
 *
 *   PLAYWRIGHT_MODULE=<module> SEND_RECOVERY_ARTIFACTS=<dir> node tools/project-assistants-send-recovery.e2e.mjs
 *   SEND_RECOVERY_SOURCE=<other web/console/src> ...   # run the same steps against a baseline tree
 *   ... --mention-recovery                             # verify @ chips through send and retry
 *   ... --serve-only                                    # print the URL and keep serving
 *   SEND_RECOVERY_URL=<served URL> SEND_RECOVERY_TAB=<tab> ... # drive a tab this Session already opened
 *     on that server (after a daemon restart, a tab the script opened was
 *     refused as another Session's while one opened from the shell was not)
 *
 * The synthetic source keeps its own records (counters, admitted sends, a
 * recorded failure) in sessionStorage and replays them into a fresh fixture
 * on load, so a full page reload keeps the source's facts while the console
 * starts from nothing but what it journaled.
 *
 * Exit 0 only when every step passed; the tab and server it opened are closed.
 */
import assert from "node:assert/strict"
import { execFileSync } from "node:child_process"
import { createServer } from "node:http"
import { mkdir, readFile, writeFile } from "node:fs/promises"
import path from "node:path"
import { fileURLToPath, pathToFileURL } from "node:url"
import { build } from "esbuild"

const here = path.dirname(fileURLToPath(import.meta.url))
const src = path.resolve(process.env.SEND_RECOVERY_SOURCE ?? path.join(here, "..", "src"))
const artifacts = process.env.SEND_RECOVERY_ARTIFACTS
const legacy = process.argv.includes("--legacy")
const readRecovery = process.argv.includes("--read-recovery")
const mentionRecovery = process.argv.includes("--mention-recovery")
const refuseLegacyStorage = legacy && process.argv.includes("--refuse-storage")
const language = process.env.SEND_RECOVERY_LANG === "zh-Hant" ? "zh-Hant" : "en"
const query = "?lang=" + language + (legacy ? "&legacy=1" : "") + (refuseLegacyStorage ? "&refuse-storage=1" : "")
const serveOnly = process.argv.includes("--serve-only")
if (!artifacts && !serveOnly) throw new Error("Set SEND_RECOVERY_ARTIFACTS to a task-owned evidence directory")
if (!legacy && !serveOnly && !process.env.PLAYWRIGHT_MODULE) throw new Error("Set PLAYWRIGHT_MODULE to an existing Playwright module")
if (artifacts) await mkdir(artifacts, { recursive: true })

const entry = String.raw`
import React from "react"
import { createRoot } from "react-dom/client"
import { Chat } from "./project-assistants/Chat"
import { fixtureSource } from "./project-assistants/fixtures"
import { words } from "./project-assistants/words"
import { createViewState, draftIdentity } from "./project-assistants/view-state"
import { ProjectAssistantSourceClient } from "./cloud/project-assistants"
import "./project-assistants/styles.css"

export function mountFixture() {
  const language = new URLSearchParams(location.search).get("lang") ?? "en"
  const fixture = fixtureSource("studio")
  const legacy = new URLSearchParams(location.search).has("legacy")
  if (legacy) fixture.seedPending(0, 1)
  const turns = [], receipts = new Map()
  let readFault = ""
  let delayedMessage = ""
  let responseGate
  const persisted = (() => { try { return JSON.parse(sessionStorage.getItem("send-recovery.synthetic-source") ?? "null") } catch { return null } })()
  const state = { mode: "normal", sends: 0, transported: [], exports: 0, revokeSend: false, admitted: [], pending: null, ...(persisted ?? {}) }
  const persist = () => sessionStorage.setItem("send-recovery.synthetic-source", JSON.stringify({ mode: state.mode, sends: state.sends, transported: state.transported, exports: state.exports, admitted: state.admitted, pending: state.pending }))
  const admit = async (request, signal) => {
    const answer = await fixture.send(request, signal)
    const receipt = answer.receipt
    if (!turns.some(t => t.id === receipt.id)) turns.push({ id: receipt.id, fence: request.fence, idempotency_key: request.command.idempotency_key, message_id: receipt.id, state: "succeeded", memory_revision: 1, instructions: { text: "", revision: 1, role_snapshot_ref: "" } })
    receipt.resource_id = receipt.id
    receipts.set(request.command.idempotency_key, answer)
    return answer
  }
  const live = { accountKey: "fixture-account", readerID: "fixture-reader", machineID: "studio", authorizationRevision: "grant-1", apiLevel: 112, paired: true, online: true, writable: true }
  // One grant refusal at the send's own pre-transport check, and nowhere else.
  const grant = () => { if (state.revokeSend && /ProjectAssistantSourceClient\.send\b/.test(new Error().stack ?? "")) { state.revokeSend = false; return { ...live, authorizationRevision: "replaced-grant" } } return live }
  const json = (value, status = 200) => Response.json(value, { status })
  const refusal = error => json(error, 409)
  const lose = () => { throw new TypeError("synthetic response lost after the write") }
  const transport = async (input, init = {}) => {
    const url = new URL(input, location.origin), method = init.method ?? "GET", q = Object.fromEntries(url.searchParams)
    const signal = init.signal ?? new AbortController().signal
    const match = /^\/v1\/project-assistants\/([^/]+)(.*)$/.exec(url.pathname)
    try {
      if (!match) throw new Error("unexpected path " + url.pathname)
      const bot = decodeURIComponent(match[1]), tail = match[2], key = { machine_id: "studio", bot_id: bot }
      if (bot === "status") return json(await fixture.status(signal))
      if (method === "GET" && tail === "/view") {
        if (readFault && (q.mode === "snapshot" || q.mode === "events")) {
          const code = readFault
          readFault = "pa_offline"
          return json({contract_version:"project-assistants.v1",error:{code,field:"synthetic_read",retry_after_seconds:0}},code==="pa_cursor_expired"?410:503)
        }
        const answer = await fixture.view({ key, conversation_id: q.conversation_id, mode: q.mode, source_epoch: q.source_epoch, cursor: q.cursor, after_seq: Number(q.after_seq), page_size: Number(q.page_size) }, signal)
        if (delayedMessage && (q.mode === "snapshot" || q.mode === "events")) {
          answer.items = answer.items.filter(row => row.message?.id !== delayedMessage && row.event?.message?.id !== delayedMessage)
          if (q.mode === "events") answer.next_seq = answer.items.at(-1)?.observed_event_seq ?? Number(q.after_seq)
        }
        return json(answer)
      }
      if (method === "GET" && tail === "/send-receipt") {
        const receipt = receipts.get(q.idempotency_key)
        return receipt ? json(receipt) : json({contract_version:"project-assistants.v1",error:{code:"pa_not_found",field:"send_receipt",retry_after_seconds:0}},404)
      }
      if (method === "GET" && tail === "/export") {
        state.exports++; persist()
        const value = await fixture.export(key, signal)
        return json({ ...value, turns: [...value.turns, ...turns.filter(t => t.fence.key.bot_id === bot)] })
      }
      if (method === "POST" && tail === "/messages") {
        const request = JSON.parse(init.body)
        state.sends++; state.transported.push(request.command.idempotency_key)
        const mode = state.mode; state.mode = "normal"; persist()
        if (responseGate) await responseGate
        if (mode === "missing") { state.pending = request; persist(); lose() }
        // The source's typed answer for a send it certainly did not admit: no receipt, no message.
        if (mode === "refuse") return refusal({contract_version:"project-assistants.v1",error:{code:"pa_capacity_full",field:"owned_cleanup",retry_after_seconds:0}})
        if (mode === "original-wins" || mode === "original-wins-lost") {
          if (!state.pending || state.pending.command.idempotency_key !== request.command.idempotency_key || !request.command.client_attempt_id) throw new Error("recovery lost its command identity")
          await admit(state.pending, signal); state.admitted.push(state.pending); persist()
          if (mode === "original-wins-lost") lose()
          return refusal({contract_version:"project-assistants.v1",error:{code:"pa_idempotency_conflict",field:"command",retry_after_seconds:0}})
        }
        const answer = await admit(request, signal)
        state.admitted.push(request); persist()
        if (mode === "lose") lose()
        if (mode === "delay-observation") delayedMessage = answer.receipt.id
        if (mode === "recover-read") readFault = "pa_cursor_expired"
        return json(answer)
      }
      if (method === "POST" && tail === "/read") return json(await fixture.markRead(JSON.parse(init.body), signal))
      if (method === "GET" && tail === "") return json(await fixture.get(key, signal))
      throw new Error("unexpected route " + method + " " + url.pathname)
    } catch (error) {
      if (error && error.contract_version) return refusal(error)
      throw error
    }
  }
  const source = new ProjectAssistantSourceClient(live, transport, grant)
  let sources = [source]
  const current = () => sources
  const legacyKey = draftIdentity("fixture-account", { machine_id: "studio", bot_id: "bot-0" })
  const seedLegacy = legacy && !sessionStorage.getItem("send-recovery.legacy-seeded")
  if (seedLegacy) {
    sessionStorage.setItem(legacyKey, "Legacy uncertain draft")
    sessionStorage.setItem("send-recovery.legacy-seeded", "yes")
  }
  const injectStorageRefusal = new URLSearchParams(location.search).has("refuse-storage")
  let refuseStorage = injectStorageRefusal && !sessionStorage.getItem("send-recovery.storage-allowed")
  const view = createViewState({ getItem: key => sessionStorage.getItem(key), setItem: (key, value) => { if (refuseStorage) throw new Error("synthetic storage refusal"); sessionStorage.setItem(key, value) }, removeItem: key => { if (refuseStorage) throw new Error("synthetic storage refusal"); sessionStorage.removeItem(key) } })
  if (seedLegacy) view.quotes.set(legacyKey, "bot-0-reply")
  const root = createRoot(document.getElementById("fixture"))
  let summary = null, generation = 0, shown = true, account = "fixture-account"
  const w = words(language)
  const button = (label, onClick) => React.createElement("button", { type: "button", onClick }, label)
  const mode = next => () => { state.mode = next; paint() }
  const compact = new URLSearchParams(location.search).has("compact")
  const paint = () => root.render(React.createElement("div", { className: "project-assistants pa-selected", style: { display: "grid", gridTemplateRows: "auto minmax(0,1fr)", height: "100dvh" } },
    // ?compact=1 folds the controls away so a phone-sized screenshot shows the chat.
    React.createElement(compact ? "details" : "div", compact ? { style: { padding: "0 8px", fontSize: 12 } } : { style: { display: "contents" } }, compact && React.createElement("summary", null, "Test controls"),
    React.createElement("nav", { "aria-label": "Synthetic test controls", style: { display: "flex", flexWrap: "wrap", gap: 6, padding: 8, fontSize: 12 } },
      injectStorageRefusal && button("Test: allow storage", () => {
        sessionStorage.setItem("send-recovery.storage-allowed", "yes"); refuseStorage = false; paint()
      }),
      !legacy && button("Test: lose next response", mode("lose")),
      !legacy && button("Test: interrupt reads after an accepted send", mode("recover-read")),
      !legacy && button("Test: resume conversation reads", () => { readFault = "" }),
      !legacy && button("Test: delay observation of the next send", mode("delay-observation")),
      !legacy && button("Test: publish the delayed message", () => { delayedMessage = "" }),
      !legacy && button("Test: refuse next send before transport", () => { state.revokeSend = true; paint() }),
      !legacy && button("Test: next send leaves no receipt", mode("missing")),
      !legacy && button("Test: refuse next send without admitting it", mode("refuse")),
      !legacy && button("Test: original wins during recovery", mode("original-wins")),
      !legacy && button("Test: original wins and loses its response", mode("original-wins-lost")),
      !legacy && button("Test: attach picture", () => {
        const canvas = document.createElement("canvas"); canvas.width = 8; canvas.height = 8
        canvas.toBlob(bytes => {
          const data = new DataTransfer(); data.items.add(new File([bytes], "fixture.png", {type:"image/png"}))
          document.querySelector(".pa-chat").dispatchEvent(new DragEvent("drop",{bubbles:true,cancelable:true,dataTransfer:data}))
        }, "image/png")
      }),
      !legacy && button("Test: forget cached attachment", () => {
        const open = indexedDB.open("clawdline-bot-outgoing",1)
        open.onsuccess = () => {
          const db = open.result, transaction = db.transaction("attachments","readwrite")
          transaction.objectStore("attachments").clear()
          transaction.oncomplete = () => { db.close(); location.reload() }
        }
      }),
      !legacy && button("Test: leave chat", () => { shown = false; paint() }),
      !legacy && button("Test: reopen chat", () => { shown = true; generation++; paint() }),
      button("Test: reload page", () => location.reload()),
      button("Test: switch account", () => { account = account === "fixture-account" ? "other-account" : "fixture-account"; generation++; paint() }),
      !legacy && button("Test: revoke grant", () => { sources = []; paint() }),
      React.createElement("output", { "aria-label": "Transport log" }, "account=" + account + " grants=" + sources.length + " mode=" + (state.revokeSend ? "revoke-before" : state.mode) + " sends=" + state.sends + " exports=" + state.exports + " keys=" + state.transported.join(",")),
      // The composer's value is not page text; report it for the reader.
      React.createElement("output", { "aria-label": "Composer state" }, (() => { const box = document.querySelector(".pa-composer textarea"); return box ? "composer=" + (box.disabled ? "locked" : "editable") + " draft=[" + box.value + "]" : "composer=absent" })()))),
    React.createElement("main", { className: "pa-main" }, shown && summary ? React.createElement(Chat, { key: account + generation, summary, source, current, roster: fixture.bots, accountKey: account, readerID: "fixture-reader", view, w, language, onBack: () => {}, onBotChanged: () => {} }) : React.createElement("p", null, "Chat closed"))))
  // Observe every DOM publication, including the first validated snapshot.
  const observation = document.createElement("output"); observation.id = "legacy-observation"; document.body.append(observation)
  let unsafeLegacyFrames = 0
  new MutationObserver(() => {
    const box = document.querySelector(".pa-composer textarea")
    if (legacy && box && !box.disabled && box.value === "Legacy uncertain draft") unsafeLegacyFrames++
    const legacyText = "Legacy uncertain draft"
    const transcript = document.querySelector(".pa-chat-scroll")?.textContent ?? ""
    const footer = document.querySelector(".pa-chat-footer")?.textContent ?? ""
    const copies = text => text.split(legacyText).length - 1
    document.querySelector("#legacy-observation")?.replaceChildren(document.createTextNode(
      "unsafe-legacy-frames=" + unsafeLegacyFrames + " legacy-transcript=" + copies(transcript) + " legacy-footer=" + copies(footer)))
  }).observe(document.getElementById("fixture"), { childList: true, subtree: true, attributes: true })
  window.sendRecovery = { state, view, turns, holdResponse: () => { responseGate = new Promise(resolve => { window.sendRecovery.releaseResponse = resolve }) } }
  // The source's own records outlive the page; the console's do not, except what it journaled.
  const replay = async () => { for (const request of state.admitted) await admit(request, new AbortController().signal) }
  replay().then(() => source.status(new AbortController().signal)).then(() => fixture.list({ machine_id: "studio", query: "", cursor: "", page_size: 100 }, new AbortController().signal)).then(page => { summary = page.items[0]; paint() })
  setInterval(paint, 500)
}
`

const bundle = await build({ stdin: { contents: entry, resolveDir: src, loader: "tsx" }, outfile: "project-assistants-fixture.js", bundle: true, write: false, format: "esm", platform: "browser", jsx: "automatic", nodePaths: [path.join(here, "..", "node_modules"), path.join(here, "..", "..", "node_modules")], define: { "process.env.NODE_ENV": '"development"' }, loader: { ".svg": "dataurl", ".png": "dataurl" } })
const content = new Map(bundle.outputFiles.map(f => ["/" + path.basename(f.path), f.text]))
const html = await readFile(path.join(here, "fixtures", "project-assistants.html"), "utf8")
const server = createServer((request, response) => {
  const url = new URL(request.url, "http://127.0.0.1")
  const body = url.pathname === "/" ? html : content.get(url.pathname)
  if (body === undefined) { response.writeHead(404).end(); return }
  response.writeHead(200, { "Content-Type": url.pathname.endsWith(".js") ? "text/javascript" : url.pathname.endsWith(".css") ? "text/css" : "text/html; charset=utf-8", "Cache-Control": "no-store" }).end(body)
})
const external = process.env.SEND_RECOVERY_URL
if (!external) await new Promise(resolve => server.listen(0, "127.0.0.1", resolve))
const origin = external ? new URL(external).origin : `http://127.0.0.1:${server.address().port}`
if (serveOnly) { console.log(origin + "/" + query); await new Promise(() => {}) }

// --- Clawdline browser driving --------------------------------------------
const steps = []
const browser = (...args) => {
  const out = execFileSync("clawdline", ["browser", ...args], { encoding: "utf8", timeout: 60000, stdio: ["inherit", "pipe", "pipe"] })
  steps.push({ args, out })
  return out
}
let tab = null
// Labels take the rest of the line, so the tab option goes right after the verb.
const withTab = ([verb, ...rest]) => tab === null ? [verb, ...rest] : [verb, "--tab", String(tab), ...rest]
// The page's text and its control labels, from the CLI's JSON answer.
const read = () => { const value = JSON.parse(browser(...withTab(["read"]))).value; return value.text + "\n" + value.elements.map(e => e.label).join("\n") }
const click = label => browser(...withTab(["click", label]))
const settle = async (ms = 900) => new Promise(resolve => setTimeout(resolve, ms))
const until = async (predicate, what, tries = 12) => { let page = ""; for (let i = 0; i < tries; i++) { page = read(); if (predicate(page)) return page; await settle(500) } throw new Error(`timed out waiting for ${what}:\n${page.slice(0, 2000)}`) }
const shot = name => artifacts && browser(...withTab(["screenshot", "--out", path.join(artifacts, `send-recovery-${name}.jpg`)]))
const log = page => /sends=(\d+) exports=(\d+) keys=(\S*)/.exec(page)
const typeDraft = async text => { click("Message"); await settle(200); browser(...withTab(["type", text])); await settle(300) }
const results = []
const record = (name, detail) => { results.push({ name, ...detail }); console.log("✔", name) }

if (mentionRecovery) {
  const { chromium } = await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
  const engine = await chromium.launch({headless:true,executablePath:process.env.CHROME,args:["--disable-features=OmniboxEverywhere"]})
  try {
    const context = await engine.newContext({viewport:{width:390,height:844},isMobile:true,hasTouch:true})
    await context.route("**/*",route=>new URL(route.request().url()).origin===origin?route.continue():route.abort())
    const page = await context.newPage()
    await page.goto(origin+"/?lang="+language+"&compact=1")
    const zh=language==="zh-Hant", button=name=>page.getByRole("button",{name,exact:true})
    const draft=page.locator(".pa-composer textarea"), send=button(zh?"傳送訊息":"Send message")
    const assertMention=async bubble=>{
      const chip=bubble.locator(".pa-mention-chip")
      await chip.waitFor({timeout:5000})
      assert.equal(await chip.textContent(),"@Code review")
      assert.equal((await bubble.locator("p").first().textContent()).trim(),"Please @Code review")
    }
    await page.getByText("Test controls",{exact:true}).click()
    await button("Test: next send leaves no receipt").click()
    await page.getByText("Test controls",{exact:true}).click()
    await page.evaluate(()=>window.sendRecovery.holdResponse())
    await draft.fill("Please @Code")
    await page.getByRole("option",{name:/Code review/}).click()
    assert.equal(await draft.inputValue(),"Please @Code review ")
    await send.click()
    await assertMention(page.locator(".pa-sending"))
    await page.evaluate(()=>window.sendRecovery.releaseResponse())
    const pending=page.locator(".pa-unsent")
    const retry=pending.getByRole("button",{name:zh?"重試送出":"Retry sending",exact:true})
    await retry.waitFor()
    await assertMention(pending)
    await retry.click()
    const posted=page.locator(".pa-chat-scroll [data-message-id]").filter({hasText:"Please @Code review"})
    await assertMention(posted)
    const state=await page.evaluate(()=>window.sendRecovery.state)
    assert.equal(state.sends,2)
    assert.equal(state.transported[0],state.transported[1])
    assert.equal(state.admitted[0].text.trim(),"Please @[Code review](bot:bot-1)")
    record("a Bot mention keeps its chip while sending, awaiting retry, and in history",{sends:2})
    await writeFile(path.join(artifacts,"send-recovery-browser-steps.json"),JSON.stringify({language,results},null,2))
  } finally {
    await engine.close()
    if (server.listening) await new Promise(resolve=>server.close(resolve))
  }
} else if (readRecovery) {
  try {
    const module=process.env.PLAYWRIGHT_MODULE
    if (!module) throw new Error("Set PLAYWRIGHT_MODULE for the isolated mobile read recovery case")
    const {chromium}=await import(pathToFileURL(module).href)
    const engine=await chromium.launch({headless:true,executablePath:process.env.CHROME,args:["--disable-features=OmniboxEverywhere"]})
    try {
      const context=await engine.newContext({viewport:{width:390,height:740},isMobile:true,hasTouch:true})
      await context.route("**/*",route=>new URL(route.request().url()).origin===origin?route.continue():route.abort())
      const page=await context.newPage()
      await page.goto(origin+"/"+query)
      await page.getByText("I split the work into five tasks",{exact:false}).first().waitFor()
      const draft=page.locator(".pa-composer textarea"),send=page.getByRole("button",{name:"Send message",exact:true})
      await page.getByRole("button",{name:"Test: interrupt reads after an accepted send"}).click()
      const text="Synthetic send during a read interruption"
      await draft.fill(text);await send.click()
      const reconnect=page.getByText("Syncing the conversation…",{exact:true})
      await reconnect.waitFor({timeout:8000})
      const quote=page.locator('[data-message-id="bot-0-reply"]')
      await quote.getByRole("button",{name:"Message actions"}).click()
      await page.getByRole("menuitem",{name:"Reply"}).click()
      const followUp="A quoted reply during recovery"
      await draft.fill(followUp)
      assert.equal(await send.isEnabled(),true,"a quoted reply can reach the source while reads recover")
      await send.click()
      await page.waitForFunction(()=>window.sendRecovery.state.sends===2)
      await page.getByRole("button",{name:"Test: resume conversation reads"}).click()
      await reconnect.waitFor({state:"hidden",timeout:12000})
      await page.locator(".pa-chat-content").getByText(text,{exact:true}).waitFor()
      assert.equal(await draft.inputValue(),"")
      await page.locator(".pa-chat-content").getByText(followUp,{exact:true}).waitFor()
      const state=await page.evaluate(()=>({sends:window.sendRecovery.state.sends,exports:window.sendRecovery.state.exports}))
      assert.deepEqual(state,{sends:2,exports:0},"both explicit sends are admitted once while automatic recovery only reads")
      const quoteID=await page.evaluate(()=>window.sendRecovery.state.admitted.at(-1).quote_message_id)
      assert.equal(quoteID,"bot-0-reply","the host receives the exact quote")
      await page.screenshot({path:path.join(artifacts,"read-recovery.png")})
      record("a quoted reply is admitted during read recovery",state)

      await page.getByRole("button",{name:"Test: delay observation of the next send"}).click()
      const delayed="Accepted while the conversation projection lags"
      await draft.fill(delayed);await send.click()
      const provisional=page.locator(".pa-sending").filter({hasText:delayed})
      await provisional.getByText("Received by the Bot’s computer",{exact:true}).waitFor()
      await page.getByRole("button",{name:"Test: attach picture"}).click()
      await page.waitForFunction(()=>document.querySelector(".pa-pictures img")?.naturalWidth===8)
      const withPicture="Follow-up with a picture"
      await draft.fill(withPicture)
      assert.equal(await send.isEnabled(),true,"a host receipt is enough to send another message with a picture")
      await send.click()
      await page.waitForFunction(()=>window.sendRecovery.state.admitted.length===4)
      await page.getByRole("button",{name:"Test: publish the delayed message"}).click()
      // Reopening reads a new snapshot even if the event poll passed the hidden row.
      await page.getByRole("button",{name:"Test: leave chat"}).click()
      await page.getByRole("button",{name:"Test: reopen chat"}).click()
      const posted=page.locator(".pa-chat-content [data-message-id]")
      await posted.getByText(delayed,{exact:true}).waitFor()
      await posted.getByText(withPicture,{exact:true}).waitFor()
      const admitted=await page.evaluate(()=>window.sendRecovery.state.admitted.slice(2))
      assert.equal(admitted[1].images.length,1)
      assert.notEqual(admitted[0].command.idempotency_key,admitted[1].command.idempotency_key)
      assert.equal(await page.evaluate(()=>window.sendRecovery.state.sends),4)
      record("an accepted but unobserved message allows a new picture send",{sends:4})

      const message="A host-confirmed message outside the current view"
      await page.getByRole("button",{name:"Test: delay observation of the next send"}).click()
      await draft.fill(message);await send.click()
      const status=page.locator(".pa-sending").filter({hasText:message})
      await status.getByText("Received by the Bot’s computer",{exact:true}).waitFor()
      const dismiss=status.getByRole("button",{name:"Dismiss",exact:true})
      await dismiss.click({timeout:4000})
      await status.waitFor({state:"hidden"})
      await page.reload()
      await posted.getByText(message,{exact:true}).waitFor()
      assert.equal(await status.count(),0,"a dismissed status does not return after reload")
      assert.equal(await page.evaluate(()=>window.sendRecovery.state.sends),5,"dismissing does not send the message again")
      record("an admitted send status can be dismissed without removing the source message",{sends:5})
    } finally { await engine.close() }
  } finally { if (server.listening) await new Promise(resolve=>server.close(resolve)) }
} else if (process.env.PLAYWRIGHT_MODULE && !legacy) {
  const {chromium}=await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
  const engine=await chromium.launch({headless:true,executablePath:process.env.CHROME,args:["--disable-features=OmniboxEverywhere"]})
  try {
    const context=await engine.newContext({viewport:{width:390,height:740},isMobile:true,hasTouch:true})
    await context.route("**/*",route=>new URL(route.request().url()).origin===origin?route.continue():route.abort())
    const page=await context.newPage()
    await page.goto(origin+"/"+query)
    await page.getByText("I split the work into five tasks",{exact:false}).first().waitFor()
    const zh=language==="zh-Hant"
    const draft=page.locator(".pa-composer textarea"), pending=page.locator(".pa-chat-scroll .pa-unsent")
    const btn=name=>page.getByRole("button",{name,exact:true})
    const send=btn(zh?"傳送訊息":"Send message")
    const retry=btn(zh?"重試送出":"Retry sending")
    const restore=btn(zh?"恢復到輸入框":"Restore to composer")
    const count=()=>page.evaluate(()=>window.sendRecovery.state.sends)
    const sendID=()=>page.evaluate(()=>window.sendRecovery.state.transported.at(-1))
    const enter=async(text)=>{await draft.fill(text);await send.click()}
    const attach=async()=>{
      await btn("Test: attach picture").click()
      await page.waitForFunction(()=>document.querySelector(".pa-pictures img")?.naturalWidth===8)
    }
    const waitDraft=async(value)=>page.waitForFunction(v=>document.querySelector(".pa-composer textarea")?.value===v,value)
    await btn("Test: refuse next send before transport").click()
    await enter("Synthetic refused draft")
    await waitDraft("Synthetic refused draft")
    assert.equal(await count(),0)
    await send.click()
    await page.waitForFunction(()=>window.sendRecovery.state.sends===1)

    await btn("Test: lose next response").click()
    await enter("Synthetic lost-response message")
    await page.locator(".pa-chat-scroll .pa-message:not(.pa-unsent):not(.pa-sending)").getByText("Synthetic lost-response message",{exact:true}).waitFor()
    await pending.waitFor({state:"hidden"})
    assert.equal(await count(),2)
    record("a lost response reattaches automatically",{sends:2})

    await btn("Test: next send leaves no receipt").click()
    await attach()
    await enter("Synthetic unsent picture")
    await retry.waitFor()
    const retryID=await sendID()
    await page.reload()
    await retry.waitFor()
    assert.equal(await count(),3)
    await waitDraft("")
    await page.screenshot({path:path.join(artifacts,"picture-after-reload.png")})
    await retry.click()
    await pending.waitFor({state:"hidden"})
    assert.equal(await count(),4);assert.equal(await sendID(),retryID)
    assert.equal(await page.evaluate(()=>window.sendRecovery.state.admitted.at(-1).images?.length),1)
    record("a reloaded picture retries under its original ID",{sends:4})

    await btn("Test: next send leaves no receipt").click()
    await attach()
    await enter("Synthetic original awaiting its picture")
    await retry.waitFor()
    const originalID=await sendID()
    await btn("Test: forget cached attachment").click()
    await restore.waitFor()
    assert.equal(await retry.count(),0)
    await draft.fill("A separate draft")
    await restore.click()
    await waitDraft("Synthetic original awaiting its picture")
    await page.getByText(zh?"請重新附上 1 張圖片。":"Reattach pictures (1 missing).",{exact:false}).first().waitFor()
    assert.equal(await send.isEnabled(),false)
    assert.equal(await count(),5)
    await page.screenshot({path:path.join(artifacts,"restored-with-missing-picture.png")})
    await attach()
    await draft.fill("Synthetic edited draft")
    await btn(zh?"Test: original wins and loses its response":"Test: original wins during recovery").click()
    await send.click()
    await page.getByText(zh?"機器已收到原訊息。你修改的內容還留在輸入框。":"The computer received the original message. Your draft is still here.",{exact:true}).waitFor()
    await waitDraft("Synthetic edited draft")
    assert.equal(await count(),6);assert.equal(await sendID(),originalID)
    await btn(zh?"回到先前的草稿":"Resume previous draft").click()
    await waitDraft("A separate draft")
    assert.equal(await page.evaluate(()=>window.sendRecovery.state.exports),0)
    assert.equal(await btn(zh?"向機器核對":"Check with the machine").count(),0)
    record("a missing image restores the composer, and the original winning preserves both drafts",{sends:6})
  } finally {
    if(artifacts)await writeFile(path.join(artifacts,"send-recovery-browser-steps.json"),JSON.stringify({language,results},null,2))
    await engine.close()
    if(server.listening)await new Promise(resolve=>server.close(resolve))
  }
} else try {
  // An open that timed out may still have run: find it by URL, never open twice.
  const url = origin + "/" + query
  if (process.env.SEND_RECOVERY_TAB) tab = Number(process.env.SEND_RECOVERY_TAB)
  else try { tab = JSON.parse(browser("open", url)).value.tab }
  catch (error) {
    if (!/browser_timeout/.test(String(error.stderr ?? error.message))) throw error
    await settle(1500)
    tab = JSON.parse(browser("tabs")).value.tabs.find(t => t.url === url)?.tab ?? null
    if (tab === null) throw error
  }
  await until(page => legacy ? /legacy-transcript=1|legacy-footer=[1-9]/.test(page) : page.includes("I split the work into five tasks"), "the synthetic chat")
  shot("01-opened")

  if (legacy) {
    browser(...withTab(["viewport", "mobile"]))
    let page = await until(p => /composer=(editable|locked) draft=/.test(p) && /legacy-transcript=1|legacy-footer=[1-9]/.test(p), "the initial narrow composer")
    shot("legacy-initial")
    if (refuseLegacyStorage) {
      assert.match(page, /composer=locked draft=\[\]/, "storage refusal must keep the composer empty and locked")
      assert.match(page, /legacy-transcript=1 legacy-footer=0/)
      assert.match(page, /Could not save the old draft/)
      assert.equal(log(page)?.[1], "0"); assert.equal(log(page)?.[2], "0")
      click("Test: allow storage"); click("Save old draft")
    } else {
      assert.match(page, /composer=editable draft=\[\]/, "the composer must open empty without an extra action")
    }
    page = await until(p => p.includes("composer=editable draft=[]"), "the empty legacy composer")
    shot("legacy-new-empty")
    assert.match(page, /unsafe-legacy-frames=0/)
    assert.match(page, /legacy-transcript=1 legacy-footer=0/, "the original belongs to one row in the scrollable transcript")
    assert.match(page, /Old draft · Delivery unconfirmed/)
    assert.equal(page.includes("Check with the machine"), false, "no invented command identity")
    assert.equal(page.includes("Write a new message"), false, "no manual continuation on successful preservation")
    assert.equal(log(page)?.[1], "0"); assert.equal(log(page)?.[2], "0")
    await typeDraft("A new legacy follow-up")
    click("Test: reload page")
    page = await until(p => p.includes("composer=editable draft=[A new legacy follow-up]"), "distinct old and new drafts after reload", 20)
    assert.match(page, /legacy-transcript=1 legacy-footer=0/)
    shot("legacy-distinct-reloaded")
    assert.equal(log(page)?.[1], "0"); assert.equal(log(page)?.[2], "0")
    click("Send message")
    page = await until(p => log(p)?.[1] === "1" && p.includes("composer=editable draft=[]"), "one explicit new legacy send")
    const keys = log(page)?.[3].split(",") ?? []
    assert.equal(keys.length, 1); assert.match(keys[0], /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    assert.match(page, /legacy-transcript=1 legacy-footer=0/)
    assert.match(page, /unsafe-legacy-frames=0/)
    assert.match(page, /Outcome unknown; no automatic retry/)
    assert.equal(log(page)?.[2], "0")
    shot("legacy-new-sent")
    click("Test: switch account")
    page = await until(p => p.includes("account=other-account") && p.includes("composer=editable"), "legacy other account")
    assert.match(page, /legacy-transcript=0 legacy-footer=0/)
    click("Test: switch account")
    page = await until(p => p.includes("account=fixture-account") && p.includes("legacy-transcript=1"), "legacy original account")
    click("Edit as new message")
    page = await until(p => p.includes("composer=editable draft=[Legacy uncertain draft]"), "legacy draft restored for editing")
    assert.equal(log(page)?.[1], "1"); assert.equal(log(page)?.[2], "0")
    click("Remove from this device")
    page = await until(p => p.includes("legacy-transcript=0") && p.includes("composer=editable draft=[Legacy uncertain draft]"), "local row removed without clearing the composer")
    click("Test: reload page")
    page = await until(p => p.includes("legacy-transcript=0") && p.includes("composer=editable draft=[Legacy uncertain draft]"), "removal and editable draft survive reload")
    assert.equal(log(page)?.[1], "1"); assert.equal(log(page)?.[2], "0")
    record("one archived draft, explicit new UUID, account scope, edit and local removal", { refusedInitialStorage: refuseLegacyStorage, sends: Number(log(page)?.[1]), exports: Number(log(page)?.[2]), keys })
  }
} finally {
  if (artifacts) await writeFile(path.join(artifacts, "send-recovery-browser-steps.json"), JSON.stringify({ origin, source: src, results, steps }, null, 2))
  try { if (tab !== null && !process.env.SEND_RECOVERY_TAB) browser("close", "--tab", String(tab)) } catch (error) { console.error("close failed:", error.message) }
  if (server.listening) server.close()
}
