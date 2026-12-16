// Run the real extension in a fresh local Chrome for Testing profile:
// CLAWDLINE_BROWSER_E2E_CHROMIUM=<binary> node --test web/console/tools/browser-worker.test.mjs
import assert from "node:assert/strict"
import { test } from "node:test"
import { spawn } from "node:child_process"
import { createServer } from "node:http"
import { once } from "node:events"
import { mkdtemp, cp, writeFile, readFile, rm } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { runInNewContext } from "node:vm"

const workerSource = await readFile(new URL("../../../extension/chrome/worker.js", import.meta.url), "utf8")
const page = await import("../../../extension/chrome/page.js")
const { forgetUploadFrames } = await import("../../../extension/chrome/upload.js")

const groupSource = await readFile(new URL("../../../extension/chrome/tab-groups.js", import.meta.url), "utf8")
const vmWorkerSource = groupSource.replace(/^export /gm, "") + "\n" + workerSource.replace(/^import .*$/gm, "")

function runWorkerVM(source, context) {
  const event = { addListener() {} }
  context.chrome.tabs.onUpdated = event
  context.chrome.tabs.onAttached = event
  context.chrome.webNavigation = { onCreatedNavigationTarget: event }
  return runInNewContext(source, { ...context, forgetUploadFrames })
}

test("every successful type result is private even when focus classification is stale", async (t) => {
  for (const secret of [false, true]) for (const person of [false, true]) {
    await t.test(`secret=${secret}, person=${person}`, async () => {
      let receive, finish
      const commands = []
      const listener = { addListener() {} }
      const chrome = {
        storage: { session: { set: async () => {} } },
        runtime: {
          getManifest: () => ({version:"test"}), onMessage: listener,
          connectNative: () => ({ onMessage: { addListener(fn) { receive = fn } },
            onDisconnect: listener, postMessage(msg) { if (msg.results) finish(msg.results[0]) } }),
        },
        tabs: {get: async () => ({url:"https://example.test/"}), onRemoved: listener},
        debugger: {attach: async () => {}, onDetach: listener,
          sendCommand: async (_source, method, params) => {
            commands.push({method, params})
            // A plain field at classification time can become a password
            // before insertText. No DOM snapshot can rule that out.
            if (method === "Runtime.evaluate") return {result:{value:false}}
            if (method === "Page.getLayoutMetrics") return {cssLayoutViewport:{clientWidth:100,clientHeight:100}}
            if (method === "Page.captureScreenshot") return {data:"page-picture"}
            return {}
          } },
      }
      runWorkerVM(vmWorkerSource,
        {...page, chrome, navigator:{userAgent:"test"}, setTimeout, clearTimeout})
      // The worker connects after reading its folder marker (no fetch here).
      for (let i = 0; i < 50 && !receive; i++) await new Promise(resolve => setTimeout(resolve, 5))
      const result = await new Promise(resolve => {
        finish = resolve
        receive({command:{id:"type",op:"type",tab:1,person,args:{text:"synthetic-🔐",secret}}})
      })
      assert.equal(result.ok, true)
      assert.equal(result.password, true)
      assert.equal(result.thumb, undefined)
      assert.equal(result.url, undefined)
      assert.equal(result.target, undefined)
      assert.equal(result.value.typed, 11)
      assert.ok(!JSON.stringify(result).includes("synthetic"))
      assert.equal(commands.filter(c => c.method === "Input.insertText").length, 1)
      assert.equal(commands.find(c => c.method === "Input.insertText").params.text, "synthetic-🔐")
      assert.equal(commands.filter(c => c.method === "Page.captureScreenshot").length, 0)
    })
  }
})

test("the phone-layout input probe leaves nothing in the page's own world", async () => {
  const calls = []
  const listener = { addListener() {} }
  const chrome = {
    storage: { session: { set: async () => {} } },
    runtime: { getManifest: () => ({version:"test"}), onMessage: listener,
      connectNative: () => ({ onMessage: listener, onDisconnect: listener, postMessage() {} }) },
    tabs: {get: async () => ({url:"https://example.test/"}), onRemoved: listener},
    debugger: {attach: async () => {}, onDetach: listener,
      sendCommand: async (_source, method, params) => {
        calls.push({method, params})
        if (method === "Page.getFrameTree") return {frameTree:{frame:{id:"main"}}}
        if (method === "Page.createIsolatedWorld") return {executionContextId: 77}
        if (method === "Input.dispatchMouseEvent") moved = true
        // The page sees the probe only after the mouse actually moved.
        if (method === "Runtime.evaluate") return {result:{value: moved ? [74, 82] : null}}
        return {}
      } },
  }
  let moved = false
  const worker = runWorkerVM(vmWorkerSource + "\n;({inputScale, layouts})",
    {...page, chrome, navigator:{userAgent:"test"}, setTimeout, clearTimeout})
  worker.layouts.set(1, "390x720-mobile")
  const scale = await worker.inputScale(1)
  assert.deepEqual([...scale], [2, 2])
  const evaluations = calls.filter(c => c.method === "Runtime.evaluate")
  assert.equal(evaluations.length, 2)
  for (const {params} of evaluations) {
    assert.equal(params.contextId, 77, "the probe must run in its isolated world, not the page's")
    assert.doesNotMatch(params.expression, /clawdline/i)
  }
  const worlds = calls.filter(c => c.method === "Page.createIsolatedWorld")
  for (const {params} of worlds) {
    assert.doesNotMatch(JSON.stringify(params), /clawdline/i)
    // A named world is reused within a document; an unnamed one is new each time.
    assert.ok(params.worldName, "the probe world must be named so Chrome reuses it")
  }
})

test("a navigation during the input probe leaves the identity mapping", async () => {
  const listener = { addListener() {} }
  let evaluations = 0
  const chrome = {
    storage: { session: { set: async () => {} } },
    runtime: { getManifest: () => ({version:"test"}), onMessage: listener,
      connectNative: () => ({ onMessage: listener, onDisconnect: listener, postMessage() {} }) },
    tabs: {get: async () => ({url:"https://example.test/"}), onRemoved: listener},
    debugger: {attach: async () => {}, onDetach: listener,
      sendCommand: async (_source, method) => {
        if (method === "Page.getFrameTree") return {frameTree:{frame:{id:"main"}}}
        if (method === "Page.createIsolatedWorld") return {executionContextId: 77}
        if (method === "Runtime.evaluate" && ++evaluations === 2) throw new Error("Cannot find context with specified id")
        return {result:{value:null}}
      } },
  }
  const worker = runWorkerVM(vmWorkerSource + "\n;({inputScale, layouts})",
    {...page, chrome, navigator:{userAgent:"test"}, setTimeout, clearTimeout})
  worker.layouts.set(1, "390x720-mobile")
  assert.deepEqual([...await worker.inputScale(1)], [1, 1])
})

test("a first scoped tab closes if saving the agent window and tab fails", async () => {
  const live = new Set()
  const listener = { addListener() {} }
  const chrome = {
    runtime: { getURL: path => "chrome-extension://fixture/" + path, onMessage: listener, connectNative: () => ({onMessage: listener, onDisconnect: listener, postMessage() {}}) },
    debugger: { onDetach: listener },
    storage: { session: {
      get: async () => ({}),
      set: async values => { if (values.agentWindowId) throw Error("storage unavailable") },
      remove: async () => {},
    } },
    tabs: { onRemoved: listener, remove: async id => live.delete(id) },
    windows: { create: async () => {
      live.add(47)
      return { id: 9, tabs: [{ id: 47 }] }
    } },
  }
  const openTab = runWorkerVM(vmWorkerSource + "\nopenTab", {
    chrome, navigator: { userAgent: "test" }, setTimeout: () => {}, clearTimeout,
  })
  await assert.rejects(openTab("https://example.test/", "desktop", "scoped-tab-fixture"), /storage unavailable/)
  assert.equal(live.size, 0)
})

test("a replacement worker closes the staged tab after its create reply is lost", async () => {
  const useURL = "http://127.0.0.1/routine"
  const tabs = new Map([[11, {id: 11, url: useURL}]])
  const saved = {agentWindowId: 9}
  const listener = {addListener() {}}
  let created
  const boundary = new Promise(resolve => { created = resolve })
  const chrome = {
    runtime: {getURL: path => "chrome-extension://fixture/" + path, onMessage: listener},
    debugger: {onDetach: listener},
    storage: {session: {
      get: async key => ({[key]: saved[key]}),
      set: async values => Object.assign(saved, values),
      remove: async key => delete saved[key],
    }},
    tabs: {
      onRemoved: listener,
      query: async () => [...tabs.values()],
      create: ({url}) => {
        tabs.set(47, {id: 47, pendingUrl: url})
        created()
        return new Promise(() => {})
      },
      remove: async id => { tabs.delete(id) },
    },
    windows: {get: async id => ({id})},
  }
  const fromWorker = name => runWorkerVM(
    vmWorkerSource.replace(/loadedFolder\(\)\.then\(.*\)\.finally\(connect\)/, "") + "\n" + name,
    {chrome, navigator: {userAgent: "test"}, setTimeout, clearTimeout},
  )
  const key = "scoped-tab-crash-fixture"
  void fromWorker("openTab")(useURL, "desktop", key)
  await boundary
  const staged = tabs.get(47)
  tabs.delete(47)
  await assert.rejects(fromWorker("run")({op: "close_scoped"}, key), /creation is unconfirmed/)
  assert.equal(saved[key], "opening")
  tabs.set(47, staged)
  const reply = await fromWorker("run")({op: "close_scoped"}, key)
  assert.equal(reply.tab, 47)
  assert.deepEqual([...tabs.keys()], [11])
  assert.equal(saved[key], undefined)
})

test("a replacement worker counts an open whose Chrome reply was lost", async () => {
  const tabs = []
  const saved = {agentWindowId: 9}
  const listener = {addListener() {}}
  let created
  const boundary = new Promise(resolve => { created = resolve })
  const chrome = {
    runtime: {getURL: path => "chrome-extension://fixture/" + path, onMessage: listener},
    debugger: {onDetach: listener},
    storage: {session: {
      get: async key => key === null ? {...saved} : {[key]: saved[key]},
      set: async values => Object.assign(saved, values),
    }},
    tabs: {
      onRemoved: listener,
      get: async id => {
        const tab = tabs.find(tab => tab.id === id)
        if (!tab) throw new Error("missing tab")
        return tab
      },
      query: async () => [...tabs],
      create: ({url}) => {
        tabs.push({id: 47, pendingUrl: url})
        created()
        return new Promise(() => {})
      },
    },
    windows: {get: async id => ({id})},
  }
  const getRun = () => runWorkerVM(
    vmWorkerSource.replace(/loadedFolder\(\)\.then\(.*\)\.finally\(connect\)/, "") + "\nrun",
    {chrome, navigator: {userAgent: "test"}, setTimeout, clearTimeout},
  )
  const command = {id:"one", op:"open", args:{url:"https://example.test/"}, open_budget:{owner:"session", tabs:[], limit:1}}
  void getRun()(command)
  await boundary
  await assert.rejects(getRun()({...command, id:"two"}), /browser_tab_limit/)
  assert.equal(tabs.length, 1)
  const inventory = await getRun()({op:"inspect_tabs", args:{opens:{one:false, never:false}}})
  assert.equal(inventory.value.opens.one, 47)
  assert.equal(inventory.value.opens.never, 0)

})

const browser = process.env.CLAWDLINE_BROWSER_E2E_CHROMIUM

test("type never discloses field text across focus boundaries", { skip: !browser, timeout: 90000 }, async (t) => {
  const dir = await mkdtemp(join(process.env.CLAWDLINE_BROWSER_TEST_TMP || tmpdir(), "worker-privacy-"))
  let chromeProcess, ws, server, closeTab
  t.after(async () => {
    if (closeTab) await closeTab().catch(() => {})
    ws?.close()
    if (chromeProcess && chromeProcess.exitCode === null && chromeProcess.signalCode === null) {
      chromeProcess.kill(); await once(chromeProcess, "exit")
    }
    if (server?.listening) await new Promise(resolve => { server.closeAllConnections(); server.close(resolve) })
    await rm(dir, { recursive: true, force: true, maxRetries: 5 })
  })
  const ext = join(dir, "extension")
  await cp(new URL("../../../extension/chrome/", import.meta.url), ext, { recursive: true })
  const manifest = JSON.parse(await readFile(join(ext, "manifest.json"), "utf8"))
  manifest.background.service_worker = "test-entry.js"
  await writeFile(join(ext, "manifest.json"), JSON.stringify(manifest))
  // Native transport alone is substituted. The product worker and actual
  // chrome.debugger commands run unchanged inside Chrome's extension realm.
  await writeFile(join(ext, "test-entry.js"), `
    let receive; const waiting = new Map(); let next = 0;
    // The worker connects once it has read its folder marker.
    chrome.runtime.connectNative = () => (globalThis.connected = true, {
      onMessage: { addListener(fn) { receive = fn } },
      onDisconnect: { addListener() {} },
      postMessage(msg) { for (const r of msg.results || []) { waiting.get(r.id)(r); waiting.delete(r.id) } }
    });
    const createTab = chrome.tabs.create.bind(chrome.tabs);
    chrome.tabs.create = async params => {
      const tab = await createTab(params);
      if (globalThis.cutScopedCreate && params.url.includes("scoped-tab.html#")) {
        globalThis.stagedTab = tab.id;
        return new Promise(() => {});
      }
      return tab;
    };
    const send = chrome.debugger.sendCommand.bind(chrome.debugger);
    globalThis.race = "";
    chrome.debugger.sendCommand = async (source, method, params) => {
      if (method === "Input.insertText" && globalThis.race) {
        const expression = globalThis.race; globalThis.race = "";
        await send(source, "Runtime.evaluate", { expression });
      }
      return send(source, method, params);
    };
    ${workerSource}
    globalThis.command = c => new Promise(resolve => {
      c.id ??= String(++next); waiting.set(c.id, resolve); receive({command:c});
    });
    globalThis.pageEval = async (tab, expression) => {
      const r = await send({tabId:tab}, "Runtime.evaluate", {expression,returnByValue:true,awaitPromise:true});
      if (r.exceptionDetails) throw Error(r.exceptionDetails.text);
      return r.result.value;
    };
    globalThis.ready = true;
  `)

  server = createServer((req, res) => {
    res.setHeader("Content-Type", "text/html")
    // What the server saw: a site that picks its layout from the user agent.
    if (req.url === "/ua") {
      const ua = String(req.headers["user-agent"] || "").replace(/[<&]/g, "")
      return res.end(`<!doctype html><div id=ua>${ua}</div><script>window.loads=(+sessionStorage.loads||0)+1;sessionStorage.loads=window.loads</script>`)
    }
    if (req.url?.startsWith("/layout")) {
      const mobile = /Mobile/.test(req.headers["user-agent"] || "")
      res.end(`<!doctype html>${mobile ? '<meta name="viewport" content="width=device-width,initial-scale=1">' : ''}<title>Layout</title><h1>${mobile ? "Mobile" : "Desktop"}</h1><p>${req.headers["sec-ch-ua-mobile"] || "missing"}</p>`)
      return
    }
    res.end(`<!doctype html><input id=plain><input id=password type=password><input id=otp autocomplete=one-time-code>
      <textarea id=area></textarea><div id=editable contenteditable=true></div>
      <div id=shadow></div><div id=nested></div><div id=closed></div>
      <iframe id=frame srcdoc="<input id=field type=password>"></iframe>
      <iframe id=opaque sandbox="allow-scripts" srcdoc="<input type=password><script>onmessage=()=>{document.querySelector('input').focus();parent.postMessage({opaque:true},'*')};document.querySelector('input').oninput=()=>parent.postMessage({opaqueLength:document.querySelector('input').value.length},'*')<\/script>"></iframe>
      <script>
      shadow.attachShadow({mode:'open'}).innerHTML='<input type=password>';
      const outer=nested.attachShadow({mode:'open'}); outer.innerHTML='<div id=inner></div>';
      outer.firstChild.attachShadow({mode:'open'}).innerHTML='<input type=password>';
      const hidden=document.getElementById('closed').attachShadow({mode:'closed'}); hidden.innerHTML='<input type=password>';
      window.focusClosed=()=>hidden.firstChild.focus();
      window.closedLength=()=>hidden.firstChild.value.length;
      window.opaqueLength=0;
      window.focusOpaque=()=>new Promise(resolve=>{
        const listener=event=>{if(event.source===opaque.contentWindow&&event.data.opaque){window.removeEventListener('message',listener);resolve(true)}};
        window.addEventListener('message',listener);opaque.contentWindow.postMessage('focus','*');
      });
      window.addEventListener('message',event=>{if(event.source===opaque.contentWindow&&typeof event.data.opaqueLength==='number')window.opaqueLength=event.data.opaqueLength});
      window.ready=true;
      </script>`)
  })
  server.listen(0, "127.0.0.1"); await once(server, "listening")
  chromeProcess = spawn(browser, ["--headless=new", "--no-first-run", "--no-default-browser-check",
    "--use-mock-keychain", "--disable-features=OmniboxEverywhere", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0",
    `--user-data-dir=${join(dir, "profile")}`, `--load-extension=${ext}`, `--disable-extensions-except=${ext}`, "about:blank"], { stdio: ["ignore", "ignore", "pipe"] })
  const endpoint = await new Promise((resolve, reject) => {
    let stderr = ""
    const timer = setTimeout(() => reject(Error(`Chrome did not start: ${stderr}`)), 15000)
    chromeProcess.stderr.on("data", data => {
      stderr += data
      const hit = stderr.match(/DevTools listening on (ws:\/\/\S+)/)
      if (hit) { clearTimeout(timer); resolve(hit[1]) }
    })
    chromeProcess.once("error", reject)
    chromeProcess.once("exit", (code, signal) => { clearTimeout(timer); reject(Error(`Chrome exited ${code}/${signal}: ${stderr}`)) })
  })
  ws = new WebSocket(endpoint); await once(ws, "open")
  let next = 0
  const pending = new Map()
  ws.onmessage = event => {
    const msg = JSON.parse(event.data), p = pending.get(msg.id)
    if (!p) return
    pending.delete(msg.id); clearTimeout(p.timer)
    msg.error ? p.reject(Error(msg.error.message)) : p.resolve(msg.result)
  }
  const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    const id = ++next
    const timer = setTimeout(() => { pending.delete(id); reject(Error(`CDP timeout: ${method} ${String(params.expression || "").slice(0,160)}`)) }, 15000)
    pending.set(id, {resolve, reject, timer}); ws.send(JSON.stringify({id, method, params, sessionId}))
  })
  let worker
  for (let i = 0; i < 100 && !worker; i++) {
    worker = (await send("Target.getTargets")).targetInfos.find(x => x.type === "service_worker" && x.url.endsWith("/test-entry.js"))
    if (!worker) await new Promise(resolve => setTimeout(resolve, 50))
  }
  assert.ok(worker, "extension worker started")
  let {sessionId} = await send("Target.attachToTarget", {targetId: worker.targetId, flatten:true})
  await send("Runtime.enable", {}, sessionId)
  await send("Runtime.runIfWaitingForDebugger", {}, sessionId)
  const evaluate = async expression => {
    const r = await send("Runtime.evaluate", {expression, returnByValue:true, awaitPromise:true}, sessionId)
    assert.equal(r.exceptionDetails, undefined, r.exceptionDetails?.text)
    return r.result.value
  }
  for (let i = 0; i < 100 && !await evaluate("globalThis.ready === true && globalThis.connected === true"); i++) await new Promise(resolve => setTimeout(resolve, 50))
  const command = c => evaluate(`command(${JSON.stringify(c)})`)
  t.diagnostic("extension is ready; opening synthetic form")
  const opened = await command({op:"open", args:{url:`http://127.0.0.1:${server.address().port}/`}})
  t.diagnostic("synthetic form opened")
  assert.equal(opened.ok, true)
  const tab = opened.tab
  closeTab = () => command({op:"close", tab})
  const page = expression => evaluate(`pageEval(${tab},${JSON.stringify(expression)})`)
  assert.equal(await page("window.ready"), true)
  const cases = [
    ["plain", "plain.focus()", "plain.value.length"],
    ["password", "password.focus()", "password.value.length"],
    ["shadow password", "shadow.shadowRoot.firstChild.focus()", "shadow.shadowRoot.firstChild.value.length"],
    ["nested shadow password", "nested.shadowRoot.firstChild.shadowRoot.firstChild.focus()", "nested.shadowRoot.firstChild.shadowRoot.firstChild.value.length"],
    ["same-origin iframe", "frame.contentDocument.querySelector('input').focus()", "frame.contentDocument.querySelector('input').value.length"],
    ["closed shadow", "focusClosed()", "closedLength()"],
    ["opaque iframe", "focusOpaque()", "window.opaqueLength"],
    ["textarea", "area.focus()", "area.value.length"],
    ["contenteditable", "editable.focus()", "editable.textContent.length"],
  ]
  for (const [name, focus, length] of cases) {
    await t.test(name, async () => {
      if (name === "opaque iframe") {
        const rect = await page("(()=>{const r=opaque.getBoundingClientRect();return {x:r.left+20,y:r.top+20}})()")
        await command({op:"click",tab,args:rect})
      }
      await page(focus)
      const before = length ? await page(length) : null
      const result = await command({op:"type", tab, args:{text:"synthetic-🔐"}})
      assert.equal(result.ok, true)
      assert.equal(result.password, true, "typing must always have a private audit result")
      assert.equal(result.thumb, undefined, "typing must never take a thumbnail")
      assert.equal(result.value.typed, 11)
      assert.ok(!JSON.stringify(result).includes("synthetic"))
      if (length) {
        const expected = before + "synthetic-🔐".length
        // Opaque frames report only the synthetic fixture's length by message.
        for (let i = 0; i < 100 && await page(length) !== expected; i++) await new Promise(resolve => setTimeout(resolve, 10))
        assert.equal(await page(length), expected, "ordinary CDP insertion is preserved")
      }
    })
  }
  for (const person of [false, true]) {
    await t.test(`focus changes before insertion (person=${person})`, async () => {
      await page("plain.focus()")
      await evaluate(`globalThis.race = "password.focus()"`)
      const before = await page("password.value.length")
      const result = await command({op:"type", tab, person, args:{text:"race"}})
      assert.equal(result.password, true)
      assert.equal(result.thumb, undefined)
      assert.equal(await page("password.value.length"), before + 4)
    })
  }
  await t.test("field type changes only during insertion", async () => {
    await page("plain.focus()")
    const before = await page("plain.value.length")
    await evaluate(`globalThis.race = "plain.type='password'; plain.addEventListener('input',()=>plain.type='text',{once:true})"`)
    const result = await command({op:"type", tab, args:{text:"transient"}})
    assert.equal(result.password, true)
    assert.equal(result.thumb, undefined)
    assert.equal(await page("plain.type"), "text")
    assert.equal(await page("plain.value.length"), before + 9)
  })
  // Under phone emulation the layout ignores the tab's zoom, but Chrome
  // multiplies dispatched mouse coordinates by it; a tester view smaller than
  // the emulated size scaled them the same way and sent every pictured tap to
  // twice its position. Zoom is the reproducible way to drive that mapping.
  for (const zoom of [2, 0.5]) {
    await t.test(`a pictured phone tap focuses its field at ${zoom * 100}% zoom`, async () => {
      assert.equal((await command({op:"viewport", tab, person:true, args:{mode:"mobile"}})).ok, true)
      await evaluate(`chrome.tabs.setZoom(${tab}, ${zoom})`)
      try {
        await page("document.activeElement.blur(); plain.value = ''")
        const shot = await command({op:"screenshot", tab, person:true, args:{}})
        assert.equal(shot.value.layout, "mobile")
        const field = shot.value.editables[0]
        const tap = await command({op:"click", tab, person:true, args:{x:Math.floor(field.x + field.width / 2), y:Math.floor(field.y + field.height / 2)}})
        assert.equal(tap.value.editable, "text", "the tap must focus the field it was pictured on")
        assert.equal(await page("document.activeElement.id"), "plain")
        assert.equal((await command({op:"type", tab, person:true, args:{text:"手機"}})).ok, true)
        assert.equal(await page("plain.value"), "手機")
      } finally {
        await evaluate(`chrome.tabs.setZoom(${tab}, 1)`)
        await command({op:"viewport", tab, person:true, args:{mode:"desktop"}})
      }
    })
  }
  // The person's check of what they sent reads the focused field, but a
  // password, one-time code or shadow password answers only its kind.
  await t.test("field reads a plain field and never a secret one", async () => {
    await page("plain.value='hello'; plain.focus(); plain.setSelectionRange(2,4)")
    const plain = await command({op:"field", tab, person:true, args:{}})
    assert.equal(plain.ok, true)
    assert.equal(plain.password, true, "a field read is never recorded")
    assert.equal(plain.thumb, undefined)
    assert.deepEqual({kind:plain.value.kind, value:plain.value.value, start:plain.value.start, end:plain.value.end}, {kind:"text", value:"hello", start:2, end:4})
    for (const [name, focus] of [["password", "password.value='hunter2'; password.focus()"], ["otp", "otp.value='123456'; otp.focus()"], ["shadow", "shadow.shadowRoot.firstChild.value='s3cret'; shadow.shadowRoot.firstChild.focus()"]]) {
      await page(focus)
      const secret = await command({op:"field", tab, person:true, args:{}})
      assert.equal(secret.value.kind, "password", name)
      assert.equal("value" in secret.value, false, name + " text must not leave the page")
      assert.ok(!JSON.stringify(secret).match(/hunter2|123456|s3cret/), name)
    }
    await page("focusClosed()")
    assert.equal((await command({op:"field", tab, person:true, args:{}})).value.kind, null, "closed shadow focus is not compared")
  })
  await t.test("replace makes the text the whole field", async () => {
    await page("plain.value='old text'; plain.focus(); plain.setSelectionRange(3,3)")
    const result = await command({op:"type", tab, person:true, args:{text:"新的", replace:true}})
    assert.equal(result.ok, true)
    assert.equal(await page("plain.value"), "新的")
  })
  await t.test("explicit secret flag is preserved", async () => {
    await page("plain.focus()")
    const result = await command({op:"type", tab, args:{text:"secret",secret:true}})
    assert.equal(result.password, true)
    assert.equal(result.thumb, undefined)
  })
  await t.test("owned tab budget counts live tabs, and navigation reuses a slot", async () => {
    const url = `http://127.0.0.1:${server.address().port}/ua`
    const budget = {owner:"test-session", limit:2, tabs:[tab]}
    const owned = await command({op:"open", args:{url}, open_budget:budget})
    assert.equal(owned.ok, true)
    const created = [owned.tab]
    try {
      const full = await command({op:"open", args:{url}, open_budget:budget})
      if (full.ok) created.push(full.tab)
      assert.equal(full.error, "browser_tab_limit")
      const moved = await command({op:"navigate", tab:owned.tab, args:{url:url + "?reused"}, agent_navigation:true})
      assert.equal(moved.ok, true)
      assert.equal(moved.tab, owned.tab)
      assert.equal(moved.value.url, url + "?reused")
      assert.equal((await command({op:"open", args:{url}, open_budget:budget})).error, "browser_tab_limit")
      const independent = {...budget, owner:"another-session", limit:1, tabs:[]}
      const attempts = await Promise.all([
        command({op:"open", args:{url}, open_budget:independent}),
        command({op:"open", args:{url}, open_budget:independent}),
      ])
      created.push(...attempts.filter(result => result.ok).map(result => result.tab))
      assert.equal(attempts.filter(result => result.ok).length, 1)
      assert.equal(attempts.find(result => !result.ok).error, "browser_session_busy")
      await evaluate(`chrome.tabs.remove(${owned.tab})`)
      const replacement = await command({op:"open", args:{url}, open_budget:budget})
      assert.equal(replacement.ok, true)
      created.push(replacement.tab)
    } finally {
      for (const other of created) await command({op:"close", tab:other})
    }
  })
  // A phone open sends its first request with the phone user agent, a layout
  // switch reloads so the server sees the new one, and reload reloads.
  await t.test("a phone open, a layout switch and reload reach the server", async () => {
    const url = `http://127.0.0.1:${server.address().port}/ua`
    const phone = await command({op:"open", args:{url, viewport:"mobile"}})
    assert.equal(phone.ok, true)
    const other = phone.tab
    try {
      const at = expression => evaluate(`pageEval(${other},${JSON.stringify(expression)})`)
      assert.match(await at("ua.textContent"), /Mobile/, "the first request already carries the phone user agent")
      assert.equal(await at("window.loads"), 1)
      assert.equal((await command({op:"screenshot", tab:other, person:true, args:{}})).value.layout, "mobile")
      assert.equal((await command({op:"viewport", tab:other, person:true, args:{mode:"desktop"}})).ok, true)
      assert.doesNotMatch(await at("ua.textContent"), /Mobile/, "the desktop switch reloaded with the desktop user agent")
      assert.equal(await at("window.loads"), 2)
      assert.equal((await command({op:"viewport", tab:other, person:true, args:{mode:"desktop"}})).ok, true)
      assert.equal(await at("window.loads"), 2, "choosing the current layout does not reload")
      const again = await command({op:"reload", tab:other, person:true, args:{}})
      assert.equal(again.ok, true)
      assert.equal(await at("window.loads"), 3)
    } finally {
      await command({op:"close", tab:other})
    }
  })
  await t.test("layout changes reload server-selected pages with matching client hints", async () => {
    await evaluate(`chrome.tabs.update(${tab}, {url:${JSON.stringify(`http://127.0.0.1:${server.address().port}/layout`)}})`)
    for (let i = 0; i < 100 && !await page('document.title === "Layout"'); i++) await new Promise(resolve => setTimeout(resolve, 50))
    assert.equal(await page('document.querySelector("h1").textContent'), "Desktop")
    assert.equal((await command({op:"viewport",tab,person:true,args:{mode:"mobile"}})).ok, true)
    assert.equal(await page('document.querySelector("h1").textContent'), "Mobile", "the server receives the new mobile identity")
    assert.equal(await page("innerWidth"), 390)
    assert.equal(await page("navigator.userAgentData.mobile"), true)
    assert.equal(await page('document.querySelector("p").textContent'), "?1")
    assert.equal((await command({op:"viewport",tab,person:true,args:{mode:"desktop"}})).ok, true)
    assert.equal(await page('document.querySelector("h1").textContent'), "Desktop")
    assert.equal(await page("navigator.userAgentData.mobile"), false)
  })
  await t.test("person navigation changes the existing tab and refuses other schemes", async () => {
    const url = `http://127.0.0.1:${server.address().port}/layout?person=1`
    const result = await command({op:"navigate",tab,person:true,args:{url}})
    assert.equal(result.ok, true)
    assert.equal(result.tab, tab)
    assert.equal(await page("location.href"), url)
    for (const url of ["javascript:alert(1)", "file:///tmp/page", "chrome://settings"]) {
      assert.equal((await command({op:"navigate",tab,person:true,args:{url}})).ok, false)
    }
    assert.equal((await command({op:"navigate",tab,args:{url}})).ok, false, "only person navigation uses this command")
    assert.equal(await page("location.href"), url)
  })
  await t.test("a stopped worker leaves a recoverable staging tab and preserves the same-site tab", async sub => {
    const url = `http://127.0.0.1:${server.address().port}/layout?scoped-crash=1`
    const person = await send("Target.createTarget", {url})
    sub.after(() => send("Target.closeTarget", {targetId: person.targetId}))
    const control = await send("Target.createTarget", {url: new URL("scoped-tab.html", worker.url).href})
    sub.after(() => send("Target.closeTarget", {targetId: control.targetId}))
    const {sessionId: pageSession} = await send("Target.attachToTarget", {targetId: control.targetId, flatten: true})
    const scope = "chrome-worker-crash"
    await evaluate(`globalThis.cutScopedCreate = true; void command(${JSON.stringify({id: scope, op: "open_scoped", args: {url}})}); true`)
    const stagedURL = new URL("scoped-tab.html#scoped-tab-" + scope, worker.url).href
    let staged
    for (let i = 0; i < 60 && !staged; i++) {
      staged = (await send("Target.getTargets")).targetInfos.find(target => target.url === stagedURL)
      if (!staged) await new Promise(resolve => setTimeout(resolve, 50))
    }
    assert.ok(staged, "Chrome created the uniquely staged tab before replying to the worker")
    assert.ok(await evaluate("Number.isInteger(globalThis.stagedTab)"))
    await send("Target.detachFromTarget", {sessionId})
    await send("ServiceWorker.enable", {}, pageSession)
    await send("ServiceWorker.stopAllWorkers", {}, pageSession)
    let stopped = false
    for (let i = 0; i < 60 && !stopped; i++) {
      stopped = !(await send("Target.getTargets")).targetInfos.some(target => target.targetId === worker.targetId)
      if (!stopped) await new Promise(resolve => setTimeout(resolve, 50))
    }
    assert.ok(stopped, "Chrome stopped the first worker")
    await send("Runtime.evaluate", {
      expression: "chrome.runtime.sendMessage({type: 'status'}).catch(() => {})",
      awaitPromise: true,
    }, pageSession)
    let replacement
    for (let i = 0; i < 60 && !replacement; i++) {
      replacement = (await send("Target.getTargets")).targetInfos.find(target => target.type === "service_worker" && target.url === worker.url && target.targetId !== worker.targetId)
      if (!replacement) await new Promise(resolve => setTimeout(resolve, 50))
    }
    assert.ok(replacement, "Chrome replaced the worker that lost the create reply")
    ;({sessionId} = await send("Target.attachToTarget", {targetId: replacement.targetId, flatten: true}))
    await send("Runtime.enable", {}, sessionId)
    await send("Runtime.runIfWaitingForDebugger", {}, sessionId)
    for (let i = 0; i < 60 && !await evaluate("globalThis.connected === true"); i++) await new Promise(resolve => setTimeout(resolve, 50))
    const closed = await command({id: "cleanup-" + scope, op: "close_scoped", scope})
    assert.equal(closed.ok, true, JSON.stringify(closed))
    assert.ok(closed.tab > 0, "cleanup found a Chrome tab despite the absent create reply")
    const remaining = (await send("Target.getTargets")).targetInfos
    assert.ok(!remaining.some(target => target.targetId === staged.targetId), "created routine tab was removed")
    assert.ok(remaining.some(target => target.targetId === person.targetId && target.url === url), "same-site person tab remained intact")
  })
})

// The worker tells its host which folder Chrome loaded: "stable" when the
// stable folder's marker is there, "revision" otherwise (docs/browser.md,
// "Updating the extension").
test("the hello names the folder Chrome loaded", { skip: !browser, timeout: 60000 }, async (t) => {
  for (const stable of [true, false]) {
    const dir = await mkdtemp(join(process.env.CLAWDLINE_BROWSER_TEST_TMP || tmpdir(), "worker-folder-"))
    let chromeProcess, ws
    try {
      const ext = join(dir, "extension")
      await cp(new URL("../../../extension/chrome/", import.meta.url), ext, { recursive: true })
      if (stable) await writeFile(join(ext, "clawdline-folder.json"), JSON.stringify({ stable: true, revision: "test", version: "test" }))
      const manifest = JSON.parse(await readFile(join(ext, "manifest.json"), "utf8"))
      manifest.background.service_worker = "test-entry.js"
      await writeFile(join(ext, "manifest.json"), JSON.stringify(manifest))
      await writeFile(join(ext, "test-entry.js"), `globalThis.sent = [];
        chrome.runtime.connectNative = () => ({ onMessage: { addListener() {} }, onDisconnect: { addListener() {} }, postMessage(msg) { globalThis.sent.push(msg) } });
        ${workerSource}
        globalThis.ready = true;`)
      chromeProcess = spawn(browser, ["--headless=new", "--no-first-run", "--no-default-browser-check",
        "--use-mock-keychain", "--disable-features=OmniboxEverywhere", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0",
        `--user-data-dir=${join(dir, "profile")}`, `--load-extension=${ext}`, `--disable-extensions-except=${ext}`, "about:blank"], { stdio: ["ignore", "ignore", "pipe"] })
      const endpoint = await new Promise((resolve, reject) => {
        let stderr = ""
        const timer = setTimeout(() => reject(Error(`Chrome did not start: ${stderr}`)), 15000)
        chromeProcess.stderr.on("data", data => { stderr += data; const hit = stderr.match(/DevTools listening on (ws:\/\/\S+)/); if (hit) { clearTimeout(timer); resolve(hit[1]) } })
      })
      ws = new WebSocket(endpoint); await once(ws, "open")
      let next = 0
      const pending = new Map()
      ws.onmessage = event => { const msg = JSON.parse(event.data), p = pending.get(msg.id); if (p) { pending.delete(msg.id); p(msg) } }
      const send = (method, params = {}, sessionId) => new Promise(resolve => {
        const id = ++next, timer = setTimeout(() => { pending.delete(id); resolve({}) }, 3000)
        pending.set(id, msg => { clearTimeout(timer); resolve(msg) }); ws.send(JSON.stringify({id, method, params, sessionId}))
      })
      let worker
      for (let i = 0; i < 100 && !worker; i++) {
        worker = (await send("Target.getTargets")).result?.targetInfos?.find(x => x.type === "service_worker" && x.url.endsWith("/test-entry.js"))
        if (!worker) await new Promise(resolve => setTimeout(resolve, 50))
      }
      assert.ok(worker, "extension worker started")
      const {sessionId} = (await send("Target.attachToTarget", {targetId: worker.targetId, flatten: true})).result
      await send("Runtime.enable", {}, sessionId)
      await send("Runtime.runIfWaitingForDebugger", {}, sessionId)
      let folder
      for (let i = 0; i < 60 && !folder; i++) {
        // Exactly one hello, and it already names the folder.
        const r = await send("Runtime.evaluate", {expression: "JSON.stringify((globalThis.sent || []).filter(m => m.hello).map(m => m.hello.folder || 'none'))", returnByValue: true}, sessionId)
        folder = JSON.parse(r.result?.result?.value || "[]")[0]
        if (!folder) await new Promise(resolve => setTimeout(resolve, 100))
      }
      assert.equal(folder, stable ? "stable" : "revision")
      const hellos = await send("Runtime.evaluate", {expression: "(globalThis.sent || []).filter(m => m.hello).length", returnByValue: true}, sessionId)
      assert.equal(hellos.result?.result?.value, 1, "one hello per connection")
    } finally {
      ws?.close()
      if (chromeProcess && chromeProcess.exitCode === null && chromeProcess.signalCode === null) { chromeProcess.kill(); await once(chromeProcess, "exit") }
      await rm(dir, { recursive: true, force: true, maxRetries: 5 })
    }
  }
})
