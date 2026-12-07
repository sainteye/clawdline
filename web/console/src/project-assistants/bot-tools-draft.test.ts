import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import React, { StrictMode, act } from "react"
import { createRoot } from "react-dom/client"
import type * as W from "@clawdline/contract"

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

test("useBotToolsDraft drops local edits permanently when saved tools move A -> B -> A under StrictMode", async () => {
  const prevAct = (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT
  const prevDoc = (globalThis as Record<string, unknown>).document
  const prevWin = (globalThis as Record<string, unknown>).window
  const prevEl = (globalThis as Record<string, unknown>).HTMLElement
  const prevIframe = (globalThis as Record<string, unknown>).HTMLIFrameElement
  const { container, doc } = makeContainer()
  ;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true
  ;(globalThis as Record<string, unknown>).document = doc
  ;(globalThis as Record<string, unknown>).window = globalThis
  if (!prevEl) (globalThis as Record<string, unknown>).HTMLElement = class {}
  if (!prevIframe) (globalThis as Record<string, unknown>).HTMLIFrameElement = class {}

  try {
    const { outputFiles } = await build({
      stdin: {
        contents: 'export { useBotToolsDraft } from "./BotToolsSettings.tsx"',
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
    const compiled = { exports: {} as { useBotToolsDraft: typeof import("./BotToolsSettings").useBotToolsDraft } }
    new Function("require", "module", "exports", outputFiles[0].text)(
      createRequire(import.meta.url),
      compiled,
      compiled.exports,
    )

    const botWithTools = (tools: string[]) => ({ tools }) as unknown as W.ProjectAssistantBot
    let latest!: ReturnType<typeof compiled.exports.useBotToolsDraft>
    function Harness({ original }: { original: W.ProjectAssistantBot }) {
      latest = compiled.exports.useBotToolsDraft(original)
      return null
    }

    const root = createRoot(container)
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { original: botWithTools([]) })))
    })
    assert.deepEqual(latest.tools, [])
    assert.equal(latest.changed, false)
    assert.deepEqual(latest.patch, {})

    // Person turns on discovery locally.
    await act(async () => {
      latest.set("discovery", true)
    })
    assert.deepEqual(latest.tools, ["discovery"])
    assert.equal(latest.changed, true)
    assert.deepEqual(latest.patch, { tools: ["discovery"] })

    // Server updates to ["discovery"] (e.g. conflict reload).
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { original: botWithTools(["discovery"]) })))
    })
    assert.deepEqual(latest.tools, ["discovery"])
    assert.equal(latest.changed, false)
    assert.deepEqual(latest.patch, {})

    // Server reverts back to []: the earlier local edit must stay discarded, not resurrect.
    await act(async () => {
      root.render(React.createElement(StrictMode, null, React.createElement(Harness, { original: botWithTools([]) })))
    })
    assert.deepEqual(latest.tools, [])
    assert.equal(latest.changed, false)
    assert.deepEqual(latest.patch, {})

    await act(async () => {
      root.unmount()
    })
  } finally {
    ;(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = prevAct
    if (prevDoc === undefined) delete (globalThis as Record<string, unknown>).document
    else (globalThis as Record<string, unknown>).document = prevDoc
    if (prevWin === undefined) delete (globalThis as Record<string, unknown>).window
    else (globalThis as Record<string, unknown>).window = prevWin
    if (prevEl === undefined) delete (globalThis as Record<string, unknown>).HTMLElement
    else (globalThis as Record<string, unknown>).HTMLElement = prevEl
    if (prevIframe === undefined) delete (globalThis as Record<string, unknown>).HTMLIFrameElement
    else (globalThis as Record<string, unknown>).HTMLIFrameElement = prevIframe
  }
})
