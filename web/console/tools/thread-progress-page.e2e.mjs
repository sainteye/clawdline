/** The progress card on the full Bots page: a Bot's request thread opened from its chat, fed live by the synthetic source (PLAYWRIGHT_MODULE, BOTS_ARTIFACTS). No daemon, provider or model. */
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {readFile,mkdir} from "node:fs/promises"
import path from "node:path"
import {createRequire} from "node:module"
import {fileURLToPath,pathToFileURL} from "node:url"

const repo=fileURLToPath(new URL("../../..",import.meta.url))
const consoleRoot=path.join(repo,"web/console")
const artifacts=process.env.BOTS_ARTIFACTS
assert.ok(artifacts&&process.env.PLAYWRIGHT_MODULE,"Set BOTS_ARTIFACTS and an existing PLAYWRIGHT_MODULE")
await mkdir(artifacts,{recursive:true})
const require=createRequire(path.join(consoleRoot,"package.json"))
const {build}=require("esbuild")
const {chromium}=await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
const bundle=await build({entryPoints:[path.join(consoleRoot,"src/project-assistants/fixtures.ts")],
  outfile:"project-assistants-fixture.js",write:false,bundle:true,format:"esm",platform:"browser",jsx:"automatic",
  define:{"process.env.NODE_ENV":'"development"'}})
const files=new Map(bundle.outputFiles.map(file=>["/"+path.basename(file.path),[file.contents,file.path.endsWith(".css")?"text/css":"text/javascript"]]))
files.set("/",[await readFile(path.join(consoleRoot,"tools/fixtures/project-assistants.html")),"text/html"])
for(const tag of ["en","zh-Hant"])files.set(`/catalog/${tag}.json`,[await readFile(path.join(consoleRoot,`public/catalogs/${tag}.json`)),"application/json"])
const server=createServer((req,res)=>{
  const file=files.get(new URL(req.url,"http://fixture").pathname)
  if(!file){res.writeHead(404).end();return}
  res.writeHead(200,{"Content-Type":file[1]}).end(file[0])
})
await new Promise((resolve,reject)=>server.once("error",reject).listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`
const failures=[]
const check=async(label,action)=>{
  try{await action();console.log("ok",label)}
  catch(error){failures.push(label);console.log("not ok",label,error.message.split("\n")[0])}
}
const start=Date.parse("2026-11-12T06:23:56Z")
const ago=seconds=>new Date(start-seconds*1000).toISOString()
// The page clock is installed, so the Chat's scheduled reads only run as it advances.
const until=async(page,test,label)=>{
  for(let i=0;i<40;i++){if(await test())return;await page.clock.runFor(500)}
  throw Error("timed out: "+label)
}
const browser=await chromium.launch({headless:true,args:["--disable-features=OmniboxEverywhere"]})

for(const width of [390,1440]){
  const context=await browser.newContext({viewport:{width,height:width===390?844:900},deviceScaleFactor:2})
  const page=await context.newPage()
  const shot=name=>page.screenshot({path:path.join(artifacts,`page-${name}-${width}.png`)})
  await page.clock.install({time:start})
  await page.goto(origin+"/?exchange-layout=review&lang=zh-Hant")
  await page.addStyleTag({content:"#voice-owner { display:none }"})
  await page.waitForFunction(()=>!!window.botsFixture)
  await page.evaluate(steps=>{for(const step of steps)window.botsFixture.a.threadStep(...step)},[
    ["opening","agent_message_chunk","先說打算怎麼做：先讀排程，再核對最後一筆，最後整理結果。",true,ago(170)],
    ["plan","plan",JSON.stringify([{content:"讀排程",status:"completed"},{content:"核對最後一筆",status:"in_progress"},{content:"整理結果",status:"pending"}]),true,ago(160)],
    ["read","tool_call","Read /work/schedule/final.csv\ncompleted\n12 rows",true,ago(120)],
    ["edit","tool_call","Edit `notes/handover.md`\ncompleted\n+ 最後一筆已核對",true,ago(60)],
    ["check","tool_call","`npm run check -- --filter schedule`\nin_progress",false,ago(30)],
  ])
  await page.evaluate(()=>window.botsFixture.open())
  await page.locator('.pa-bot-row[data-bot-key=\'["studio","bot-2"]\']').click()
  const handoff=page.locator('[data-message-id="exchange-layout-incoming"] .pa-background-handoff')
  await handoff.waitFor()
  await handoff.locator("button:not(.pa-background-stop)").first().click()
  const card=page.locator(".pa-thread-progress")
  const thread=page.locator(".pa-chat-surface").filter({has:page.locator(".pa-thread-header")})
  await check(`${width} a running request thread shows the progress card`,async()=>{
    await until(page,async()=>(await card.count())>0&&/npm run check/.test(await card.innerText()),"card with steps")
    const text=await card.innerText()
    assert.match(text,/正在跑檢查 npm run check/)
    assert.match(text,/計畫 1\/3 · 核對最後一筆/)
    assert.match(text,/已完成 4 步/)
    assert.match(text,/最後動態 3\d 秒前/)
    assert.match(text,/改了 handover\.md/)
    assert.doesNotMatch(text,/可能卡住/)
    assert.equal(await card.locator(".pa-thread-progress-step").count(),3)
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"no horizontal page scroll")
  })
  await check(`${width} the running thread lists its steps only once`,async()=>{
    assert.equal(await thread.locator(".pa-trace-summary").count(),0,"no 查看處理過程 chip while the card shows the steps")
    assert.equal(await thread.locator(".pa-working .pa-trace-list").count(),0)
  })
  await shot("running")
  await check(`${width} a new step arrives through the stream without a reload`,async()=>{
    await page.evaluate(at=>window.botsFixture.a.threadStep("check","tool_call","`npm run check -- --filter schedule`\ncompleted\nok",true,at),new Date(start).toISOString())
    await page.evaluate(at=>window.botsFixture.a.threadStep("summary","tool_call","Write `notes/summary.md`\nin_progress",false,at),new Date(start).toISOString())
    await until(page,async()=>/summary\.md/.test(await card.innerText()),"new step")
    assert.match(await card.innerText(),/檢查 npm run check 通過/)
  })
  await check(`${width} six quiet minutes mark the thread possibly stuck`,async()=>{
    await page.clock.fastForward(6*60*1000)
    await until(page,async()=>/可能卡住/.test(await card.innerText()),"stuck")
    assert.match(await card.innerText(),/超過 5 分鐘沒有新動態/)
    await card.getByRole("button",{name:"補充訊息"}).waitFor()
    await card.locator(".pa-background-stop").waitFor()
  })
  await shot("stuck")
  await check(`${width} the working line does not repeat the card's current step`,async()=>{
    assert.equal(await thread.locator(".pa-working").filter({hasText:"summary.md"}).count(),0)
  })
  await check(`${width} add a message focuses the thread composer`,async()=>{
    await card.getByRole("button",{name:"補充訊息"}).click()
    assert.equal(await page.evaluate(()=>document.activeElement?.closest(".pa-composer")!==null&&document.activeElement?.tagName==="TEXTAREA"),true)
  })
  await check(`${width} stop asks before it stops`,async()=>{
    await card.locator(".pa-background-stop").click()
    const dialog=page.locator("dialog.pa-roster-confirm[open]")
    await dialog.waitFor()
    await dialog.getByRole("button",{name:"取消"}).click()
    await card.waitFor()
  })
  await check(`${width} a finished thread drops the card and keeps its trace readable`,async()=>{
    await page.evaluate(()=>{const at=new Date().toISOString()
      window.botsFixture.a.threadStep("summary","tool_call","Write `notes/summary.md`\ncompleted",true,at)
      window.botsFixture.a.finishThread("最後一筆已核對，結果整理在 handover.md。",at)})
    const chip=thread.locator(".pa-trace-summary")
    await until(page,async()=>(await card.count())===0&&(await chip.count())>0,"finished")
    assert.equal(await chip.count(),1,"the finished trace appears once")
    await chip.click()
    await until(page,async()=>(await thread.locator(".pa-trace-row").count())>=4,"finished rows")
    assert.ok(await thread.locator(".pa-trace-row").count()>=4)
  })
  await shot("finished")
  await context.close()
}

// The main chat's own "查看處理過程" on the default fixture, unchanged by the card.
{
  const context=await browser.newContext({viewport:{width:390,height:844},deviceScaleFactor:2})
  const page=await context.newPage()
  await page.goto(origin+"/?lang=zh-Hant")
  await page.addStyleTag({content:"#voice-owner { display:none }"})
  await page.waitForFunction(()=>!!window.botsFixture)
  await page.evaluate(()=>window.botsFixture.open())
  await page.locator('.pa-bot-row[data-bot-key=\'["studio","bot-0"]\']').click()
  await check("390 the main chat's 查看處理過程 still opens its steps",async()=>{
    const chip=page.locator(".pa-chat .pa-trace-summary").first()
    await chip.waitFor({timeout:10000})
    assert.match(await chip.innerText(),/查看處理過程/)
    assert.equal(await page.locator(".pa-thread-progress").count(),0)
    await chip.click()
    await page.locator(".pa-chat .pa-trace-row").first().waitFor()
  })
  await page.screenshot({path:path.join(artifacts,"page-main-chat-trace-390.png")})
  await context.close()
}
await browser.close();server.close()
assert.deepEqual(failures,[])
