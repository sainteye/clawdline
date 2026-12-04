// "What Bots are for": the team charter's version history and its workflow,
// photographed from the Bots window with an invented charter
// (`tools/fixtures/site-charter.tsx`, bundled here with esbuild).
// `tools/site-shots.sh` runs this once per language; docs/site-shots.md is the
// whole of it.
import { test, before, after } from "node:test"
import { createServer, type Server } from "node:http"
import { readFileSync } from "node:fs"
import { basename, dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { build } from "esbuild"
import { SITE_LANG, takes } from "./site-shots.ts"
import { Chrome, capture, sleep, type Page } from "./site-shots-harness.ts"

const SKIP = !takes("blog")
const consoleRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../..")
const NOW = "2026-11-28T21:40:00+08:00"
const PAGE = `<!doctype html><html lang="${SITE_LANG}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="stylesheet" href="/site-charter.css"><style>html,body,#fixture{margin:0;height:100%;background:#080808;color:#fafafa;font-family:-apple-system,BlinkMacSystemFont,sans-serif}#fixture{height:100dvh}.fixture-sessions,#voice-owner{display:none}</style>
</head><body><div id="fixture"></div><script type="module">import { mountSiteCharter } from "/site-charter.js"; mountSiteCharter()</script></body></html>`

let server: Server, chrome: Chrome, origin: string
before(async () => {
  if (SKIP) return
  const bundle = await build({ entryPoints: [join(consoleRoot, "tools/fixtures/site-charter.tsx")], outfile: "site-charter.js", bundle: true, write: false, format: "esm",
    platform: "browser", jsx: "automatic", loader: { ".webp": "file" }, define: { "process.env.NODE_ENV": '"production"' }, logLevel: "silent" })
  const files = new Map<string, [Uint8Array | string, string]>(bundle.outputFiles.map((f) => ["/" + basename(f.path), [f.contents, f.path.endsWith(".css") ? "text/css" : f.path.endsWith(".webp") ? "image/webp" : "text/javascript"]]))
  files.set("/", [PAGE, "text/html; charset=utf-8"])
  for (const tag of ["en", "zh-Hant"]) files.set(`/catalog/${tag}.json`, [readFileSync(join(consoleRoot, `public/catalogs/${tag}.json`)), "application/json"])
  server = createServer((req, res) => {
    const file = files.get(new URL(req.url ?? "/", "http://fixture").pathname)
    if (!file) { res.writeHead(404).end(); return }
    res.writeHead(200, { "content-type": file[1], "cache-control": "no-store" }).end(file[0])
  })
  await new Promise<void>((ok) => server.listen(0, "127.0.0.1", ok))
  const address = server.address(); origin = "http://127.0.0.1:" + (typeof address === "object" && address ? address.port : 0)
  chrome = await Chrome.start()
})
after(async () => {
  await chrome?.stop()
  server?.closeAllConnections(); await new Promise<void>((ok) => server ? server.close(() => ok()) : ok())
})

/** Opens the charter page of the Bots window. */
async function openCharter(width: number, height: number, scale = 2): Promise<Page> {
  const page = await chrome.open({ width, height, scale, now: NOW,
    init: `try{localStorage.clear();sessionStorage.clear();Object.defineProperty(navigator,"languages",{get:()=>[${JSON.stringify(SITE_LANG)}]});Object.defineProperty(navigator,"language",{get:()=>${JSON.stringify(SITE_LANG)}})}catch{}` })
  await page.goto(`${origin}/?lang=${SITE_LANG}`)
  await page.until("!!window.charterFixture && !!window.botsFixture")
  await page.run("window.botsFixture.open()")
  await page.until("!!document.querySelector('.pa-charter-row')")
  await page.click(".pa-charter-row")
  await page.until("!!document.querySelector('.pa-charter-section, .pa-wf')")
  return page
}
/**
 * Sets the device scale so the element's `width` CSS pixels become `pixels` in
 * the picture: the panel and the graph are narrower than the post's pictures,
 * which keep their old pixel sizes.
 */
async function scaleTo(page: Page, viewport: { width: number; height: number }, width: number, pixels: number) {
  const scale = pixels / width
  await page.send("Emulation.setDeviceMetricsOverride", { ...viewport, deviceScaleFactor: scale, mobile: false })
  await sleep(500)
  return scale
}
const rect = (page: Page, sel: string) => page.run(`(() => { const r = document.querySelector(${JSON.stringify(sel)}).getBoundingClientRect(); return { x: r.left, y: r.top, width: r.width, height: r.height } })()`)

test("site shot: blog, the charter's version history", { skip: SKIP }, async () => {
  const page = await openCharter(1280, 900)
  try {
    await page.click(`button[aria-label=${JSON.stringify(SITE_LANG === "en" ? "Version history" : "版本紀錄")}], .pa-charter-history-open`)
    await page.until("!!document.querySelector('.pa-charter-history .pa-charter-versions button')")
    // Version 30 selected, as in the post; the picture starts at version 32, the last of the change
    // of structure (version 33 is the saved workflow).
    await page.run(`[...document.querySelectorAll('.pa-charter-history .pa-charter-versions button')][3].click()`)
    await sleep(800)
    const list = await rect(page, ".pa-charter-history .pa-charter-versions")
    // 960 pixels wide, as the post's picture: the list with an 8-pixel margin.
    const scale = await scaleTo(page, { width: 1280, height: 900 }, list.width + 16, 960)
    const box = await page.run(`(() => { const r = document.querySelectorAll('.pa-charter-history .pa-charter-versions button')[1].getBoundingClientRect(); return { x: r.left, y: r.top } })()`)
    await capture(page, "blog-charter-history", { format: "jpeg", clip: { x: list.x - 8, y: box.y - 8, width: list.width + 16, height: (SITE_LANG === "en" ? 1404 : 1240) / scale } })
  } finally { await page.close() }
})

test("site shot: blog, the charter's workflow", { skip: SKIP }, async () => {
  const page = await openCharter(1700, 1400, 1)
  try {
    await page.until("!!document.querySelector('.pa-wf .pa-wf-state')")
    await page.run(`document.querySelector('.pa-wf').scrollIntoView({ block: "start" })`)
    await sleep(800)
    // 1444 pixels wide, as the post's picture: the whole workflow card.
    const frame = await rect(page, ".pa-wf")
    const scale = await scaleTo(page, { width: 1700, height: 1400 }, frame.width, 1444)
    const box = await rect(page, ".pa-wf")
    await capture(page, "blog-charter-workflow", { format: "jpeg", clip: { x: box.x, y: box.y, width: box.width, height: (SITE_LANG === "en" ? 1046 : 1140) / scale } })
  } finally { await page.close() }
})
