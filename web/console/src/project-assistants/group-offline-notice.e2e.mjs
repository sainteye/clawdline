// PLAYWRIGHT_MODULE=<playwright index.mjs> BOTS_ARTIFACTS=<dir> node group-offline-notice.e2e.mjs
// A group room whose machine does not answer for a moment, as when a phone
// returns from the background before Cloud has seen the machine again, keeps
// its lines and says nothing; one that stays away past the grace is named in
// plain words. No group failure shows a pa_* code.
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir} from "node:fs/promises"
import path from "node:path"
import {fileURLToPath,pathToFileURL} from "node:url"
import {build} from "esbuild"

const {PLAYWRIGHT_MODULE,BOTS_ARTIFACTS,CHROME}=process.env
assert.ok(PLAYWRIGHT_MODULE&&BOTS_ARTIFACTS,"Use an existing Playwright installation and a task-owned evidence directory")
const {chromium}=await import(pathToFileURL(PLAYWRIGHT_MODULE).href)
await mkdir(BOTS_ARTIFACTS,{recursive:true})
const built=await build({entryPoints:[fileURLToPath(new URL("./group-offline.fixture.tsx",import.meta.url))],bundle:true,write:false,outfile:"group.js",format:"esm",platform:"browser",jsx:"automatic",define:{"process.env.NODE_ENV":'"development"'}})
const files=new Map(built.outputFiles.map(f=>["/"+path.basename(f.path),f.contents]))
const server=createServer((req,res)=>{
  const file=files.get(new URL(req.url,"http://fixture").pathname)
  if(file){res.setHeader("Content-Type",req.url.endsWith("css")?"text/css":"text/javascript");res.end(file);return}
  res.setHeader("Content-Type","text/html")
  res.end('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/group.css"><div id="app"></div><script type="module" src="/group.js"></script>')
})
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`
const GraceMs=6_000,Reconnecting=/這台電腦暫時連不上，正在重新連線…/

async function groupOffline(page,width){
  await page.goto(origin+"/?lang=zh-Hant")
  await page.locator(".pa-group-row").filter({hasText:"產品小組"}).click()
  const room=page.getByRole("dialog",{name:"產品小組",exact:true})
  await room.getByText("我來整理，稍後貼上草稿。").waitFor()
  const footer=room.locator(".pa-chat-footer")
  const notice=footer.locator('p[role="alert"],p[role="status"]')
  const shot=name=>page.screenshot({path:path.join(BOTS_ARTIFACTS,`${name}-${width}.png`)})
  const refused=()=>page.evaluate(()=>window.groupFixture.refused)

  // 1. A passing offline, recovered inside the grace: no line, the room stays.
  await page.evaluate(()=>{window.groupFixture.offline=true})
  await page.waitForFunction(()=>window.groupFixture.refused>0,undefined,{timeout:8000})
  await page.waitForTimeout(GraceMs-2_500)
  assert.equal(await notice.count(),0,"an offline read inside the grace shows nothing")
  assert.ok(await room.getByText("我來整理，稍後貼上草稿。").isVisible(),"the room keeps its lines")
  await page.evaluate(()=>{window.groupFixture.offline=false})
  await page.waitForTimeout(4_000)
  assert.equal(await notice.count(),0,"a recovered read leaves no line")
  await shot("group-offline-passing")
  console.log(`PASS ${width}: ${await refused()} refused reads recovered, no line`)

  // 2. Away past the grace: plain words, no code.
  await page.evaluate(()=>{window.groupFixture.offline=true;window.groupFixture.refused=0})
  await page.waitForFunction(()=>window.groupFixture.refused>0,undefined,{timeout:8000})
  const started=Date.now()
  await page.waitForTimeout(GraceMs-2_000)
  assert.equal(await notice.count(),0,"still inside the grace")
  await notice.filter({hasText:Reconnecting}).waitFor({timeout:GraceMs})
  const text=await footer.innerText()
  assert.doesNotMatch(text,/pa_/)
  assert.ok(await room.getByText("我來整理，稍後貼上草稿。").isVisible(),"the room keeps its lines while reconnecting")
  await shot("group-offline-notice")
  const shown=Date.now()-started
  assert.ok(shown>=GraceMs-1_000,`the line waited ${shown} ms`)
  console.log(`PASS ${width}: reconnecting line ${shown} ms after the first refused read: ${JSON.stringify(text.trim().split("\n").at(-1))}`)

  // 3. The machine answers again: the line goes by itself.
  await page.evaluate(()=>{window.groupFixture.offline=false})
  await notice.filter({hasText:Reconnecting}).waitFor({state:"detached",timeout:5_000})
  console.log(`PASS ${width}: the next read clears it`)

  // 4. Actions say what happened in words, never a code.
  const field=footer.locator("textarea")
  await page.evaluate(()=>{window.groupFixture.sendOffline=true})
  await field.fill("我先送一則");await field.press("Enter")
  await footer.locator('[role="alert"]').filter({hasText:Reconnecting}).waitFor()
  assert.doesNotMatch(await footer.innerText(),/pa_/)
  await shot("group-send-offline")
  await page.evaluate(()=>{window.groupFixture.sendOffline=false})
  await field.press("Enter")
  await footer.locator('[role="alert"]').filter({hasText:"目前無法進行這項群組操作。"}).waitFor()
  assert.doesNotMatch(await footer.innerText(),/pa_|\(\s*\)/)
  console.log(`PASS ${width}: send refusals read ${JSON.stringify(await footer.locator('[role="alert"]').innerText())}`)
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
    try{await groupOffline(page,width);assert.deepEqual(errors,[])}
    catch(error){failures.push(error);console.error(`FAIL ${width}`,error)}
    finally{await page.close()}
  }
}finally{await browser?.close();server.close()}
if(failures.length)process.exitCode=1
