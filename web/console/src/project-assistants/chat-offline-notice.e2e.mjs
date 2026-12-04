// PLAYWRIGHT_MODULE=<playwright index.mjs> BOTS_ARTIFACTS=<dir> node chat-offline-notice.e2e.mjs
// A machine that does not answer for a moment, as when a phone returns from the
// background, puts no notice on a Bot chat; one that stays away past the grace
// is named in plain words, not by its error code.
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir,readFile} from "node:fs/promises"
import path from "node:path"
import {pathToFileURL} from "node:url"
import {build} from "esbuild"

const {PLAYWRIGHT_MODULE,BOTS_ARTIFACTS,CHROME}=process.env
assert.ok(PLAYWRIGHT_MODULE&&BOTS_ARTIFACTS,"Use an existing Playwright installation and a task-owned evidence directory")
const {chromium}=await import(pathToFileURL(PLAYWRIGHT_MODULE).href)
await mkdir(BOTS_ARTIFACTS,{recursive:true})
const bundle=await build({
  entryPoints:[new URL("fixtures.ts",import.meta.url).pathname],
  outfile:"project-assistants-fixture.js",write:false,bundle:true,format:"esm",platform:"browser",
  jsx:"automatic",define:{"process.env.NODE_ENV":'"development"'},
})
const files=new Map(bundle.outputFiles.map(file=>["/"+path.basename(file.path),file.contents]))
const html=await readFile(new URL("../../tools/fixtures/project-assistants.html",import.meta.url))
const catalog=await readFile(new URL("../../public/catalogs/zh-Hant.json",import.meta.url))
const server=createServer((req,res)=>{
  const {pathname}=new URL(req.url,"http://fixture")
  const file=files.get(pathname)
  if(file){res.setHeader("Content-Type",pathname.endsWith(".css")?"text/css":"text/javascript");res.end(file);return}
  if(pathname==="/catalog/zh-Hant.json"){res.setHeader("Content-Type","application/json");res.end(catalog);return}
  if(pathname==="/"){res.setHeader("Content-Type","text/html");res.end(html);return}
  res.writeHead(404).end()
})
await new Promise((resolve,reject)=>server.once("error",reject).listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`
const GraceMs=6_000

async function offlineNotice(page,width) {
  await page.addInitScript(()=>localStorage.setItem("ui_language","zh-Hant"))
  await page.goto(origin+"/?lang=zh-Hant")
  await page.waitForFunction(()=>!!window.botsFixture)
  await page.evaluate(()=>{
    const {a,open}=window.botsFixture
    // The read cursor write is refused the way Cloud refuses it while the
    // machine's connection is being renewed.
    a.markReadRefusals=0
    a.markRead=async()=>{a.markReadRefusals++;throw {contract_version:"project-assistants.v1",error:{code:"pa_offline",field:"",retry_after_seconds:0}}}
    const view=a.view.bind(a)
    a.holdEvents=false;a.held=[]
    a.release=()=>{a.holdEvents=false;a.held.splice(0).forEach(go=>go())}
    a.view=async(request,signal)=>{
      // Held reads answer only when released, so no read can clear the line meanwhile.
      if(a.holdEvents)await new Promise((resolve,reject)=>{a.held.push(resolve);signal.addEventListener("abort",()=>reject(new DOMException("Aborted","AbortError")),{once:true})})
      const answer=await view(request,signal)
      answer.head.memory_revision=answer.head.conversation.memory_revision=a.memoryFixtureRevision
      return answer
    }
    a.memoryFixtureRevision=1
    a.memoryOffline=false
    a.canMemorySettings=()=>true
    a.memoryView=async(key,conversation_id)=>{
      if(a.memoryOffline)throw {contract_version:"project-assistants.v1",error:{code:"pa_offline",field:"",retry_after_seconds:0}}
      const bot=a.bots.find(bot=>bot.key.bot_id===key.bot_id)
      return {contract_version:"project-assistants.v1",source_epoch:"epoch-1",view:{bot,conversation_id,
        layers:[{layer:"bot",available:true,cap:200,used:1,revision:String(a.memoryFixtureRevision),truncated:false,
          entries:[{id:"fixture-memory",author:"bot",text:"記憶 "+a.memoryFixtureRevision,sources:[],updated_at:"2026-11-26T00:00:00Z"}]}],
        memory:{key,project:bot.project,revision:a.memoryFixtureRevision,forgotten_through:0,forgotten_count:0}}}
    }
    open()
  })
  await page.locator('.pa-bot-row[data-bot-key=\'["studio","bot-0"]\']').first().click()
  await page.getByText("Help me plan the next tasks.",{exact:true}).waitFor()
  const line=page.locator(".pa-chat-error")
  const shot=name=>page.screenshot({path:path.join(BOTS_ARTIFACTS,`${name}-${width}.png`)})

  // 1. A refused read cursor write is housekeeping: it never reaches the line.
  await page.evaluate(()=>{window.botsFixture.a.holdEvents=true})
  await page.locator(".pa-chat-scroll").focus()
  await page.waitForFunction(()=>window.botsFixture.a.markReadRefusals>0,undefined,{timeout:8000})
  await page.waitForTimeout(GraceMs+1_500)
  assert.equal(await line.count(),0,"a refused read cursor write shows no notice")
  await page.evaluate(()=>window.botsFixture.a.release())
  console.log(`PASS ${width}: ${await page.evaluate(()=>window.botsFixture.a.markReadRefusals)} refused read cursor writes, no notice after ${GraceMs+1500} ms`)

  // 2. An offline answer waits out the grace, then is said in plain words.
  const identity=page.locator(".pa-chat-identity"),info=page.locator(".pa-info-panel")
  await identity.click()
  await info.getByRole("tab",{name:"記憶",exact:true}).click()
  await info.getByText("記憶 1",{exact:false}).first().waitFor()
  if(width===390)await info.locator(".pa-info-close").click()
  const started=Date.now()
  await page.evaluate(()=>{const {a}=window.botsFixture;a.memoryOffline=true;a.memoryFixtureRevision++})
  await page.waitForTimeout(GraceMs-2_000)
  assert.equal(await line.count(),0,"an offline answer inside the grace shows no notice")
  await line.waitFor({timeout:GraceMs+4_000})
  const shown=Date.now()-started
  assert.ok(shown>=GraceMs-500,`the notice waited ${shown} ms`)
  const text=await line.innerText()
  assert.match(text,/正在重新連上這台電腦…/)
  assert.doesNotMatch(text,/pa_offline/)
  await shot("chat-offline-notice")
  console.log(`PASS ${width}: offline notice shown after ${shown} ms: ${JSON.stringify(text.split("\n")[0])}`)

  // 3. Answering again clears it.
  await page.evaluate(()=>{window.botsFixture.a.memoryOffline=false})
  await line.getByRole("button").first().click()
  await line.waitFor({state:"detached"})
  console.log(`PASS ${width}: retry clears the notice`)
}

const failures=[]
let browser
try{
  browser=await chromium.launch({headless:true,executablePath:CHROME,args:["--disable-features=OmniboxEverywhere"]})
  for(const [width,height] of [[1440,900],[390,844]]){
    const page=await browser.newPage({viewport:{width,height},reducedMotion:"reduce"})
    page.setDefaultTimeout(8000)
    const errors=[]
    page.on("pageerror",error=>errors.push(error.message))
    await page.route("**/*",route=>new URL(route.request().url()).origin===origin?route.continue():route.abort())
    try{await offlineNotice(page,width);assert.deepEqual(errors,[])}
    catch(error){failures.push(error);console.error(`FAIL ${width}`,error)}
    finally{await page.close()}
  }
}finally{await browser?.close();server.close()}
if(failures.length)process.exitCode=1
