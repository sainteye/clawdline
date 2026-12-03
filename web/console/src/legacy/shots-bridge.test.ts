// The composer's pictures in real browser engines:
// `PLAYWRIGHT_MODULE=<playwright entry> node --experimental-strip-types --test web/console/src/legacy/shots-bridge.test.ts`.
import { test } from "node:test"
import assert from "node:assert/strict"
import { createServer } from "node:http"
import { fileURLToPath, pathToFileURL } from "node:url"

// The browsers are not part of the repository; with an installed Playwright the suite drives them.
const playwrightModule = process.env.PLAYWRIGHT_MODULE
const skip = playwrightModule ? false : "PLAYWRIGHT_MODULE is not set; canvas and SVG drawing need a real browser engine"

interface Outcome {
  taken: boolean
  toasts: [string, boolean][]
  urls: string[]
  busy: boolean
  size: string
  corner: number[]
  centre: number[]
}

/** Runs in the page: attach each file through `Shots.add` and read back what the composer holds. */
async function attachAll(cases: Record<string, [string, string, string]>): Promise<Record<string, Outcome>> {
  const lab = (window as unknown as { lab: { createShots: () => { Shots: any }; isPicture: (file: File) => boolean } }).lab
  const out: Record<string, Outcome> = {}
  for (const [name, [text, fileName, type]] of Object.entries(cases)) {
    const file = new File([text], fileName, { type })
    const toasts: [string, boolean][] = []
    const { Shots } = lab.createShots()
    Shots.add([file], (words: string, bad: boolean) => toasts.push([words, bad]))
    for (let i = 0; i < 400 && Shots.busy(); i++) await new Promise((r) => setTimeout(r, 25))
    const urls: string[] = Shots.urls()
    const outcome: Outcome = { taken: lab.isPicture(file), toasts, urls: urls.map((url) => url.slice(0, 22)), busy: Shots.busy(), size: "", corner: [], centre: [] }
    if (urls[0]) {
      const img = new Image()
      img.src = urls[0]
      await img.decode()
      const canvas = document.createElement("canvas")
      canvas.width = img.naturalWidth
      canvas.height = img.naturalHeight
      const context = canvas.getContext("2d")!
      context.drawImage(img, 0, 0)
      outcome.size = canvas.width + "x" + canvas.height
      outcome.corner = Array.from(context.getImageData(0, 0, 1, 1).data)
      outcome.centre = Array.from(context.getImageData(canvas.width >> 1, canvas.height >> 1, 1, 1).data)
    }
    out[name] = outcome
  }
  return out
}

const dot = '<circle cx="50" cy="50" r="40" fill="#f00"/>'
const cases: Record<string, [string, string, string]> = {
  sized: [`<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100" viewBox="0 0 100 100">${dot}</svg>`, "a.svg", "image/svg+xml"],
  viewBoxOnly: [`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">${dot}</svg>`, "b.svg", "image/svg+xml"],
  noSize: [`<svg xmlns="http://www.w3.org/2000/svg"><rect x="100" y="25" width="100" height="100" fill="#f00"/></svg>`, "c.svg", "image/svg+xml"],
  untyped: [`<svg xmlns="http://www.w3.org/2000/svg" width="200" height="100" viewBox="0 0 100 100">${dot}</svg>`, "d.svg", ""],
  large: [`<svg xmlns="http://www.w3.org/2000/svg" width="4000" height="1000" viewBox="0 0 100 100">${dot}</svg>`, "e.svg", "image/svg+xml"],
  broken: ["<svg this is not xml", "f.svg", "image/svg+xml"],
  notSVG: ["<html xmlns='http://www.w3.org/1999/xhtml'><body/></html>", "g.svg", "image/svg+xml"],
}

async function inEachEngine(run: (engine: string, outcomes: Record<string, Outcome>) => void): Promise<void> {
  const { build } = await import("esbuild")
  const bridge = fileURLToPath(new URL("./shots-bridge.ts", import.meta.url))
  const bundle = await build({
    stdin: { contents: `import { createShots, isPicture } from ${JSON.stringify(bridge)}\nwindow.lab = { createShots, isPicture }`, resolveDir: fileURLToPath(new URL(".", import.meta.url)), loader: "js" },
    bundle: true, write: false, format: "iife", platform: "browser", logLevel: "error",
  })
  const server = createServer((req, res) => {
    if (req.url === "/shots.js") res.writeHead(200, { "Content-Type": "text/javascript" }).end(bundle.outputFiles[0].text)
    else res.writeHead(200, { "Content-Type": "text/html" }).end('<!doctype html><script src="/shots.js"></script>')
  })
  await new Promise<void>((ready) => server.listen(0, "127.0.0.1", ready))
  try {
    const pw = await import(pathToFileURL(playwrightModule!).href)
    for (const engine of ["chromium", "webkit"]) {
      const browser = await pw[engine].launch({ headless: true })
      try {
        const page = await browser.newPage()
        await page.goto(`http://127.0.0.1:${(server.address() as { port: number }).port}/`)
        run(engine, await page.evaluate(attachAll, cases))
      } finally {
        await browser.close()
      }
    }
  } finally {
    server.close()
  }
}

test("an attached SVG joins the message as a PNG, and one that cannot be drawn says so", { skip }, async () => {
  await inEachEngine((engine, got) => {
    const expected: Record<string, string> = { sized: "1024x512", viewBoxOnly: "1024x1024", noSize: "1024x512", untyped: "1024x512", large: "1600x400" }
    for (const [name, size] of Object.entries(expected)) {
      const at = `${engine} ${name}`
      assert.equal(got[name].taken, true, at)
      assert.deepEqual(got[name].toasts, [], at)
      assert.deepEqual(got[name].urls, ["data:image/png;base64,"], at)
      assert.equal(got[name].size, size, at)
      assert.equal(got[name].busy, false, at)
      assert.deepEqual(got[name].corner, [0, 0, 0, 0], `${at}: the unpainted corner stays transparent`)
      assert.deepEqual(got[name].centre, [255, 0, 0, 255], `${at}: the drawing fills the canvas`)
    }
    for (const name of ["broken", "notSVG"]) {
      const at = `${engine} ${name}`
      assert.deepEqual(got[name].urls, [], `${at}: undrawn bytes never join the message`)
      assert.deepEqual(got[name].toasts, [["That picture could not be read (unsupported_image)", true]], at)
      assert.equal(got[name].busy, false, at)
    }
  })
})
