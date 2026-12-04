// The Cloud guide's two Settings pictures, photographed from the built console
// against a stand-in daemon: this machine connected to Cloud, and the pairing
// QR a phone scans. The QR encodes an invented link that pairs nothing. The
// pairing guide's machine-side pictures (`pairing` group) come from the same
// stand-in: connecting the machine, pasting a browser's code, this device's
// notifications, and the whole Remote area with its QR.
// `tools/site-shots.sh` runs this once per language; docs/site-shots.md is the
// whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type Server } from "node:http"
import { existsSync } from "node:fs"
import { join } from "node:path"
import { takes } from "./site-shots.ts"
import { Chrome, capture, dist, json, serveConsole, sleep, type Page } from "./site-shots-harness.ts"

const SKIP_CLOUD = !takes("cloud")
const SKIP_PAIRING = !takes("pairing")
const SKIP = SKIP_CLOUD && SKIP_PAIRING
/** The pictures' wall clock, so the QR's countdown and expiry read the same on every run. */
const NOW = "2026-12-04T10:21:34+08:00"
const now = Math.floor(Date.parse(NOW) / 1000)
/** A pairing link nobody can use: the invitation and its secret are spelled out as an example. */
export const INVENTED_PAIRING_LINK = "https://app.clawdline.com/pair#invitation=example-not-a-real-invitation&secret=example-pairs-nothing-0000000000000000000000000000000000000000"
const snapshot = () => ({
  at: Date.now(),
  scan: { complete: true, completed: { complete: true, sequence: 1 }, emptyAuthoritative: true, epoch: 1, generation: 1, provenance: "fixture" },
  sessions: [],
})

const unknown = new Set<string>()
function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    if (path === "/v1/health") return json(res, 200, { ok: true, authed: true, version: "site", api_level: 99 })
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      return
    }
    if (path === "/v1/push/key") return json(res, 200, { key: "BExampleNotARealApplicationServerKey0000000000000000000000000000000000000000000000000" })
    if (path === "/v1/settings/notifications") return json(res, 200, {})
    // The Remote area's left half reads this machine's own settings: viewing over the network is off.
    if (path === "/v1/settings/browser") return json(res, 200, { remote: false })
    if (path === "/v1/provider-quotas") return json(res, 200, { at: now, updating: false, providers: [
      { id: "claude", label: "Claude", source: "cli", stale: false, observed_at: now - 40, windows: [{ name: "7d", used_percent: 12, resets_at: now + 4 * 86400 }] }] })
    if (path === "/v1/cloud/login") return json(res, 200, { phase: "complete" })
    if (path.startsWith("/v1/") && path !== "/v1/strings") unknown.add(req.method + " " + path)
    serveConsole(req, res, path)
  })
}

let server: Server, chrome: Chrome, origin: string
before(async () => {
  if (SKIP) return
  assert.ok(existsSync(join(dist, "index.html")), "build the console first")
  server = daemon(); await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start()
})
after(async () => {
  if (unknown.size) console.log("site-shots cloud: unanswered " + [...unknown].join(", "))
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

/**
 * The macOS app's local pairing bridge, as Settings sees it inside the app's
 * window: this machine is connected to Cloud and may draw a pairing QR. The
 * invitation it answers carries the invented link above.
 */
const nativeBridge = (connected = true) => `(() => {
  const machine = { ok: true, machine_id: "machine-example", machine_name: ${JSON.stringify("studio")}, native_setup: true, configured: ${connected}, enabled: ${connected},
    state: ${connected ? '"connected"' : '"off"'}, fingerprint: "EXAM-PLE0-0000-0000", pairing_invitation: true }
  const pairing = { phase: "waiting", invitation_id: "invitation-example", link: ${JSON.stringify(INVENTED_PAIRING_LINK)},
    expires_at: Math.floor(Date.now() / 1000) + 9 * 60 + 23, machine_fingerprint: "EXAM-PLE0-0000-0000" }
  window.webkit = { messageHandlers: { clawdlinePairLocal: { postMessage: async (body) => {
    if (body.kind === "status" || body.kind === "connection-status") return machine
    if (body.kind === "invitation" || body.kind === "invitation-status") return { ...machine, pairing }
    return { ok: false, error: "not_in_the_picture" }
  } } } }
})()`

/**
 * This browser already subscribed to notifications: the daemon remembered its
 * id and the browser still holds an (invented) subscription.
 */
const SUBSCRIBED = `try { localStorage.setItem("clawdline.push", "device-example")
  PushManager.prototype.getSubscription = async function () { return { endpoint: "https://push.example.invalid/not-a-real-endpoint", unsubscribe: async () => true, toJSON: () => ({}) } } } catch {}`

async function settings(options: { connected?: boolean; section?: string; viewport?: { width: number; height: number; scale: number } } = {}): Promise<Page> {
  const viewport = options.viewport ?? { width: 1280, height: 1400, scale: 2 }
  const page = await chrome.open({ ...viewport, now: NOW,
    init: "try{localStorage.clear();localStorage.setItem('clawdline.first-session-tour','done')}catch{};" + nativeBridge(options.connected ?? true) + ";" + SUBSCRIBED })
  await page.goto(origin + "/#page=settings&section=" + (options.section ?? "remote"))
  return page
}

/** Where the Remote area's pairing column is, in CSS pixels. */
const column = (page: Page) => page.run(`(() => { const r = document.querySelector('.cloud-local-setup').getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)

test("site shot: Cloud, this machine connected", { skip: SKIP_CLOUD }, async () => {
  const page = await settings()
  try {
    await page.until(`!!document.querySelector('.cloud-local-setup details') && document.querySelector('.cloud-local-setup').textContent.includes("studio")`)
    // The pairing methods unfolded, so the picture ends on the button that draws the QR.
    await page.run(`document.querySelector('.cloud-local-setup details').open = true`)
    await page.until(`!!document.querySelector('.settings-browser-pairing button.go.chip')`)
    await sleep(600)
    const box = await column(page)
    // 909 × 730 at 2×, as the guide's picture was: the column with a margin.
    await capture(page, "cloud-connect", { clip: { x: box.x - 14, y: box.y - 14, width: 454.5, height: 365 }, forbid: ["not_found"] })
  } finally { await page.close() }
})

test("site shot: Cloud, the pairing QR", { skip: SKIP_CLOUD }, async () => {
  const page = await settings()
  try {
    await page.until(`!!document.querySelector('.cloud-local-setup details')`)
    await page.run(`document.querySelector('.cloud-local-setup details').open = true`)
    await page.click('.settings-browser-pairing button.go.chip')
    await page.until(`!!document.querySelector('.settings-browser-pairing .sw-qr svg')`)
    await sleep(800)
    await page.run(`document.querySelector('.settings-browser-pairing .sw-qr').scrollIntoView({ block: "start" })`)
    await sleep(300)
    const box = await page.run(`(() => { const r = document.querySelector('.settings-browser-pairing .sw-qr').getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)
    await capture(page, "cloud-pair-qr", { clip: { x: box.x - 14, y: Math.max(0, box.y - 14), width: 454.5, height: 645 }, forbid: ["not_found"] })
  } finally { await page.close() }
})

/**
 * Narrows the window until the element `sel` is `width` CSS pixels wide, so a
 * crop at the old picture's width wraps its words as the old one did.
 */
async function fit(page: Page, sel: string, width: number, height: number, scale: number) {
  let window = 1280
  for (let i = 0; i < 6; i++) {
    const now = await page.run(`document.querySelector(${JSON.stringify(sel)}).getBoundingClientRect().width`)
    if (Math.abs(now - width) < 1) break
    window = Math.round(window - (now - width) * 2)
    await page.send("Emulation.setDeviceMetricsOverride", { width: window, height, deviceScaleFactor: scale, mobile: false })
    await sleep(300)
  }
  return page.run(`(() => { const r = document.querySelector(${JSON.stringify(sel)}).getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)
}

test("site shot: pairing, connecting this machine to the account", { skip: SKIP_PAIRING }, async () => {
  const page = await settings({ connected: false, viewport: { width: 1280, height: 900, scale: 1 } })
  try {
    await page.until(`!!document.querySelector('.cloud-local-setup button.go.chip')`)
    await sleep(500)
    // 400 pixels wide at 1×, as the guide's picture: the card with a 14-pixel margin.
    const box = await fit(page, ".cloud-local-setup", 372, 900, 1)
    await capture(page, "pairing-connect", { format: "jpeg", clip: { x: box.x - 14, y: box.y - 14, width: 400, height: Math.ceil(box.height) + 28 }, forbid: ["not_found"] })
  } finally { await page.close() }
})

test("site shot: pairing, pasting a browser's code on the machine", { skip: SKIP_PAIRING }, async () => {
  const page = await settings({ viewport: { width: 1280, height: 900, scale: 1 } })
  try {
    await page.until(`!!document.querySelector('.cloud-local-setup details')`)
    await page.run(`document.querySelector('.cloud-local-setup details').open = true`)
    await page.until(`!!document.querySelector('.settings-browser-pairing details')`)
    await page.run(`document.querySelector('.settings-browser-pairing details').open = true`)
    await sleep(500)
    const box = await fit(page, ".settings-browser-pairing", 324, 900, 1)
    await capture(page, "pairing-settings", { format: "jpeg", clip: { x: box.x - 7, y: box.y - 7, width: 338, height: Math.ceil(box.height) + 14 }, forbid: ["not_found"] })
  } finally { await page.close() }
})

test("site shot: pairing, this device's notifications", { skip: SKIP_PAIRING }, async () => {
  const page = await settings({ section: "appearance", viewport: { width: 1280, height: 900, scale: 1 } })
  try {
    await page.until(`!!document.querySelector('#notification-device-state') && document.querySelector('#notification-device-state').textContent.length > 0 && !!document.querySelector('.notification-device')?.offsetParent`, 10_000)
    await sleep(800)
    const box = await page.run(`(() => { const r = document.querySelector('.notification-wrap').getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)
    console.log("notifications", JSON.stringify(box), await page.run(`document.querySelector('#notification-device-state').textContent`))
    await capture(page, "pairing-notifications", { format: "jpeg", clip: { x: box.x, y: box.y, width: 318, height: Math.ceil(box.height) }, forbid: ["not_found"] })
  } finally { await page.close() }
})

test("site shot: pairing, the whole Remote area with its QR", { skip: SKIP_PAIRING }, async () => {
  const page = await settings({ viewport: { width: 1200, height: 1450, scale: 1 } })
  try {
    await page.until(`!!document.querySelector('.cloud-local-setup details')`)
    await page.run(`document.querySelector('.cloud-local-setup details').open = true`)
    await page.click('.settings-browser-pairing button.go.chip')
    await page.until(`!!document.querySelector('.settings-browser-pairing .sw-qr svg')`)
    await sleep(800)
    await capture(page, "pairing-remote-settings", { format: "jpeg", forbid: ["not_found"] })
  } finally { await page.close() }
})
