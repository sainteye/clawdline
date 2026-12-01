/** The chat header shows how many background threads hold a slot, live, at the end of the subtitle line just before the chevron, without taking width from the name, on a phone and a desktop. */
// Run: BOTS_ARTIFACTS=<dir> PLAYWRIGHT_MODULE=/path/to/playwright/index.mjs node tools/project-assistants-header-threads.e2e.mjs
import assert from 'node:assert/strict'
import {createServer} from 'node:http'
import {mkdir,writeFile} from 'node:fs/promises'
import {fileURLToPath,pathToFileURL} from 'node:url'
import path from 'node:path'
import {build} from 'esbuild'
const artifacts=process.env.BOTS_ARTIFACTS
if(!artifacts||!process.env.PLAYWRIGHT_MODULE)throw Error('Set BOTS_ARTIFACTS and installed PLAYWRIGHT_MODULE')
await mkdir(artifacts,{recursive:true})
const built=await build({entryPoints:[fileURLToPath(new URL('../src/project-assistants/motion-surfaces.fixture.tsx',import.meta.url))],bundle:true,write:false,outfile:'motion.js',format:'esm',platform:'browser',jsx:'automatic',define:{'process.env.NODE_ENV':'"development"','import.meta.env':'{}'},external:['/hero-orchestration-v4-task-clinic.webp']})
const files=new Map(built.outputFiles.map(f=>['/'+path.basename(f.path),f.contents]))
const server=createServer((req,res)=>{
 const name=new URL(req.url,'http://fixture').pathname
 if(files.has(name)){res.setHeader('Content-Type',name.endsWith('.css')?'text/css':'text/javascript');res.end(files.get(name));return}
 if(name.startsWith('/v1/')){res.writeHead(500);res.end('No real API in this fixture');return}
 res.setHeader('Content-Type','text/html');res.end('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{margin:0;background:#080808;color:#fafafa;font:15px system-ui}.pane-list{height:80vh}footer{position:fixed;bottom:0;padding:12px}</style><link rel="stylesheet" href="/motion.css"><div id="app"></div><script type="module" src="/motion.js"></script>')
})
await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve))
const origin=`http://127.0.0.1:${server.address().port}`
const pw=await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href),results=[]
const layout=page=>page.evaluate(()=>{
 const box=node=>{const r=node.getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom,width:r.width,height:r.height}}
 const identity=document.querySelector('.pa-chat-identity'),name=identity.querySelector('.pa-chat-identity-text strong'),badge=identity.querySelector('.pa-header-threads')
 const subtitle=identity.querySelector('.pa-row-project>span:not(.pa-header-threads)')
 return {identity:box(identity),name:box(name),nameCut:name.scrollWidth>name.clientWidth,subtitle:box(subtitle),subtitleCut:subtitle.scrollWidth>subtitle.clientWidth,
  avatar:box(identity.querySelector('.pa-avatar-status')),chevron:box(identity.querySelector('.pa-chat-identity-chevron')),header:box(document.querySelector('.pa-chat-header')),
  badge:badge&&{...box(badge),text:badge.textContent,ring:getComputedStyle(badge,'::after').animationName,clipped:(()=>{for(let n=badge;n&&n!==identity;n=n.parentElement)if(getComputedStyle(n).overflow!=='visible')return n.className||n.tagName;return ''})()},label:identity.getAttribute('aria-label'),
  viewport:innerWidth,scroll:document.documentElement.scrollWidth}
})
async function phoneThreadTitles(browser, expired) {
 const page=await browser.newPage({viewport:{width:390,height:844},deviceScaleFactor:1,reducedMotion:"reduce"})
 const errors=[]
 page.on("pageerror",error=>errors.push(String(error)))
 try {
  await page.goto(origin+"/?lang=zh-Hant&threadTitles"+(expired?"&expireProjectCursor":""))
  await page.locator(".pa-dock").click()
  await page.locator(".pa-bot-row").filter({hasText:"Project assistant"}).click()
  const header=page.locator(".pa-chat-identity-text .pa-row-project>span:not(.pa-header-threads)")
  await page.waitForFunction(()=>document.querySelector(".pa-chat-identity-text .pa-row-project")?.textContent?.includes("clawdline"),{},{timeout:5000})
  assert.match(await header.innerText(),/^clawdline · Claude Code$/)
  await page.locator(".pa-chat-identity").click()
  const panel=page.locator(".pa-info-panel:not([hidden])")
  await panel.locator(".pa-background-row").first().waitFor()
  assert.match(await panel.locator(".pa-info-identity").innerText(),/clawdline/)
  assert.match(await panel.locator(".pa-background-list").first().locator("h3").innerText(),/執行緒\s+3 \/ 3/)
  const rows=panel.locator(".pa-background-row")
  assert.equal(await rows.count(),5)
  assert.match(await rows.first().locator("strong").innerText(),/^核對手機版執行緒的標題/)
  assert.equal(await rows.first().locator("small").innerText(),"測試窗口 派來・正在執行指令")
  assert.equal(await rows.nth(2).locator("small").innerText(),"正在回覆…")
  assert.match(await rows.nth(3).locator("small").innerText(),/^測試窗口 派來・/)
  assert.equal(await rows.nth(4).locator("small").innerText(),"測試窗口 派來・完成")
  assert.equal(await rows.locator("small").count(),5)
  const measured=await rows.first().evaluate(row=>{
   const title=row.querySelector("strong"),time=row.querySelector("time"),arrow=row.lastElementChild
   const box=element=>element.getBoundingClientRect()
   return {clamp:getComputedStyle(title).webkitLineClamp,clipped:title.scrollHeight>title.clientHeight,
    time:time.textContent,arrow:arrow.textContent,timeFits:box(time).width>=time.scrollWidth-.5,
    noWrap:getComputedStyle(time).whiteSpace==="nowrap",arrowWithinRow:box(arrow).left>=box(time).right&&box(arrow).right<=box(row).right,
    width:innerWidth,height:innerHeight,scrollWidth:document.documentElement.scrollWidth}
  })
  assert.equal(measured.clamp,"2")
  assert.equal(measured.clipped,true)
  assert.match(measured.time,/^\d+:\d\d$/)
  assert.equal(measured.arrow,"›")
  assert.ok(measured.timeFits&&measured.noWrap&&measured.arrowWithinRow)
  assert.equal(measured.scrollWidth,390)
  const cursors=await page.evaluate(()=>window.fixtureMotion.projectCursors())
  assert.deepEqual(cursors,expired?["","next-page","","next-page"]:["","next-page"])
  assert.deepEqual(errors,[])
  if(!expired)await page.screenshot({path:path.join(artifacts,"bot-thread-titles-390x844.png")})
  results.push({expired,cursors,...measured})
 } finally {
  await page.close()
 }
}
if(process.argv.includes("--thread-titles")){
 try{
  const browser=await pw.chromium.launch({headless:true,channel:"chromium"})
  try{
   await phoneThreadTitles(browser,false)
   await phoneThreadTitles(browser,true)
  }finally{await browser.close()}
 }finally{server.closeAllConnections();await new Promise(resolve=>server.close(resolve))}
 await writeFile(path.join(artifacts,"bot-thread-titles-evidence.json"),JSON.stringify(results,null,2)+"\n")
 console.log("Phone thread titles and page-two project resolution passed, including cursor restart")
 process.exit(0)
}
const apart=(a,b)=>a.right<=b.left||b.right<=a.left||a.bottom<=b.top||b.bottom<=a.top
try{for(const engine of ['chromium','webkit']){
 const browser=await pw[engine].launch({headless:true})
 try{for(const [language,width,height,reducedMotion,crowded] of [['zh-Hant',390,844,'no-preference',false],['zh-Hant',390,844,'no-preference',true],['zh-Hant',320,700,'reduce',false],['zh-Hant',320,700,'reduce',true],['en',1280,800,'no-preference',false]]){
  const page=await browser.newPage({viewport:{width,height},reducedMotion,deviceScaleFactor:width<700?3:1}),errors=[],shot=`${engine}-${language}-${width}x${height}${crowded?'-crowded':''}`
  const clip={x:0,y:0,width,height:Math.min(height,140)}
  page.on('pageerror',e=>errors.push(String(e)))
  await page.route('**/v1/**',route=>route.abort())
  await page.goto(origin+'/?lang='+language+(crowded?'&crowded':''))
  await page.locator('.pa-dock').waitFor()
  await page.evaluate(()=>window.fixtureMotion.phase('idle'))
  await page.locator('.pa-dock').click()
  await page.locator(`.pa-bot-row[data-bot-key='${JSON.stringify(['motion','bot-0'])}']`).click()
  await page.locator('.pa-chat-identity').waitFor()
  const before=await layout(page)
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-none.png`),clip})
  assert.equal(before.badge,null,`${shot}: a badge without threads`)
  if(crowded)assert.ok(before.nameCut&&before.subtitleCut,`${shot}: the crowded header is not short of room`)
  await page.evaluate(()=>window.fixtureMotion.background('active','Read notes.md'))
  await page.locator('.pa-header-threads').waitFor()
  const active=await layout(page)
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-active.png`),clip})
  assert.equal(active.badge.text,'1')
  assert.equal(active.badge.clipped,'',`${shot}: the ring is clipped`)
  assert.equal(active.badge.ring,reducedMotion==='reduce'?'none':'pa-header-threads-turn',`${shot}: ring motion`)
  assert.ok(active.name.width>=before.name.width,`${shot}: the badge took width from the name`)
  assert.ok(!active.nameCut||before.nameCut,`${shot}: the badge cut the name`)
  assert.equal(active.identity.height,before.identity.height,`${shot}: the badge changed the header's height`)
  assert.ok(active.badge.right<=active.chevron.left&&active.chevron.left-active.badge.right<=12,`${shot}: the badge is not just left of the chevron`)
  assert.ok(active.badge.left>=active.subtitle.right&&apart(active.badge,active.avatar)&&apart(active.badge,active.name),`${shot}: the badge overlaps the avatar, name or subtitle`)
  assert.ok(active.badge.top>=active.header.top&&active.badge.right<=active.viewport,`${shot}: badge outside the header`)
  if(crowded)assert.ok(active.subtitle.width<=before.subtitle.width&&(width>320||active.subtitle.width<before.subtitle.width&&active.subtitleCut),`${shot}: the subtitle did not give way`)
  assert.ok(active.scroll<=active.viewport,`${shot}: page scrolls sideways`)
  assert.match(active.label,language==='en'?/Background threads running: 1/:/1 個執行緒執行中/)
  await page.evaluate(()=>window.fixtureMotion.background('waiting_permission'))
  await page.locator('.pa-header-threads[data-asking]').waitFor()
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-asking.png`),clip})
  const asking=await layout(page)
  assert.deepEqual(asking.name,active.name,`${shot}: the asking state moved the name`)
  await page.evaluate(()=>window.fixtureMotion.background(undefined))
  await page.locator('.pa-header-threads').waitFor({state:'detached'})
  const after=await layout(page)
  for(const part of ['identity','name','subtitle','avatar','chevron'])assert.deepEqual(after[part],before[part],`${shot}: the ${part} did not return once the threads ended`)
  await page.evaluate(()=>window.fixtureMotion.background('active','Read notes.md'))
  await page.locator('.pa-header-threads:not([data-asking])').waitFor()
  await page.locator('.pa-header-threads').click()
  const list=page.locator('.pa-info-panel:not([hidden]) .pa-background-list')
  await list.waitFor()
  assert.ok(await list.isVisible(),`${shot}: the badge did not open the thread list`)
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-opened.png`)})
  await page.keyboard.press('Escape')
  await page.evaluate(()=>window.fixtureMotion.background(undefined))
  await page.locator('.pa-header-threads').waitFor({state:'detached'})
  assert.deepEqual(errors,[])
  results.push({engine,language,width,height,reducedMotion,crowded,before,active,asking,after})
  console.log(shot,reducedMotion,'passed');await page.close()
 }}finally{await browser.close()}
}}finally{server.closeAllConnections();await new Promise(resolve=>server.close(resolve))}
await writeFile(path.join(artifacts,'header-threads-evidence.json'),JSON.stringify(results,null,2)+'\n')
