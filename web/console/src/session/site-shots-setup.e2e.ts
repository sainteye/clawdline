// The setup guide's pictures. The four wizard pages are the setup capture page
// (`src/setup/capture.tsx`: the real wizard components with sample data, its
// QR carrying a link that pairs nothing), bundled here with esbuild; `entry` is
// the built console on a new machine against a stand-in daemon, with the
// "Setup 0/3" chip that opens the wizard. `tools/site-shots.sh` runs this once
// per language; docs/site-shots.md is the whole of it.
import { test, before, after } from "node:test"
import assert from "node:assert/strict"
import { createServer, type Server } from "node:http"
import { existsSync, readFileSync } from "node:fs"
import { basename, dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import { SITE_LANG, takes } from "./site-shots.ts"
import { Chrome, capture, dist, json, serveConsole, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("setup")
const consoleRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../..")
/** The pictures' wall clock, so the QR's expiry is the same on every run. */
const NOW = "2026-12-04T10:21:34+08:00"
const now = Math.floor(Date.parse(NOW) / 1000)

const snapshot = () => ({
  at: Date.now(),
  scan: { complete: true, completed: { complete: true, sequence: 1 }, emptyAuthoritative: true, epoch: 1, generation: 1, provenance: "fixture" },
  sessions: [],
})

let files = new Map<string, [Uint8Array | string, string]>()
const PAGE = `<!doctype html><html lang="en" dir="ltr" class="booting"><head><meta charset="utf-8"><meta name="color-scheme" content="dark">
<link rel="stylesheet" href="/setup-capture.css"><style>body{margin:0;min-height:100vh;background:#0e0e11;color:#e8e6e3;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif}.setup-dialog:focus,.setup-dialog:focus-visible{outline:none}</style>
</head><body><div id="root"></div><script type="module" src="/setup-capture.js"></script></body></html>`

function daemon(): Server {
  return createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://fixture")
    const path = url.pathname
    // The wizard capture page and what it loads.
    if (path === "/setup-capture.html") { res.writeHead(200, { "content-type": "text/html; charset=utf-8" }); return res.end(PAGE) }
    const file = files.get(path)
    if (file) { res.writeHead(200, { "content-type": file[1] }); return res.end(file[0]) }
    if (path.startsWith("/catalogs/") && path.endsWith(".json")) { const f = join(dist, "catalogs", basename(path)); if (existsSync(f)) { res.writeHead(200, { "content-type": "application/json" }); return res.end(readFileSync(f)) } }
    // A new machine for the console: no Sessions, Cloud not connected, nothing set up yet.
    if (path === "/v1/health") return json(res, 200, { ok: true, authed: true, local_owner: true, version: "site", api_level: 99 })
    if (path === "/v1/sessions") return json(res, 200, snapshot())
    if (path === "/v1/events") {
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" })
      res.write("event: sessions\ndata: " + JSON.stringify(snapshot()) + "\n\n")
      return
    }
    if (path === "/v1/settings/browser") return json(res, 200, {})
    if (path === "/v1/diagnostics") return json(res, 200, { platform: { os: "darwin" } })
    if (path === "/v1/cloud/status") return json(res, 200, { enabled: false, terminal_direct: false, configured: false, state: "off", connects: 0, reconnects: 0,
      published: 0, acked: 0, publish_errors: 0, inbound_total: 0, answered: 0, refused: 0, queue_refused: 0, queue_unanswered: 0, roster_readable: true, devices: [] })
    if (path === "/v1/places") return json(res, 200, { places: [], assistants: [{ id: "claude", label: "Claude Code" }, { id: "codex", label: "Codex" }] })
    if (path === "/v1/provider-quotas") return json(res, 200, { at: now, updating: false, providers: [
      { id: "claude", label: "Claude", source: "cli", stale: false, observed_at: now - 40, windows: [{ name: "7d", used_percent: 3, resets_at: now + 6 * 86400 }] }] })
    if (path === "/v1/orchestrator/tasks") return json(res, 200, { at: Date.now(), tasks: [] })
    if (path === "/v1/orchestrator/schedules") return json(res, 200, { at: Date.now(), schedules: [] })
    serveConsole(req, res, path)
  })
}

let server: Server, chrome: Chrome, origin: string
before(async () => {
  if (SKIP) return
  assert.ok(existsSync(join(dist, "index.html")), "build the console first")
  const bundle = await build({ entryPoints: [join(consoleRoot, "src/setup/capture.tsx")], outfile: "setup-capture.js", bundle: true, write: false, format: "esm",
    platform: "browser", jsx: "automatic", loader: { ".woff2": "file", ".svg": "file", ".png": "file", ".webp": "file" }, define: { "process.env.NODE_ENV": '"production"' }, logLevel: "silent" })
  files = new Map(bundle.outputFiles.map((f) => ["/" + basename(f.path), [f.contents, f.path.endsWith(".css") ? "text/css" : f.path.endsWith(".js") ? "text/javascript" : "application/octet-stream"]]))
  server = daemon(); await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start()
})
after(async () => {
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

const WIZARD = { "setup-wizard-app": "app", "setup-wizard-browser": "browser", "setup-wizard-phone-apple": "phone-apple", "setup-wizard-phone-android": "phone-android" } as const

for (const [scene, screen] of Object.entries(WIZARD) as [keyof typeof WIZARD, string][]) {
  test(`site shot: setup guide, the ${screen} page`, { skip: SKIP }, async () => {
    // 1360 × 1200, as the guide's pictures: a 680 × 600 window at 2×.
    const page: Page = await chrome.open({ width: 680, height: 600, scale: 2, now: NOW })
    try {
      await page.goto(origin + `/setup-capture.html?screen=${screen}&lang=${SITE_LANG}`)
      await page.until(`!!document.querySelector('dialog.setup-dialog[open], .setup-dialog') && !document.documentElement.classList.contains('booting')`)
      await sleep(700)
      await page.run(`document.activeElement?.blur?.()`)
      await capture(page, scene)
    } finally { await page.close() }
  })
}

test("site shot: setup guide, where it starts on a new machine", { skip: SKIP }, async () => {
  // 2560 × 1346, as the guide's picture: a 1280 × 673 window at 2×.
  const page: Page = await chrome.open({ width: 1280, height: 673, scale: 2, now: NOW,
    init: "try{localStorage.clear();localStorage.setItem('clawdline.first-session-tour','done');delete window.PushManager}catch{}" })
  try {
    await page.goto(origin + "/")
    await page.until(`!!document.querySelector('.setup-chip[data-kind="progress"]') && !!document.querySelector('#list-empty:not([hidden])')`, 10_000)
    // A machine this new opens the wizard by itself; the picture is the chip that opens it, so it is closed.
    await sleep(600)
    if (await page.run(`!!document.querySelector('dialog[open] .setup-x')`)) await page.click("dialog[open] .setup-x")
    await page.until(`!document.querySelector('dialog[open]')`)
    await sleep(900)
    await page.run(`document.activeElement?.blur?.()`)
    await capture(page, "setup-entry", { forbid: ["not_found"] })
  } finally { await page.close() }
})
