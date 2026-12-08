import { pageLabels } from "./page.js"

const unavailable = "browser_field_unavailable"
const rejected = "browser_edit_rejected"
const missing = "browser_element_not_found"
const ambiguous = "browser_element_ambiguous"
const permission = "browser_upload_file_access"
const multiple = "browser_upload_multiple"

function uploadTarget(args) {
  const { normalize, label, visible, named, labelledFile } = pageLabels()
  const inputs = "input[type=file]"
  const buttons = "button,input[type=button],[role=button]"
  const zones = "[aria-label],[aria-labelledby],[title],div,section,p,span,label,button"
  const scopes = args.within ? Array.from(document.querySelectorAll("[aria-label],[aria-labelledby]"))
    .filter(el => visible(el) && normalize(named(el).slice(0, 120)) === normalize(args.within)) : []
  const scope = scopes[0]
  if (args.within && scopes.length !== 1) return { scopes: scopes.length }
  const inside = el => !scope || el !== scope && scope.contains(el)
  const enabled = el => !el.matches(":disabled") && !el.closest("[inert],[aria-disabled=true]")
  const matches = new Map()
  let blocked = false
  for (const el of document.querySelectorAll(args.drop ? zones : inputs + "," + buttons)) {
    if (normalize(label(el).slice(0, 120)) !== normalize(args.label) || !inside(el)) continue
    if (!visible(el) && !(el.matches(inputs) && labelledFile(el))) continue
    let target = el
    if (!args.drop && !el.matches(inputs)) {
      const controlled = document.getElementById(el.getAttribute("aria-controls"))
      if (controlled?.matches(inputs)) target = controlled
      else if (!args.picker || el.form && (el.type === "submit" || el.type === "reset")) {
        blocked = true
        continue
      }
    }
    if (!enabled(el) || !enabled(target) || !inside(target)) {
      blocked = true
      continue
    }
    // A direct match needs no alias authorization.
    if (target === el || !matches.has(target)) matches.set(target, el)
  }
  if (args.drop) {
    // Nested text describes one surface. Drag events bubble to its handler.
    for (const el of matches.keys()) {
      for (let parent = el.parentElement; parent; parent = parent.parentElement) matches.delete(parent)
    }
  }
  const [[target, alias] = []] = matches
  return {
    scopes: scopes.length,
    status: matches.size > 1 ? "ambiguous" : blocked ? "unavailable" : matches.size ? "matched" : "missing",
    target, alias, scope,
  }
}

function describeInput(alias, scope) {
  const enabled = el => el.isConnected && !el.matches(":disabled") && !el.closest("[inert],[aria-disabled=true]") &&
    (!scope || scope.isConnected && el !== scope && scope.contains(el))
  if (!enabled(this) || alias && (!enabled(alias) || alias !== this && document.getElementById(alias.getAttribute("aria-controls")) !== this)) {
    return "unavailable"
  }
  if (!this.matches("input[type=file]")) return "picker"
  if (this.webkitdirectory) return "unavailable"
  return this.multiple ? "multiple" : "single"
}

function dropInput() {
  const input = document.createElement("input")
  input.type = "file"
  input.multiple = true
  return input
}

function fileList() {
  return Array.from(this.files, file => ({ name: file.name, bytes: file.size }))
}

// The detached CDP staging input has no page listeners. Check the approved
// live target and deliver its files within the same isolated JavaScript turn.
function deliverFiles(staging, alias, scope, drop, deadline) {
  const available = el => el.isConnected && !el.matches(":disabled") && !el.closest("[inert],[aria-disabled=true]") &&
    (!scope || scope.isConnected && el !== scope && scope.contains(el))
  if (Date.now() >= deadline || !available(this) ||
      alias && (!available(alias) || alias !== this && document.getElementById(alias.getAttribute("aria-controls")) !== this)) {
    return "unavailable"
  }
  if (!drop && (!this.matches("input[type=file]") || this.webkitdirectory)) return "unavailable"
  if (!drop && !this.multiple && staging.files.length > 1) return "multiple"
  const dataTransfer = new DataTransfer()
  for (const file of staging.files) dataTransfer.items.add(file)
  if (drop) {
    for (const type of ["dragenter", "dragover", "drop"]) {
      this.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, composed: true, dataTransfer }))
    }
  } else {
    this.files = dataTransfer.files
    this.dispatchEvent(new Event("input", { bubbles: true, composed: true }))
    this.dispatchEvent(new Event("change", { bubbles: true }))
  }
  return "attached"
}

const send = (source, method, params = {}) => chrome.debugger.sendCommand(source, method, params)

// Each tab's existing debugger attachment also owns its flattened iframe
// sessions. Retain them until that attachment ends, including across uploads.
const frameTabs = new Map()
const iframeAttach = {
  autoAttach: true, waitForDebuggerOnStart: false, flatten: true,
  filter: [{ type: "iframe" }, { exclude: true }],
}

export function forgetUploadFrames(tabId) {
  const state = frameTabs.get(tabId)
  if (!state) return
  chrome.debugger.onEvent.removeListener(state.onEvent)
  frameTabs.delete(tabId)
}

function watchFrames(tabId) {
  const existing = frameTabs.get(tabId)
  if (existing) return existing
  const root = { tabId }
  const sessions = new Map([[undefined, root]])
  const pending = new Set()
  function onEvent(source, method, params) {
    if (source.tabId !== tabId || !sessions.has(source.sessionId)) return
    if (method === "Target.attachedToTarget" && params.targetInfo.type === "iframe") {
      const child = { tabId, sessionId: params.sessionId }
      sessions.set(child.sessionId, child)
      const ready = send(child, "Target.setAutoAttach", iframeAttach).catch(() => {}).finally(() => pending.delete(ready))
      pending.add(ready)
    }
    if (method === "Target.detachedFromTarget") sessions.delete(params.sessionId)
  }
  chrome.debugger.onEvent.addListener(onEvent)
  const state = { onEvent, sessions, pending, ready: send(root, "Target.setAutoAttach", iframeAttach) }
  frameTabs.set(tabId, state)
  return state
}

async function withFrames(tabId, group, action) {
  const flat = Number(/Chrome\/(\d+)/.exec(navigator.userAgent)?.[1]) >= 125
  const state = flat ? watchFrames(tabId) : { sessions: new Map([[undefined, { tabId }]]), pending: new Set() }
  try {
    await state.ready
  } catch (error) {
    forgetUploadFrames(tabId)
    throw error
  }
  while (state.pending.size) await Promise.all(state.pending)
  const frames = new Map()
  const add = (source, tree) => {
    frames.set(tree.frame.id, { source, id: tree.frame.id, group })
    for (const child of tree.childFrames || []) add(source, child)
  }
  const sources = [...state.sessions.values()]
  for (const source of sources) {
    const { frameTree } = await send(source, "Page.getFrameTree")
    add(source, frameTree)
  }
  try {
    return await action([...frames.values()])
  } finally {
    await Promise.all(sources.map(source =>
      send(source, "Runtime.releaseObjectGroup", { objectGroup: group }).catch(() => {})))
  }
}

async function evalInFrame(frame, expression) {
  if (!frame.context) {
    const { executionContextId } = await send(frame.source, "Page.createIsolatedWorld", { frameId: frame.id, worldName: "clawdline-upload" })
    frame.context = executionContextId
  }
  const result = await send(frame.source, "Runtime.evaluate", { expression, contextId: frame.context, objectGroup: frame.group })
  if (result.exceptionDetails) throw new Error(rejected)
  return result.result
}

async function callOn(frame, objectId, fn, args = [], { userGesture = false, returnByValue = true } = {}) {
  const result = await send(frame.source, "Runtime.callFunctionOn", {
    objectId, functionDeclaration: fn.toString(), arguments: args, userGesture, returnByValue, objectGroup: frame.group,
  })
  if (result.exceptionDetails) throw new Error(rejected)
  return returnByValue ? result.result.value : result.result.objectId
}

const argument = objectId => objectId ? { objectId } : { value: null }

async function findTarget(frames, args) {
  const matches = []
  let scopes = 0
  let blocked = false
  const expression = `(() => {
    const pageLabels = ${pageLabels.toString()}
    return (${uploadTarget.toString()})(${JSON.stringify({label: args.label, within: args.within, drop: args.drop, picker: args.picker})})
  })()`
  for (const frame of frames) {
    const answer = await evalInFrame(frame, expression)
    const { result } = await send(frame.source, "Runtime.getProperties", { objectId: answer.objectId, ownProperties: true })
    const fields = Object.fromEntries(result.map(({ name, value }) => [name, value]))
    const status = fields.status?.value
    scopes += fields.scopes.value
    if (status === "ambiguous" || scopes > 1) throw new Error(ambiguous)
    blocked ||= status === "unavailable"
    if (status === "matched") {
      matches.push({ frame, target: fields.target.objectId, alias: fields.alias.objectId, scope: fields.scope?.objectId })
    }
  }
  if (matches.length > 1) throw new Error(ambiguous)
  if (blocked) throw new Error(unavailable)
  if (!matches.length) throw new Error(missing)
  return matches[0]
}

async function interceptPicker(frame, button, scope, deadline) {
  let listener, timer, activating = false
  const opened = new Promise(resolve => {
    listener = (source, method, params) => {
      if (activating && method === "Page.fileChooserOpened" && source.tabId === frame.source.tabId &&
          source.sessionId === frame.source.sessionId && params.frameId === frame.id) resolve(params.backendNodeId)
    }
    timer = setTimeout(() => resolve(null), Math.max(0, deadline - Date.now()))
  })
  chrome.debugger.onEvent.addListener(listener)
  try {
    await send(frame.source, "Page.enable")
    await send(frame.source, "Page.setInterceptFileChooserDialog", { enabled: true })
    activating = true
    const clicked = await callOn(frame, button, function (scope, deadline) {
      if (Date.now() >= deadline || !this.isConnected || this.matches(":disabled") ||
          this.closest("[inert],[aria-disabled=true]") || this.form && (this.type === "submit" || this.type === "reset") ||
          scope && (!scope.isConnected || this === scope || !scope.contains(this))) return false
      this.click()
      return true
    }, [argument(scope), { value: deadline }], { userGesture: true })
    if (!clicked) throw new Error(unavailable)
    const backendNodeId = await opened
    if (!backendNodeId) throw new Error(unavailable)
    const { object } = await send(frame.source, "DOM.resolveNode", { backendNodeId, executionContextId: frame.context, objectGroup: frame.group })
    return object.objectId
  } finally {
    clearTimeout(timer)
    chrome.debugger.onEvent.removeListener(listener)
    await send(frame.source, "Page.setInterceptFileChooserDialog", { enabled: false }).catch(() => {})
    await send(frame.source, "Page.disable").catch(() => {})
  }
}

async function stageFiles(frame, files, deadline) {
  const { objectId } = await evalInFrame(frame, `(${dropInput.toString()})()`)
  if (Date.now() >= deadline) throw new Error(rejected)
  await send(frame.source, "DOM.setFileInputFiles", { objectId, files: files.map(file => file.path) })
  const actual = await callOn(frame, objectId, fileList)
  if (actual.length !== files.length || actual.some((file, i) => file.name !== files[i].name || file.bytes !== files[i].bytes)) {
    throw new Error(rejected)
  }
  return { objectId, actual }
}

export async function uploadFiles(tab, args, deadline, commandId) {
  try {
    if (!(await chrome.extension.isAllowedFileSchemeAccess())) throw new Error(permission)
    if (Date.now() >= deadline) throw new Error("browser_cancelled")
    return await withFrames(tab, commandId, async frames => {
      const { frame, target, scope, alias } = await findTarget(frames, args)
      let destination = target
      let related = alias
      if (!args.drop) {
        const kind = await callOn(frame, target, describeInput, [argument(alias), argument(scope)])
        if (kind === "unavailable") throw new Error(unavailable)
        if (kind === "picker") {
          if (!args.picker) throw new Error(unavailable)
          destination = await interceptPicker(frame, target, scope, deadline)
          related = null
        }
      }
      const { objectId, actual: files } = await stageFiles(frame, args.files, deadline)
      const delivered = await callOn(frame, destination, deliverFiles, [
        argument(objectId), argument(related), argument(scope), { value: Boolean(args.drop) }, { value: deadline },
      ])
      if (delivered === "multiple") throw new Error(multiple)
      if (delivered !== "attached") throw new Error(unavailable)
      return { tab, value: { tab, attached: true, files, bytes: files.reduce((total, file) => total + file.bytes, 0) } }
    })
  } catch (error) {
    if ([unavailable, rejected, missing, ambiguous, multiple, permission, "browser_cancelled"].includes(error.message)) throw error
    if (/^not allowed\.?$/i.test(error.message)) throw new Error(permission)
    throw new Error(rejected)
  }
}
