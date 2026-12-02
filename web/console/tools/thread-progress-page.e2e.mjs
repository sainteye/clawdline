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
  catch(error){failures.push(label);console.log("not ok",label,error.message.split("\n").slice(0,12).join(" | "))}
}
const start=Date.parse("2026-11-12T06:23:56Z")
const ago=seconds=>new Date(start-seconds*1000).toISOString()
// The page clock is installed, so the Chat's scheduled reads only run as it advances.
const until=async(page,test,label)=>{
  for(let i=0;i<40;i++){if(await test())return;await page.clock.runFor(500)}
  throw Error("timed out: "+label)
}
// Every element inside the given cards that would show its own scrollbar.
const innerScrollers=(page,selector)=>page.evaluate(selector=>[...document.querySelectorAll(selector)].flatMap(card=>[card,...card.querySelectorAll("*")]).filter(node=>{
  const style=getComputedStyle(node)
  const y=/(auto|scroll)/.test(style.overflowY)&&node.scrollHeight>node.clientHeight+1
  const x=/(auto|scroll)/.test(style.overflowX)&&node.scrollWidth>node.clientWidth+1
  return y||x
}).map(node=>node.className||node.tagName),selector)
const browser=await chromium.launch({headless:true,args:["--disable-features=OmniboxEverywhere"]})

for(const width of [390,1440]){
  const context=await browser.newContext({viewport:{width,height:width===390?844:900},deviceScaleFactor:2})
  const page=await context.newPage()
  // The disclosure's open and close motion runs in real time, outside the installed clock.
  const shot=async name=>{await page.waitForTimeout(500);await page.screenshot({path:path.join(artifacts,`page-${name}-${width}.png`)})}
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
  await check(`${width} a running request thread shows a collapsed progress row`,async()=>{
    await until(page,async()=>(await card.count())>0&&/npm run check/.test(await card.locator("summary.pa-working").innerText()),"row with the current step")
    assert.equal(await card.evaluate(node=>node.open),false,"collapsed by default")
    assert.equal(await card.locator(".pa-thread-progress-body").isVisible(),false)
    assert.equal(await card.evaluate(node=>!!node.closest(".pa-chat-scroll")),true,"the card is part of the timeline, not fixed over it")
    const row=await card.locator("summary.pa-working").boundingBox()
    assert.ok(row.height<=48,`one line, not a panel (${row.height}px)`)
    assert.deepEqual(await innerScrollers(page,".pa-thread-progress, .pa-thread-brief"),[])
  })
  await shot("collapsed")
  await check(`${width} tapping the row opens the steps without an inner scrollbar`,async()=>{
    await card.locator("summary.pa-working").click()
    await card.locator(".pa-thread-progress-body").waitFor({state:"visible"})
    await page.clock.runFor(1500) // across a clock tick: the opened card stays open
    assert.equal(await card.evaluate(node=>node.open),true)
    const text=await card.innerText()
    assert.match(text,/正在跑檢查 npm run check/)
    assert.match(text,/計畫 1\/3 · 核對最後一筆/)
    assert.match(text,/已完成 4 步/)
    assert.match(text,/最後動態 3\d 秒前/)
    assert.match(text,/改了 handover\.md/)
    assert.doesNotMatch(text,/可能卡住/)
    assert.equal(await card.locator(".pa-thread-progress-step").count(),3)
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"no horizontal page scroll")
    await card.getByRole("button",{name:/看全部/}).click()
    await card.locator(".pa-thread-progress-step[data-kind=read] summary").click()
    await card.locator(".pa-thread-progress-step[data-kind=read] .pa-thread-step-detail").waitFor({state:"visible"})
    assert.deepEqual(await innerScrollers(page,".pa-thread-progress, .pa-thread-brief"),[])
  })
  await shot("expanded")
  await check(`${width} the brief is a small card that opens a dialog`,async()=>{
    const brief=thread.locator("button.pa-thread-brief")
    await brief.scrollIntoViewIfNeeded()
    assert.match(await brief.innerText(),/交辦內容/)
    assert.equal(await thread.getByRole("button",{name:"交辦內容",exact:true}).count(),1,"named by its label, not by the whole preview")
    assert.match(await brief.evaluate(n=>document.getElementById(n.getAttribute("aria-describedby"))?.textContent??""),/核對排程的最後一筆/)
    assert.ok((await brief.boundingBox()).height<=90,"two preview lines, not the whole brief")
    assert.equal(await thread.locator(".pa-thread-brief-slot .pa-markdown").count(),0,"the full brief is not rendered in the card")
    await brief.click()
    const dialog=page.locator("dialog.pa-thread-brief-sheet[open]")
    await dialog.waitFor()
    assert.match(await dialog.innerText(),/第 14 筆/)
    assert.equal(await dialog.locator("strong").first().innerText(),"核對排程的最後一筆")
    await shot("brief-dialog")
    await page.keyboard.press("Escape")
    await dialog.waitFor({state:"detached"})
    assert.equal(await page.evaluate(()=>document.activeElement?.classList.contains("pa-thread-brief")),true,"focus returns to the card after Esc")
    await brief.click()
    await dialog.waitFor()
    await dialog.getByRole("button",{name:"關閉"}).click()
    await dialog.waitFor({state:"detached"})
    assert.equal(await page.evaluate(()=>document.activeElement?.classList.contains("pa-thread-brief")),true,"focus returns to the card after close")
  })
  await check(`${width} the running thread lists its steps only once`,async()=>{
    assert.equal(await thread.locator(".pa-trace-summary").count(),0,"no 查看處理過程 chip while the card shows the steps")
    assert.equal(await thread.locator(".pa-working .pa-trace-list").count(),0)
  })
  await check(`${width} a new step arrives through the stream without a reload`,async()=>{
    await page.evaluate(at=>window.botsFixture.a.threadStep("check","tool_call","`npm run check -- --filter schedule`\ncompleted\nok",true,at),new Date(start).toISOString())
    await page.evaluate(at=>window.botsFixture.a.threadStep("summary","tool_call","Write `notes/summary.md`\nin_progress",false,at),new Date(start).toISOString())
    await until(page,async()=>/summary\.md/.test(await card.innerText()),"new step")
    assert.match(await card.innerText(),/檢查 npm run check 通過/)
  })
  await check(`${width} six quiet minutes mark the thread possibly stuck`,async()=>{
    await card.locator("summary.pa-working").click()
    assert.equal(await card.evaluate(node=>node.open),false)
    await page.clock.fastForward(6*60*1000)
    await until(page,async()=>/可能卡住/.test(await card.locator("summary.pa-working").innerText()),"stuck")
    assert.equal(await card.locator(".pa-thread-progress-badge").isVisible(),true,"the badge shows on the collapsed row")
    await shot("stuck-collapsed")
    await card.locator("summary.pa-working").click()
    await card.getByText(/超過 5 分鐘沒有新動態/).waitFor()
    await card.getByRole("button",{name:"補充訊息"}).waitFor()
    await card.locator(".pa-background-stop").waitFor()
  })
  await shot("stuck")
  await check(`${width} the thread has one working line, the card's own row`,async()=>{
    // The card's own row is the thread's only working line. The thread panel sits inside the main
    // chat's surface, so look only inside the chat that owns the thread header.
    const own=page.locator(".pa-chat:has(> .pa-thread-header)")
    assert.deepEqual(await own.locator(".pa-working").evaluateAll(nodes=>nodes.map(n=>n.parentElement.className)),["pa-working-steps pa-flow-disclosure pa-thread-progress"])
    assert.equal(await own.locator(".pa-working-transition").count(),0)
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
