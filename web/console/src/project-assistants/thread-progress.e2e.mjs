/** The thread progress card in a real browser at phone and desktop widths. No daemon, provider or paid API. */
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir} from "node:fs/promises"
import {fileURLToPath,pathToFileURL} from "node:url"
import path from "node:path"
import {build} from "esbuild"
const artifacts=process.env.BOTS_ARTIFACTS
if(!artifacts||!process.env.PLAYWRIGHT_MODULE)throw Error("Set BOTS_ARTIFACTS and an existing PLAYWRIGHT_MODULE")
await mkdir(artifacts,{recursive:true})
const pw=await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
const built=await build({entryPoints:[fileURLToPath(new URL("./thread-progress.fixture.tsx",import.meta.url))],bundle:true,write:false,outfile:"progress.js",format:"esm",platform:"browser",target:"es2022",jsx:"automatic",loader:{".webp":"dataurl",".png":"dataurl",".svg":"dataurl",".mp3":"dataurl",".wav":"dataurl"},define:{"process.env.NODE_ENV":'"development"',"import.meta.env":"{}"}})
const files=new Map(built.outputFiles.map(f=>["/"+path.basename(f.path),f.contents]))
const server=createServer((req,res)=>{
 const file=files.get(new URL(req.url,"http://fixture").pathname)
 if(file){res.setHeader("Content-Type",req.url.endsWith("css")?"text/css":"text/javascript");res.end(file);return}
 res.setHeader("Content-Type","text/html");res.end(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{margin:0;background:#080808;color:#eee;font-family:system-ui}</style><link rel="stylesheet" href="/progress.css"><div id="app"></div><script type="module" src="/progress.js"></script>`)
})
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`
const failures=[]
async function check(label,run){try{await run();console.log(`ok ${label}`)}catch(error){failures.push(`${label}: ${error.message}`);console.log(`not ok ${label}: ${error.message.split("\n")[0]}`)}}
const browser=await pw.chromium.launch({headless:true,args:["--disable-features=OmniboxEverywhere"]})
const open=async(width,query)=>{
 const context=await browser.newContext({viewport:{width,height:width<500?844:900},deviceScaleFactor:2})
 const page=await context.newPage()
 await page.goto(`${origin}/?${query}`)
 await page.waitForSelector(".pa-thread-progress")
 return {page,context}
}
for(const width of [390,1440]){
 await check(`running card at ${width}`,async()=>{
  const {page,context}=await open(width,"quiet=10"+(width>500?"&wide=1":""))
  const card=page.locator(".pa-thread-progress")
  assert.equal(await card.evaluate(node=>node.open),false,"collapsed by default")
  assert.match(await card.locator("summary.pa-working").innerText(),/正在跑檢查 go test/)
  await card.locator("summary.pa-working").click()
  await card.getByText(/已完成 4 步/).waitFor()
  const text=await card.innerText()
  assert.match(text,/正在跑檢查 go test/)
  assert.match(text,/已完成 4 步/)
  assert.match(text,/最後動態 1\d 秒前/)
  assert.doesNotMatch(text,/可能卡住/)
  assert.equal(await page.locator(".pa-thread-progress-step").count(),3)
  assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"no horizontal scroll")
  await page.screenshot({path:path.join(artifacts,`thread-progress-running-${width}.png`)})
  await page.getByRole("button",{name:/看全部/}).click()
  assert.equal(await page.locator(".pa-thread-progress-step").count(),5)
  assert.match(await card.innerText(),/先說打算怎麼做/)
    await page.locator(".pa-thread-progress-step[data-kind=change] summary").click()
  await page.waitForTimeout(1500) // across a clock tick: an opened step stays open
  await page.locator(".pa-thread-progress-step[data-kind=change] .pa-thread-step-detail").waitFor({state:"visible"})
  assert.match(await page.locator(".pa-thread-progress-step[data-kind=change] .pa-thread-step-detail").textContent(),/stop now waits for the receipt/)
  assert.equal(await page.locator(".pa-thread-progress-step[data-kind=change] details").evaluate(node=>node.open),true)
  assert.deepEqual(await page.locator(".pa-thread-progress, .pa-thread-progress *").evaluateAll(nodes=>nodes.filter(node=>{
    const style=getComputedStyle(node)
    return /(auto|scroll)/.test(style.overflowY)&&node.scrollHeight>node.clientHeight+1||/(auto|scroll)/.test(style.overflowX)&&node.scrollWidth>node.clientWidth+1
  }).map(node=>node.className)),[],"nothing in the card scrolls on its own")
  // The main chat's disclosure still opens with the same steps.
  await page.locator("[data-main-trace] .pa-trace-summary").click()
  await page.locator("[data-main-trace] .pa-trace-row").first().waitFor({state:"visible"})
  assert.ok(await page.locator("[data-main-trace] .pa-trace-row").count()>=3,"the main chat's trace lists its steps")
  await context.close()
 })
 await check(`stuck card at ${width}`,async()=>{
  const {page,context}=await open(width,"quiet=320"+(width>500?"&wide=1":""))
  const card=page.locator(".pa-thread-progress")
  assert.match(await card.locator("summary.pa-working").innerText(),/可能卡住/,"the badge shows while collapsed")
  await card.locator("summary.pa-working").click()
  await card.getByText(/超過 5 分鐘沒有新動態/).waitFor()
  await page.screenshot({path:path.join(artifacts,`thread-progress-stuck-${width}.png`)})
  await page.getByRole("button",{name:"補充訊息"}).click()
  assert.equal(await page.evaluate(()=>document.activeElement?.tagName),"TEXTAREA")
  await page.locator(".pa-thread-progress .pa-background-stop").click()
  await page.waitForSelector("dialog.pa-roster-confirm[open]")
  assert.equal(await page.evaluate(()=>document.body.dataset.stopped),undefined,"stopping asks first")
  await page.locator("dialog .pa-danger").click()
  assert.equal(await page.evaluate(()=>document.body.dataset.stopped),"1")
  await context.close()
 })
}
await browser.close();server.close()
assert.deepEqual(failures,[])
