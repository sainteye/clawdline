// Build the console first, then run with `node --test` to exercise a real
// desktop and phone viewport against a stand-in daemon.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { spawn, type ChildProcess } from "node:child_process"
import { createServer, type Server, type ServerResponse } from "node:http"
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { dirname, extname, join, normalize, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const dist = resolve(dirname(fileURLToPath(import.meta.url)), "../../dist")
const chrome = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
const shots = process.env.HUMAN_INTERVENTION_SHOTS || ""
const SESSION = "fixture-note-pane"
const CONVERSATION = "10000000-0000-4000-8000-000000000031"
const NOTE = "10000000-0000-4000-8000-000000000032"
const now = Math.floor(Date.now() / 1000)
let sendRequests = 0
// How many times the panel read this conversation's notes: a counted row
// reads none while its head is closed (`attention-reads.ts`).
let noteReads = 0
// How many times the page read this Session's to-dos: the fold reads them as it
// mounts, which is a test's signal that the panel has had its chance to read.
let todoReads = 0
let sentTexts: string[] = []
let sentBeforeResolve: number[] = []
let failSends = false
let sendDelay = 0
let failReads = false
let failActions = false
let readDelay = 0
let noteCount = 1
let showOptions = true
let singleOption = false
let secretMode = false
let handoffValues: string[] = []
let handoffDelay = 0
let failHandoff = false
let listWaiting = false
let listAttentionCount = 1
let documentMode: "ready" | "refused" | "keyed" | "starting" = "ready"
let documentListMode: "ready" | "empty" | "starting" = "ready"
let documentReadDelay = 0
let promptMode = false
let nativePrompt = { id: "prompt-1", state: "available", text: "Run the fixture tests", conversation_id: CONVERSATION, source: "claude-terminal", observed_at: 1 }
let questionTool = ""
const row = {
  id: SESSION, label: "Delivery Session", backend: "owned", state: "idle", work_state: "ready",
  evidence: "process", assistant: "codex", sessionId: CONVERSATION, cwd: "/tmp/fixture",
  agents_reading: { state: "complete" },
  agents: [{ id: "fixture-agent", at: now, depth: 1, type: "Explore", what: "Inspect fixture", state: "done" }],
  closeability: { activity_generation: 1, attestation_id: null, mover: null, obligation_generation: 1,
    observed_at: 1, provenance: [], reasons: [], session_generation: 1, source: "broker", state: "safe", version: "fixture" },
}

for (const [tag, width, title, projectMeta, listMeta, invalid] of [
  ["ja", 390, "ドキュメント", "プロジェクト · 47 バイト", "プロジェクト · 57 バイト", "ドキュメントのリンクが無効です。"],
  ["es", 1280, "Documentos", "Proyecto · 47 bytes", "Proyecto · 57 bytes", "El enlace del documento no es válido."],
] as const) {
  test(`Documents ${tag} at ${width}px translates states without changing document data`, async () => {
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    const until = async (expression: string) => {
      const deadline = Date.now() + 8_000
      while (!(await run(expression))) {
        if (Date.now() > deadline) assert.fail("Documents did not reach " + expression + ": " + JSON.stringify(await run(`({status: document.getElementById("documents-status")?.textContent, lang: document.documentElement.lang})`)))
        await new Promise((resolve) => setTimeout(resolve, 50))
      }
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 2, mobile: width < 900 }, id)
      await browser.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: width < 900 ? "dark" : "light" }] }, id)
      const address = `${origin}/?ui=${tag}#document=1&machine=this-mac&session=${SESSION}&scope=project&path=demo.md`
      const mark = browser.loadCount; await browser.send("Page.navigate", { url: address }, id); await browser.loaded(id, mark)
      await until(`document.getElementById("document-body")?.textContent?.includes("The document opened directly.")`)
      assert.equal(await run(`document.documentElement.lang`), tag)
      assert.equal(await run(`document.getElementById("documents-title")?.textContent`), title)
      assert.equal(await run(`document.activeElement?.id`), "documents-title")
      assert.equal(await run(`document.getElementById("document-meta")?.textContent`), projectMeta)
      assert.equal(await run(`document.getElementById("document-title")?.textContent`), "demo.md")
      assert.equal(await run(`document.getElementById("document-share")?.disabled`), true)
      assert.match(await run(`document.getElementById("document-share")?.getAttribute("title")`), /document_share_unavailable/)
      assert.equal(await run(`document.getElementById("document-share")?.getAttribute("title")?.includes(${JSON.stringify(tag === "ja" ? "文書のホスト識別情報を確認してください。" : "Comprueba la identidad del anfitrión de este documento.")})`), true)
      assert.equal(await run(`document.getElementById("document-copy")`), null)

      // Reading: one heading row, the page itself does not scroll, and the
      // document reaches the bottom of the window.
      assert.equal(await run(`document.getElementById("documents-page").classList.contains("is-reading")`), true)
      assert.equal(await run(`getComputedStyle(document.querySelector(".documents-head")).display`), "none")
      assert.equal(await run(`(() => { const p = document.getElementById("documents-page"); return p.scrollHeight <= p.clientHeight + 1 })()`), true)
      assert.ok(await run(`innerHeight - document.getElementById("document-body").getBoundingClientRect().bottom`) < 40)
      assert.ok(await run(`document.querySelector("#document-viewer .document-heading").getBoundingClientRect().height`) <= 60)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `document-reading-${tag}-${width}.png`), Buffer.from(data, "base64")) }

      // Full screen: a layer over the whole window and a history step, whose
      // controls fold into the corner button and come back from it.
      assert.equal(await run(`document.getElementById("document-fullscreen").disabled`), false)
      // The layer is what every browser gets; iPhone Safari, which this
      // width stands for, has no element full screen to add to it.
      if (width < 900) await run(`Element.prototype.requestFullscreen = undefined`)
      await run(`document.getElementById("document-fullscreen").click()`)
      assert.equal(await run(`document.getElementById("document-viewer").classList.contains("is-fullscreen")`), true)
      assert.equal(await run(`history.state?.documentFullscreen`), true)
      assert.deepEqual(await run(`(() => { const r = document.getElementById("document-viewer").getBoundingClientRect(); return [r.top, r.left, Math.round(r.width), Math.round(r.height)] })()`), [0, 0, width, 844])
      assert.equal(await run(`document.elementFromPoint(${width / 2}, 400)?.closest("#document-viewer") !== null`), true)
      assert.equal(await run(`document.getElementById("document-reveal").hidden`), true)
      await run(`document.activeElement?.blur()`)
      await until(`document.getElementById("document-viewer").classList.contains("chrome-folded")`)
      assert.equal(await run(`document.getElementById("document-reveal").hidden`), false)
      await until(`getComputedStyle(document.querySelector("#document-viewer .document-heading")).visibility === "hidden"`)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `document-fullscreen-${tag}-${width}.png`), Buffer.from(data, "base64")) }
      await run(`document.getElementById("document-reveal").click()`)
      assert.equal(await run(`document.getElementById("document-viewer").classList.contains("chrome-folded")`), false)
      assert.equal(await run(`document.activeElement?.id`), "document-fullscreen")
      // Back leaves full screen, not the document.
      await run(`history.back()`)
      await until(`!document.getElementById("document-viewer").classList.contains("is-fullscreen")`)
      await until(`document.fullscreenElement === null`)
      assert.equal(await run(`document.getElementById("document-viewer").hidden`), false)
      assert.equal(await run(`document.getElementById("document-body")?.textContent?.includes("The document opened directly.")`), true)
      // The same button leaves it too, and takes its history step with it:
      // entering and leaving again does not pile up history entries.
      const depth = await run(`history.length`)
      await run(`document.getElementById("document-fullscreen").click()`)
      assert.equal(await run(`document.getElementById("document-fullscreen").getAttribute("aria-label")`) !== await run(`document.getElementById("document-share").getAttribute("aria-label")`), true)
      await run(`document.getElementById("document-fullscreen").click()`)
      await until(`!document.getElementById("document-viewer").classList.contains("is-fullscreen") && !history.state?.documentFullscreen`)
      await until(`document.fullscreenElement === null`)
      assert.equal(await run(`history.length`), depth)

      await run(`document.getElementById("document-list-back").click()`)
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      assert.equal(await run(`document.querySelector("#documents-rows button span")?.textContent`), listMeta)
      assert.equal(await run(`document.querySelectorAll("#documents-rows button strong")[1]?.textContent`), "notes/long-name.md")
      assert.equal(await run(`document.querySelectorAll("#documents-rows button span")[1]?.textContent?.includes("A very long user supplied task title that stays exactly as written")`), true)
      assert.equal(await run(`document.querySelectorAll("#documents-rows button span")[2]?.textContent`), tag === "ja" ? "プロジェクト · 0 バイト" : "Proyecto · 0 bytes")
      assert.equal(await run(`document.querySelectorAll("#documents-rows button span")[3]?.textContent`), tag === "ja" ? "プロジェクト · 1 バイト" : "Proyecto · 1 byte")
      assert.equal(await run(`document.querySelectorAll("#documents-rows button span")[4]?.textContent`), tag === "ja" ? "タスク · User supplied tiny task · 1 バイト" : "Tarea · User supplied tiny task · 1 byte")
      const accessibility = await browser.send("Accessibility.getFullAXTree", {}, id)
      assert.ok(accessibility.nodes.some((node: any) => node.role?.value === "button" && String(node.name?.value || "").includes(listMeta)))
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `documents-${tag}-${width}.png`), Buffer.from(data, "base64")) }
      await run(`document.querySelectorAll("#documents-rows button")[1].click()`)
      await until(`document.getElementById("document-meta")?.textContent?.includes("notes/long-name.md")`)
      assert.equal(await run(`document.getElementById("document-meta")?.textContent?.includes(${JSON.stringify(tag === "ja" ? "1.2 KB" : "1,2 kB")})`), true)
      assert.equal(await run(`document.getElementById("document-title")?.textContent`), "A very long user supplied task title that stays exactly as written")
      await run(`document.getElementById("document-list-back").click()`)
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      await run(`document.querySelectorAll("#documents-rows button")[2].click()`)
      await until(`document.getElementById("document-title")?.textContent === "empty.txt" && document.getElementById("document-viewer").dataset.state === "ready"`)
      assert.equal(await run(`document.getElementById("document-meta")?.textContent`), tag === "ja" ? "プロジェクト · 0 バイト" : "Proyecto · 0 bytes")
      await run(`document.getElementById("document-list-back").click()`)
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      await fetch(origin + "/__fixture/document-read-delay?ms=350")
      await run(`document.querySelectorAll("#documents-rows button")[4].click()`)
      await new Promise((resolve) => setTimeout(resolve, 50))
      assert.equal(await run(`document.getElementById("document-meta")?.textContent`), "")
      await until(`document.getElementById("document-meta")?.textContent?.includes("notes/one.txt")`)
      await fetch(origin + "/__fixture/document-read-delay?ms=0")
      assert.equal(await run(`document.getElementById("document-meta")?.textContent`), tag === "ja" ? "タスク · notes/one.txt · 1 バイト" : "Tarea · notes/one.txt · 1 byte")
      assert.equal(await run(`document.getElementById("document-title")?.textContent`), "User supplied tiny task")
      await run(`document.getElementById("document-list-back").click()`)
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      await fetch(origin + "/__fixture/document-list-mode?value=empty")
      await run(`document.dispatchEvent(new CustomEvent("clawdline:open-documents", { detail: { id: ${JSON.stringify(SESSION)} } }))`)
      await until(`document.getElementById("documents-status")?.textContent?.includes(${JSON.stringify(tag === "ja" ? "読み取り可能な Markdown" : "documentos Markdown")})`)
      assert.equal(await run(`document.querySelectorAll("#documents-rows button").length`), 0)
      await fetch(origin + "/__fixture/document-list-mode?value=starting")
      await run(`document.dispatchEvent(new CustomEvent("clawdline:open-documents", { detail: { id: ${JSON.stringify(SESSION)} } }))`)
      await until(`document.getElementById("documents-status")?.textContent?.includes(${JSON.stringify(tag === "ja" ? "暗号化された接続" : "conexión cifrada")})`)
      await fetch(origin + "/__fixture/document-list-mode?value=ready")
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      await fetch(origin + "/__fixture/document-mode?value=refused")
      await run(`document.querySelector("#documents-rows button").focus()`)
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", text: "\r", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }, id)
      await until(`document.getElementById("documents-status")?.textContent?.includes("Raw document policy detail in English.")`)
      assert.equal(await run(`document.getElementById("documents-status")?.querySelector("span[lang=en]")?.textContent`), "Raw document policy detail in English.")
      assert.equal(await run(`document.getElementById("documents-status")?.lang`), "")
      assert.equal(await run(`document.getElementById("documents-status")?.textContent?.includes("forbidden")`), true)
      // A refused document is a card in the document's place: the sentence,
      // its code on a line of its own, and the two ways on.
      assert.equal(await run(`document.getElementById("document-viewer").dataset.state`), "error")
      assert.equal(await run(`document.getElementById("documents-status").parentElement.id`), "document-state-text")
      assert.equal(await run(`document.querySelector("#documents-status .failure-tag")?.textContent`), "forbidden")
      assert.equal(await run(`document.getElementById("document-retry").getBoundingClientRect().height >= 44 && document.getElementById("document-others").getBoundingClientRect().height >= 44`), true)
      assert.equal(await run(`document.getElementById("document-fullscreen").disabled`), true)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `document-refused-${tag}-${width}.png`), Buffer.from(data, "base64")) }
      await run(`document.getElementById("document-others").click()`)
      await until(`document.querySelectorAll("#documents-rows button").length === 5`)
      assert.equal(await run(`document.getElementById("documents-status").parentElement.classList.contains("documents-shell")`), true)
      // Waiting for the encrypted connection: the card says it will open by itself.
      await fetch(origin + "/__fixture/document-mode?value=starting")
      await run(`document.querySelector("#documents-rows button").click()`)
      await until(`document.getElementById("document-viewer").dataset.state === "connecting"`)
      assert.equal(await run(`getComputedStyle(document.getElementById("document-state-detail")).display`), "block")
      assert.equal(await run(`getComputedStyle(document.querySelector(".document-state-actions")).display`), "none")
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `document-connecting-${tag}-${width}.png`), Buffer.from(data, "base64")) }
      await fetch(origin + "/__fixture/document-mode?value=ready")
      await until(`document.getElementById("document-viewer").dataset.state === "ready"`)
      assert.equal(await run(`document.getElementById("document-body")?.textContent?.includes("The document opened directly.")`), true)
      await fetch(origin + "/__fixture/document-mode?value=refused")
      await fetch(origin + "/__fixture/document-mode?value=keyed")
      await browser.send("Page.navigate", { url: `${origin}/?ui=${tag}&fixture=keyed#document=1&machine=this-mac&session=${SESSION}&scope=project&path=demo.md` }, id)
      const translated = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))["http.1e31c72f0db9eb5b"]
      await until(`document.getElementById("documents-status")?.textContent?.includes(${JSON.stringify(translated)})`)
      assert.equal(await run(`document.getElementById("documents-status")?.querySelector("span[lang=en]")?.textContent`), undefined)
      assert.equal(await run(`document.getElementById("documents-status")?.textContent?.includes("not_found")`), true)
      await browser.send("Page.navigate", { url: `${origin}/?ui=${tag}#document=invalid` }, id)
      await until(`document.getElementById("documents-status")?.textContent?.includes(${JSON.stringify(invalid)})`)
      assert.equal(await run(`document.getElementById("documents-status")?.textContent?.includes("malformed_document_locator")`), true)
      assert.equal(await run(`document.getElementById("documents-status")?.textContent?.includes("{arg0}")`), false)
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
    } finally { await browser.send("Target.closeTarget", { targetId }) }
  })
}

test("Documents all nine catalogs paint the active page before it is shown", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    for (const tag of ["en", "zh-Hant", "ja", "zh-Hans", "ko", "es", "pt-BR", "fr", "de"]) {
      const catalog = JSON.parse(readFileSync(join(dist, "catalogs", `${tag}.json`), "utf8"))
      const mark = browser.loadCount
      await browser.send("Page.navigate", { url: `${origin}/?ui=${tag}#document=1&machine=this-mac&session=${SESSION}&scope=project&path=demo.md` }, id)
      await browser.loaded(id, mark)
      const deadline = Date.now() + 8_000
      while (!(await run(`document.getElementById("document-body")?.textContent?.includes("The document opened directly.")`))) {
        if (Date.now() > deadline) assert.fail(`Documents ${tag} did not load`)
        await new Promise((resolve) => setTimeout(resolve, 50))
      }
      assert.equal(await run(`document.documentElement.lang`), tag)
      assert.equal(await run(`document.getElementById("documents-title")?.textContent`), catalog["documents.title"])
      assert.equal(await run(`document.getElementById("document-share")?.getAttribute("aria-label")`), catalog["documents.share"])
      assert.equal(await run(`document.getElementById("document-fullscreen")?.getAttribute("aria-label")`), catalog["documents.fullscreen"] ?? JSON.parse(readFileSync(join(dist, "catalogs", "en.json"), "utf8"))["documents.fullscreen"])
      assert.equal(await run(`document.getElementById("session-documents")?.textContent`), catalog["literal.6a2079c8124f"])
      assert.equal(await run(`document.getElementById("document-meta")?.textContent`), catalog["documents.projectSize"].replace("{arg0}", catalog["documents.sizeBytes"].replace("{arg0}", "47")))
      assert.equal(await run(`document.getElementById("document-title")?.textContent`), "demo.md")
    }
  } finally { await browser.send("Target.closeTarget", { targetId }) }
})

for (const width of [320, 375, 390, 1280]) {
  test(`list at ${width}px keeps attention and provider waiting visible`, async () => {
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/list-waiting?on=1")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 2, mobile: width < 900 }, id)
      const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/" }, id); await browser.loaded(id, mark)
      const deadline = Date.now() + 8000
      while (!(await run(`!!document.querySelector('.row[data-id="${SESSION}"] .session-attention')`))) {
        if (Date.now() > deadline) assert.fail("list attention did not load")
        await new Promise((r) => setTimeout(r, 50))
      }
      const visible = await run(`(() => {
        const row = document.querySelector('.row[data-id="${SESSION}"]');
        const attention = row.querySelector('.session-attention');
        const waiting = row.querySelector('.wants');
        const box = attention.getBoundingClientRect();
        const waitBox = waiting?.getBoundingClientRect();
        return { attention: attention.textContent, waiting: waiting?.textContent,
          within: box.width > 0 && box.left >= 0 && box.right <= ${width},
          waitWithin: !!waitBox && waitBox.width > 0 && waitBox.left >= 0 && waitBox.right <= ${width},
          scrollWidth: document.documentElement.scrollWidth };
      })()`)
      assert.match(visible.attention, /關注 · 待處理 1/)
      assert.equal(visible.within, true, JSON.stringify(visible))
      assert.equal(visible.waitWithin, true, JSON.stringify(visible))
      assert.equal(visible.scrollWidth <= width, true, JSON.stringify(visible))
      const ax = await browser.send("Accessibility.getFullAXTree", {}, id)
      assert.ok(ax.nodes.some((node: any) => node.role?.value === "option" && /待處理 1/.test(node.name?.value ?? "")), "the list option names the unresolved note")
      await fetch(origin + "/__fixture/list-count?value=0")
      while (await run(`!!document.querySelector('.row[data-id="${SESSION}"] .session-attention')`)) {
        if (Date.now() > deadline) assert.fail("resolved note stayed on the list")
        await new Promise((r) => setTimeout(r, 50))
      }
      await fetch(origin + "/__fixture/list-count?value=-1")
      while (await run(`!!document.querySelector('.row[data-id="${SESSION}"] .session-attention, .row[data-id="${SESSION}"][data-attention]')`)) {
        if (Date.now() > deadline) assert.fail("unknown count still showed a list indicator")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run(`document.querySelector('.row[data-id="${SESSION}"] .wants')?.textContent?.length > 0`), true)
      await fetch(origin + "/__fixture/list-count?value=1")
      while (!(await run(`document.querySelector('.row[data-id="${SESSION}"] .session-attention')?.textContent?.includes('待處理 1')`))) {
        if (Date.now() > deadline) assert.fail("reopened note did not return to the list")
        await new Promise((r) => setTimeout(r, 50))
      }
      await run(`document.querySelector('.row[data-id="${SESSION}"]').focus()`)
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", text: "\r", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }, id)
      while (!(await run(`location.hash.includes('session=${SESSION}')`))) {
        if (Date.now() > deadline) assert.fail("Enter did not open the Session")
        await new Promise((r) => setTimeout(r, 50))
      }
    } finally {
      await browser.send("Target.closeTarget", { targetId })
    }
  })
}
test("opening a Session repairs a stale list attention count from its verified note read", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    await browser.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true }, id)
    const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/" }, id); await browser.loaded(id, mark)
    const until = async (expression: string) => {
      const deadline = Date.now() + 8000
      while (!(await run(expression))) {
        if (Date.now() > deadline) assert.fail("attention did not settle: " + expression)
        await new Promise((resolve) => setTimeout(resolve, 50))
      }
    }
    await until(`document.querySelector('.row[data-id="${SESSION}"] .session-attention')?.textContent?.includes('待處理 1')`)
    await fetch(origin + "/__fixture/quiet-resolve")
    await run(`document.querySelector('.row[data-id="${SESSION}"]').click()`)
    await until(`document.querySelector('.human-interventions-head')?.textContent?.includes('關注')`)
    await until(`!document.querySelector('.row[data-id="${SESSION}"] .session-attention')`)
  } finally { await browser.send("Target.closeTarget", { targetId }) }
})

const snapshot = () => ({ at: Date.now(), scan: { complete: true, completed: { complete: true, sequence: 1 },
  emptyAuthoritative: true, epoch: 1, generation: 1, provenance: "fixture" },
  sessions: [{ ...row, ...(promptMode ? { backend: "tmux", assistant: "claude", prompt_suggestion: nativePrompt } : {}), ...(listAttentionCount < 0 ? {} : { attention_count: listAttentionCount }),
    state: listWaiting ? "waiting" : "idle", work_state: listWaiting ? "waiting_you" : "ready" }] })
const TYPES: Record<string, string> = { ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".json": "application/json", ".webp": "image/webp" }
function json(res: ServerResponse, status: number, value: unknown) { res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(value)) }
function document(ui = "zh-Hant"): string {
  const html = readFileSync(join(dist, "index.html"), "utf8")
  const words = JSON.parse(readFileSync(join(dist, "strings", "zh-Hant.json"), "utf8"))
  words.lang = "zh-Hant"; words.dir = "ltr"
  return html.replace("<!-- clawdline:strings -->", "<script>" + (ui ? "localStorage.setItem('ui_language'," + JSON.stringify(ui) + ");" : "") + "window.__strings=" + JSON.stringify(words).replaceAll("</", "<\\/") + "</script>")
    .replace("<!-- clawdline:cloud -->", "")
}
function fixture(): Server {
  let readAt: number | null = null
  let resolvedAt: number | null = null
  let withdrawn = false
  let version = 1
  const eventClients = new Set<ServerResponse>()
  const publish = () => { for (const client of eventClients) client.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n") }
  return createServer((req, res) => {
    const path = new URL(req.url ?? "/", "http://fixture").pathname
    if (path === "/__fixture/reset") { promptMode = false; withdrawn = false; questionTool = ""; readAt = null; resolvedAt = null; version = 1; failReads = false; failActions = false; readDelay = 0; noteReads = 0; todoReads = 0; noteCount = 1; showOptions = true; singleOption = false; secretMode = false; handoffValues = []; handoffDelay = 0; failHandoff = false; listWaiting = false; listAttentionCount = 1; documentMode = "ready"; documentListMode = "ready"; documentReadDelay = 0; sendRequests = 0; sentTexts = []; sentBeforeResolve = []; failSends = false; sendDelay = 0; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/native-prompt") {
      const params = new URL(req.url ?? "/", "http://fixture").searchParams
      promptMode = true
      nativePrompt = { ...nativePrompt, id: "prompt-" + (nativePrompt.observed_at + 1), observed_at: nativePrompt.observed_at + 1,
        state: params.get("clear") === "1" ? "none" : "available", text: params.get("text") || "Run the fixture tests" }
      publish()
      for (const client of eventClients) client.write("event: screen\ndata: " + JSON.stringify({ id: SESSION, revision: nativePrompt.id }) + "\n\n")
      return json(res, 200, { ok: true })
    }
    if (path === "/v1/sessions/" + SESSION + "/screen") return json(res, 200, { screen: { id: SESSION, backend: "tmux", channel: "signalled",
      readable: true, pending: false, captures: 1, signals: 1, revision: nativePrompt.id, watchingUntil: Math.floor(Date.now()/1000)+30,
      prompt_suggestion: nativePrompt } })
    if (path === "/__fixture/handoff-delay") { handoffDelay = 400; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/handoff-fail") { failHandoff = true; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/document-mode") { const mode = new URL(req.url ?? "/", "http://fixture").searchParams.get("value"); documentMode = mode === "refused" || mode === "keyed" || mode === "starting" ? mode : "ready"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/document-list-mode") { const value = new URL(req.url ?? "/", "http://fixture").searchParams.get("value"); documentListMode = value === "empty" || value === "starting" ? value : "ready"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/document-read-delay") { documentReadDelay = Number(new URL(req.url ?? "/", "http://fixture").searchParams.get("ms")) || 0; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/fail-sends") { failSends = new URL(req.url ?? "/", "http://fixture").searchParams.get("on") === "1"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/send-delay") { sendDelay = Number(new URL(req.url ?? "/", "http://fixture").searchParams.get("ms")) || 0; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/list-waiting") { listWaiting = new URL(req.url ?? "/", "http://fixture").searchParams.get("on") === "1"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/list-count") { listAttentionCount = Number(new URL(req.url ?? "/", "http://fixture").searchParams.get("value")); publish(); return json(res, 200, { ok: true }) }
    if (path === "/__fixture/withdraw") { withdrawn = true; resolvedAt = now; listAttentionCount = 0; publish(); return json(res, 200, { ok: true }) }
    if (path === "/__fixture/quiet-resolve") { resolvedAt = now; listAttentionCount = 0; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/count") { noteCount = Number(new URL(req.url ?? "/", "http://fixture").searchParams.get("value")) || 1; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/options") { showOptions = new URL(req.url ?? "/", "http://fixture").searchParams.get("on") !== "0"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/single-option") { singleOption = true; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/secret-mode") { secretMode = true; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/fail-reads") { failReads = new URL(req.url ?? "/", "http://fixture").searchParams.get("on") === "1"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/fail-actions") { failActions = new URL(req.url ?? "/", "http://fixture").searchParams.get("on") === "1"; return json(res, 200, { ok: true }) }
    if (path === "/__fixture/read-delay") { readDelay = Number(new URL(req.url ?? "/", "http://fixture").searchParams.get("ms")) || 0; return json(res, 200, { ok: true }) }
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/strings") {
      const tag = new URL(req.url ?? "/", "http://fixture").searchParams.get("lang") || "en"
      const file = join(dist, "catalogs", `${tag}.json`)
      return existsSync(file) ? json(res, 200, JSON.parse(readFileSync(file, "utf8"))) : json(res, 404, { error: "not_found" })
    }
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      eventClients.add(res)
      res.on("close", () => eventClients.delete(res))
      return
    }
    if (path === "/__fixture/question") { questionTool = new URL(req.url ?? "/", "http://fixture").searchParams.get("tool") || ""; return json(res, 200, {}) }
    if (path === "/v1/transcript") return json(res, 200, { entries: questionTool ? [{ role: "tool", tool: questionTool,
      text: "\u0001ask\u0001" + JSON.stringify([{ q: "Choose a release day", o: [{ l: "Tuesday", d: "Recommended" }, { l: "Wednesday" }] }]), at: now }] : [], evidence: "transcript", id: SESSION, signature: "fixture" })
    if (path === `/v1/sessions/${SESSION}/documents`) {
      if (documentListMode === "starting") return json(res, 503, { error: "cloud_starting", detail: "The encrypted connection is starting." })
      if (documentListMode === "empty") return json(res, 200, { documents: [] })
      return json(res, 200, { documents: [
      { source: "project", path: "demo.md", label: "demo.md", bytes: 57, modified: now, url: "/fixture/demo.md" },
      { source: "task", path: "notes/long-name.md", label: "notes/long-name.md", bytes: 1200, modified: now,
        url: "/fixture/long-name.md", task: { id: "10000000-0000-4000-8000-000000000033", title: "A very long user supplied task title that stays exactly as written" } },
      { source: "project", path: "empty.txt", label: "empty.txt", bytes: 0, modified: now, url: "/fixture/empty.txt" },
      { source: "project", path: "one.md", label: "one.md", bytes: 1, modified: now, url: "/fixture/one.md" },
      { source: "task", path: "notes/one.txt", label: "notes/one.txt", bytes: 1, modified: now,
        url: "/fixture/task-one.txt", task: { id: "10000000-0000-4000-8000-000000000033", title: "User supplied tiny task" } },
    ] })
    }
    if (path === `/v1/sessions/${SESSION}/documents/task/10000000-0000-4000-8000-000000000033/notes/one.txt`) {
      const answer = () => { res.writeHead(200, { "content-type": "text/plain; charset=utf-8" }); res.end("x") }
      return documentReadDelay ? setTimeout(answer, documentReadDelay) : answer()
    }
    if (path === `/v1/sessions/${SESSION}/documents/task/10000000-0000-4000-8000-000000000033/notes/long-name.md`) {
      res.writeHead(200, { "content-type": "text/markdown; charset=utf-8" }); return res.end("x".repeat(1200))
    }
    if (path === `/v1/sessions/${SESSION}/documents/project/empty.txt`) {
      res.writeHead(200, { "content-type": "text/plain; charset=utf-8" }); return res.end("")
    }
    if (path === `/v1/sessions/${SESSION}/documents/project/demo.md`) {
      if (documentMode === "refused") return json(res, 403, { error: "forbidden", detail: "Raw document policy detail in English." })
      if (documentMode === "starting") return json(res, 503, { error: "cloud_starting", detail: "The encrypted connection is starting." })
      if (documentMode === "keyed") return json(res, 404, { error: "not_found", detail: "No document named that.", detail_key: "http.1e31c72f0db9eb5b" })
      res.writeHead(200, { "content-type": "text/markdown; charset=utf-8" }); return res.end("# Demo document\n\nThe document opened directly.\n")
    }
    if (path.startsWith("/v1/work/v2/session-todos/")) { todoReads++; return json(res, 200, { ok: true, direct_todos: [], assigned_items: [], recent_items: [], truncated: false }) }
    if (path.startsWith("/v1/work/v2/human-interventions/")) {
      const note = { id: NOTE, source_conversation: "10000000-0000-4000-8000-000000000001", source_label: "Manager Session",
        target_conversation: CONVERSATION, target_session: SESSION, kind: secretMode ? "secret" : "answer", title: secretMode ? "Secret Handoff" : "Choose a release day",
        summary: secretMode ? "Production API key" : "The release is waiting for a date.", action: secretMode ? "Paste the credential." : "Choose a date.", reason: secretMode ? "The Session needs it for the tool." : "Only the person knows the preferred date.",
        document_url: secretMode ? "" : origin + `/#document=1&machine=this-mac&session=${SESSION}&scope=project&path=demo.md`,
        detail: secretMode ? "" : ("The report is ready. Please review the proposed date and the linked evidence.\n").repeat(36), options: secretMode ? [] : showOptions ? [
          { label: "Tuesday", draft: "Tuesday works for me." }, ...singleOption ? [] : [{ label: "Wednesday", draft: "Wednesday works for me." }] ] : [],
        created_at: now, withdrawn, resolution: withdrawn ? "The prerequisite is satisfied." : "", read_at: readAt, resolved_at: resolvedAt, secret_received: secretMode && handoffValues.length > 0 && !resolvedAt, version }
      if (req.method === "GET") {
        noteReads++
        const answer = () => failReads ? json(res, 503, { error: "read_failed" }) : json(res, 200, { ok: true, rows: Array.from({ length: noteCount }, (_, index) => ({ ...note, id: `10000000-0000-4000-8000-${String(32 + index).padStart(12, "0")}` })), pruned_resolved: 0 })
        if (readDelay) setTimeout(answer, readDelay); else answer()
        return
      }
      if (req.method === "POST") {
        const chunks: Buffer[] = []
        req.on("data", (c: Buffer) => chunks.push(c))
        req.on("end", () => {
          if (failActions) { setTimeout(() => json(res, 503, { error: "action_failed" }), 200); return }
          const body = JSON.parse(Buffer.concat(chunks).toString("utf8"))
          if (secretMode && path.endsWith("/handoff")) {
            return setTimeout(() => {
              if (failHandoff) return json(res, 503, { error: "machine_offline" })
              handoffValues.push(body.value)
              json(res, 200, { ok: true, received: true })
            }, handoffDelay)
          }
          if (body.expected_version !== version) return json(res, 409, { error: "version_conflict" })
          if (path.endsWith("/read")) readAt = now
          else if (path.endsWith("/resolve")) { sentBeforeResolve.push(sentTexts.length); readAt = now; resolvedAt = now; listAttentionCount = 0; publish() }
          else if (path.endsWith("/reopen")) { withdrawn = false; resolvedAt = null; listAttentionCount = 1; publish() }
          else return json(res, 404, { error: "not_found" })
          version++
          return json(res, 200, { ok: true, note: { ...note, read_at: readAt, resolved_at: resolvedAt, version } })
        })
        return
      }
    }
    if (req.method === "POST" && path === `/v1/sessions/${SESSION}/send`) {
      sendRequests++
      const chunks: Buffer[] = []
      req.on("data", (c: Buffer) => chunks.push(c))
      req.on("end", () => setTimeout(() => {
        if (failSends) return json(res, 503, { error: "machine_offline", outcome: "not_done" })
        sentTexts.push(JSON.parse(Buffer.concat(chunks).toString("utf8")).text)
        json(res, 200, { ok: true })
      }, sendDelay))
      return
    }
    if (path.startsWith("/v1/")) {
      if (req.method === "POST" && (path.endsWith("/send") || path === "/v1/messages")) sendRequests++
      return json(res, 404, { error: "not_found", detail: path })
    }
    if (path === "/") { res.writeHead(200, { "content-type": "text/html; charset=utf-8" }); return res.end(document(new URL(req.url ?? "/", "http://fixture").searchParams.get("ui") || undefined)) }
    const file = normalize(join(dist, path))
    if (!file.startsWith(dist + "/") || !existsSync(file) || !statSync(file).isFile()) return json(res, 404, {})
    res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" }); res.end(readFileSync(file))
  })
}
class Browser {
  private seq = 0
  private pending = new Map<number, { ok: (v: any) => void; fail: (e: Error) => void }>()
  private loads: string[] = []
  private ws: WebSocket
  private constructor(ws: WebSocket) {
    this.ws = ws
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data))
      if (msg.id === undefined) { if (msg.method === "Page.loadEventFired") this.loads.push(msg.sessionId); return }
      const p = this.pending.get(msg.id); this.pending.delete(msg.id)
      if (msg.error) p?.fail(new Error(msg.error.message)); else p?.ok(msg.result)
    })
  }
  static async connect(url: string): Promise<Browser> {
    const ws = new WebSocket(url)
    await new Promise<void>((ok, fail) => { ws.addEventListener("open", () => ok()); ws.addEventListener("error", () => fail(new Error("Chrome unreachable"))) })
    return new Browser(ws)
  }
  send(method: string, params: object = {}, sessionId?: string): Promise<any> {
    const id = ++this.seq; this.ws.send(JSON.stringify({ id, method, params, sessionId }))
    return new Promise((ok, fail) => {
      const timer = setTimeout(() => fail(new Error(method + " timed out")), 15_000)
      this.pending.set(id, { ok: (v) => { clearTimeout(timer); ok(v) }, fail: (e) => { clearTimeout(timer); fail(new Error(method + ": " + e.message)) } })
    })
  }
  async loaded(sessionId: string, before: number): Promise<void> {
    const deadline = Date.now() + 10_000
    while (!this.loads.slice(before).includes(sessionId)) { if (Date.now() > deadline) throw new Error("page did not load"); await new Promise((r) => setTimeout(r, 50)) }
  }
  get loadCount() { return this.loads.length }
  close() { this.ws.close() }
}
let server: Server, browserProcess: ChildProcess, browser: Browser, profile: string, origin: string
before(async () => {
  assert.ok(existsSync(join(dist, "index.html")), "build the console first")
  assert.ok(existsSync(chrome), "Chrome is required")
  server = fixture(); await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  console.log(`Session fixture origin: ${origin}; reset: ${origin}/__fixture/reset`)
  profile = mkdtempSync(join(tmpdir(), "clawdline-human-interventions-"))
  browserProcess = spawn(chrome, ["--headless=new", "--disable-features=OmniboxEverywhere", "--remote-debugging-port=0", "--use-mock-keychain", "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check", "about:blank"])
  const endpoint = await new Promise<string>((ok, fail) => {
    let said = ""; const timer = setTimeout(() => { browserProcess.kill(); fail(new Error("Chrome did not start: " + said)) }, 20_000)
    browserProcess.stderr?.on("data", (chunk) => { said += String(chunk); const match = /DevTools listening on (ws:\/\/\S+)/.exec(said); if (match) { clearTimeout(timer); ok(match[1]) } })
  })
  browser = await Browser.connect(endpoint)
})
after(async () => {
  const gone = browserProcess && browserProcess.exitCode === null && browserProcess.signalCode === null
    ? new Promise<void>((ok) => browserProcess.once("exit", () => ok())) : Promise.resolve()
  if (browser) await browser.send("Browser.close").catch(() => {})
  await Promise.race([gone, new Promise((ok) => setTimeout(ok, 5000))])
  if (browserProcess && browserProcess.exitCode === null && browserProcess.signalCode === null) {
    browserProcess.kill()
    await gone
  }
  browser?.close()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
  if (profile) rmSync(profile, { recursive: true, force: true, maxRetries: 5 })
})
for (const [name, width, height] of [["desktop", 1280, 800], ["phone", 390, 844]] as const) {
  test(name + ": one suggestion enters the composer without sending", async () => {
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/single-option")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 2, mobile: name === "phone" }, id)
      const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
      const deadline = Date.now() + 8000
      while (!(await run(`!!document.querySelector(".human-interventions-head") && !!document.querySelector("#msg")`))) {
        if (Date.now() > deadline) assert.fail("composer did not load")
        await new Promise((r) => setTimeout(r, 50))
      }
      await run(`document.querySelector("#msg").value = "Existing draft."; document.querySelector(".human-interventions-head").click()`)
      while (!(await run(`!!document.querySelector(".human-intervention-option")`))) {
        if (Date.now() > deadline) assert.fail("suggestion did not load")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run(`document.querySelectorAll(".human-intervention-option").length`), 1)
      assert.match(await run(`document.querySelector(".human-intervention-option").getAttribute("aria-label")`), /^填入對話框/)
      assert.match(await run(`document.querySelector(".human-intervention-hint").textContent`), /確認或修改後再送出/)
      await run(`document.querySelector(".human-intervention-option").focus()`)
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", text: "\r", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }, id)
      while (!(await run(`document.querySelector("#msg").value.includes("Tuesday works for me.")`))) {
        if (Date.now() > deadline) assert.fail("suggestion did not enter composer")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.match(await run(`document.querySelector("#msg").value`), /^Existing draft\..*Tuesday works for me\./s)
      assert.equal(await run(`document.activeElement?.id`), "msg")
      assert.equal(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded")`), "false")
      assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), true)
      assert.equal(sentTexts.length, 0)
      assert.equal(sendRequests, 0)
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
    } finally {
      await browser.send("Target.closeTarget", { targetId })
    }
  })
  test(name + ": tapping a suggested reply sends it once and then resolves the note", async () => {
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    const until = async (expression: string, timeout = 8_000) => {
      const deadline = Date.now() + timeout
      while (!(await run(expression))) { if (Date.now() > deadline) assert.fail("UI did not reach " + expression); await new Promise((r) => setTimeout(r, 50)) }
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/read-delay?ms=1200")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 2, mobile: name === "phone" }, id)
      const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
      await until(`!!document.querySelector(".human-interventions-head")`)
      await until(`!!document.querySelector(".human-interventions-dot")`)
      // The count arrived with the row, so the closed head draws the dot and
      // the number before anything is read, and keeps drawing them while the
      // notes themselves are read: never 載入中 over a number already there.
      assert.equal(await run(`!!document.querySelector(".human-interventions-count")`), true)
      assert.doesNotMatch(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-label")`), /載入中/)
      assert.doesNotMatch(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-label")`), /0 筆/)
      const readDeadline = Date.now() + 8_000
      while (noteReads === 0) { if (Date.now() > readDeadline) assert.fail("the notes were never read"); await new Promise((r) => setTimeout(r, 50)) }
      assert.equal(noteReads, 1, "one read as the page opens, not two")
      assert.doesNotMatch(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-label")`), /載入中/)
      await fetch(origin + "/__fixture/read-delay?ms=0")
      assert.match(await run(`document.querySelector(".human-interventions-live").textContent`), /1 筆未處理/)
      assert.equal(await run(`document.querySelector(".session-todos").open`), false)
      assert.equal(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded")`), "false")
      assert.match(await run(`document.querySelector(".human-interventions-head").innerText`), /待處理：1/)
      assert.equal(await run(`!!document.querySelector(".human-intervention-card")`), false)
      assert.equal(await run(`document.querySelector(".session-todos > summary").contains(document.querySelector(".human-interventions-head"))`), true)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, name + "-collapsed.png"), Buffer.from(data, "base64")) }
      await browser.send("Target.activateTarget", { targetId })
      await run(`document.querySelector(".human-interventions-head").focus()`)
      assert.equal(await run(`document.activeElement?.classList.contains("human-interventions-head")`), true)
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Enter", code: "Enter", text: "\r", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 }, id)
      await until(`!!document.querySelector(".human-intervention-card")`)
      // The words were read as the page opened, so opening the panel asks
      // for nothing more.
      assert.equal(noteReads, 1)
      assert.equal(await run(`document.querySelector(".session-todos").open`), false)
      assert.match(await run(`document.querySelector(".human-intervention-card").innerText`), /Manager Session/)
      const deliveredISO = new Date(now * 1000).toISOString()
      const deliveredText = await run(`document.querySelector(".human-intervention-created").textContent`)
      assert.equal(await run(`document.querySelector(".human-intervention-created").getAttribute("datetime")`), deliveredISO)
      assert.equal(deliveredText, await run(`"送達 " + new Date(${now * 1000}).toLocaleString("zh-TW", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })`))
      assert.equal(await run(`document.querySelectorAll(".human-intervention-option").length`), 2)
      assert.equal(await run(`document.querySelector(".human-intervention-option").tagName`), "BUTTON")
      assert.equal(await run(`document.querySelector(".human-intervention-option span").textContent`), "Tuesday works for me.")
      assert.doesNotMatch(await run(`document.querySelector(".human-intervention-option").getAttribute("aria-label")`), /Clawdline 便條/)
      assert.equal(await run(`document.querySelector(".human-intervention-drafts h4").textContent`), "建議回覆")
      assert.equal(await run(`document.querySelector(".human-intervention-hint").textContent`), "點一下就直接送出到對話。")
      assert.match(await run(`document.querySelector(".human-intervention-option").getAttribute("aria-label")`), /^送出這個回覆並移到已處理：Tuesday/)
      assert.equal(await run(`document.querySelector(".human-intervention-option").getBoundingClientRect().height >= 48`), true)
      assert.equal(await run(`!!document.querySelector(".human-intervention-explain, .human-intervention-read, .human-intervention-option-actions")`), false)
      assert.equal(await run(`document.querySelector(".human-intervention-stage").textContent`), "待處理")
      assert.equal(await run(`document.querySelector(".human-intervention-drafts").getBoundingClientRect().top < document.querySelector(".human-intervention-state").getBoundingClientRect().top`), true)
      assert.equal(await run(`!!document.querySelector(".human-interventions-panelbar button")`), true)
      assert.equal(await run(`document.querySelector(".human-interventions-panelbar h2").textContent`), "需要你關注")
      const accessibility = await browser.send("Accessibility.getFullAXTree", {}, id)
      assert.ok(accessibility.nodes.some((node: any) => node.role?.value === "heading" && node.name?.value === "Choose a release day"))
      assert.ok(accessibility.nodes.some((node: any) => node.role?.value === "button" && node.name?.value === "需要你關注，1 筆未處理便條"))
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, name + "-note.png"), Buffer.from(data, "base64")) }
      const backdropPoint = await run(`(() => { const r = document.querySelector(".human-interventions").getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.bottom + 20 } })()`)
      assert.equal(await run(`document.elementFromPoint(${backdropPoint.x}, ${backdropPoint.y})?.classList.contains("human-interventions-backdrop")`), true)
      await browser.send("Input.dispatchMouseEvent", { type: "mousePressed", x: backdropPoint.x, y: backdropPoint.y, button: "left", clickCount: 1 }, id)
      await browser.send("Input.dispatchMouseEvent", { type: "mouseReleased", x: backdropPoint.x, y: backdropPoint.y, button: "left", clickCount: 1 }, id)
      await until(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded") === "false"`)
      assert.equal(await run(`document.activeElement?.classList.contains("human-interventions-head")`), true)
      await run(`document.querySelector(".human-interventions-head").click()`)
      await until(`!!document.querySelector(".human-intervention-card")`)
      await run(`document.querySelector(".human-intervention-option").focus()`)
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27, nativeVirtualKeyCode: 27 }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, id)
      await until(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded") === "false"`)
      assert.equal(await run(`document.activeElement?.classList.contains("human-interventions-head")`), true)
      await run(`document.querySelector(".human-interventions-head").click()`)
      await until(`!!document.querySelector(".human-intervention-card")`)
      await run(`document.querySelector(".human-intervention-card details summary").click()`)
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
      const expand = async () => {
        if (await run(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded")`) !== "true") await run(`document.querySelector(".human-interventions-head").click()`)
        await until(`!!document.querySelector(".human-intervention-card")`)
      }
      const reopen = async () => {
        await expand()
        await run(`document.querySelector(".human-interventions-recent").open = true; document.querySelector(".human-intervention-reopen").click()`)
        await until(`!!document.querySelector(".human-intervention-resolve") && !document.querySelector(".human-intervention-option").disabled`)
      }
      // A double tap, and a second suggestion while the first is on its way, send one message.
      await run(`document.getElementById("msg").value = "Existing draft."`)
      await fetch(origin + "/__fixture/send-delay?ms=600")
      await run(`(() => { const options = document.querySelectorAll(".human-intervention-option"); options[0].click(); options[0].click(); options[1].click() })()`)
      await until(`document.querySelector(".human-interventions-status")?.textContent === "正在送出回覆…"`)
      assert.equal(await run(`document.querySelector(".human-intervention-option").disabled`), true)
      assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), true, "the note stays pending while the reply is on its way")
      await until(`document.querySelector(".human-interventions-status")?.textContent === "回覆已送出，便條已移到最近已處理"`)
      await fetch(origin + "/__fixture/send-delay?ms=0")
      assert.equal(sentTexts.length, 1, "one tap sends exactly one message")
      assert.equal(sendRequests, 1)
      assert.match(sentTexts[0], /^Tuesday works for me\.\n\n\(Clawdline 便條 10000000-0000-4000-8000-000000000032：「Choose a release day」；待回覆事項：Choose a date\.\)$/)
      assert.deepEqual(sentBeforeResolve, [1], "the note is resolved only after the reply was sent")
      assert.equal(await run(`document.getElementById("msg").value`), "Existing draft.", "the composer's own text is untouched")
      await until(`!document.querySelector(".human-interventions-dot")`)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, name + "-sent.png"), Buffer.from(data, "base64")) }
      assert.equal(await run(`document.querySelector(".human-interventions-recent .human-intervention-stage").textContent`), "已處理")
      assert.match(await run(`document.querySelector(".human-interventions-recent .human-intervention-option").getAttribute("aria-label")`), /^再次送出這個回覆：/)

      // A send that fails leaves the note pending and says the reply was not sent.
      await reopen()
      await fetch(origin + "/__fixture/fail-sends?on=1")
      await run(`document.querySelector(".human-intervention-option").click()`)
      await until(`document.querySelector(".human-interventions-error")?.textContent.includes("回覆沒有送出，便條仍待處理")`)
      assert.match(await run(`document.querySelector(".human-interventions-error").textContent`), /再點一次建議回覆重試/)
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, name + "-send-failed.png"), Buffer.from(data, "base64")) }
      assert.match(await run(`document.querySelector(".human-interventions-head").innerText`), /操作失敗/)
      assert.equal(await run(`!!document.querySelector(".human-interventions-live[role=alert]")`), true)
      assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), true)
      assert.equal(await run(`document.querySelector(".human-intervention-stage").textContent`), "待處理")
      assert.deepEqual(sentBeforeResolve, [1], "a failed send resolves nothing")
      assert.equal(sentTexts.length, 1)
      assert.equal(await run(`document.getElementById("msg").value`), "Existing draft.")
      // Retrying the tap sends it.
      await fetch(origin + "/__fixture/fail-sends?on=0")
      await until(`!document.querySelector(".human-intervention-option").disabled`)
      await run(`document.querySelector(".human-intervention-option").click()`)
      await until(`!document.querySelector(".human-interventions-dot")`)
      assert.equal(sentTexts.length, 2)
      assert.deepEqual(sentBeforeResolve, [1, 2])

      // A sent reply whose note could not be resolved says so.
      await reopen()
      await fetch(origin + "/__fixture/fail-actions?on=1")
      await run(`document.querySelector(".human-intervention-option").click()`)
      await until(`document.querySelector(".human-interventions-error")?.textContent.includes("回覆已送出，但便條仍待處理")`)
      assert.equal(sentTexts.length, 3)
      assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), true)
      await fetch(origin + "/__fixture/fail-actions?on=0")

      // From a subagent's transcript the reply still goes to the Session, and the Root view comes back with the draft intact.
      await run(`document.querySelector(".human-interventions-head").click()`)
      await until(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded") === "false"`)
      await run(`document.getElementById("bg-strip-line").click()`)
      await until(`!!document.querySelector("#bg-sheet .agents .one.child")`)
      await run(`document.querySelector("#bg-sheet .agents .one.child").click()`)
      await until(`!document.getElementById("msg")`)
      await expand()
      await until(`!document.querySelector(".human-intervention-option").disabled`)
      await run(`document.querySelector(".human-intervention-option").click()`)
      await until(`!document.querySelector(".human-interventions-dot")`)
      assert.equal(sentTexts.length, 4)
      await until(`!!document.getElementById("msg")`)
      assert.equal(await run(`document.getElementById("msg").value`), "Existing draft.")

      await reopen()
      await run(`fetch("/__fixture/fail-reads?on=1")`)
      await run(`document.querySelector(".human-intervention-resolve").click()`)
      await until(`!!document.querySelector(".human-interventions-error") && document.querySelector(".human-intervention-option").disabled`)
      assert.equal(await run(`document.querySelector(".human-intervention-resolve").disabled`), true)
      await run(`fetch("/__fixture/fail-reads?on=0"); document.querySelector(".human-interventions-error button").click()`)
      await until(`!document.querySelector(".human-interventions-error") && !document.querySelector(".human-interventions-dot")`)
      assert.equal(await run(`!!document.querySelector(".human-interventions-recent")`), true)
      assert.doesNotMatch(await run(`document.querySelector(".human-interventions-head").innerText`), /待處理：1/)
      assert.equal(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded")`), "true")
      assert.equal(sentTexts.length, 4, "resolving by hand sends nothing")
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/count?value=8")
      const nextLoad = browser.loadCount
      await browser.send("Page.reload", {}, id); await browser.loaded(id, nextLoad)
      await until(`!!document.querySelector(".human-interventions-dot")`)

      await run(`fetch("/__fixture/fail-reads?on=1")`)
      // A count that moves asks for the page again, so a read can fail with
      // the panel closed; the head says so without anything being opened.
      await fetch(origin + "/__fixture/list-count?value=7")
      await until(`document.querySelector(".human-interventions-head").innerText.includes("讀取失敗")`, 20000)
      await run(`fetch("/__fixture/fail-reads?on=0")`)
      await run(`document.querySelector(".human-interventions-head").click()`)
      assert.equal(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-expanded")`), "false")
      assert.equal(await run(`!!document.querySelector(".human-interventions")`), false)
      await until(`!document.querySelector(".human-interventions-head").innerText.includes("讀取失敗")`)

      assert.equal(await run(`!!document.querySelector(".human-intervention-card")`), false)
      await run(`document.querySelector(".human-interventions-head").click()`)
      await until(`document.querySelectorAll(".human-intervention-card").length === 8`)
      assert.equal(await run(`document.querySelector(".human-intervention-created").getAttribute("datetime")`), deliveredISO)
      assert.equal(await run(`document.querySelector(".human-intervention-created").textContent`), deliveredText)
      assert.equal(await run(`(() => { const time = document.querySelector(".human-intervention-created").getBoundingClientRect(); const summary = document.querySelector(".human-intervention-card > p").getBoundingClientRect(); return time.bottom <= summary.top })()`), true)
      assert.equal(await run(`document.querySelector(".human-interventions-body").scrollHeight > document.querySelector(".human-interventions-body").clientHeight`), true)
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true)
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/options?on=0")
      const noOptionsLoad = browser.loadCount
      await browser.send("Page.reload", {}, id); await browser.loaded(id, noOptionsLoad)
      await until(`!!document.querySelector(".human-interventions-dot")`)
      await run(`document.querySelector(".human-interventions-head").click()`)
      await until(`!!document.querySelector(".human-intervention-option")`)
      assert.equal(await run(`document.querySelector(".human-intervention-drafts h4").textContent`), "建議回覆")
      assert.equal(await run(`document.querySelector(".human-intervention-option span").textContent`), "Choose a date.")
      await run(`document.querySelector(".human-intervention-option").click()`)
      await until(`document.getElementById("msg").value.includes("Choose a date.")`)
      assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), true)
      assert.equal(sentTexts.length, 0)
      assert.equal(sendRequests, 0)
      assert.match(await run(`document.getElementById("msg").value`), /^Choose a date\.\n\n\(Clawdline 便條 10000000-0000-4000-8000-000000000032/)
    } finally { await browser.send("Target.closeTarget", { targetId }) }
  })
  test(name + ": a document link opens its text directly", async () => {
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string, sessionId = id) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 2, mobile: name === "phone" }, id)
      const mark = browser.loadCount
      await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id)
      await browser.loaded(id, mark)
      const link = origin + `/#document=1&machine=this-mac&session=${SESSION}&scope=project&path=demo.md`
      const deadline = Date.now() + 8000
      while (!(await run(`!!document.querySelector(".human-interventions-dot")`))) {
        if (Date.now() > deadline) assert.fail("the note did not appear")
        await new Promise((r) => setTimeout(r, 50))
      }
      await run(`document.querySelector(".human-interventions-head").click()`)
      // The dot is the row's count, so the notes' own words can still be on
      // their way when the panel opens.
      const cardDeadline = Date.now() + 8000
      while (!(await run(`!!document.querySelector(".human-intervention-document")`))) {
        if (Date.now() > cardDeadline) assert.fail("the note card did not open")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run(`document.querySelector(".human-intervention-document").textContent`), "閱讀文件")
      assert.equal(await run(`document.querySelector(".human-intervention-document").target`), "")
      if (name === "phone") await run(`Object.defineProperty(navigator, "standalone", { value: true, configurable: true })`)
      const point = await run(`(() => { const el = document.querySelector(".human-intervention-document"); el.scrollIntoView({ block: "center" }); const r = el.getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 } })()`)
      await browser.send("Target.activateTarget", { targetId })
      await browser.send("Input.dispatchMouseEvent", { type: "mousePressed", x: point.x, y: point.y, button: "left", clickCount: 1 }, id)
      await browser.send("Input.dispatchMouseEvent", { type: "mouseReleased", x: point.x, y: point.y, button: "left", clickCount: 1 }, id)
      while (!(await run(`document.querySelector("#document-body")?.textContent?.includes("The document opened directly.")`))) {
        if (Date.now() > deadline) assert.fail("document link did not open: " + JSON.stringify(await run(`({ page: document.documentElement.getAttribute("data-page"), hash: location.hash, hidden: document.getElementById("documents-page")?.hidden, status: document.getElementById("documents-status")?.textContent, body: document.getElementById("document-body")?.textContent?.slice(0, 120) })`)))
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run(`location.href`), link)
      assert.equal(await run(`document.documentElement.getAttribute("data-page")`), "documents")
      assert.equal(await run(`document.documentElement.scrollWidth <= ${width}`), true, JSON.stringify(await run(`({ width: document.documentElement.scrollWidth, bad: [...document.querySelectorAll("body *")].filter(el => el.getBoundingClientRect().right > ${width}).slice(0, 10).map(el => ({ tag: el.tagName, id: el.id, className: el.className, right: el.getBoundingClientRect().right })) })`)))
      await run(`history.back()`)
      while (!(await run(`document.documentElement.getAttribute("data-page") === "sessions" && location.hash === "#session=${SESSION}"`))) {
        if (Date.now() > deadline) assert.fail("Back did not return to the Session")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run(`!!document.querySelector(".human-intervention-card")`), true, "the original note stays open")
      if (name === "phone") assert.equal(await run(`history.state?.view`), "detail", "Back returns to the Session history entry")
      assert.equal(await run(`document.getElementById("pane-detail")?.hidden`), false, "Back keeps the Session detail open")
    } finally {
      await browser.send("Target.closeTarget", { targetId })
    }
  })
}
// A machine from before `attention_count`, or a conversation whose identity
// could not be established: the row carries no number, so the panel keeps what
// it had — a read as the page opens, and the head saying it is reading rather
// than showing a zero nobody established (`attention-reads.ts`).
test("a Session whose row does not count its notes reads them as it opens", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  const until = async (expression: string, timeout = 8_000) => {
    const deadline = Date.now() + timeout
    while (!(await run(expression))) { if (Date.now() > deadline) assert.fail("UI did not reach " + expression); await new Promise((r) => setTimeout(r, 50)) }
  }
  const label = `document.querySelector(".human-interventions-head").getAttribute("aria-label")`
  try {
    await fetch(origin + "/__fixture/reset")
    await fetch(origin + "/__fixture/list-count?value=-1")
    await fetch(origin + "/__fixture/read-delay?ms=1200")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    await browser.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true }, id)
    const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
    await until(`!!document.querySelector(".human-interventions-head")`)
    assert.match(await run(label), /載入中/)
    assert.doesNotMatch(await run(label), /0 筆/)
    assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), false, "no dot before anybody has said")
    await until(`!!document.querySelector(".human-interventions-dot")`)
    assert.ok(noteReads >= 1, "the panel read the notes with no count to draw from")
    assert.match(await run(`document.querySelector(".human-interventions-live").textContent`), /1 筆未處理/)
    assert.match(await run(`document.querySelector(".human-interventions-head").innerText`), /待處理：1/)
    assert.doesNotMatch(await run(label), /載入中/)
  } finally {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Target.closeTarget", { targetId })
  }
})
// The ordinary Session: the row says zero unresolved notes, so the page reads
// none of them — not when it opens and not on any clock — and the head draws
// the row's own count. Opening the panel is what reads them.
test("a Session the row says has no notes reads none of them until the panel is opened", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  const until = async (expression: string, timeout = 8_000) => {
    const deadline = Date.now() + timeout
    while (!(await run(expression))) { if (Date.now() > deadline) assert.fail("UI did not reach " + expression); await new Promise((r) => setTimeout(r, 50)) }
  }
  // The to-dos beside the notes are read as the fold mounts: once that has
  // happened the panel has had its own chance to read, and did not take it.
  const untilTodoRead = async (timeout = 8_000) => {
    const deadline = Date.now() + timeout
    while (todoReads === 0) { if (Date.now() > deadline) assert.fail("the Session fold never read its to-dos"); await new Promise((r) => setTimeout(r, 50)) }
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await fetch(origin + "/__fixture/list-count?value=0")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    await browser.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true }, id)
    const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
    await until(`!!document.querySelector(".human-interventions-head")`)
    await untilTodoRead()
    await new Promise((r) => setTimeout(r, 300))
    assert.equal(noteReads, 0, "the notes were read for a Session the row said had none")
    assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`), false)
    assert.equal(await run(`!!document.querySelector(".human-interventions-count")`), false)
    assert.doesNotMatch(await run(`document.querySelector(".human-interventions-head").getAttribute("aria-label")`), /載入中/)
    await run(`document.querySelector(".human-interventions-head").click()`)
    await until(`!!document.querySelector(".human-intervention-card")`)
    assert.equal(noteReads, 1, "opening the panel is the read")
  } finally {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Target.closeTarget", { targetId })
  }
})

test("Secret Handoff pastes one-line and multi-line values without sending them as messages", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  const until = async (expression: string) => {
    const deadline = Date.now() + 8_000
    while (!(await run(expression))) {
      if (Date.now() > deadline) assert.fail("Secret Handoff did not reach " + expression)
      await new Promise((resolve) => setTimeout(resolve, 50))
    }
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await fetch(origin + "/__fixture/secret-mode")
    await fetch(origin + "/__fixture/handoff-delay")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    await browser.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true }, id)
    const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
    await until(`!!document.querySelector(".human-interventions-head")`)
    await run(`document.querySelector(".human-interventions-head").click()`)
    await until(`!!document.querySelector(".secret-handoff-form textarea")`)
    assert.equal(await run(`document.querySelector(".secret-handoff-form label")?.textContent`), "Production API key")
    assert.equal(await run(`document.querySelector(".human-intervention-title")?.textContent?.includes("Production API key")`), false)
    assert.equal(await run(`!!document.querySelector(".secret-handoff-form input")`), false)
    assert.equal(await run(`!!document.querySelector(".human-intervention-option")`), false)
    await run(`document.querySelector(".secret-handoff-form textarea").value = "SAFE_ONE_LINE_FIXTURE"; document.querySelector(".secret-handoff-form button[type=submit]").click()`)
    await until(`document.querySelector(".secret-handoff-form button")?.textContent?.includes("安全交付中")`)
    assert.equal(await run(`document.querySelector(".secret-handoff-form textarea")?.disabled`), true)
    assert.deepEqual(handoffValues, [], "the delayed machine has not acknowledged the value")
    await until(`document.querySelector(".secret-handoff-received")?.textContent?.includes("已收到機密值")`)
    assert.deepEqual(handoffValues, ["SAFE_ONE_LINE_FIXTURE"])
    assert.equal(sentTexts.some((text) => text.includes("SAFE_ONE_LINE_FIXTURE")), false)
    assert.equal(await run(`document.querySelector("#msg")?.value?.includes("SAFE_ONE_LINE_FIXTURE")`), false)
    await until(`document.querySelector(".human-interventions-head")?.getAttribute("aria-expanded") === "false"`)
    await run(`document.querySelector(".human-interventions-head").click()`)
    await until(`!!document.querySelector(".secret-handoff-received")`)
    assert.equal(await run(`!!document.querySelector(".secret-handoff-form textarea")`), false, "a received value is not an open form")
    const reload = browser.loadCount; await browser.send("Page.reload", {}, id); await browser.loaded(id, reload)
    await until(`!!document.querySelector(".human-interventions-head")`)
    await run(`document.querySelector(".human-interventions-head").click()`)
    await until(`!!document.querySelector(".secret-handoff-received")`)
    await run(`document.querySelector(".secret-handoff-received button").click()`)
    await until(`!!document.querySelector(".secret-handoff-form textarea")`)
    await run(`document.querySelector(".secret-handoff-form textarea").value = "-----BEGIN FIXTURE-----\\nline two"; document.querySelector(".secret-handoff-form button[type=submit]").click()`)
    await until(`!!document.querySelector(".secret-handoff-received")`)
    assert.deepEqual(handoffValues, ["SAFE_ONE_LINE_FIXTURE", "-----BEGIN FIXTURE-----\nline two"])
    assert.equal(sentTexts.some((text) => text.includes("BEGIN FIXTURE")), false)
    await run(`document.querySelector(".secret-handoff-received button").click()`)
    await fetch(origin + "/__fixture/handoff-fail")
    await run(`document.querySelector(".secret-handoff-form textarea").value = "REJECTED_FIXTURE"; document.querySelector(".secret-handoff-form button[type=submit]").click()`)
    await until(`!!document.querySelector(".human-interventions-error")`)
    assert.deepEqual(handoffValues, ["SAFE_ONE_LINE_FIXTURE", "-----BEGIN FIXTURE-----\nline two"], "a rejected value is not reported as received")
    assert.equal(sentTexts.some((text) => text.includes("REJECTED_FIXTURE")), false)
    assert.equal(await run(`document.documentElement.scrollWidth <= 390`), true)
  } finally {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Target.closeTarget", { targetId })
  }
})

test("the Session header keeps its name on phones and offers an aligned Close when a desktop Session is open", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    for (const [width, mobile, language] of [[390, true, "en"], [899, true, "en"], [900, false, "en"], [1280, false, "zh-Hant"]] as const) {
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 2, mobile }, id)
      const mark = browser.loadCount
      await browser.send("Page.navigate", { url: origin + "/?ui=" + language + "&width=" + width + "#session=" + SESSION }, id)
      await browser.loaded(id, mark)
      const deadline = Date.now() + 8000
      while (!(await run(`document.querySelector(".detail-head .name")?.textContent === "Delivery Session"`))) {
        if (Date.now() > deadline) assert.fail("the Session header never showed")
        await new Promise((r) => setTimeout(r, 50))
      }
      assert.equal(await run("innerWidth"), width)
      assert.equal(await run(`document.querySelector("#tx-end")?.checkVisibility() ?? false`), !mobile, `the Close shortcut at ${width}px`)
      const { nodes } = await browser.send("Accessibility.getFullAXTree", {}, id)
      const accessibleName = language === "en" ? "Close session" : "關閉 session"
      assert.equal(nodes.some((node: any) => node.role?.value === "button" && node.name?.value === accessibleName), !mobile)
      if (width === 390) {
        const name = await run(`(() => { const n = document.querySelector(".detail-head .name"); return { shown: n.clientWidth, needs: n.scrollWidth } })()`)
        assert.ok(name.needs <= name.shown, `the Session's name needs ${name.needs}px and was given ${name.shown}px`)
        assert.ok(!nodes.some((node: any) => node.role?.value === "button" && node.name?.value === "Show on this machine"))
        assert.equal(await run(`document.documentElement.scrollWidth <= 390`), true)
      }
      if (language === "zh-Hant") {
        const alignment = await run(`(() => {
          const button = document.querySelector("#tx-end")
          const center = (node) => {
            const box = node.getBoundingClientRect()
            return box.top + box.height / 2
          }
          const icon = button.querySelector("svg")
          const label = button.querySelector("span")
          return { label: label.textContent, iconOffset: center(icon) - center(button), labelOffset: center(label) - center(button) }
        })()`)
        await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, id)
        await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, id)
        while (!(await run(`document.querySelector("#tx.home")?.checkVisibility()`))) {
          if (Date.now() > deadline) assert.fail("the desktop detail pane never returned home")
          await new Promise((r) => setTimeout(r, 50))
        }
        const visibleAtHome = await run(`document.querySelector("#tx-end")?.checkVisibility() ?? false`)
        assert.equal(visibleAtHome, false, "the desktop Close shortcut disappears when the detail pane returns home")
        assert.equal(alignment.label, "關閉")
        assert.ok(Math.abs(alignment.iconOffset) < 0.25, `the icon is ${alignment.iconOffset}px off center`)
        assert.ok(Math.abs(alignment.labelOffset) < 0.25, `the label is ${alignment.labelOffset}px off center`)
      }
    }
  } finally { await browser.send("Target.closeTarget", { targetId }) }
})


test("async question options send once with context and preserve the composer's draft", async () => {
  const { targetId } = await browser.send("Target.createTarget", { url: "about:blank" })
  const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
  const run = async (expression: string) => {
    const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
    return result.value
  }
  const until = async (expression: string) => {
    const deadline = Date.now() + 8000
    while (!(await run(expression))) {
      if (Date.now() > deadline) assert.fail("question did not settle: " + expression)
      await new Promise((resolve) => setTimeout(resolve, 50))
    }
  }
  try {
    await fetch(origin + "/__fixture/reset")
    await fetch(origin + "/__fixture/question?tool=request_user_input_async")
    await fetch(origin + "/__fixture/send-delay?ms=400")
    await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
    await browser.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 2, mobile: true }, id)
    const mark = browser.loadCount; await browser.send("Page.navigate", { url: origin + "/#session=" + SESSION }, id); await browser.loaded(id, mark)
    await until(`document.querySelectorAll('.async-question-option').length === 2 && !!document.querySelector('#msg')`)
    await run(`document.querySelector('#msg').value = 'Keep this draft'; document.querySelectorAll('.async-question-option')[1].click(); document.querySelectorAll('.async-question-option')[0].click()`)
    await until(`Array.from(document.querySelectorAll('.async-question-option')).every(b => b.disabled)`)
    await until(`document.querySelector('.async-question [role=status]')?.textContent`)
    assert.equal(sendRequests, 1)
    assert.deepEqual(sentTexts, ["Choose a release day\n\nWednesday"])
    assert.equal(await run(`document.querySelector('#msg').value`), "Keep this draft")
    assert.equal(await run(`document.documentElement.scrollWidth <= 390`), true)
    // Blocking Claude questions keep their terminal picker, without message buttons.
    await fetch(origin + "/__fixture/question?tool=AskUserQuestion")
    await browser.send("Page.reload", {}, id)
    await until(`!!document.querySelector('.askbox') && !document.querySelector('.async-question-option')`)
    assert.equal(sendRequests, 1)
  } finally { await browser.send("Target.closeTarget", { targetId }) }
})


test("an Agent-withdrawn Note keeps its reason without requesting a reply and can be reopened", async () => {
 const { targetId } = await browser.send("Target.createTarget", {url:"about:blank"})
 const { sessionId: id } = await browser.send("Target.attachToTarget", {targetId,flatten:true})
 const run = async (expression: string) => {
  const {result,exceptionDetails} = await browser.send("Runtime.evaluate", {expression,returnByValue:true,awaitPromise:true},id)
  if (exceptionDetails) throw new Error(exceptionDetails.text)
  return result.value
 }
 const until = async (expression: string) => {
  const deadline=Date.now()+8000
  while (!(await run(expression))) { if(Date.now()>deadline) assert.fail("UI did not reach "+expression); await new Promise(r=>setTimeout(r,50)) }
 }
 try {
  await fetch(origin+"/__fixture/reset")
  await browser.send("Page.enable",{},id); await browser.send("Runtime.enable",{},id)
  await browser.send("Emulation.setDeviceMetricsOverride",{width:390,height:844,deviceScaleFactor:2,mobile:true},id)
  const mark=browser.loadCount; await browser.send("Page.navigate",{url:origin+"/#session="+SESSION},id); await browser.loaded(id,mark)
  await until(`!!document.querySelector(".human-interventions-head")`)
  await run(`document.querySelector(".human-interventions-head").click()`)
  await until(`!!document.querySelector(".human-intervention-card")`)
  await fetch(origin+"/__fixture/withdraw")
  await until(`!!document.querySelector(".human-intervention-withdrawn")`)
  await run(`document.querySelector(".human-interventions-recent").open=true`)
  assert.match(await run(`document.querySelector(".human-intervention-stage").textContent`),/不再需要關注.*Agent/)
  assert.match(await run(`document.querySelector(".human-intervention-withdrawal").textContent`),/The prerequisite is satisfied/)
  assert.equal(await run(`!!document.querySelector(".human-intervention-option")`),false)
  assert.equal(await run(`!!document.querySelector(".human-interventions-dot")`),false)
  assert.equal(sendRequests,0)
  await run(`document.querySelector(".human-intervention-reopen").click()`)
  await until(`!!document.querySelector(".human-intervention-resolve")`)
  assert.equal(await run(`!!document.querySelector(".human-intervention-withdrawn")`),false)
  assert.equal(await run(`!!document.querySelector(".human-intervention-option")`),true)
 } finally { await fetch(origin+"/__fixture/reset"); await browser.send("Target.closeTarget",{targetId}) }
})


for (const width of [1280, 390]) {
  test(`native prompt placeholder at ${width}px accepts Space and Tab without sending`, async () => {
    const { browserContextId } = await browser.send("Target.createBrowserContext")
    const { targetId } = await browser.send("Target.createTarget", { url: "about:blank", browserContextId })
    const { sessionId: id } = await browser.send("Target.attachToTarget", { targetId, flatten: true })
    const run = async (expression: string) => {
      const { result, exceptionDetails } = await browser.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, id)
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text)
      return result.value
    }
    const until = async (expression: string) => {
      const deadline = Date.now() + 8000
      while (!(await run(expression))) {
        if (Date.now() > deadline) assert.fail("native prompt did not reach " + expression + ": " + JSON.stringify(await run(`({text:document.getElementById('msg')?.value,placeholder:document.querySelector('.msg-suggestion')?.textContent,active:document.activeElement?.id})`)))
        await new Promise(resolve => setTimeout(resolve, 25))
      }
    }
    const key = async (value: string, modifiers = 0) => {
      await browser.send("Input.dispatchKeyEvent", { type: "keyDown", key: value, code: value === " " ? "Space" : value,
        windowsVirtualKeyCode: value === " " ? 32 : 9, modifiers }, id)
      await browser.send("Input.dispatchKeyEvent", { type: "keyUp", key: value, code: value === " " ? "Space" : value,
        windowsVirtualKeyCode: value === " " ? 32 : 9, modifiers }, id)
    }
    try {
      await fetch(origin + "/__fixture/reset")
      await fetch(origin + "/__fixture/native-prompt")
      await browser.send("Page.enable", {}, id); await browser.send("Runtime.enable", {}, id)
      await browser.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: width < 900 }, id)
      const mark = browser.loadCount
      await browser.send("Page.navigate", { url: `${origin}/?ui=zh-Hant#session=${SESSION}` }, id)
      await browser.loaded(id, mark)
      await until(`!!document.querySelector('#msg[data-prompt-suggestion]')`)
      const empty = `document.getElementById('msg').value`
      assert.equal(await run(empty), "")
      assert.equal(await run(`document.querySelector('.msg-suggestion')?.textContent`), "Run the fixture tests")
      if (shots) { const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id); writeFileSync(join(shots, `native-prompt-placeholder-${width}.png`), Buffer.from(data, "base64")) }

      assert.equal(await run(`document.querySelector('.composer button.send').disabled`), true)
      const label = await run(`document.getElementById('msg').getAttribute('aria-label')`)
      await run(`document.getElementById('msg').focus()`)
      for (const modifier of ["shiftKey", "ctrlKey", "altKey", "metaKey"]) {
        const intercepted = await run(`(() => { const el = document.getElementById('msg'); el.dispatchEvent(new KeyboardEvent('keydown', {bubbles:true,key:' ',[${JSON.stringify(modifier)}]:true})); const intercepted = !el.dispatchEvent(new InputEvent('beforeinput', {bubbles:true,cancelable:true,inputType:'insertText',data:' '})); el.dispatchEvent(new KeyboardEvent('keyup', {bubbles:true,key:' '})); return intercepted })()`)
        assert.equal(intercepted, false, modifier + " Space must retain its ordinary behavior")
        assert.equal(await run(empty), "")
      }
      await key("Tab", 8)
      assert.equal(await run(empty), "", "Shift+Tab must keep keyboard navigation")
      await run(`document.getElementById('msg').focus()`)
      await key("Tab")
      await until(`document.getElementById('msg').value === 'Run the fixture tests'`)
      assert.equal(sendRequests, 0)
      assert.equal(await run(`document.getElementById('msg').getAttribute('aria-label')`), label)
      await run(`document.execCommand('undo')`)
      await until(`document.getElementById('msg').value === ''`)
      assert.equal(await run(`document.getElementById('msg').hasAttribute('data-prompt-suggestion')`), false)

      await fetch(origin + "/__fixture/native-prompt?clear=1")
      await fetch(origin + "/__fixture/native-prompt?text=Inspect%20the%20new%20result")
      await until(`document.querySelector('.msg-suggestion')?.textContent === 'Inspect the new result'`)
      await run(`document.getElementById('msg').focus()`)
      await key(" ")
      await until(`document.getElementById('msg').value === 'Inspect the new result'`)
      assert.equal(sendRequests, 0)
      await browser.send("Input.insertText", { text: " " }, id)
      assert.equal(await run(`document.getElementById('msg').value.replace(/\u00a0/g, ' ')`), "Inspect the new result ", "ordinary Space in a draft remains text")
      await run(`document.execCommand('selectAll'); document.execCommand('delete')`)

      await fetch(origin + "/__fixture/native-prompt?clear=1")
      await fetch(origin + "/__fixture/native-prompt?text=Soft%20keyboard%20completion")
      await until(`document.querySelector('.msg-suggestion')?.textContent === 'Soft keyboard completion'`)
      await run(`document.getElementById('msg').dispatchEvent(new InputEvent('beforeinput', {bubbles:true,cancelable:true,inputType:'insertText',data:' '}))`)
      await until(`document.getElementById('msg').value === 'Soft keyboard completion'`)
      assert.equal(sendRequests, 0)
      await run(`document.execCommand('selectAll'); document.execCommand('delete')`)

      await fetch(origin + "/__fixture/native-prompt?clear=1")
      await fetch(origin + "/__fixture/native-prompt?text=Keep%20IME%20selection")
      await until(`!!document.querySelector('#msg[data-prompt-suggestion]')`)
      await run(`document.getElementById('msg').dispatchEvent(new CompositionEvent('compositionstart', {bubbles:true,data:''}))`)
      await until(`!document.querySelector('#msg[data-prompt-suggestion]')`)
      const prevented = await run(`!document.getElementById('msg').dispatchEvent(new InputEvent('beforeinput', {bubbles:true,cancelable:true,inputType:'insertCompositionText',isComposing:true,data:' '}))`)
      assert.equal(prevented, false)
      assert.equal(await run(empty), "")
      await run(`document.getElementById('msg').dispatchEvent(new CompositionEvent('compositionend', {bubbles:true,data:'測試'}))`)
      assert.equal(sendRequests, 0)
      assert.equal(await run(`document.documentElement.scrollWidth <= innerWidth`), true)
      if (shots) {
        const { data } = await browser.send("Page.captureScreenshot", { format: "png" }, id)
        writeFileSync(join(shots, `native-prompt-${width}.png`), Buffer.from(data, "base64"))
      }
    } finally { await browser.send("Target.closeTarget", { targetId }); await browser.send("Target.disposeBrowserContext", { browserContextId }) }
  })
}
