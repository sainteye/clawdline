// The Clawdline extension's service worker (docs/browser.md).
//
// Chrome starts `clawdline browser-host` for this extension through native
// messaging. The host relays commands from the daemon; this worker carries
// them out with chrome.debugger in a dedicated "agent window", so an agent's
// tabs never rearrange the person's own windows, and answers each command
// with one result. It holds no secret and opens no network connection.

import { ensureControlGroup, isSharedWith, leaveControlGroup, watchControlGroups } from "./tab-groups.js"
import { forgetUploadFrames, uploadFiles } from "./upload.js"
import { readPage, locate, editableRects, focusedEditableKind, focusedField, selectFocusedField, pageAction, pageLabels } from "./page.js"

const HOST = "com.clawdline.browser"
const TEXT_LIMIT = 200 * 1024
const ELEMENT_LIMIT = 300
const LOAD_WAIT_MS = 15000
const FIELD_LIMIT = 16384

let port = null
let state = { host: "connecting", daemon: "unknown", since: Date.now() }
const attached = new Set()
const layouts = new Map()
const scopedCommands = new Map()
const tabCommands = new Map()
const openingOwners = new Set()

function setState(next) {
  state = { ...state, ...next, since: Date.now() }
  chrome.storage.session.set({ state }).catch(() => {})
}

// The version of this worker's own code. Chrome can keep running an older
// registered worker after the folder's manifest changes (2026-11-15), so the
// hello reports the code's version, not the manifest's. A test keeps it equal
// to manifest.json.
const WORKER_VERSION = "0.6.2"
const activeOpenIDs = new Set()
const replayGroups = watchControlGroups(event => port?.postMessage({ results: [event] }), detachTab)

let loadedFolderKind = "revision"

async function loadedFolder() {
  try {
    const answer = await fetch(chrome.runtime.getURL("clawdline-folder.json"), { cache: "no-store" })
    if (!answer.ok) return "revision"
    return (await answer.json()).stable === true ? "stable" : "revision"
  } catch {
    return "revision"
  }
}

function connect() {
  try {
    port = chrome.runtime.connectNative(HOST)
  } catch (e) {
    setState({ host: "missing", error: String(e && e.message || e) })
    return
  }
  setState({ host: "connected", error: "" })
  // One hello, naming the folder Chrome loaded: the stable one picks up new
  // releases at Chrome's next start, an older one-off folder needs a one-time
  // move. The folder is read once, before the first connection (a second,
  // later hello never reached the daemon on 2026-11-15).
  port.postMessage({ hello: { version: WORKER_VERSION, scoped_tabs: "1", editing: "1", upload_paths: "1", tab_groups: "1", managed_tabs: "1", open_inventory: "1", browser: navigator.userAgent, folder: loadedFolderKind } })
  port.onMessage.addListener(onHostMessage)
  port.onDisconnect.addListener(() => {
    const error = chrome.runtime.lastError ? chrome.runtime.lastError.message : ""
    port = null
    setDaemonState({ host: "missing", daemon: "unknown", error })
    setTimeout(connect, 5000)
  })
}

function setDaemonState(next) {
  // Self-reload can disable the extension when Developer mode is off.
  const outdated = next.daemon === "connected" && next.extensionOutdated === true
  if (state.extensionOutdated !== outdated) {
    chrome.action.setBadgeText({ text: outdated ? "↻" : "" }).catch(() => {})
    chrome.action.setTitle({ title: chrome.i18n.getMessage(outdated ? "statusUpdateAvailable" : "actionTitle") }).catch(() => {})
  }
  setState({ ...next, extensionOutdated: outdated })
}

async function onHostMessage(msg) {
  if (msg.daemon) {
    if (msg.daemon === "connected" && state.daemon !== "connected") replayGroups()
    setDaemonState({ daemon: msg.daemon, extensionOutdated: msg.extension_outdated })
    return
  }
  if (!msg.command) return
  const c = msg.command
  if (c.op !== "open_scoped" && c.op !== "close_scoped") return answerCommand(c)

  // Chrome can receive cleanup while a cancelled open is still loading. It
  // must resolve the same open's tab after creation, even without an open ACK.
  const id = c.op === "open_scoped" ? c.id : c.scope
  const active = scopedCommands.get(id) || {}
  if (active[c.op]) return
  const next = (async () => {
    if (c.op === "close_scoped") await active.open_scoped?.catch(() => {})
    await answerCommand(c, `scoped-tab-${id}`)
  })()
  active[c.op] = next
  scopedCommands.set(id, active)
  try {
    await next
  } finally {
    delete active[c.op]
    if (!active.open_scoped && !active.close_scoped) scopedCommands.delete(id)
  }
}

async function answerCommand(c, scopeKey) {
  let result
  const opening = c.op === "open" || c.op === "open_scoped"
  if (opening) activeOpenIDs.add(c.id)
  const current = c.tab ? tabCommands.get(c.tab) : null
  const viewer = c.person && c.op === "screenshot"
  const closing = c.op === "close" || c.op === "close_scoped"
  const conflict = !viewer && !closing && (current?.has("upload") || c.op === "upload" && current?.size)
  const active = c.tab && !conflict ? current || new Set() : null
  if (active) {
    active.add(c.id)
    if (c.op === "upload") active.add("upload")
    tabCommands.set(c.tab, active)
  }
  try {
    if (conflict) throw new Error("browser_session_busy")
    if (c.group_anchor && !await isSharedWith(c.tab, c.group_anchor)) throw new Error("browser_tab_other_session")
    const out = await run(c, scopeKey)
    if (c.group_anchor && c.op !== "release" && !await isSharedWith(c.tab, c.group_anchor)) {
      throw new Error("browser_tab_other_session")
    }
    result = { id: c.id, ok: true, ...out }
  } catch (e) {
    const tab = c.tab || 0
    let url = ""
    if (tab && !c.group_anchor) url = (await chrome.tabs.get(tab).catch(() => ({}))).url || ""
    result = { id: c.id, ok: false, error: String(e && e.message || e).slice(0, 500), tab, url }
    if (opening && (scopeKey || c.open_budget)) {
      const effect = await inspectOpen(c.id, Boolean(scopeKey)).catch(() => undefined)
      if (effect === 0) result.open_missing = true
    }
  } finally {
    if (opening) activeOpenIDs.delete(c.id)
    if (active) {
      active.delete(c.id)
      if (c.op === "upload") active.delete("upload")
      if (!active.size) tabCommands.delete(c.tab)
    }
  }
  if (port) port.postMessage({ results: [result] })
}

// ---- the agent window ----

async function agentWindow() {
  const { agentWindowId } = await chrome.storage.session.get("agentWindowId")
  if (agentWindowId) {
    const w = await chrome.windows.get(agentWindowId).catch(() => null)
    if (w) return w.id
  }
  return null
}

const scopedTabURL = key => chrome.runtime.getURL("scoped-tab.html") + "#" + key
const managedOpenPrefix = "managed-open-"
const managedTabKey = tab => `managed-tab-${tab}`

async function openManagedTab(c) {
  const { owner, limit, tabs } = c.open_budget
  if (openingOwners.has(owner)) throw new Error("browser_session_busy")
  openingOwners.add(owner)
  try {
    const saved = await chrome.storage.session.get(null)
    const liveTabs = await chrome.tabs.query({})
    const liveIDs = new Set(liveTabs.map(tab => tab.id))
    const scopeKey = managedOpenPrefix + c.id
    const previous = saved[scopeKey]
    if (previous && liveIDs.has(previous.tab)) return previous.tab
    if (previous && previous.tab === undefined) throw new Error("browser_session_busy")
    const occupied = new Set(tabs.filter(id => liveIDs.has(id)))
    const missing = []
    for (const [key, record] of Object.entries(saved)) {
      if (!key.startsWith(managedOpenPrefix) || record.owner !== owner) continue
      if (record.tab === undefined) {
        // Chrome may still finish a creation after its worker is replaced.
        // Count the original command even before its staged tab appears.
        const marker = scopedTabURL(key)
        const staged = liveTabs.find(tab => tab.url === marker || tab.pendingUrl === marker)
        if (staged) {
          await chrome.storage.session.set({ [key]: { owner, tab: staged.id }, [managedTabKey(staged.id)]: key })
        }
        occupied.add(staged?.id ?? key)
      } else if (liveIDs.has(record.tab)) {
        occupied.add(record.tab)
      } else {
        missing.push(key, managedTabKey(record.tab))
      }
    }
    if (missing.length) await chrome.storage.session.remove(missing)
    if (limit > 0 && occupied.size >= limit) throw new Error("browser_tab_limit")
    return await openTab(c.args.url, c.args.viewport, scopeKey, owner)
  } finally {
    openingOwners.delete(owner)
  }
}

async function createAgentTab(url) {
  const existing = await agentWindow()
  if (existing) {
    const tab = await chrome.tabs.create({ windowId: existing, url, active: true })
    return { tab }
  }
  const w = await chrome.windows.create({ url, focused: false, width: 1280, height: 860 })
  return { tab: w.tabs[0], windowId: w.id }
}

// Chrome can finish tab creation after its calling worker stops. Give the
// new tab a private URL that the next worker can match before it navigates.
async function openTab(url, layout, scopeKey, managedOwner) {
  const mobile = layout === "mobile"
  const first = scopeKey ? scopedTabURL(scopeKey) : mobile ? "about:blank" : url
  if (scopeKey) await chrome.storage.session.set({ [scopeKey]: managedOwner ? { owner: managedOwner } : "opening" })
  let created
  try {
    created = await createAgentTab(first)
  } catch (error) {
    if (scopeKey) await chrome.storage.session.remove(scopeKey)
    throw error
  }
  const { tab, windowId } = created
  if (scopeKey || windowId) {
    const state = {}
    if (scopeKey) state[scopeKey] = managedOwner ? { owner: managedOwner, tab: tab.id } : tab.id
    if (managedOwner) state[managedTabKey(tab.id)] = scopeKey
    if (windowId) state.agentWindowId = windowId
    try {
      await chrome.storage.session.set(state)
    } catch (error) {
      if (scopeKey) {
        await chrome.tabs.remove(tab.id)
        await chrome.storage.session.remove(scopeKey)
      }
      throw error
    }
  }
  await waitForLoad(tab.id)
  if (mobile) {
    await ensureAttached(tab.id)
    await applyLayout(tab.id, "mobile")
  }
  if (scopeKey || mobile) {
    const loaded = waitForNavigation(tab.id)
    await chrome.tabs.update(tab.id, { url })
    await loaded
  }
  return tab.id
}

async function findScopedTab(key) {
  const { [key]: stored } = await chrome.storage.session.get(key)
  if (typeof stored === "number") return stored
  const marker = scopedTabURL(key)
  const staged = (await chrome.tabs.query({})).filter(tab => tab.url === marker || tab.pendingUrl === marker)
  if (staged.length > 1 || (staged.length === 0 && stored === "opening")) {
    throw new Error("The scoped tab's creation is unconfirmed")
  }
  return staged[0]?.id
}

// Waits for the next completed load only, never a page already complete.
function waitForNavigation(tabId) {
  return new Promise((resolve) => {
    let started = false
    const timer = setTimeout(done, LOAD_WAIT_MS)
    function done() {
      clearTimeout(timer)
      chrome.tabs.onUpdated.removeListener(listen)
      resolve()
    }
    function listen(id, info) {
      if (id !== tabId) return
      if (info.status === "loading") started = true
      if (started && info.status === "complete") done()
    }
    chrome.tabs.onUpdated.addListener(listen)
  })
}

// The phone layout overrides the user agent and the viewport together; the
// desktop layout clears both.
async function applyLayout(tab, mode, size) {
  const mobile = size ? size.mobile === true : mode === "mobile"
  if (size) {
    // An agent's own size in CSS pixels; mobile and touch are its choices.
    if (mobile) await phoneAgent(tab)
    else await cdp(tab, "Emulation.setUserAgentOverride", { userAgent: "" })
    await cdp(tab, "Emulation.setDeviceMetricsOverride", { width: size.width, height: size.height, deviceScaleFactor: 0, mobile })
    await cdp(tab, "Emulation.setTouchEmulationEnabled", { enabled: size.touch === true || mobile })
    layouts.set(tab, `${size.width}x${size.height}${mobile ? "-mobile" : ""}`)
    return
  }
  if (mobile) {
    const userAgent = await evaluate(tab, () => navigator.userAgent)
    await cdp(tab, "Emulation.setUserAgentOverride", {
      userAgent: userAgent.replace(/\([^)]*\)/, "(Linux; Android 13; Mobile)"), platform: "Android",
      userAgentMetadata: { platform: "Android", platformVersion: "13.0.0", architecture: "", model: "", mobile: true },
    })
    await cdp(tab, "Emulation.setDeviceMetricsOverride", { width: 390, height: 720, deviceScaleFactor: 1, mobile: true })
  } else {
    await cdp(tab, "Emulation.setUserAgentOverride", { userAgent: "" })
    await cdp(tab, "Emulation.clearDeviceMetricsOverride")
  }
  await cdp(tab, "Emulation.setTouchEmulationEnabled", { enabled: mobile })
  layouts.set(tab, mode)
}

async function phoneAgent(tab) {
  const userAgent = await evaluate(tab, () => navigator.userAgent)
  await cdp(tab, "Emulation.setUserAgentOverride", {
    userAgent: userAgent.replace(/\([^)]*\)/, "(Linux; Android 13; Mobile)"), platform: "Android",
    userAgentMetadata: { platform: "Android", platformVersion: "13.0.0", architecture: "", model: "", mobile: true },
  })
}

async function reload(tab) {
  const loaded = waitForNavigation(tab)
  await cdp(tab, "Page.reload", { ignoreCache: false })
  await loaded
}

function waitForLoad(tabId) {
  return new Promise((resolve) => {
    const timer = setTimeout(done, LOAD_WAIT_MS)
    function done() {
      clearTimeout(timer)
      chrome.tabs.onUpdated.removeListener(listen)
      resolve()
    }
    function listen(id, info) { if (id === tabId && info.status === "complete") done() }
    chrome.tabs.onUpdated.addListener(listen)
    chrome.tabs.get(tabId).then((t) => { if (t.status === "complete") done() }).catch(done)
  })
}

// ---- chrome.debugger ----

async function ensureAttached(tabId) {
  if (attached.has(tabId)) return
  try {
    await chrome.debugger.attach({ tabId }, "1.3")
  } catch (e) {
    // Chrome lets one debugger client own a tab; another extension (Claude in
    // Chrome, for one) or DevTools may already hold it. Say so by name.
    const said = String(e && e.message || e)
    if (/already attached|another debugger/i.test(said)) throw new Error("browser_other_debugger: another program is already controlling this tab")
    throw e
  }
  attached.add(tabId)
}

// A small picture of the page after an action, for the person's list of what
// the agent did. Best effort: an action never fails for want of it.
async function thumb(tabId) {
  try {
    const m = await cdp(tabId, "Page.getLayoutMetrics")
    const w = m.cssLayoutViewport.clientWidth, h = m.cssLayoutViewport.clientHeight
    const scale = Math.min(1, 320 / Math.max(1, w))
    const shot = await cdp(tabId, "Page.captureScreenshot", { format: "jpeg", quality: 35, clip: { x: 0, y: 0, width: w, height: h, scale } })
    return shot.data.length <= 96 * 1024 ? shot.data : undefined
  } catch {
    return undefined
  }
}

function forgetTab(tabId) {
  attached.delete(tabId)
  layouts.delete(tabId)
  forgetUploadFrames(tabId)
}

async function detachTab(tab) {
  if (attached.has(tab)) await chrome.debugger.detach({ tabId: tab }).catch(() => {})
  forgetTab(tab)
}

chrome.debugger.onDetach.addListener(source => forgetTab(source.tabId))
chrome.tabs.onRemoved.addListener(tab => {
  forgetTab(tab)
  forgetManagedTab(tab).catch(() => {})
})

async function forgetManagedTab(tab) {
  const key = managedTabKey(tab)
  const { [key]: scope } = await chrome.storage.session.get(key)
  if (scope) await chrome.storage.session.remove([key, scope])
}

const cdp = (tabId, method, params = {}) => chrome.debugger.sendCommand({ tabId }, method, params)

async function evaluate(tabId, fn, ...args) {
  const invoke = `(${fn.toString()})(${args.map((a) => JSON.stringify(a)).join(",")})`
  const needsLabels = fn === readPage || fn === locate || fn === pageAction
  const expression = needsLabels ? `(() => { const pageLabels = ${pageLabels.toString()}; return ${invoke} })()` : invoke
  const r = await cdp(tabId, "Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true })
  if (r.exceptionDetails) throw new Error("the page refused the script: " + (r.exceptionDetails.text || "exception"))
  return r.result.value
}

// The extension's isolated world in the tab's main frame. Chrome returns the
// same context for the same name in one document, so repeated probes reuse
// one world instead of allocating a new one each time. The name is never
// visible to the page and does not name the product.
const ISOLATED_WORLD = "isolated"

async function isolatedWorld(tabId) {
  const { frameTree } = await cdp(tabId, "Page.getFrameTree")
  const { executionContextId } = await cdp(tabId, "Page.createIsolatedWorld", { frameId: frameTree.frame.id, worldName: ISOLATED_WORLD })
  return executionContextId
}

async function evaluateIn(tabId, contextId, fn) {
  const r = await cdp(tabId, "Runtime.evaluate", { expression: `(${fn.toString()})()`, contextId, returnByValue: true })
  if (r.exceptionDetails) throw new Error("the page refused the script: " + (r.exceptionDetails.text || "exception"))
  return r.result.value
}

// Under the phone layout's device emulation the page lays out at the emulated
// 390 x 720 whatever the real view is, but Chrome can still map dispatched
// mouse coordinates through a scale: the tab's zoom multiplies them, and an
// emulated size larger than the actual view is fitted into it. The tester's
// agent view once measured 195 x 360, so every pictured tap reached twice its
// position. No CDP metric reported that scale, so measure it: move the mouse
// to a known point and read where the page saw it. The desktop layout reflows
// with the view and maps 1:1. Two alternating probe points guarantee that
// each probe is an actual movement.
const PROBES = [[37, 41], [43, 47]]
const probeTurn = new Map()

async function inputScale(tabId) {
  const layout = layouts.get(tabId)
  if (!layout || layout === "desktop") return [1, 1]
  const turn = probeTurn.get(tabId) || 0
  probeTurn.set(tabId, 1 - turn)
  const [px, py] = PROBES[turn]
  // The probe runs in the extension's isolated world: it shares the page's
  // DOM events but not its globals, so the page can neither see nor trap the
  // listener. A navigation between the two steps discards the world and
  // leaves the identity mapping, as before measuring.
  let seen
  try {
    const world = await isolatedWorld(tabId)
    await evaluateIn(tabId, world, () => {
      const w = window
      if (w.probe) removeEventListener("mousemove", w.probe, true)
      w.seen = null
      w.probe = (e) => { w.seen = [e.clientX, e.clientY]; removeEventListener("mousemove", w.probe, true); w.probe = null }
      addEventListener("mousemove", w.probe, true)
    })
    await cdp(tabId, "Input.dispatchMouseEvent", { type: "mouseMoved", x: px, y: py, button: "none" })
    seen = await evaluateIn(tabId, world, () => {
      const w = window, seen = w.seen
      if (w.probe) removeEventListener("mousemove", w.probe, true)
      w.probe = null; w.seen = null
      return seen
    })
  } catch { return [1, 1] }
  // A page that swallowed the probe, or a probe outside the fitted picture,
  // leaves the identity mapping: the same behaviour as before measuring.
  if (!Array.isArray(seen)) return [1, 1]
  const sx = seen[0] / px, sy = seen[1] / py
  const sane = (s) => Number.isFinite(s) && s > 0.05 && s < 20
  return [sane(sx) ? sx : 1, sane(sy) ? sy : 1]
}

// The element under a CSS-pixel point: its tag, role and short label, and
// the viewport it was measured in. No field value crosses this boundary.
function pointElement(x, y) {
  const view = { width: innerWidth, height: innerHeight, scale: devicePixelRatio }
  const el = document.elementFromPoint(x, y)
  if (!el) return { found: false, view }
  const target = el.closest("a[href],button,input,select,textarea,summary,label,[role],[onclick]") || el
  const label = (target.getAttribute("aria-label") || (target.tagName === "INPUT" || target.tagName === "TEXTAREA" ? target.placeholder : target.innerText) || target.getAttribute("title") || target.getAttribute("alt") || "").replace(/\s+/g, " ").trim().slice(0, 80)
  return { found: true, tag: target.tagName.toLowerCase(), role: target.getAttribute("role") || undefined, label, view }
}

async function click(tabId, x, y) {
  const [sx, sy] = await inputScale(tabId)
  for (const type of ["mouseMoved", "mousePressed", "mouseReleased"]) {
    await cdp(tabId, "Input.dispatchMouseEvent", { type, x: x / sx, y: y / sy, button: type === "mouseMoved" ? "none" : "left", clickCount: 1 })
  }
}

const KEYS = {
  Enter: { code: "Enter", keyCode: 13, text: "\r" },
  Tab: { code: "Tab", keyCode: 9 },
  Backspace: { code: "Backspace", keyCode: 8 },
  Escape: { code: "Escape", keyCode: 27 },
  ArrowDown: { code: "ArrowDown", keyCode: 40 },
  ArrowUp: { code: "ArrowUp", keyCode: 38 },
  ArrowLeft: { code: "ArrowLeft", keyCode: 37 },
  ArrowRight: { code: "ArrowRight", keyCode: 39 },
  PageDown: { code: "PageDown", keyCode: 34 },
  PageUp: { code: "PageUp", keyCode: 33 },
}

async function key(tabId, name) {
  const k = KEYS[name]
  if (!k) throw new Error(`unknown key ${name}; use one of ${Object.keys(KEYS).join(", ")}`)
  const base = { key: name, code: k.code, windowsVirtualKeyCode: k.keyCode, nativeVirtualKeyCode: k.keyCode }
  await cdp(tabId, "Input.dispatchKeyEvent", { type: k.text ? "keyDown" : "rawKeyDown", ...base, text: k.text })
  await cdp(tabId, "Input.dispatchKeyEvent", { type: "keyUp", ...base })
}

const EDIT_KEYS = new Map([
  ["SelectAll", "select_all"],
  ["Clear", "fill"],
  ["Copy", "copy"],
  ["Cut", "cut"],
  ["Paste", "paste"],
  ["Undo", "undo"],
  ["Redo", "redo"],
])

async function editPage(tab, op, args) {
  const result = await evaluate(tab, pageAction, op, args, FIELD_LIMIT, LOAD_WAIT_MS)
  if (result.error) throw new Error(result.error)
  return { tab, password: true, value: { tab, ...result } }
}

async function tabURL(tabId) {
  return (await chrome.tabs.get(tabId).catch(() => ({}))).url || ""
}

async function removeTab(tab) {
  try {
    await chrome.tabs.remove(tab)
  } catch (error) {
    if (!String(error.message).startsWith("No tab with id:")) throw error
  }
  forgetTab(tab)
}

// ---- commands ----

async function inspectOpen(id, scoped) {
  const key = scoped ? "scoped-tab-" + id : managedOpenPrefix + id
  const { [key]: entry } = await chrome.storage.session.get(key)
  const tab = scoped ? entry : entry?.tab
  if (Number.isInteger(tab)) return (await chrome.tabs.get(tab).catch(() => null)) ? tab : 0
  const marker = scopedTabURL(key)
  const staged = (await chrome.tabs.query({})).filter(tab => tab.url === marker || tab.pendingUrl === marker)
  if (staged.length === 1) return staged[0].id
  if (staged.length === 0 && entry === undefined) return 0
  return undefined
}

async function inspectOwnedTabs(anchors) {
  const tabs = await Promise.all(Object.entries(anchors).map(async ([id, anchor]) => {
    const tab = Number(id)
    const info = await chrome.tabs.get(tab).catch(() => null)
    if (info && (!anchor || await isSharedWith(tab, anchor))) return { tab, url: info.url, title: info.title }
  }))
  return tabs.filter(Boolean)
}

async function run(c, scopeKey) {
  const a = c.args || {}
  if (c.op === "close_scoped") {
    const tab = await findScopedTab(scopeKey)
    if (tab) {
      await removeTab(tab)
      await chrome.storage.session.remove(scopeKey)
    }
    const closedTab = tab || c.tab
    return { tab: closedTab, value: { tab: closedTab, closed: true } }
  }
  if (c.op === "open" || c.op === "open_scoped") {
    const tab = c.open_budget ? await openManagedTab(c) : await openTab(a.url, a.viewport, scopeKey)
    if (c.create_group) await ensureControlGroup(tab).catch(() => {})
    const url = await tabURL(tab)
    const t = await chrome.tabs.get(tab)
    let picture
    try { await ensureAttached(tab); picture = await thumb(tab) } catch {}
    return { tab, url, thumb: picture, value: { tab, url, title: t.title } }
  }
  if (c.op === "owned_tabs") return { value: { tabs: await inspectOwnedTabs(a) } }
  if (c.op === "inspect_tabs") {
    const opens = {}
    for (const [id, scoped] of Object.entries(a.opens || {})) {
      if (activeOpenIDs.has(id)) continue
      const tab = await inspectOpen(id, scoped)
      if (tab !== undefined) opens[id] = tab
    }
    return { value: { tabs: await inspectOwnedTabs(a.tabs || {}), opens } }
  }
  if (c.op === "tabs") {
    const w = await agentWindow()
    const tabs = w ? await chrome.tabs.query({ windowId: w }) : []
    return { value: { tabs: tabs.map((t) => ({ tab: t.id, url: t.url, title: t.title })) } }
  }
  const tab = c.tab
  if (!tab) throw new Error("no tab")
  const target = await chrome.tabs.get(tab).catch(() => { throw new Error("the tab was closed") })
  if (c.op === "close") {
    if (c.group_anchor) throw new Error("browser_shared_tab_close")
    const url = target.url || ""
    await removeTab(tab)
    return { tab, url, value: { tab, closed: true } }
  }
  if (c.op === "release") {
    await leaveControlGroup(tab)
    await detachTab(tab)
    return { tab, url: await tabURL(tab), value: { tab } }
  }
  if (c.create_group) await ensureControlGroup(tab).catch(() => {})
  if (c.op === "navigate") {
    if (!c.person && !c.agent_navigation) throw new Error("navigation needs person or Session control")
    let url
    try { url = new URL(a.url) } catch { throw new Error("use an http or https address") }
    if (url.protocol !== "http:" && url.protocol !== "https:") throw new Error("use an http or https address")
    const loaded = waitForNavigation(tab)
    await chrome.tabs.update(tab, { url: url.href })
    await loaded
    const current = await chrome.tabs.get(tab)
    const address = current.url || url.href
    return { tab, url: address, value: { tab, url: address, title: current.title || "" } }
  }
  await ensureAttached(tab)
  switch (c.op) {
    case "viewport": {
      const size = Number.isInteger(a.width) && Number.isInteger(a.height) ? { width: a.width, height: a.height, mobile: a.mobile === true, touch: a.touch === true } : null
      if (!size && a.mode !== "mobile" && a.mode !== "desktop") throw new Error("use mode mobile or desktop, or width and height")
      const before = layouts.get(tab) || "desktop"
      await applyLayout(tab, a.mode, size)
      const layout = layouts.get(tab)
      const changed = before !== layout && (before.endsWith("mobile") || layout.endsWith("mobile"))
      // The user agent reaches the server only with a new request: reload so
      // a site that picks its layout on the server shows the chosen one.
      if (changed) await reload(tab)
      else await new Promise((r) => setTimeout(r, 250))
      const m = await cdp(tab, "Page.getLayoutMetrics")
      const value = size ? { tab, width: m.cssLayoutViewport.clientWidth, height: m.cssLayoutViewport.clientHeight, mobile: size.mobile, touch: size.touch || size.mobile } : { tab, mode: a.mode }
      return { tab, url: await tabURL(tab), target: size ? layout : a.mode, thumb: c.person ? undefined : await thumb(tab), value }
    }
    case "reload": {
      await reload(tab)
      return { tab, url: await tabURL(tab), value: { tab, reloaded: true } }
    }
    case "read": {
      const page = await evaluate(tab, readPage, TEXT_LIMIT, ELEMENT_LIMIT)
      return { tab, url: page.url, value: { tab, ...page } }
    }
    case "click": {
      let x = a.x, y = a.y, name = ""
      if (a.target !== undefined) {
        const hit = await evaluate(tab, locate, a.target, a.within ?? "")
        if (hit.ambiguous) throw new Error("browser_element_ambiguous")
        if (!hit.found) throw new Error(`no visible element matches "${String(a.target).slice(0, 80)}"; read the page for the exact labels`)
        ;({ x, y, name } = hit)
        await new Promise((r) => setTimeout(r, 150))
      }
      if (!Number.isFinite(x) || !Number.isFinite(y)) throw new Error("give target (visible text) or x and y in CSS pixels")
      // What sits under a point, so an agent clicking by coordinates can see
      // whether it hit what it meant; agents only, never the person's taps.
      const at = c.person ? undefined : await evaluate(tab, pointElement, x, y)
      await click(tab, x, y)
      await new Promise((r) => setTimeout(r, 300))
      return { tab, url: await tabURL(tab), thumb: c.person ? undefined : await thumb(tab), target: name || `${Math.round(x)},${Math.round(y)}`, value: { tab, clicked: name || null, x: Math.round(x), y: Math.round(y), at, editable: c.person ? await evaluate(tab, focusedEditableKind) : undefined } }
    }
    case "type": {
      // Replace selects the whole focused field first, so the insertion
      // becomes its entire text.
      if (a.replace && !(await evaluate(tab, selectFocusedField))) throw new Error("no editable field has focus to replace")
      await cdp(tab, "Input.insertText", { text: String(a.text) })
      // Input.insertText targets Chrome's current focus, which may be inside
      // closed shadow DOM or another frame. A separate Runtime.evaluate can
      // neither inspect every target nor freeze focus/type until insertion.
      // Mark all typing private, including ordinary text, rather than let a
      // stale or inaccessible focus snapshot authorize plaintext persistence.
      // The bridge's password flag also strips URL/target metadata; never
      // capture a post-input picture or query the page for its typed content.
      return { tab, password: true, value: { tab, typed: [...String(a.text)].length } }
    }
    case "field": {
      // Only the person's own route sends this. Marked private like typing,
      // with no picture, so nothing about the field is kept.
      return { tab, password: true, value: { tab, ...(await evaluate(tab, focusedField, FIELD_LIMIT)) } }
    }
    case "fill":
    case "copy":
    case "cut":
    case "paste":
    case "select":
    case "check":
      return editPage(tab, c.op, a)
    case "upload":
      return uploadFiles(tab, a, Math.min(Date.now() + LOAD_WAIT_MS, c.expires_at_millis || 0), c.id)
    case "wait":
      return { tab, value: { tab, ...(await evaluate(tab, pageAction, c.op, a, FIELD_LIMIT, LOAD_WAIT_MS)) } }
    case "key": {
      if (EDIT_KEYS.has(a.key)) return editPage(tab, EDIT_KEYS.get(a.key), a)
      await key(tab, a.key)
      await new Promise((r) => setTimeout(r, 200))
      return { tab, url: await tabURL(tab), thumb: c.person ? undefined : await thumb(tab), target: a.key, value: { tab, key: a.key, editable: c.person ? await evaluate(tab, focusedEditableKind) : undefined } }
    }
    case "scroll": {
      const m = await cdp(tab, "Page.getLayoutMetrics")
      const vw = m.cssLayoutViewport.clientWidth, vh = m.cssLayoutViewport.clientHeight
      const [sx, sy] = await inputScale(tab)
      await cdp(tab, "Input.dispatchMouseEvent", { type: "mouseWheel", x: vw / 2 / sx, y: vh / 2 / sy, deltaX: 0, deltaY: (a.direction === "up" ? -1 : 1) * vh * 0.8 })
      await new Promise((r) => setTimeout(r, 250))
      return { tab, url: await tabURL(tab), value: { tab, direction: a.direction } }
    }
    case "screenshot": {
      // The page's own size in CSS pixels comes with the image, so a viewer
      // can turn a tap on the picture into a click on the page.
      const m = await cdp(tab, "Page.getLayoutMetrics")
      const width = m.cssLayoutViewport.clientWidth, height = m.cssLayoutViewport.clientHeight
      const quality = Number.isFinite(a.quality) ? Math.max(20, Math.min(80, a.quality)) : 60
      const shot = await cdp(tab, "Page.captureScreenshot", { format: "jpeg", quality })
      const t = await chrome.tabs.get(tab)
      return { tab, url: t.url || "", value: { tab, url: t.url || "", title: t.title || "", width, height, layout: (layouts.get(tab) || "").endsWith("mobile") ? "mobile" : "desktop", editables: await evaluate(tab, editableRects, ELEMENT_LIMIT), data: shot.data } }
    }
  }
  throw new Error(`unknown command ${c.op}`)
}

chrome.runtime.onMessage.addListener((msg, _sender, reply) => {
  if (msg && msg.type === "status") reply(state)
})

loadedFolder().then((kind) => { loadedFolderKind = kind }).finally(connect)
