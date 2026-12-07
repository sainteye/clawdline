/** Library thumbnails, the space line and deleting old files, in the real UI against a task-owned Go HTTP/SQLite fixture.
 * Run through TestProjectAssistantLibraryPruneBrowser (internal/daemon/projectassistants). It deletes only the fixture's files. */
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {spawn} from "node:child_process"
import {mkdir,mkdtemp,readFile,writeFile,rm,readdir,access} from "node:fs/promises"
import {constants} from "node:fs"
import {homedir} from "node:os"
import path from "node:path"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"
const {BOTS_ORIGIN:upstream,BOTS_TOKEN:token,BOTS_MACHINE:machine,BOTS_BOT:bot,BOTS_ARTIFACTS:artifacts}=process.env
assert.ok(upstream&&token&&machine&&bot&&artifacts)
await mkdir(artifacts,{recursive:true})
const root=fileURLToPath(new URL("..",import.meta.url)),work=path.join(path.dirname(artifacts),"work")
await mkdir(work,{recursive:true})
async function testBrowser() {
  if(process.env.CHROME){await access(process.env.CHROME,constants.X_OK);return process.env.CHROME}
  // Discover only the existing Playwright browser cache; never install a browser.
  const cache=process.env.PLAYWRIGHT_BROWSERS_PATH??(process.platform==="darwin"?path.join(homedir(),"Library/Caches/ms-playwright"):process.platform==="win32"?path.join(process.env.LOCALAPPDATA??path.join(homedir(),"AppData/Local"),"ms-playwright"):path.join(process.env.XDG_CACHE_HOME??path.join(homedir(),".cache"),"ms-playwright"))
  const entries=await readdir(cache,{withFileTypes:true})
  const shells=entries.filter(entry=>entry.isDirectory()&&/^chromium_headless_shell-\d+$/.test(entry.name)).sort((a,b)=>Number(b.name.split("-").at(-1))-Number(a.name.split("-").at(-1)))
  const suffix=process.platform==="darwin"?"chrome-mac/headless_shell":process.platform==="win32"?"chrome-win/headless_shell.exe":"chrome-linux/headless_shell"
  for(const shell of shells){const executable=path.join(cache,shell.name,suffix);try{await access(executable,constants.X_OK);return executable}catch{}}
  throw Error("No installed Playwright Chromium headless shell. Set PLAYWRIGHT_BROWSERS_PATH or CHROME to the existing test browser; this harness installs nothing.")
}
const bundle=await build({stdin:{contents:`
import React,{useEffect,useState} from "react";import {createRoot} from "react-dom/client";
import {OutputLibrary} from "./src/project-assistants/OutputLibrary";
import {OutputCard} from "./src/project-assistants/OutputCard";
import {InputCard} from "./src/project-assistants/InputCard";
import {BotPicture} from "./src/project-assistants/ChatRows";
import {ProjectAssistantSourceClient} from "./src/cloud/project-assistants";
import {words} from "./src/project-assistants/words";import {bootCatalog} from "./src/catalog";
import "./src/project-assistants/styles.css";import "./src/project-assistants/topic-memory.css";
window.fixtureErrors=[];window.addEventListener("error",e=>window.fixtureErrors.push(e.message));window.addEventListener("unhandledrejection",e=>window.fixtureErrors.push(String(e.reason)));
const q=new URL(location.href).searchParams,lang=q.get("lang");localStorage.setItem("ui_language",lang);await bootCatalog(tag=>"/catalog/"+tag+".json");
const grant={accountKey:"local",readerID:"synthetic-reader",machineID:${JSON.stringify(machine)},authorizationRevision:"grant",apiLevel:999,paired:true,online:true,writable:true};
const source=new ProjectAssistantSourceClient(grant,(input,init)=>fetch("/proxy"+input,init),()=>grant);
const got=await source.get({machine_id:grant.machineID,bot_id:${JSON.stringify(bot)}},new AbortController().signal);
const w=words(lang);
async function shared(){
  const all=[];let cursor="",epoch="",mode="snapshot"
  for(let i=0;i<5;i++){
    const page=await source.view({key:got.bot.key,conversation_id:got.bot.conversation_id,mode,source_epoch:epoch,cursor,after_seq:0,page_size:100},new AbortController().signal)
    for(const item of page.items)if(item.message&&(item.message.output||item.message.files?.length||item.message.attachments?.length))all.push(item.message)
    if(!page.next_cursor)break
    cursor=page.next_cursor;epoch=page.source_epoch;mode="history"
  }
  return all.sort((a,b)=>a.seq-b.seq)
}
function Chat(){
  const [messages,setMessages]=useState(null),[round,setRound]=useState(0)
  window.reloadChat=()=>setRound(n=>n+1)
  useEffect(()=>{setMessages(null);void shared().then(setMessages)},[round])
  if(!messages)return null
  return <section className="pa-fixture-chat" data-round={round}>{messages.map(m=><div className="pa-message-bubble" key={m.id} data-message={m.id}>
    {m.files?.map(file=><InputCard key={file.id} message={m} file={file} source={source} w={w}/>)}
    {(m.attachments?.length??0)>0&&<div className="pa-message-pictures">{m.attachments.map(a=><BotPicture key={a.id} id={a.id} deleted={a.deleted} localURL={null} source={source} botKey={got.bot.key} w={w}/>)}</div>}
    {m.output&&<OutputCard message={m} source={source} w={w}/>}
  </div>)}</section>
}
function Fixture(){
  const view=q.get("view")
  return <div className="project-assistants" style={{padding:12}}>{view==="chat"?<Chat/>:<OutputLibrary embedded source={source} bot={got.bot} messages={[]} w={w} onClose={()=>{}}/>}</div>
}
createRoot(document.getElementById("app")).render(<Fixture/>);
`,resolveDir:root,loader:"tsx"},bundle:true,write:false,outdir:"out",entryNames:"prune",format:"esm",platform:"browser",jsx:"automatic",define:{"process.env.NODE_ENV":'"development"'}})
const files=new Map(bundle.outputFiles.map(f=>["/"+path.basename(f.path),f.contents])),requests=[]
const server=createServer(async(req,res)=>{try{
  const url=new URL(req.url,"http://fixture")
  if(url.pathname.startsWith("/proxy/")){
    const route=url.pathname.slice("/proxy".length)+url.search,headers={Authorization:"Bearer "+token}
    let body
    if(req.method!=="GET"){const chunks=[];for await(const chunk of req)chunks.push(chunk);body=Buffer.concat(chunks);headers["Content-Type"]="application/json";if(req.headers["idempotency-key"])headers["Idempotency-Key"]=req.headers["idempotency-key"]}
    const answer=await fetch(upstream+route,{method:req.method,body,headers}),bytes=Buffer.from(await answer.arrayBuffer())
    requests.push({method:req.method,path:route,status:answer.status,body:body&&route.includes("/library/")?JSON.parse(body.toString()):undefined,answer:route.includes("/library/")?JSON.parse(bytes.toString()):undefined})
    res.writeHead(answer.status,{"Content-Type":answer.headers.get("content-type")??"application/json"});res.end(bytes);return
  }
  if(url.pathname.startsWith("/catalog/")){res.setHeader("Content-Type","application/json");res.end(await readFile(path.join(root,"public/catalogs",path.basename(url.pathname))));return}
  if(files.has(url.pathname)){res.setHeader("Content-Type",url.pathname.endsWith(".css")?"text/css":"text/javascript");res.end(files.get(url.pathname));return}
  res.setHeader("Content-Type","text/html");res.end('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="stylesheet" href="/prune.css"><body style="margin:0;background:#080808;color:#eee;font-family:system-ui"><div id="app"></div><script type="module" src="/prune.js"></script>')
}catch(e){res.writeHead(500);res.end(String(e))}})
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve));const origin=`http://127.0.0.1:${server.address().port}`
const profile=await mkdtemp(path.join(work,"prune-profile-")),executable=await testBrowser()
const chrome=spawn(executable,["--headless=new","--remote-debugging-port=0","--use-mock-keychain","--user-data-dir="+profile,"--no-first-run","--no-default-browser-check","--disable-features=OmniboxEverywhere","about:blank"],{stdio:["ignore","ignore","pipe"]})
let ws
const shot=async(send,sessionId,name)=>{const {data}=await send("Page.captureScreenshot",{format:"png",captureBeyondViewport:true},sessionId);await writeFile(path.join(artifacts,name),Buffer.from(data,"base64"))}
try {
  const endpoint=await new Promise((resolve,reject)=>{let output="";const timer=setTimeout(()=>reject(Error("Chrome startup timeout: "+output)),20000);chrome.on("error",reject);chrome.on("exit",(code,signal)=>{clearTimeout(timer);reject(Error("Chrome exited: "+code+" "+signal+" "+output))});chrome.stderr.on("data",chunk=>{output+=chunk;const match=/DevTools listening on (ws:\/\/\S+)/.exec(output);if(match){clearTimeout(timer);resolve(match[1])}})})
  ws=new WebSocket(endpoint);await new Promise((resolve,reject)=>{ws.addEventListener("open",resolve);ws.addEventListener("error",reject)})
  let serial=0;const pending=new Map()
  ws.addEventListener("message",event=>{const message=JSON.parse(String(event.data));if(!message.id)return;const job=pending.get(message.id);pending.delete(message.id);if(message.error)job?.reject(Error(message.error.message));else job?.resolve(message.result)})
  const send=(method,params={},sessionId)=>new Promise((resolve,reject)=>{const id=++serial,timer=setTimeout(()=>reject(Error(method+" timed out")),15000);pending.set(id,{resolve:v=>{clearTimeout(timer);resolve(v)},reject:e=>{clearTimeout(timer);reject(e)}});ws.send(JSON.stringify({id,method,params,sessionId}))})
  const open=async(query,width)=>{
    const {targetId}=await send("Target.createTarget",{url:"about:blank"}),{sessionId}=await send("Target.attachToTarget",{targetId,flatten:true})
    await send("Page.enable",{},sessionId);await send("Runtime.enable",{},sessionId)
    await send("Emulation.setDeviceMetricsOverride",{width,height:844,deviceScaleFactor:2,mobile:width<700},sessionId)
    await send("Page.navigate",{url:origin+"/?"+query},sessionId)
    const run=async expression=>{const r=await send("Runtime.evaluate",{expression,awaitPromise:true,returnByValue:true,userGesture:true},sessionId);if(r.exceptionDetails)throw Error(r.exceptionDetails.exception?.description??r.exceptionDetails.text);return r.result.value}
    const until=async expression=>{const deadline=Date.now()+10000;while(!await run(expression)){if(Date.now()>deadline)throw Error("Timed out waiting for: "+expression);await new Promise(r=>setTimeout(r,50))}}
    const click=async text=>run(`(()=>{const b=[...document.querySelectorAll("button")].find(b=>b.textContent===${JSON.stringify(text)}&&!b.disabled);if(!b)throw Error("Missing button: "+${JSON.stringify(text)}+" in "+[...document.querySelectorAll("button")].map(b=>b.textContent).join("|"));b.click()})()`)
    return {targetId,sessionId,run,until,click}
  }
  const results={}
  for(const [lang,width] of [["zh-Hant",390],["en",1280]]){
    const zh=lang!=="en"
    const page=await open("lang="+lang,width)
    const {run,until,click}=page
    await until('!!document.querySelector(".pa-library")&&!!document.querySelector(".pa-library-usage")')
    // Load every page first, so the counts below compare the whole Library.
    for(let page=0;page<10&&await run('[...document.querySelectorAll("button")].some(b=>/Earlier|較早/.test(b.textContent))');page++){
      await until('[...document.querySelectorAll("button")].some(b=>/Earlier|較早/.test(b.textContent)&&!b.disabled)')
      await run('[...document.querySelectorAll("button")].find(b=>/Earlier|較早/.test(b.textContent)).click()')
      await until('!document.querySelector(".pa-library .pa-form-body > [role=status]")')
    }
    assert.equal(await run('[...document.querySelectorAll("button")].some(b=>/Earlier|較早/.test(b.textContent))'),false,"every Library page loads")
    await until('!![...document.querySelectorAll("[data-library-kind=picture]")].length')
    // Every picture row carries a thumbnail square; the rendered ones decode.
    await until('[...document.querySelectorAll("[data-library-kind=picture]")].every(row=>row.querySelector(".pa-library-thumb img")?.complete&&row.querySelector(".pa-library-thumb img").naturalWidth>0)')
    const before={rows:await run('document.querySelectorAll("[data-library-kind]").length'),usage:await run('document.querySelector(".pa-library-usage").textContent')}
    await shot(send,page.sessionId,`library-thumbs-${lang}-${width}.png`)
    if(zh){
      await click("刪除舊檔案")
      await run('document.querySelector(".pa-library-prune input[value=\\"custom\\"]").click()')
      await until('!!document.querySelector(".pa-library-prune-custom input")')
      assert.equal(await run('document.querySelector(".pa-library-prune-actions button[type=submit]").disabled'),true,"an empty custom day count cannot be checked")
      await run('document.querySelector(".pa-library-prune input[value=\\"30\\"]").click()')
      await click("查看會刪除的檔案")
      await until('/會刪除 30 天前的 \\d+ 個檔案/.test(document.querySelector(".pa-library-prune [role=status]")?.textContent??"")')
      const preview=await run('document.querySelector(".pa-library-prune [role=status]").textContent')
      await shot(send,page.sessionId,`library-prune-preview-${lang}-${width}.png`)
      const dry=requests.findLast(r=>r.path.includes("/library/prune"))
      assert.equal(dry.body.dry_run,true);assert.equal(dry.body.older_than_days,30)
      assert.equal(await run('document.querySelectorAll("[data-library-kind]").length'),before.rows,"a preview deletes nothing")
      await run('document.querySelector(".pa-library-prune-delete").click()')
      await until('/已刪除 \\d+ 個檔案/.test(document.querySelector(".pa-library-prune [role=status]")?.textContent??"")')
      const done=await run('document.querySelector(".pa-library-prune [role=status]").textContent')
      const real=requests.findLast(r=>r.path.includes("/library/prune"))
      assert.equal(real.body.dry_run,false);assert.equal(real.status,200);assert.equal(real.answer.failed,0)
      assert.equal(real.answer.files,dry.answer.files,"the confirmed deletion matches its preview")
      await until(`document.querySelectorAll("[data-library-kind]").length===${before.rows}-${dry.answer.files}`)
      await until(`document.querySelector(".pa-library-usage")?.textContent!==${JSON.stringify(before.usage)}`)
      results.prune={preview,done,dry:dry.answer,real:real.answer,usageBefore:before.usage,usageAfter:await run('document.querySelector(".pa-library-usage").textContent'),rowsBefore:before.rows,rowsAfter:await run('document.querySelectorAll("[data-library-kind]").length')}
      await shot(send,page.sessionId,`library-prune-done-${lang}-${width}.png`)
      // Running the same deletion again finds nothing left.
      await click("關閉");await click("刪除舊檔案");await click("查看會刪除的檔案")
      await until('document.querySelector(".pa-library-prune [role=status]")?.textContent==="沒有 30 天前的檔案。"')
    }
    results[lang]={width,...before,errors:await run("window.fixtureErrors")}
    assert.deepEqual(results[lang].errors,[])
    await send("Target.closeTarget",{targetId:page.targetId})
  }
  // The chat keeps the deleted files' cards and says they were deleted.
  for(const [lang,width] of [["zh-Hant",390],["en",1280]]){
    const page=await open("view=chat&lang="+lang,width),deleted=lang==="en"?"File deleted":"檔案已刪除"
    await page.until('!!document.querySelector(".pa-fixture-chat")')
    await page.until(`document.querySelectorAll(".pa-file-deleted").length>=3&&[...document.querySelectorAll(".pa-file-deleted")].every(e=>e.textContent.includes(${JSON.stringify(deleted)}))`)
    results["chat-"+lang]={deleted:await page.run('[...document.querySelectorAll(".pa-file-deleted")].map(e=>e.textContent)'),live:await page.run('document.querySelectorAll(".pa-message-pictures img").length'),errors:await page.run("window.fixtureErrors")}
    await shot(send,page.sessionId,`chat-deleted-${lang}-${width}.png`)
    await send("Target.closeTarget",{targetId:page.targetId})
  }
  await writeFile(path.join(artifacts,"prune-results.json"),JSON.stringify(results,null,2));console.log(JSON.stringify(results))
}finally{
  await writeFile(path.join(artifacts,"prune-requests.json"),JSON.stringify(requests,null,2));ws?.close();chrome.kill()
  await new Promise(resolve=>chrome.exitCode!==null||chrome.signalCode!==null?resolve():chrome.once("exit",resolve));server.closeAllConnections();await new Promise(resolve=>server.close(resolve));await rm(profile,{recursive:true,force:true})
}
