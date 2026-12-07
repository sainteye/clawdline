import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React, { StrictMode, act } from "react"
import { createRoot } from "react-dom/client"
import type { SessionRow } from "@clawdline/contract"

function makeContainer() {
  const listeners = new Map<string, Set<(...args: unknown[]) => void>>()
  const node: Record<string, unknown> = {
    nodeType: 1,
    tagName: "DIV",
    nodeName: "DIV",
    namespaceURI: "http://www.w3.org/1999/xhtml",
    childNodes: [],
    style: {},
    ownerDocument: null,
    addEventListener(type: string, fn: (...args: unknown[]) => void) {
      if (!listeners.has(type)) listeners.set(type, new Set())
      listeners.get(type)!.add(fn)
    },
    removeEventListener(type: string, fn: (...args: unknown[]) => void) {
      listeners.get(type)?.delete(fn)
    },
    appendChild(child: Record<string, unknown>) {
      ;(this.childNodes as unknown[]).push(child)
      child.parentNode = this
      return child
    },
    removeChild(child: Record<string, unknown>) {
      const list = this.childNodes as unknown[]
      const i = list.indexOf(child)
      if (i >= 0) list.splice(i, 1)
      child.parentNode = null
      return child
    },
  }
  const doc = {
    nodeType: 9,
    createElement: () => makeContainer(),
    createTextNode: (text: string) => ({ nodeType: 3, nodeValue: text, parentNode: null }),
    getElementById: () => null,
    querySelector: () => null,
    querySelectorAll: () => [],
    documentElement: node,
    body: node,
    activeElement: null,
    addEventListener() {},
    removeEventListener() {},
  }
  node.ownerDocument = doc
  return { container: node as unknown as Element, doc }
}

test("usePermissionTarget clears permanently when execution_generation drops to undefined and returns under StrictMode", async () => {
  const prevAct = (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT
  const prevDoc = (globalThis as Record<string, unknown>).document
  const prevWin = (globalThis as Record<string, unknown>).window
  const prevLoc = (globalThis as Record<string, unknown>).location
  const prevEl = (globalThis as Record<string, unknown>).HTMLElement
  const prevIframe = (globalThis as Record<string, unknown>).HTMLIFrameElement
  const origSetInterval = globalThis.setInterval
  const intervals = new Set<ReturnType<typeof setInterval>>()
  globalThis.setInterval = ((...args: Parameters<typeof setInterval>) => {
    const id = origSetInterval(...args)
    intervals.add(id)
    id.unref?.()
    return id
  }) as typeof setInterval
  const { container, doc } = makeContainer()
  ;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
  ;(globalThis as Record<string, unknown>).document = doc
  ;(globalThis as Record<string, unknown>).window = globalThis
  if (!prevEl) (globalThis as Record<string, unknown>).HTMLElement = class {}
  if (!prevIframe) (globalThis as Record<string, unknown>).HTMLIFrameElement = class {}
  if (!prevLoc) {
    ;(globalThis as Record<string, unknown>).location = { origin: "http://127.0.0.1:7727", pathname: "/", search: "", hash: "" }
  }

  try {
    const { outputFiles } = await build({
      stdin: {
        contents: 'export { usePermissionTarget } from "./Waiting.tsx"',
        resolveDir: fileURLToPath(new URL(".", import.meta.url)),
        loader: "ts",
      },
      bundle: true,
      platform: "node",
      format: "cjs",
      packages: "external",
      write: false,
      jsx: "automatic",
      loader: { ".css": "empty" },
    })
    const compiled = { exports: {} as { usePermissionTarget: typeof import("./Waiting").usePermissionTarget } }
    new Function("require", "module", "exports", outputFiles[0].text)(
      createRequire(import.meta.url),
      compiled,
      compiled.exports,
    )

    const makeRow = (id: string, gen?: number) =>
      ({ id, execution_generation: gen }) as unknown as SessionRow

    let latest!: ReturnType<typeof compiled.exports.usePermissionTarget>
    function Harness({ row }: { row: SessionRow | null }) {
      latest = compiled.exports.usePermissionTarget(row)
      return null
    }

    const root = createRoot(container)
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { row: makeRow("s1", 1) })))
    })
    assert.equal(latest.target, null)

    await act(async () => {
      latest.open()
    })
    assert.notEqual(latest.target, null)

    // Same row temporarily loses execution_generation (e.g. partial snapshot).
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { row: makeRow("s1", undefined) })))
    })
    assert.equal(latest.target, null)

    // Same row regains the earlier generation: dialog must NOT silently reopen.
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { row: makeRow("s1", 1) })))
    })
    assert.equal(latest.target, null)

    // Switching to another session and back also keeps the dialog closed.
    await act(async () => {
      latest.open()
    })
    assert.notEqual(latest.target, null)
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { row: makeRow("s2", 1) })))
    })
    assert.equal(latest.target, null)
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { row: makeRow("s1", 1) })))
    })
    assert.equal(latest.target, null)

    await act(async () => {
      root.unmount()
    })
  } finally {
    for (const id of intervals) clearInterval(id)
    globalThis.setInterval = origSetInterval
    ;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = prevAct
    if (prevDoc === undefined) delete (globalThis as Record<string, unknown>).document
    else (globalThis as Record<string, unknown>).document = prevDoc
    if (prevWin === undefined) delete (globalThis as Record<string, unknown>).window
    else (globalThis as Record<string, unknown>).window = prevWin
    if (prevLoc === undefined) delete (globalThis as Record<string, unknown>).location
    else (globalThis as Record<string, unknown>).location = prevLoc
    if (prevEl === undefined) delete (globalThis as Record<string, unknown>).HTMLElement
    else (globalThis as Record<string, unknown>).HTMLElement = prevEl
    if (prevIframe === undefined) delete (globalThis as Record<string, unknown>).HTMLIFrameElement
    else (globalThis as Record<string, unknown>).HTMLIFrameElement = prevIframe
  }
})
