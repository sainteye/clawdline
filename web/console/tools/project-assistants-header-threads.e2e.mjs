/** The chat header shows how many background threads hold a slot, live, without taking width from the name, on a phone and a desktop. */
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
 const box=node=>{const r=node.getBoundingClientRect();return {left:r.left,right:r.right,top:r.top,bottom:r.bottom,width:r.width}}
 const identity=document.querySelector('.pa-chat-identity'),name=identity.querySelector('.pa-chat-identity-text strong'),badge=identity.querySelector('.pa-header-threads')
 return {identity:box(identity),name:box(name),nameCut:name.scrollWidth>name.clientWidth,header:box(document.querySelector('.pa-chat-header')),
  badge:badge&&{...box(badge),text:badge.textContent,ring:getComputedStyle(badge,'::after').animationName},label:identity.getAttribute('aria-label'),
  viewport:innerWidth,scroll:document.documentElement.scrollWidth}
})
try{for(const engine of ['chromium','webkit']){
 const browser=await pw[engine].launch({headless:true})
 try{for(const [language,width,height,reducedMotion] of [['zh-Hant',390,844,'no-preference'],['zh-Hant',320,700,'reduce'],['en',1280,800,'no-preference']]){
  const page=await browser.newPage({viewport:{width,height},reducedMotion,deviceScaleFactor:width<700?3:1}),errors=[],shot=`${engine}-${language}-${width}x${height}`
  page.on('pageerror',e=>errors.push(String(e)))
  await page.route('**/v1/**',route=>route.abort())
  await page.goto(origin+'/?lang='+language)
  await page.locator('.pa-dock').waitFor()
  await page.evaluate(()=>window.fixtureMotion.phase('idle'))
  await page.locator('.pa-dock').click()
  await page.locator(`.pa-bot-row[data-bot-key='${JSON.stringify(['motion','bot-0'])}']`).click()
  await page.locator('.pa-chat-identity').waitFor()
  const before=await layout(page)
  assert.equal(before.badge,null,`${shot}: a badge without threads`)
  await page.evaluate(()=>window.fixtureMotion.background('active','Read notes.md'))
  await page.locator('.pa-header-threads').waitFor()
  const active=await layout(page)
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-active.png`),clip:{x:0,y:0,width,height:Math.min(height,140)}})
  assert.equal(active.badge.text,'1')
  assert.equal(active.badge.ring,reducedMotion==='reduce'?'none':'pa-header-threads-turn',`${shot}: ring motion`)
  assert.deepEqual(active.identity,before.identity,`${shot}: the badge moved the header button`)
  assert.deepEqual(active.name,before.name,`${shot}: the badge took width from the name`)
  assert.equal(active.nameCut,before.nameCut,`${shot}: the badge cut the name`)
  assert.ok(active.badge.top>=active.header.top&&active.badge.right<=active.viewport,`${shot}: badge outside the header`)
  assert.ok(active.scroll<=active.viewport,`${shot}: page scrolls sideways`)
  assert.match(active.label,language==='en'?/Background threads running: 1/:/1 個執行緒執行中/)
  await page.evaluate(()=>window.fixtureMotion.background('waiting_permission'))
  await page.locator('.pa-header-threads[data-asking]').waitFor()
  await page.screenshot({path:path.join(artifacts,`header-threads-${shot}-asking.png`),clip:{x:0,y:0,width,height:Math.min(height,140)}})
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
  results.push({engine,language,width,height,reducedMotion,before,active})
  console.log(shot,reducedMotion,'passed');await page.close()
 }}finally{await browser.close()}
}}finally{server.closeAllConnections();await new Promise(resolve=>server.close(resolve))}
await writeFile(path.join(artifacts,'header-threads-evidence.json'),JSON.stringify(results,null,2)+'\n')
