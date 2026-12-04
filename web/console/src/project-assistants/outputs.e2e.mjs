/** The browser reads the actual owned-MCP publications over the real HTTP gate. */
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir,readFile,writeFile} from "node:fs/promises"
import {createHash} from "node:crypto"
import path from "node:path"
import {fileURLToPath,pathToFileURL} from "node:url"
import {build} from "esbuild"

const {BOTS_ORIGIN:upstream,BOTS_TOKEN:token,BOTS_ARTIFACTS:artifacts}=process.env
// ARTIFACT_LINKS_ONLY=1 runs only the link boundary below, which needs no Go fixture.
const linksOnly=process.env.ARTIFACT_LINKS_ONLY==="1"
if(!artifacts||(!linksOnly&&(!upstream||!token)))throw new Error("Requires the task-owned Go MCP/HTTP fixture")
await mkdir(artifacts,{recursive:true})
if(!process.env.PLAYWRIGHT_MODULE)throw new Error("Set PLAYWRIGHT_MODULE to the installed local Playwright module")
const {chromium,webkit}=await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE).href)
const bundle=await build({entryPoints:[fileURLToPath(new URL("./outputs.fixture.tsx",import.meta.url))],bundle:true,write:false,outfile:"outputs.js",format:"esm",platform:"browser",jsx:"automatic",define:{"process.env.NODE_ENV":'"development"'}})
const catalogs=new Map(await Promise.all(["en","zh-Hant"].map(async tag=>[`/catalog/${tag}.json`,await readFile(new URL(`../../public/catalogs/${tag}.json`,import.meta.url))])))
const content=new Map(bundle.outputFiles.map(f=>["/"+path.basename(f.path),f.contents]))
// A bare host for the link boundary: the real artifactFrame and subscribeArtifactLinks.
const linkHost=await build({stdin:{contents:'import {artifactFrame,subscribeArtifactLinks} from "./outputs.ts";const f=document.createElement("iframe");f.className="pa-artifact-frame";f.setAttribute("sandbox","allow-scripts");f.referrerPolicy="no-referrer";f.srcdoc=artifactFrame(window.ARTIFACT_HTML);document.body.append(f);subscribeArtifactLinks()',resolveDir:fileURLToPath(new URL(".",import.meta.url)),loader:"ts"},bundle:true,write:false,format:"esm",platform:"browser"})
content.set("/links.js",linkHost.outputFiles[0].contents)
const LINK_ARTIFACT=`<meta name="referrer" content="unsafe-url"><style>body{font:16px sans-serif}</style>
<p><a id="ext" href="https://example.invalid/report">Reference</a> <a href="#far">Jump</a> <button id="flood">Flood</button></p>
<img id="pic" referrerpolicy="unsafe-url" src="https://images.invalid/pic.png" width="10" height="10">
<div style="height:3000px"></div><h2 id="far">Far section</h2>
<script>
document.getElementById("flood").addEventListener("click",function(){
  // A real click on a button that is not a link, then forged messages every 200 ms for 5 s.
  var n=0,t=setInterval(function(){n++;var m={type:"clawdline:artifact-open-link",href:"https://example.invalid/forged"+n,key:"0123456789abcdef0123456789abcdef",seq:n,at:performance.timeOrigin+performance.now()};
    parent.postMessage(m,"*");top.postMessage(m,"*");document.getElementById("ext").click();if(n>=25)clearInterval(t)},200)})
</script>`
let reads=0
const server=createServer(async(req,res)=>{
  try{
    if(req.url.startsWith("/v1/")){
      if(req.url.includes("/output?"))reads++
      const chunks=[];for await(const chunk of req)chunks.push(chunk)
      const body=Buffer.concat(chunks),headers={Authorization:`Bearer ${token}`}
      if(req.headers['content-type'])headers['Content-Type']=req.headers['content-type']
      if(req.headers['idempotency-key'])headers['Idempotency-Key']=req.headers['idempotency-key']
      const r=await fetch(upstream+req.url,{method:req.method,headers,...(body.length?{body}:{})})
      if(!r.ok)console.log("HTTP refusal",req.url,r.status)
      res.writeHead(r.status,{"Content-Type":r.headers.get("content-type")??"application/json"});res.end(Buffer.from(await r.arrayBuffer()));return
    }
    const pathname=new URL(req.url,"http://fixture").pathname
    if(pathname==="/links.html"){res.setHeader("Content-Type","text/html");res.end(`<!doctype html><meta charset="utf-8"><style>iframe{width:600px;height:400px}</style><textarea aria-label="Console draft"></textarea><script>window.ARTIFACT_HTML=${JSON.stringify(LINK_ARTIFACT).replaceAll("<","\\u003c")}</script><script type="module" src="/links.js"></script>`);return}
    if(pathname==="/fixture.json"){res.setHeader("Content-Type","application/json");res.end(JSON.stringify({machine:process.env.BOTS_MACHINE,bot:process.env.BOTS_BOT}));return}
    if(catalogs.has(pathname)){res.setHeader("Content-Type","application/json");res.end(catalogs.get(pathname));return}
    if(content.has(pathname)){res.setHeader("Content-Type",pathname.endsWith(".css")?"text/css":"text/javascript");res.end(content.get(pathname));return}
    res.setHeader("Content-Type","text/html");res.end('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{margin:0}</style><link rel="stylesheet" href="/outputs.css"><div id="app"></div><script type="module" src="/outputs.js"></script>')
  }catch(e){res.writeHead(500);res.end(String(e))}
})
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`

/** Each link from an artifact opens at most once per real click on it, never
 * from forged messages or console typing; #fragment links scroll in the frame;
 * the artifact's own referrer policy cannot override no-referrer. Popups are
 * seen through the context, which page.route does not cover. */
async function linkBoundary(engine,launch){
  const browser=await launch()
  const context=await browser.newContext({viewport:{width:900,height:700}})
  const popups=[],images=[],errors=[]
  await context.route("https://**/*",r=>{
    const req=r.request()
    if(req.url().startsWith("https://images.invalid/")){images.push(req.headers()["referer"]??null);return r.fulfill({status:200,contentType:"image/gif",body:Buffer.from("R0lGODlhAQABAAAAACw=","base64")})}
    return r.fulfill({status:200,contentType:"text/html",body:"<p>external</p>"})
  })
  const page=await context.newPage()
  context.on("page",p=>popups.push(p))
  page.on("pageerror",e=>errors.push(String(e)))
  try{
    await page.goto(origin+"/links.html")
    const inner=page.frameLocator(".pa-artifact-frame").frameLocator("iframe")
    await inner.locator("#ext").waitFor()
    const innerFrame=()=>page.frames().find(f=>f.parentFrame()&&f.parentFrame()!==page.mainFrame())
    await page.waitForFunction(()=>document.querySelector(".pa-artifact-frame"))
    await inner.locator("#pic").evaluate(img=>img.complete||new Promise(r=>img.addEventListener("load",r,{once:true})))
    // S1: the artifact's meta and attribute are gone and no referrer reaches the image host.
    assert.deepEqual(images,[null],engine+": image request carried no Referer")
    assert.equal(await innerFrame().evaluate(()=>[...document.querySelectorAll('meta[name="referrer"]')].map(m=>m.content).join()),"no-referrer")
    assert.equal(await inner.locator("#pic").getAttribute("referrerpolicy"),null)
    // B2: a #fragment link scrolls the artifact and leaves it in place.
    await inner.getByRole("link",{name:"Jump",exact:true}).click()
    await page.waitForTimeout(200)
    assert.ok(await innerFrame().evaluate(()=>scrollY)>1000,engine+": #far scrolled into view")
    assert.equal(await inner.locator("#far").textContent(),"Far section")
    assert.equal(innerFrame().url(),"about:srcdoc")
    await innerFrame().evaluate(()=>scrollTo(0,0))
    // B1: typing in the console during a forged flood opens nothing.
    await inner.locator("#flood").click()
    await page.getByLabel("Console draft").click()
    await page.keyboard.type("typing in the console while the artifact floods",{delay:40})
    await page.waitForTimeout(5600)
    assert.equal(popups.length,0,engine+": forged messages and console typing opened "+popups.map(p=>p.url()))
    // B1: one real link click, then a forged flood, opens exactly one URL.
    await inner.locator("#flood").click()
    await page.waitForTimeout(1100)
    await inner.locator("#ext").click()
    await page.waitForTimeout(5600)
    assert.equal(popups.length,1,engine+": opened "+popups.map(p=>p.url()))
    await popups[0].waitForLoadState().catch(()=>{})
    assert.equal(popups[0].url(),"https://example.invalid/report")
    assert.equal(await popups[0].evaluate(()=>window.opener),null,engine+": no opener")
    assert.deepEqual(errors,[])
    await page.screenshot({path:path.join(artifacts,engine+"-links.png")})
    return {engine,popups:popups.map(p=>p.url()),imageReferer:images,anchorScrolled:true}
  }finally{await browser.close()}
}
const linkEvidence=[await linkBoundary("chromium",()=>chromium.launch({headless:true,executablePath:process.env.CHROME,args:["--disable-features=OmniboxEverywhere"]}))]
if(process.env.ARTIFACT_LINKS_WEBKIT==="1")linkEvidence.push(await linkBoundary("webkit",()=>webkit.launch({headless:true})))
await writeFile(path.join(artifacts,"link-evidence.json"),JSON.stringify(linkEvidence,null,2)+"\n")
if(linksOnly){server.closeAllConnections();await new Promise(resolve=>server.close(resolve));process.exit(0)}

const browser=await chromium.launch({headless:true,executablePath:process.env.CHROME,args:["--disable-features=OmniboxEverywhere"]})
const evidence=[]
try{
  for(const [language,width,height] of [["en",1280,900],["zh-Hant",390,844]]){
    const context=await browser.newContext({viewport:{width,height},locale:language==="en"?"en-US":"zh-TW",acceptDownloads:true}),errors=[],external=[],popups=[]
    const page=await context.newPage()
    context.on("page",p=>popups.push(p))
    page.on("pageerror",e=>errors.push(String(e)))
    // Context routing also sees requests from popups the artifact's links open.
    await context.route("https://**/*",r=>{external.push(r.request().url());return r.abort()})
    await page.goto(origin+"/?lang="+language)
    const zh=language!=="en",close=zh?"關閉":"Close"
    try{await page.locator(".pa-output-card").first().waitFor({timeout:10000})}catch(e){console.log("page errors",errors,"body",await page.locator("body").innerText());await page.screenshot({path:path.join(artifacts,"failure.png"),fullPage:true});throw e}
    assert.equal(await page.locator(".pa-output-card").count(),4,"two files and two artifact publish cards; retries create none")
    const reply=page.locator("article").filter({hasText:"You can open it here."})
    const openReport=reply.getByRole("button",{name:"Interactive report",exact:true})
    assert.equal(await openReport.count(),1,"the last reply has one shortcut for both versions of its artifact")
    await page.waitForFunction(() => {
      const bounds = document.querySelector(".pa-reply-artifacts button")?.getBoundingClientRect()
      return bounds && bounds.top >= 0 && bounds.bottom <= innerHeight
    })
    assert.equal(await page.locator("article").filter({hasText:"The report is ready."}).getByRole("button",{name:"Interactive report",exact:true}).count(),0)
    await page.screenshot({path:path.join(artifacts,language+"-chat.png"),fullPage:true})
    await page.locator(".pa-output-card>button").filter({hasText:"result.bin"}).click()
    const dialog=page.locator(".pa-output-overlay")
    await dialog.getByRole("button",{name:zh?"下載檔案":"Download file",exact:true}).waitFor()
    const download=page.waitForEvent("download");await dialog.getByRole("button",{name:zh?"下載檔案":"Download file",exact:true}).click();const file=await download
    const saved=path.join(artifacts,language+"-result.bin");await file.saveAs(saved)
    const expected=Buffer.alloc(384*1024+4);for(let i=0;i<expected.length;i++)expected[i]=[0,255,3,10][i%4]
    assert.deepEqual(await readFile(saved),expected,"verified bytes save exactly")
    assert.equal(await dialog.getByRole("heading",{name:"閱讀手冊"}).count(),0)
    await dialog.getByRole("button",{name:close,exact:true}).click()
    await page.locator(".pa-output-card>button").filter({hasText:"guide.MD"}).click()
    const markdown=page.getByRole("dialog",{name:"guide.MD",exact:true})
    await markdown.getByRole("heading",{name:"閱讀手冊",exact:true}).waitFor({timeout:3000})
    await markdown.getByRole("listitem").filter({hasText:"First item"}).waitFor()
    await markdown.getByRole("cell",{name:"Ready",exact:true}).waitFor()
    assert.equal(await markdown.locator("pre").textContent(),"example command")
    assert.equal(await markdown.getByRole("link",{name:"Unsafe"}).count(),0)
    assert.equal(await markdown.locator("script").count(),0)
    assert.equal(await page.locator("body").getAttribute("data-markdown-executed"),null)
    assert.equal(await markdown.evaluate(el=>el.scrollWidth),await markdown.evaluate(el=>el.clientWidth))
    const markdownDownload=page.waitForEvent("download")
    await markdown.getByRole("button",{name:zh?"下載檔案":"Download file",exact:true}).click()
    const markdownSaved=path.join(artifacts,language+"-guide.MD")
    await(await markdownDownload).saveAs(markdownSaved)
    assert.match(await readFile(markdownSaved,"utf8"),/^# 閱讀手冊\n\n- First item/)
    await page.screenshot({path:path.join(artifacts,language+"-markdown.png"),fullPage:true})
    await page.keyboard.press("Escape")
    await markdown.waitFor({state:"detached"})
    const chatDraft=page.locator(".pa-chat .pa-composer textarea")
    await chatDraft.fill("Synthetic main chat draft")
    // Opening the first artifact card follows the newest whole snapshot.
    await page.locator(".pa-artifact-card").first().scrollIntoViewIfNeeded()
    const preview=page.locator(".pa-artifact-preview iframe").first()
    await preview.waitFor({state:"attached"})
    assert.match(await preview.getAttribute("srcdoc"),/Interactive report/)
    assert.equal(await preview.evaluate(el=>getComputedStyle(el).pointerEvents),"none")
    await openReport.click()
    try {
      await page.frameLocator(".pa-artifact-frame").frameLocator("iframe").getByRole("button",{name:"Try interaction",exact:true}).waitFor({timeout:9000})
    } catch(error) {
      await page.screenshot({path:path.join(artifacts,language+"-artifact-failure.png"),fullPage:true})
      console.log("Artifact workspace diagnosis",await page.locator("dialog,[role=dialog]").allTextContents(),page.frames().map(frame=>frame.url()),errors)
      throw error
    }
    const workspace=page.getByRole("dialog",{name:"Interactive report"})
    const share=workspace.getByLabel(zh?"分享 Artifact":"Share artifact")
    assert.equal(await workspace.evaluate(el=>el.offsetWidth),width)
    const inner=page.frameLocator(".pa-artifact-frame").frameLocator("iframe")
    assert.equal(await inner.locator("#isolation").textContent(),"Isolated 2")
    await inner.getByRole("button",{name:"Try interaction",exact:true}).click();await inner.getByRole("button",{name:"Clicked",exact:true}).waitFor()
    assert.equal(await page.locator("body").getAttribute("data-compromised"),null)
    await inner.getByRole("link",{name:"Reference",exact:true}).click();await inner.getByRole("button",{name:"Clicked",exact:true}).waitFor()
    // The real click opens exactly the link, in a new page with no opener.
    await page.waitForTimeout(300)
    assert.deepEqual(popups.map(p=>p.url().replace(/^chrome-error:.*/,"error")).length,1,"one popup for one link click")
    assert.deepEqual(external,["https://example.invalid/report"],"the only external request is the clicked link")
    await popups[0].close()
    await page.screenshot({path:path.join(artifacts,language+"-artifact.png"),fullPage:true})
    await share.click()
    const htmlDownload=page.waitForEvent("download");await workspace.getByRole("button",{name:zh?"另存 HTML":"Save as HTML",exact:true}).click()
    const htmlSaved=path.join(artifacts,language+"-report.html");await(await htmlDownload).saveAs(htmlSaved);assert.match(await readFile(htmlSaved,"utf8"),/Interactive report/)
    await inner.getByRole("button",{name:"Try blocked navigation",exact:true}).click();await page.waitForTimeout(100)
    assert.deepEqual(external,["https://example.invalid/report"],"scripted navigation is blocked by the trusted wrapper before a request")
    assert.equal(popups.length,1,"scripted navigation opens no page")
    await workspace.getByRole("button",{name:zh?"檢查新訊息":"Check for updates",exact:true}).click()
    await inner.getByRole("button",{name:"Try interaction",exact:true}).waitFor()
    const artifactDraft=workspace.locator(".pa-composer textarea")
    await artifactDraft.fill("Synthetic document change")
    await artifactDraft.press("Escape")
    assert.equal(await workspace.isVisible(),true,"Escape in an editor keeps the viewer open")
    assert.match(await artifactDraft.getAttribute("aria-label"),/Interactive report/)
    const quoteMessageID=await page.locator(".pa-artifact-card").last().evaluate(card=>card.closest("[data-message-id]").dataset.messageId)
    const inset=await artifactDraft.evaluate(el=>el.getBoundingClientRect().left-el.closest("form").getBoundingClientRect().left+parseFloat(getComputedStyle(el).paddingLeft))
    assert.ok(inset>=14,`artifact composer text is only ${inset}px from the left border`)
    let sent,release
    let pending=new Promise(resolve=>release=resolve)
    let accept=false
    await page.route("**/v1/project-assistants/*/messages",async route=>{
      if(route.request().method()!=="POST")return route.continue()
      sent=route.request().postDataJSON()
      await pending
      if(accept){
        await route.fulfill({json:{contract_version:"project-assistants.v1",receipt:{command:sent.command,id:"synthetic-receipt",resource_id:"synthetic-turn",event_seq:0,state:"accepted"}}})
      }else await route.fulfill({status:409,json:{contract_version:"project-assistants.v1",error:{code:"pa_stale_version",field:"synthetic_REFUSAL"}}})
    })
    await workspace.locator(".pa-send").click()
    await workspace.getByText(zh?"傳送中…":"Sending…",{exact:true}).waitFor()
    assert.equal(await workspace.locator(".pa-send").isDisabled(),true)
    release()
    await workspace.getByRole("alert").waitFor()
    assert.equal(sent.quote_message_id,quoteMessageID)
    assert.equal(sent.text,"Synthetic document change")
    assert.equal(await artifactDraft.inputValue(),"Synthetic document change")
    accept=true;pending=new Promise(resolve=>release=resolve)
    await workspace.locator(".pa-send").click()
    await workspace.getByText(zh?"傳送中…":"Sending…",{exact:true}).waitFor()
    release()
    await workspace.getByText(zh?"訊息已送出":"Message sent",{exact:true}).waitFor()
    assert.equal(await artifactDraft.inputValue(),"")
    await workspace.getByRole("button",{name:zh?"查看對話":"View conversation",exact:true}).click()
    await workspace.waitFor({state:"detached"})
    assert.equal(await chatDraft.inputValue(),"Synthetic main chat draft")
    const before=reads;await page.waitForTimeout(100);assert.equal(reads,before,"closed viewer performs no further reads")
    await page.locator(".pa-chat-identity").click()
    const libraryName=zh?"檔案庫":"Library"
    await page.getByRole("tab",{name:libraryName,exact:true}).click()
    const library=page.getByRole("tabpanel",{name:libraryName,exact:true});await library.locator(".pa-output-card").first().waitFor()
    assert.equal(await library.locator(".pa-output-card").count(),3,"library deduplicates artifact revisions")
    await page.screenshot({path:path.join(artifacts,language+"-library.png"),fullPage:true})
    await library.locator(".pa-output-card>button").filter({hasText:"guide.MD"}).click()
    await markdown.getByRole("heading",{name:"閱讀手冊",exact:true}).waitFor()
    await markdown.getByRole("button",{name:close,exact:true}).click()
    assert.deepEqual(external,["https://example.invalid/report"],"sandbox blocks script network and popups before requests")
    assert.equal(popups.length,1,"the artifact's window.open opened nothing")
    assert.deepEqual(errors,[])
    evidence.push({language,width,height,downloadBytes:expected.length,sha256:createHash("sha256").update(expected).digest("hex"),cards:4,libraryItems:3,markdownPreview:true,scriptExecuted:true,parentDenied:true,storageDenied:true,scriptNavigationBlocked:true,externalRequests:external.length,linkPopups:popups.length})
    await context.close()
  }
  await writeFile(path.join(artifacts,"browser-evidence.json"),JSON.stringify({modelRequests:0,evidence},null,2)+"\n")
}finally{await browser.close();server.closeAllConnections();await new Promise(resolve=>server.close(resolve))}
