import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import test from "node:test"
import vm from "node:vm"
import {
  bindServiceWorkerNavigation,
  navigateFromNotification,
  notificationAddress,
} from "./navigation.ts"

test("a worker tap navigates only to this console's own Session or Bot address", () => {
  const here = "https://app.example.com/#all-machines"
  assert.equal(
    notificationAddress("/#session=%2514&machine=mac_1&generation=0123456789abcdef0123456789abcdef", here),
    "https://app.example.com/#session=%2514&machine=mac_1&generation=0123456789abcdef0123456789abcdef",
  )
  assert.equal(
    notificationAddress("/#bot=lead&conversation=chat-1&machine=mac_1&message=m1", here),
    "https://app.example.com/#bot=lead&conversation=chat-1&machine=mac_1&message=m1",
  )
  assert.equal(notificationAddress("https://other.example.com/#session=x", here), null)
  assert.equal(notificationAddress("/other/#session=x", here), null)
  assert.equal(notificationAddress("javascript:alert(1)", here), null)
})

test("repeated tap on the exact same Bot URL dispatches in-place instead of a no-op assign", () => {
  const same = "https://app.example.com/#bot=lead&conversation=chat-1&machine=mac_1&message=m1"
  const assigned: string[] = []
  const inPlace: string[] = []
  const ok = navigateFromNotification(
    "/#bot=lead&conversation=chat-1&machine=mac_1&message=m1",
    { location: { href: same, assign: (url) => assigned.push(String(url)) } },
    (hash) => inPlace.push(hash),
  )
  assert.equal(ok, true)
  assert.deepEqual(assigned, [])
  assert.deepEqual(inPlace, ["#bot=lead&conversation=chat-1&machine=mac_1&message=m1"])
})

test("a Bot notification while Bots already owns history replaces in place and keeps paView state", () => {
  const state = { paView: "view-1", paBot: '["mac_1","other"]', paDepth: 2 }
  const assigned: string[] = []
  const replaced: { state: unknown; url: string }[] = []
  const inPlace: string[] = []
  const ok = navigateFromNotification(
    "/#bot=lead&conversation=chat-1&machine=mac_1&decision=d1",
    {
      location: { href: "https://app.example.com/#session=%2514", assign: (url) => assigned.push(String(url)) },
      history: {
        state,
        replaceState(nextState, _unused, url) {
          replaced.push({ state: nextState, url: String(url) })
        },
      },
    },
    (hash) => inPlace.push(hash),
  )
  assert.equal(ok, true)
  assert.deepEqual(assigned, [])
  assert.deepEqual(replaced, [{ state, url: "https://app.example.com/#bot=lead&conversation=chat-1&machine=mac_1&decision=d1" }])
  assert.deepEqual(inPlace, ["#bot=lead&conversation=chat-1&machine=mac_1&decision=d1"])
})

test("a Session notification while Bots owns history still assigns normally", () => {
  const assigned: string[] = []
  const inPlace: string[] = []
  const ok = navigateFromNotification(
    "/#session=%2514",
    {
      location: { href: "https://app.example.com/#bot=lead&conversation=c", assign: (url) => assigned.push(String(url)) },
      history: { state: { paView: "view-1", paDepth: 1 }, replaceState() { assert.fail("should not replaceState for session") } },
    },
    (hash) => inPlace.push(hash),
  )
  assert.equal(ok, true)
  assert.deepEqual(assigned, ["https://app.example.com/#session=%2514"])
  assert.deepEqual(inPlace, [])
})

test("ref-counted service worker binding delivers once across CloudGate + App and cleans up", () => {
  const listeners = new Set<(event: MessageEvent) => void>()
  const worker = {
    addEventListener(type: string, fn: EventListenerOrEventListenerObject) {
      if (type === "message" && typeof fn === "function") listeners.add(fn as (event: MessageEvent) => void)
    },
    removeEventListener(type: string, fn: EventListenerOrEventListenerObject) {
      if (type === "message" && typeof fn === "function") listeners.delete(fn as (event: MessageEvent) => void)
    },
  }
  const previousLocation = globalThis.location
  const previousHistory = globalThis.history
  const same = "https://app.example.com/#bot=lead&conversation=c&machine=m1"
  Object.defineProperty(globalThis, "location", { value: { href: same, assign() {} }, configurable: true })
  Object.defineProperty(globalThis, "history", { value: { state: null, replaceState() {} }, configurable: true })
  try {
    const received: string[] = []
    const stopA = bindServiceWorkerNavigation(worker as unknown as ServiceWorkerContainer, (hash) => received.push(hash))
    const stopB = bindServiceWorkerNavigation(worker as unknown as ServiceWorkerContainer, (hash) => received.push(hash))
    assert.equal(listeners.size, 1)
    for (const fn of listeners) fn({ data: { type: "navigate", url: "/#bot=lead&conversation=c&machine=m1" } } as MessageEvent)
    assert.deepEqual(received, ["#bot=lead&conversation=c&machine=m1"])
    stopA()
    assert.equal(listeners.size, 1)
    stopB()
    assert.equal(listeners.size, 0)
  } finally {
    Object.defineProperty(globalThis, "location", { value: previousLocation, configurable: true })
    Object.defineProperty(globalThis, "history", { value: previousHistory, configurable: true })
  }
})

function loadServiceWorker(windows: { url: string; focused?: boolean; focus?: () => Promise<void>; postMessage?: (msg: unknown) => void }[]) {
  const handlers: Record<string, (event: unknown) => void> = {}
  const opened: string[] = []
  const self = {
    location: { origin: "https://app.clawdline.com" },
    addEventListener(name: string, fn: (event: unknown) => void) {
      handlers[name] = fn
    },
    skipWaiting() {},
    registration: { showNotification: async () => {} },
    clients: {
      claim: async () => {},
      matchAll: async () => windows,
      openWindow: async (url: string) => {
        opened.push(url)
      },
    },
    caches: { keys: async () => [], delete: async () => true },
  }
  const source = readFileSync(new URL("../../public/sw.js", import.meta.url), "utf8")
  vm.runInNewContext(source, { self, clients: self.clients, caches: self.caches, URL, Promise })
  return {
    opened,
    async click(url: string) {
      let pending: Promise<unknown> | undefined
      handlers.notificationclick({
        notification: { data: { url }, close() {} },
        waitUntil(promise: Promise<unknown>) {
          pending = promise
        },
      })
      await pending
    },
  }
}

test("sw.js skips non-console tabs like /help and targets a matching console window", async () => {
  const helpMessages: unknown[] = []
  const consoleMessages: unknown[] = []
  let focused = ""
  const sw = loadServiceWorker([
    {
      url: "https://app.clawdline.com/help/questions",
      focused: true,
      postMessage: (m) => helpMessages.push(m),
      focus: async () => {
        focused = "help"
      },
    },
    {
      url: "https://app.clawdline.com/#all-machines",
      focused: false,
      postMessage: (m) => consoleMessages.push(structuredClone(m)),
      focus: async () => {
        focused = "console"
      },
    },
  ])
  await sw.click("/#bot=lead&conversation=chat-1&machine=mac_1&message=m1")
  assert.deepEqual(helpMessages, [])
  assert.deepEqual(consoleMessages, [{ type: "navigate", url: "/#bot=lead&conversation=chat-1&machine=mac_1&message=m1" }])
  assert.equal(focused, "console")
  assert.deepEqual(sw.opened, [])
})

test("sw.js opens a new window when only non-console tabs are open", async () => {
  const helpMessages: unknown[] = []
  const sw = loadServiceWorker([
    {
      url: "https://app.clawdline.com/help/questions",
      focused: true,
      postMessage: (m) => helpMessages.push(m),
      focus: async () => {},
    },
  ])
  await sw.click("/#bot=lead&conversation=chat-1&machine=mac_1")
  assert.deepEqual(helpMessages, [])
  assert.deepEqual(sw.opened, ["/#bot=lead&conversation=chat-1&machine=mac_1"])
})

test("sw.js prefers the focused console tab when multiple console tabs exist", async () => {
  const first: unknown[] = []
  const second: unknown[] = []
  const sw = loadServiceWorker([
    { url: "https://app.clawdline.com/#page=sessions", focused: false, postMessage: (m) => first.push(structuredClone(m)), focus: async () => {} },
    { url: "https://app.clawdline.com/#all-machines", focused: true, postMessage: (m) => second.push(structuredClone(m)), focus: async () => {} },
  ])
  await sw.click("/#bot=lead&conversation=chat-1")
  assert.deepEqual(first, [])
  assert.deepEqual(second, [{ type: "navigate", url: "/#bot=lead&conversation=chat-1" }])
})
