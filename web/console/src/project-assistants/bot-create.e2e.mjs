import assert from "node:assert/strict"
import { createServer } from "node:http"
import { readFile } from "node:fs/promises"
import { fileURLToPath, pathToFileURL } from "node:url"
import { basename, join } from "node:path"
import { build } from "esbuild"

assert.ok(process.env.PLAYWRIGHT_MODULE, "Set PLAYWRIGHT_MODULE")
const pw = await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
const bundle = await build({
  entryPoints: [fileURLToPath(new URL("fixtures.ts", import.meta.url))],
  outfile: "project-assistants-fixture.js", bundle: true, write: false,
  format: "esm", platform: "browser", jsx: "automatic",
})
const files = new Map(bundle.outputFiles.map(file => ["/" + basename(file.path), file.contents]))
files.set("/", await readFile(new URL("../../tools/fixtures/project-assistants.html", import.meta.url)))
for (const tag of ["en", "zh-Hant"]) {
  files.set(`/catalog/${tag}.json`, await readFile(new URL(`../../public/catalogs/${tag}.json`, import.meta.url)))
}
const server = createServer((req, res) => {
  const path = new URL(req.url, "http://fixture").pathname
  if (!files.has(path)) return res.writeHead(404).end()
  res.setHeader("Content-Type", path === "/" ? "text/html" : path.endsWith(".css") ? "text/css" : path.endsWith(".json") ? "application/json" : "text/javascript")
  res.end(files.get(path))
})
await new Promise(resolve => server.listen(0, "127.0.0.1", resolve))
try {
  for (const engine of (process.env.BOTS_ENGINES ?? "chromium,webkit").split(",")) {
    const browser = await pw[engine].launch(engine === "chromium" ? { args: ["--disable-features=OmniboxEverywhere"] } : {})
    try {
      for (const [language, width] of [["zh-Hant", 390], ["en", 1440]]) {
        const zh = language === "zh-Hant"
        const context = await browser.newContext({ viewport: { width, height: 844 }, hasTouch: zh, reducedMotion: "reduce" })
        const page = await context.newPage()
        await page.addInitScript(tag => localStorage.setItem("ui_language", tag), language)
        page.setDefaultTimeout(6000)
        const picker = page.getByRole("dialog", { name: zh ? "要在哪一台機器上新增 Bot？" : "Create the Bot on which machine?" })
        const dialog = page.getByRole("dialog", { name: zh ? "新增 Bot" : "Create Bot", exact: true })
        const nameInput = dialog.getByRole("textbox", { name: zh ? "名稱" : "Name", exact: true })
        const projectSelect = dialog.getByRole("button", { name: /^Project\b/ })
        const button = dialog.locator(".pa-create-bottom")
        async function openPicker() {
          await page.goto(`http://127.0.0.1:${server.address().port}/?lang=${language}&header=1`)
          await page.waitForFunction(() => !!window.botsFixture)
          await page.evaluate(() => {
            document.documentElement.style.setProperty("--indicator", "34px")
            window.botsFixture.open()
          })
          await page.getByRole("button", { name: zh ? "新增" : "Add", exact: true }).click()
          await page.getByRole("menuitem", { name: zh ? "新增 Bot" : "Create Bot", exact: true }).click()
          await picker.waitFor()
          assert.equal(await dialog.isVisible(), false, "choose a machine before the creation form")
        }
        for (const mobileWidth of [390, 320]) {
          await page.setViewportSize({ width: mobileWidth, height: 844 })
          await openPicker()
          await page.evaluate(() => document.fonts.ready)
          const label = zh ? "取消" : "Cancel"
          const cancel = picker.getByRole("button", { name: label, exact: true })
          const scenario = `${engine} ${language} at ${mobileWidth}px`
          assert.equal(await cancel.getAttribute("aria-label"), label, `${scenario}: Cancel is labelled`)
          assert.equal(await cancel.getAttribute("title"), label, `${scenario}: Cancel has a localized tooltip`)
          assert.ok(await cancel.locator("svg").isVisible(), `${scenario}: Cancel shows a close icon`)
          assert.equal(await cancel.textContent(), "", `${scenario}: Cancel shows only the icon`)
          const layout = await cancel.evaluate(node => {
            const range = document.createRange()
            range.selectNodeContents(node.parentElement.querySelector("h2"))
            const button = node.getBoundingClientRect()
            const dialog = node.closest("dialog").getBoundingClientRect()
            return {
              targetFits: button.width >= 44 && button.height >= 44,
              buttonFits: button.right <= dialog.right,
              titleFits: [...range.getClientRects()].every(rect => rect.right <= button.left),
            }
          })
          assert.ok(layout.targetFits, `${scenario}: Cancel has a 44 × 44px touch target`)
          assert.ok(layout.buttonFits, `${scenario}: Cancel fits inside the dialog`)
          assert.ok(layout.titleFits, `${scenario}: title text stays clear of Cancel`)
          if (process.env.BOTS_ARTIFACTS && zh && mobileWidth === 390) {
            await page.screenshot({ path: join(process.env.BOTS_ARTIFACTS, `machine-picker-${engine}-390.png`) })
          }
          await cancel.click()
          await picker.waitFor({ state: "hidden" })
          console.log(`PASS ${scenario}: machine picker heading and Cancel layout`)
        }
        await page.setViewportSize({ width, height: 844 })
        async function open() {
          await openPicker()
          await picker.getByRole("button", { name: "studio", exact: true }).click()
          await dialog.locator("header strong").getByText("studio", { exact: true }).waitFor()
          await nameInput.fill("Synthetic create")
          await projectSelect.click()
          await dialog.getByRole("option").first().click()
        }
        const requests = method => page.evaluate(method => window.botsFixture.log.filter(row => row.method === method), method)
        if (zh) {
          await open()
          await button.evaluate(node => node.scrollIntoView({ block: "end" }))
          const hit = await button.evaluate(node => {
            const r = node.getBoundingClientRect()
            return node.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2))
          })
          assert.equal(hit, true, "the machine connection footer must not cover the Create button")
        }
        await open()
        await dialog.getByRole("button", { name: zh ? "更換機器" : "Change machine" }).click()
        await page.evaluate(() => window.botsFixture.b.configureProjects({ count: 3 }))
        await picker.getByRole("button", { name: "notebook", exact: true }).click()
        await dialog.locator("header strong").getByText("notebook", { exact: true }).waitFor()
        assert.equal(await nameInput.inputValue(), "Synthetic create")
        assert.equal(await button.isDisabled(), true, "a Project on the previous machine cannot be reused")
        await projectSelect.click()
        await dialog.getByRole("option", { name: "Project 3" }).click()
        await button.click()
        await dialog.waitFor({ state: "hidden" })
        const [notebookCreate] = await requests("create")
        assert.equal(notebookCreate.machine, "notebook")
        assert.deepEqual(notebookCreate.request.settings.target, { machine_id: "notebook", project_id: "project-2" })

        await open()
        await dialog.getByRole("radio", {name: "Gemini", exact: true}).click()
        assert.equal(await dialog.getByRole("radio", {name: "Gemini", exact: true}).getAttribute("aria-checked"), "true")
        await dialog.getByText(zh ? /個人 Google 登入/ : /personal Google sign-in/).waitFor()
        await page.evaluate(() => window.botsFixture.a.loseCreateReply())
        await button.click()
        await dialog.waitFor({ state: "hidden" })
        const creates = await requests("create")
        assert.equal(creates.length, 1)
        assert.equal(creates[0].request.settings.agent, "antigravity")
        assert.equal((await requests("get")).length, 1, "look up the original Bot id to recover a lost reply")

        await open()
        await page.evaluate(() => window.botsFixture.a.unknownCreate(true))
        await button.click()
        await dialog.getByRole("alert").filter({ hasText: zh ? "還沒找到" : "hasn't found" }).waitFor()
        assert.equal((await requests("create")).length, 1, "never silently repeat a create")
        await page.evaluate(() => window.botsFixture.a.unknownCreate(false))
        await button.click()
        await dialog.waitFor({ state: "hidden" })
        const attempts = await requests("create")
        assert.equal(attempts.length, 2)
        assert.deepEqual(attempts[0].request, attempts[1].request)
        await context.close()
        console.log(`PASS ${engine} ${language}: machine first, machine switch, create, lost reply, same-command retry`)
      }
    } finally { await browser.close() }
  }
} finally {
  server.closeAllConnections()
  await new Promise(resolve => server.close(resolve))
}
