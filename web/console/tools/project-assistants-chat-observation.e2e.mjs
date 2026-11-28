/** Follow an accepted send through the real Chat, Cloud decoder, HTTP Host and SQLite. */
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {spawn} from "node:child_process"
import {access,mkdir,mkdtemp,readFile,readdir,rm,writeFile} from "node:fs/promises"
import {constants} from "node:fs"
import {userInfo,tmpdir} from "node:os"
import path from "node:path"
import {fileURLToPath} from "node:url"
import {build} from "esbuild"

const {BOTS_CLOUD_ORIGIN:cloud,BOTS_MACHINE:machine,BOTS_ARTIFACTS:artifacts,BOTS_CASE:scenario}=process.env
assert.ok(cloud&&machine&&artifacts,"requires the task-owned Go chat fixture")
await mkdir(artifacts,{recursive:true})
const root=fileURLToPath(new URL("..",import.meta.url)),fixture=path.join(root,"tools/fixtures/project-assistants-chat-observation.tsx")
async function testBrowser(){
  if(process.env.CHROME){await access(process.env.CHROME,constants.X_OK);return process.env.CHROME}
  const cache=process.env.PLAYWRIGHT_BROWSERS_PATH??(process.platform==="darwin"?path.join(userInfo().homedir,"Library/Caches/ms-playwright"):process.platform==="win32"?path.join(process.env.LOCALAPPDATA??path.join(userInfo().homedir,"AppData/Local"),"ms-playwright"):path.join(process.env.XDG_CACHE_HOME??path.join(userInfo().homedir,".cache"),"ms-playwright"))
  const shells=(await readdir(cache,{withFileTypes:true})).filter(e=>e.isDirectory()&&/^chromium_headless_shell-\d+$/.test(e.name)).sort((a,b)=>Number(b.name.split("-").at(-1))-Number(a.name.split("-").at(-1)))
  const suffix=process.platform==="darwin"?"chrome-mac/headless_shell":process.platform==="win32"?"chrome-win/headless_shell.exe":"chrome-linux/headless_shell"
  for(const shell of shells){const executable=path.join(cache,shell.name,suffix);try{await access(executable,constants.X_OK);return executable}catch{}}
  throw Error("No installed headless shell. This harness installs nothing.")
}
const files=new Map(),traffic=[],results=[]
let decisionAttempts=0,sendAttempts=0,finished=false,heldPermission,finishedAt
const follows=scenario==="follow"||scenario==="follow-busy"
let sent=false,started=false,failReads=scenario==="read-failure",holdNextSnapshot=false,releaseHeld,held=false
for(const name of ["current"]){
  const contents=(await readFile(fixture,"utf8")).replaceAll('"../../src/',JSON.stringify(path.join(root,"src/")).slice(0,-1))
  const bundle=await build({stdin:{contents,resolveDir:root,loader:"tsx"},bundle:true,write:false,outfile:name+".js",format:"esm",target:"es2022",platform:"browser",jsx:"automatic",nodePaths:[path.join(root,"node_modules"),path.join(root,"../node_modules")],define:{"process.env.NODE_ENV":'"development"',READ_MACHINE:JSON.stringify(machine)}})
  for(const file of bundle.outputFiles)files.set("/"+path.basename(file.path),file.contents)
}
const server=createServer(async(req,res)=>{
  try{
    const url=new URL(req.url,"http://fixture")
    if(url.pathname==="/finish"){
      await fetch(cloud+"/finish",{method:"POST"})
      finished=true
      finishedAt=performance.now()
      if(heldPermission)heldPermission.finishedAt=finishedAt
      res.writeHead(204);res.end();return
    }
    if(url.pathname==="/control"){
      if(url.searchParams.has("hold"))holdNextSnapshot=true
      if(url.searchParams.has("release")){releaseHeld?.();releaseHeld=undefined}
      if(url.searchParams.has("recover"))failReads=false
      if(url.searchParams.has("fail"))failReads=true
      res.setHeader("Content-Type","application/json");res.end(JSON.stringify({held}));return
    }
    if(url.pathname==="/relay"){
      const chunks=[];for await(const chunk of req)chunks.push(chunk)
      let raw=Buffer.concat(chunks).toString()
      const envelope=JSON.parse(raw)
      if(scenario==="event-backlog"&&finished&&envelope.mode==="events"){
        envelope.page_size=1
        raw=JSON.stringify(envelope)
      }
      const follow=envelope.type==="project-assistants.view-follow"
      const record={word:envelope.type,mode:follow?"events":envelope.mode,acceptedAt:performance.now()};traffic.push(record)
      if(follow&&scenario==="follow-busy"){
        record.status=429;record.returnedAt=performance.now()
        res.writeHead(429,{"Content-Type":"application/json"})
        res.end(JSON.stringify({error:{code:"cloud_ingress_busy"}}));return
      }
      if(scenario==="restart-held-mobile"&&envelope.type==="project-assistants.send")record.request=envelope.request
      if((sent||scenario==="restart-review-mobile")&&failReads&&envelope.type==="project-assistants.view"){
        record.status=503;record.returnedAt=performance.now();res.writeHead(503,{"Content-Type":"application/json"});res.end(JSON.stringify({body:{contract_version:"project-assistants.v1",error:{code:"pa_offline",field:"fixture_read",retry_after_seconds:0}}}));return
      }
      if(scenario==="decision-recovery"&&envelope.type==="project-assistants.answer"){
        decisionAttempts++
        if(decisionAttempts===1){
          record.status=400
          res.writeHead(400,{"Content-Type":"application/json"})
          res.end(JSON.stringify({error:{code:"malformed_command",layer:"mac_preflight",message:"Synthetic preflight refusal"}}))
          return
        }
        if(decisionAttempts===2){
          record.status=502
          res.writeHead(502,{"Content-Type":"application/json"})
          res.end("{}")
          return
        }
      }
      if(scenario==="restart-held-mobile"&&envelope.type==="project-assistants.send"&&++sendAttempts===1){
        record.status=502
        res.writeHead(502,{"Content-Type":"application/json"})
        res.end("{}")
        return
      }
      const answer=await fetch(cloud,{method:"POST",body:raw});let payload=await answer.text()
      // Capture the first post-send read against the admission fence, then
      // release the provider so later reads see the running fence.
      if(!scenario.startsWith("restart-")&&sent&&!started&&envelope.type==="project-assistants.view"&&["events","snapshot"].includes(envelope.mode)){
        started=true
        const transition=await fetch(cloud+"/start",{method:"POST"})
        assert.equal(transition.status,204,"the local provider must reach the new running binding")
        record.bindingTransition=true
      }
      if(envelope.type==="project-assistants.send"){
        sent=true
        if(scenario==="unknown"||scenario==="inspect")payload=JSON.stringify({body:{contract_version:"project-assistants.v1",error:{code:"pa_outcome_unknown",field:"fixture_write",retry_after_seconds:0}}})
        if(scenario==="malformed")payload=JSON.stringify({body:{contract_version:"project-assistants.v1"}})
      }
      if(envelope.type==="project-assistants.view"&&envelope.mode==="snapshot"&&holdNextSnapshot){
        holdNextSnapshot=false;held=true
        await new Promise(resolve=>releaseHeld=resolve);held=false
      }
      if((scenario==="slow-permissions"||scenario==="follow")&&started&&!heldPermission&&envelope.mode==="permissions"){
        heldPermission=record
        await new Promise(resolve=>setTimeout(resolve,6500))
      }
      if(scenario==="late-message"&&envelope.mode==="events"){
        const value=JSON.parse(payload),body=value.body
        if(body?.items){const previous=body.items.length;body.items=body.items.filter(row=>row.event?.message?.kind!=="assistant");record.delayedAssistantRows=previous-body.items.length;record.terminal=body.items.some(row=>row.event?.turn?.state==="succeeded");payload=JSON.stringify(value)}
      }
      if(scenario==="event-backlog"&&finished&&envelope.mode==="events"){
        const body=JSON.parse(payload).body
        record.hasMore=body?.has_more
        record.afterSeq=envelope.after_seq
        record.nextSeq=body?.next_seq
      }
      record.status=answer.status;record.returnedAt=performance.now();res.writeHead(answer.status,{"Content-Type":"application/json"});res.end(payload);return
    }
    if(url.pathname.startsWith("/catalog/")){res.setHeader("Content-Type","application/json");res.end(await readFile(path.join(root,"public/catalogs",path.basename(url.pathname))));return}
    if(files.has(url.pathname)){res.setHeader("Content-Type",url.pathname.endsWith(".css")?"text/css":"text/javascript");res.end(files.get(url.pathname));return}
    res.setHeader("Content-Type","text/html");res.end('<!doctype html><html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Synthetic chat observation proof</title><style>html,body,#app{height:100%;margin:0}</style><link rel="stylesheet" href="/current.css"><div id="app"></div><script type="module" src="/current.js"></script></html>')
  }catch(error){res.writeHead(500);res.end(JSON.stringify({error:String(error)}))}
})
await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
const origin=`http://127.0.0.1:${server.address().port}`,profile=await mkdtemp(path.join(tmpdir(),"clawdline-chat-observation-")),executable=await testBrowser()
const chrome=spawn(executable,["--headless=new","--remote-debugging-port=0","--use-mock-keychain","--user-data-dir="+profile,"--no-first-run","--no-default-browser-check","--disable-features=OmniboxEverywhere","about:blank"],{stdio:["ignore","ignore","pipe"]})
let ws
try{
  const endpoint=await new Promise((resolve,reject)=>{let output="";const timer=setTimeout(()=>reject(Error("Chrome startup: "+output)),20000);chrome.once("error",reject);chrome.once("exit",(code,signal)=>{clearTimeout(timer);reject(Error("Chrome exited: "+code+" "+signal+" "+output))});chrome.stderr.on("data",chunk=>{output+=chunk;const match=/DevTools listening on (ws:\/\/\S+)/.exec(output);if(match){clearTimeout(timer);resolve(match[1])}})})
  ws=new WebSocket(endpoint);await new Promise((resolve,reject)=>{ws.addEventListener("open",resolve);ws.addEventListener("error",reject)})
  let serial=0;const pending=new Map()
  ws.addEventListener("message",event=>{const message=JSON.parse(String(event.data)),job=pending.get(message.id);if(!job)return;pending.delete(message.id);message.error?job.reject(Error(message.error.message)):job.resolve(message.result)})
  const send=(method,params={},sessionId)=>new Promise((resolve,reject)=>{const id=++serial,timer=setTimeout(()=>{pending.delete(id);reject(Error(method+" timed out"))},15000);pending.set(id,{resolve:v=>{clearTimeout(timer);resolve(v)},reject:e=>{clearTimeout(timer);reject(e)}});ws.send(JSON.stringify({id,method,params,sessionId}))})
  const evaluate=async(sessionId,expression)=>{const reply=await send("Runtime.evaluate",{expression,awaitPromise:true,returnByValue:true},sessionId);if(reply.exceptionDetails)throw Error(reply.exceptionDetails.exception?.description??reply.exceptionDetails.text);return reply.result.value}
  const until=async(sessionId,expression)=>{const deadline=Date.now()+12000;while(Date.now()<deadline){if(await evaluate(sessionId,expression))return;await new Promise(r=>setTimeout(r,50))}await capture(sessionId,"failed-wait");throw Error("UI wait: "+expression+"\n"+await evaluate(sessionId,"document.body.innerText"))}
  const capture=async(sessionId,name)=>{
    const state=await evaluate(sessionId,"({visibility:document.visibilityState,rows:document.querySelectorAll('[data-bot-key]').length,loading:!!document.querySelector('[data-loading-id=\"bots-roster\"]'),phases:window.chatObservation.phases,text:document.body.innerText,html:document.documentElement.outerHTML})")
    const shot=await send("Page.captureScreenshot",{format:"png"},sessionId)
    await writeFile(path.join(artifacts,name+".png"),Buffer.from(shot.data,"base64"));await writeFile(path.join(artifacts,name+".json"),JSON.stringify(state,null,2));return state
  }
  const {targetId}=await send("Target.createTarget",{url:"about:blank"}),{sessionId}=await send("Target.attachToTarget",{targetId,flatten:true})
  const text="Synthetic observation message"
  const showsReplyTo=text=>`[...document.querySelectorAll('.pa-message:not(.pa-mine) .pa-message-bubble')].some(bubble=>bubble.innerText.startsWith('Answer to ')&&bubble.innerText.includes(${JSON.stringify(text)}))`
  await send("Page.enable",{},sessionId);await send("Runtime.enable",{},sessionId)
  const mobile=["hidden-zh-mobile","read-failure","cleanup-timeout","quota-card","decision-card","decision-recovery","interrupted-exchange","restart-held-mobile","restart-review-mobile","restart-review-clear-mobile"].includes(scenario),lang=mobile?"zh-Hant":"en"
  await send("Emulation.setDeviceMetricsOverride",{width:mobile?390:1280,height:mobile?844:800,deviceScaleFactor:1,mobile},sessionId)
  await send("Page.navigate",{url:origin+"/?lang="+lang+(follows?"&follow=1":"")},sessionId)
  await until(sessionId,"!!document.querySelector('[data-bot-key]')")
  if(scenario==="restart-review-mobile"){
    await evaluate(sessionId,"[...document.querySelectorAll('[data-bot-key]')].find(row=>row.innerText.includes('Synthetic Bot')).click()")
    const notice=".pa-turn-review",button=notice+" button.pa-pill"
    await until(sessionId,`document.querySelector('${button}')?.innerText==='請 Bot 核對進度'`)
    const before=await capture(sessionId,"restart-review-before")
    assert.match(before.text,/Clawdline 在上一輪執行時重新啟動/)
    assert.match(before.text,/有 1 則訊息正在等待處理/)
    assert.equal(await evaluate(sessionId,`getComputedStyle(document.querySelector('${notice}')).rowGap`),"12px")
    assert.ok(await evaluate(sessionId,`document.querySelector('${button}').getBoundingClientRect().height>=44`))
    await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
    await send("Input.insertText",{text:"Keep this draft"},sessionId)
    await fetch(origin+"/control?fail=1")
    await evaluate(sessionId,`document.querySelector('${button}').click()`)
    await until(sessionId,`document.querySelector('${notice}')?.innerText.includes('核對請求未能送出')&&!document.querySelector('${button}').disabled`)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,0)
    await fetch(origin+"/control?recover=1")
    await fetch(origin+"/control?hold=1")
    await evaluate(sessionId,`document.querySelector('${button}').click()`)
    await until(sessionId,`document.querySelector('${button}')?.disabled&&document.querySelector('${button}')?.innerText==='正在送出核對請求…'`)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,0)
    await capture(sessionId,"restart-review-sending")
    const deadline=Date.now()+5000
    while(!held&&Date.now()<deadline)await new Promise(resolve=>setTimeout(resolve,20))
    assert.equal(held,true)
    await fetch(origin+"/control?release=1")
    await until(sessionId,showsReplyTo("請核對造成這個聊天室暫停的回合"))
    await until(sessionId,`!document.querySelector('${notice}')`)
    assert.equal(await evaluate(sessionId,"document.querySelector('.pa-composer textarea').value"),"Keep this draft")
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,1)
    await capture(sessionId,"restart-review-replied")
    results.push({scenario,sends:1,draftPreserved:true})
  }else if(scenario==="restart-review-clear-mobile"){
    const openBot="([...document.querySelectorAll('[data-bot-key]')].find(row=>row.innerText.includes('Synthetic Bot'))).click()"
    const notice=".pa-turn-review",clear=notice+" .pa-turn-review-clear"
    const draft="Keep this draft"
    const showsPausedTurn="document.body.innerText.includes('上一輪已暫停')&&document.body.innerText.includes('等待處理')"
    const observedQueue="window.chatObservation.phases.some(p=>p.head?.queued_turn_count===1&&p.head?.unknown_turn_count===1)"
    await send("Emulation.setTouchEmulationEnabled",{enabled:true,maxTouchPoints:1},sessionId)
    await evaluate(sessionId,openBot)
    await until(sessionId,`document.querySelector('${clear}[aria-label="清除提示"]')?.innerText==='×'`)
    await until(sessionId,showsPausedTurn)
    await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
    await send("Input.insertText",{text:draft},sessionId)
    await capture(sessionId,"before-clear")
    const {target,card,heading}=await evaluate(sessionId,`({
      target:document.querySelector('${clear}').getBoundingClientRect().toJSON(),
      card:document.querySelector('${notice}').getBoundingClientRect().toJSON(),
      heading:document.querySelector('${notice} strong').getBoundingClientRect().toJSON(),
    })`)
    assert.ok(target.width>=44&&target.height>=44,"the close icon has a 44px touch target")
    assert.ok(target.right<=card.right&&card.right-target.right<=12,"the close icon is against the right edge")
    assert.ok(target.top>=card.top&&target.top<=heading.top&&target.left>=heading.right,"the close icon is beside the heading")
    await send("Input.dispatchTouchEvent",{type:"touchStart",touchPoints:[{x:target.x+target.width/2,y:target.y+target.height/2}]},sessionId)
    await send("Input.dispatchTouchEvent",{type:"touchEnd",touchPoints:[]},sessionId)
    await until(sessionId,`!document.querySelector('${notice}')`)
    assert.equal(await evaluate(sessionId,"document.querySelector('.pa-composer textarea').value"),draft)
    assert.ok(await evaluate(sessionId,showsPausedTurn))
    await capture(sessionId,"after-clear")
    await send("Page.reload",{},sessionId)
    await until(sessionId,"!![...document.querySelectorAll('[data-bot-key]')].find(row=>row.innerText.includes('Synthetic Bot'))")
    await evaluate(sessionId,openBot)
    await until(sessionId,showsPausedTurn)
    assert.equal(await evaluate(sessionId,`!!document.querySelector('${notice}')`),false)
    assert.ok(await evaluate(sessionId,observedQueue))
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,0)
    results.push({scenario,sends:0,draftPreserved:true,hiddenAfterReload:true})
  }else if(scenario==="restart-held-mobile"){
    await evaluate(sessionId,"[...document.querySelectorAll('[data-bot-key]')].find(row=>row.innerText.includes('Synthetic Bot')).click()")
    await until(sessionId,"document.body.innerText.includes('上一輪已暫停')")
    await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
    const followup="Synthetic restart follow-up"
    await send("Input.insertText",{text:followup},sessionId)
    await until(sessionId,"!!document.querySelector('.pa-composer .pa-send:not(:disabled)')")
    await evaluate(sessionId,"document.querySelector('.pa-composer .pa-send').click()")
    const retry=".pa-unsent button"
    await until(sessionId,`[...document.querySelectorAll('${retry}')].some(button=>button.innerText==='重試送出'&&!button.disabled)`)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,1)
    await capture(sessionId,"restart-held-before-retry")
    await evaluate(sessionId,`[...document.querySelectorAll('${retry}')].find(button=>button.innerText==='重試送出').click()`)
    await until(sessionId,`${showsReplyTo(followup)}&&!document.querySelector('.pa-unsent')`)
    const sends=traffic.filter(p=>p.word==="project-assistants.send")
    assert.deepEqual(sends.map(p=>p.status),[502,200])
    assert.ok(sends[0].request&&sends[0].request===sends[1].request,"manual retry must keep the original request identity")
    await capture(sessionId,"restart-held-after-retry")
    results.push({scenario,retryAccepted:true,sends:sends.length})
  }else if(scenario.startsWith("interrupted-exchange")){
    await evaluate(sessionId,"[...document.querySelectorAll('[data-bot-key]')].find(row=>row.innerText.includes('Synthetic Bot')).click()")
    await until(sessionId,"!!document.querySelector('.pa-exchange-entry[data-failed]')")
    const chat=await capture(sessionId,"interrupted-exchange")
    assert.match(chat.text,mobile?/上一輪已暫停/:/Previous turn paused/)
    assert.doesNotMatch(chat.text,/pa_execution_effect_unknown|Clawdline 重新啟動時|paused during a Clawdline restart/)
    assert.doesNotMatch(chat.text,/不確定有沒有成功/)
    await evaluate(sessionId,"document.querySelector('.pa-exchange-entry[data-failed]').click()")
    await until(sessionId,`document.querySelector('.pa-exchange-panel')?.innerText.includes(${JSON.stringify(mobile?"已停止傳遞回覆":"Reply delivery stopped")})`)
    const status=await capture(sessionId,"interrupted-exchange-details")
    assert.match(status.text,mobile?/請求狀態 · 結果不明/:/Request state · Unknown/i)
    assert.match(status.text,mobile?/Clawdline 重新啟動時，這一輪暫停/:/This turn paused during a Clawdline restart/)
    assert.match(status.text,mobile?/回覆送達狀態 · 已停止傳遞回覆/:/Reply delivery · Reply delivery stopped/i)
    assert.doesNotMatch(status.text,/execution_effect_unknown/)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,0)
    results.push({scenario,requestAndDeliveryVisible:true,sends:0})
  }else{
  await evaluate(sessionId,"document.querySelector('[data-bot-key]').click()")
  await until(sessionId,"!!document.querySelector('.pa-composer textarea:not(:disabled)')")
  if(scenario==="busy"){
    await fetch(origin+"/control?hold=1")
    await evaluate(sessionId,"window.chatObservation.visibility('visible')")
    const deadline=Date.now()+5000
    while(!held&&Date.now()<deadline)await new Promise(resolve=>setTimeout(resolve,20))
    assert.equal(held,true,"the foreground read must be held before sending")
  }
  await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
  await send("Input.insertText",{text},sessionId)
  await until(sessionId,"!!document.querySelector('.pa-composer .pa-send:not(:disabled)')")
  await evaluate(sessionId,"document.querySelector('.pa-composer .pa-send').click()")
  await until(sessionId,"window.chatObservation.phases.some(p=>p.phase==='returned'&&p.word==='project-assistants.send')")
  await new Promise(r=>setTimeout(r,200))
  const accepted=await capture(sessionId,"accepted-before-result")
  if(scenario.startsWith("hidden-")){
    const acknowledged=traffic.find(p=>p.word==="project-assistants.send")
    const next=traffic.find(p=>p.word==="project-assistants.view"&&p.acceptedAt>acknowledged.returnedAt)
    assert.equal(next?.mode,"events","a saved message must first reconcile with incremental events")
  }
  const uncertain=scenario==="unknown"||scenario==="malformed"||scenario==="inspect"
  assert.ok(accepted.text.includes(text)||uncertain&&await evaluate(sessionId,`document.querySelector('.pa-composer textarea').value===${JSON.stringify(text)}`),"the submitted message disappeared before its canonical row was observed")
  if(uncertain&&scenario!=="inspect"){
    assert.ok(await evaluate(sessionId,"document.querySelector('.pa-composer textarea').disabled"))
    await send("Page.reload",{},sessionId)
    await until(sessionId,"!!document.querySelector('[data-bot-key]')")
    await evaluate(sessionId,"document.querySelector('[data-bot-key]').click()")
    await until(sessionId,"!!document.querySelector('.pa-composer textarea:disabled')")
    await new Promise(resolve=>setTimeout(resolve,3300))
    assert.equal(traffic.filter(p=>p.word==='project-assistants.send').length,1,"unknown sends must never be replayed")
    await capture(sessionId,"unknown-after-reopen");results.push({scenario,sends:1,unknownRetained:true});await fetch(origin+"/finish",{method:"POST"})
  }else{
  if(scenario==="inspect"){
    await fetch(origin+"/control?fail=1")
    await evaluate(sessionId,"document.querySelector('.pa-held-send button').click()")
    await until(sessionId,"!!document.querySelector('.pa-chat-error[data-reconnecting][role=status]')")
    const checked=await capture(sessionId,"confirmed-admission-read-failed")
    assert.ok(checked.text.includes(text),"an explicit confirmed admission must keep its text until the canonical row is observed")
    assert.equal(traffic.filter(p=>p.word==='project-assistants.export').length,1)
    await fetch(origin+"/control?recover=1")
    await evaluate(sessionId,"document.querySelector('.pa-chat-error[data-reconnecting] button').click()")
  }
  if(scenario==="busy"){
    await evaluate(sessionId,"window.chatObservation.visibility('visible')")
    await fetch(origin+"/control?release=1")
  }
  if(scenario==="read-failure"){
    await until(sessionId,"!!document.querySelector('.pa-chat-error[data-reconnecting][role=status]')")
    await send("Page.reload",{},sessionId)
    await until(sessionId,"!!document.querySelector('[data-bot-key]')")
    await evaluate(sessionId,"document.querySelector('[data-bot-key]').click()")
    await until(sessionId,"!!document.querySelector('.pa-chat-error[data-reconnecting][role=status]')")
    const failed=await capture(sessionId,"accepted-read-failed-after-reopen")
    assert.ok(failed.text.includes(text),"accepted text must survive a failed read and reload")
    assert.equal(traffic.filter(p=>p.word==='project-assistants.send').length,1)
    await fetch(origin+"/control?recover=1")
    await evaluate(sessionId,"document.querySelector('.pa-chat-error[data-reconnecting] button').click()")
  }
  await until(sessionId,"window.chatObservation.phases.some(p=>p.phase==='returned'&&p.head?.current_fence.generation>=2)")
  if(scenario==="event-backlog"){
    await until(sessionId,"window.chatObservation.phases.some(p=>p.phase==='returned'&&p.mode==='snapshot'&&p.head?.current_fence.generation>=2)")
  }
  if(scenario==="slow-permissions"||scenario==="follow"){
    const deadline=Date.now()+5000
    while(!heldPermission&&Date.now()<deadline)await new Promise(resolve=>setTimeout(resolve,20))
    assert.ok(heldPermission,"the permission response must be held before the Bot finishes")
  }
  if(follows){
    const deadline=Date.now()+2000
    while(!traffic.some(p=>p.word==="project-assistants.view-follow")&&Date.now()<deadline)await new Promise(resolve=>setTimeout(resolve,20))
    assert.ok(traffic.some(p=>p.word==="project-assistants.view-follow"),"a capable chat must arm its event wait")
  }
  if(scenario==="busy")await evaluate(sessionId,"window.chatObservation.visibility('hidden')")
  if(scenario==="leave"||scenario==="revoke"){
    if(scenario==="leave"){await evaluate(sessionId,"document.querySelector('.pa-chat-back').click()");await until(sessionId,"!document.querySelector('.pa-chat-layout')")}
    else await evaluate(sessionId,"window.chatObservation.revoke()")
    const reads=traffic.filter(p=>p.word==='project-assistants.view').length
    await new Promise(resolve=>setTimeout(resolve,3300))
    assert.equal(traffic.filter(p=>p.word==='project-assistants.view').length,reads,"leaving or revoking must stop owned reads")
    assert.equal(traffic.filter(p=>p.word==='project-assistants.send').length,1)
    await capture(sessionId,"observation-stopped");results.push({scenario,stopped:true,sends:1});await fetch(origin+"/finish",{method:"POST"})
  }else{
  await fetch(origin+"/finish",{method:"POST"})
  if(scenario==="cleanup-timeout"){
    await until(sessionId,"document.body.innerText.includes('Clawdline 在確認這一輪的 Agent 是否已關閉時逾時。')")
    const stopped=await capture(sessionId,"cleanup-timeout")
    assert.equal(stopped.text.includes("execution_effect_unknown"),false,"the technical code is collapsed")
    assert.equal(stopped.text.includes("先前回合的結果無法確認"),false,"one interruption should have one explanation")
    const followup="Synthetic follow-up retained in the composer"
    await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
    await send("Input.insertText",{text:followup},sessionId)
    await until(sessionId,"!!document.querySelector('.pa-composer .pa-send:not(:disabled)')")
    await evaluate(sessionId,"document.querySelector('.pa-composer .pa-send').click()")
    await until(sessionId,"document.body.innerText.includes('這則訊息保留在輸入框。')")
    assert.equal(await evaluate(sessionId,"document.querySelector('.pa-composer textarea').value"),followup)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,2)
    await capture(sessionId,"cleanup-refusal-preserves-draft")
    results.push({scenario,draftRetained:true,sends:2})
  }else if(scenario==="quota-card"){
    await until(sessionId,"document.querySelector('.pa-interruption strong')?.innerText==='Agent 可用額度已用完。'")
    const card=".pa-interruption"
    const outcome=await capture(sessionId,"quota-card-mobile")
    assert.match(outcome.text,/已顯示的回覆會保留。/)
    assert.equal(outcome.text.includes("execution_effect_unknown"),false)
    assert.equal(await evaluate(sessionId,`document.querySelector('${card}').getBoundingClientRect().right<=innerWidth`),true)
    await evaluate(sessionId,`document.querySelector('${card} summary').click()`)
    const expanded=await capture(sessionId,"quota-card-details")
    assert.match(expanded.text,/execution_effect_unknown · provider_usage_limit/)
    const beforeRefresh=traffic.length
    await evaluate(sessionId,`document.querySelector('${card} button').click()`)
    await until(sessionId,`!!document.querySelector('${card} button:not(:disabled)')`)
    assert.ok(traffic.slice(beforeRefresh).some(p=>p.word==="project-assistants.view"&&p.mode==="snapshot"&&p.status===200),"refresh fetches a new snapshot")
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,1,"a refresh reads without resending the prompt")
    results.push({scenario,closedDetails:true,refreshDoesNotResend:true})
  }else if(scenario==="decision-card"||scenario==="decision-recovery"){
    await until(sessionId,"document.body.innerText.includes('Synthetic observation final answer')")
    await send("Page.reload",{},sessionId)
    await until(sessionId,"!!document.querySelector('[data-bot-key]')")
    await evaluate(sessionId,"window.chatObservation.visibility('visible')")
    await evaluate(sessionId,"document.querySelector('[data-bot-key]').click()")
    const reply=".pa-decision button[data-option-kind=decision]:not(:disabled)"
    await until(sessionId,`!!document.querySelector('${reply}')`)
    const reopened=await capture(sessionId,"decision-with-history")
    assert.match(reopened.text,/Which synthetic option should I use\?/)
    assert.match(reopened.text,/Synthetic observation message/)
    assert.match(reopened.text,/Synthetic observation final answer/)
    assert.equal(traffic.filter(p=>p.word==="project-assistants.send").length,1,"opening the chat does not resend the earlier message")
    if(scenario==="decision-card"){
      await evaluate(sessionId,`document.querySelector('${reply}').click()`)
      await until(sessionId,"[...document.querySelectorAll('.pa-message-bubble')].some(e=>e.textContent.includes('Use the first option'))")
      assert.equal(traffic.filter(p=>p.word==="project-assistants.answer"&&p.status===200).length,1)
      results.push({scenario,historyRetained:true,decisionAnswered:true})
    }else{
      const first="[...document.querySelectorAll('.pa-decision')].find(e=>e.innerText.includes('Which synthetic option'))"
      const other="[...document.querySelectorAll('.pa-decision')].find(e=>e.innerText.includes('Which second option'))"
      const draft="保留這句自訂答覆"
      await until(sessionId,`!!(${other})?.querySelector('button[data-option-kind]:not(:disabled)')`)
      await evaluate(sessionId,`(${first}).querySelector('.pa-decision-own').click()`)
      await until(sessionId,`!!(${first})?.querySelector('textarea:focus')`)
      await send("Input.insertText",{text:draft},sessionId)
      const submit=`(${first}).querySelector('button[type=submit]')`
      await evaluate(sessionId,`${submit}.click()`)
      await until(sessionId,`(${first})?.querySelector('[role=alert]')?.textContent.includes('pa_invalid')`)
      assert.equal(await evaluate(sessionId,`(${first}).querySelector('textarea').value`),draft)
      assert.ok(await evaluate(sessionId,`!${submit}.disabled`))
      await evaluate(sessionId,`${submit}.click()`)
      await until(sessionId,`(${first})?.querySelector('[role=alert]')?.textContent.includes('結果未知；不會自動重送')`)
      assert.equal(await evaluate(sessionId,`(${first}).querySelector('textarea').value`),draft)
      assert.ok(await evaluate(sessionId,`!!(${other}).querySelector('button[data-option-kind]:not(:disabled)')`))
      await evaluate(sessionId,"document.querySelector('.pa-composer textarea').focus()")
      await send("Input.insertText",{text:"Independently editable chat draft"},sessionId)
      await until(sessionId,"!!document.querySelector('.pa-composer .pa-send:not(:disabled)')")
      await capture(sessionId,"permission-unknown-chat-usable")
      assert.equal(decisionAttempts,2,"neither failure may replay the answer")
      await evaluate(sessionId,`${submit}.click()`)
      await until(sessionId,`[...document.querySelectorAll('.pa-message-bubble')].some(e=>e.textContent.includes(${JSON.stringify(draft)}))`)
      assert.equal(await evaluate(sessionId,`[...document.querySelectorAll('.pa-message-bubble')].filter(e=>e.textContent.includes(${JSON.stringify(draft)})).length`),1)
      assert.equal(await evaluate(sessionId,"document.querySelector('.pa-composer textarea').value"),"Independently editable chat draft")
      assert.deepEqual(traffic.filter(p=>p.word==="project-assistants.answer").map(p=>p.status),[400,502,200])
      await capture(sessionId,"typed-reply-delivered")
      results.push({scenario,replyAttempts:decisionAttempts,chatDraftRetained:true,otherCardUsable:true,typedDelivered:true})
    }
  }else{
  await until(sessionId,"document.body.innerText.includes('Synthetic observation final answer')")
  const visibleAt=performance.now()
  const complete=await capture(sessionId,"completed")
  assert.equal(await evaluate(sessionId,`[...document.querySelectorAll('.pa-message')].filter(e=>e.textContent.includes(${JSON.stringify(text)})).length`),1,"the optimistic and canonical message must not duplicate")
  assert.equal(await evaluate(sessionId,"document.querySelectorAll('.pa-sending').length"),0)
  assert.equal(traffic.filter(p=>p.word==='project-assistants.send').length,1)
  if(scenario==="slow-permissions"){
    const next=traffic.find(p=>p.mode==="events"&&p.acceptedAt>=heldPermission.finishedAt)
    assert.ok(next,"the chat must read events after the Bot finishes")
    console.log(JSON.stringify({eventAfterFinishMs:next.acceptedAt-heldPermission.finishedAt,replyVisibleAfterFinishMs:visibleAt-heldPermission.finishedAt,permissionAnsweredBeforeEvents:heldPermission.returnedAt<=next.acceptedAt}))
    assert.ok(!heldPermission.returnedAt||next.acceptedAt<heldPermission.returnedAt,"the pending permission response must not block delivery of a Bot reply")
  }
  if(scenario==="follow"){
    const response=traffic.find(p=>p.word==="project-assistants.view-follow"&&p.returnedAt>=finishedAt)
    assert.equal(response?.status,200,"the waiting event read must deliver the new reply")
    assert.ok(response.acceptedAt<=finishedAt,"the browser must already be waiting before the Bot finishes")
    const visibleMs=visibleAt-finishedAt
    console.log(JSON.stringify({followReplyVisibleMs:visibleMs,followReplyHTTPMs:response.returnedAt-finishedAt}))
    assert.ok(visibleMs<1500,"a new reply must wake the waiting read before the fallback cadence")
  }
  if(scenario==="follow-busy"){
    const follow=traffic.find(p=>p.word==="project-assistants.view-follow")
    const fallback=traffic.find(p=>p.word==="project-assistants.view"&&p.mode==="events"&&p.acceptedAt>follow.returnedAt)
    assert.equal(follow.status,429)
    assert.equal(fallback?.status,200,"a full follow lane must leave regular event reads usable")
    assert.equal(traffic.filter(p=>p.word==="project-assistants.view-follow").length,1,"a busy lane must not cause a retry loop")
  }
  if(scenario==="late-message"){
    const terminal=traffic.find(p=>p.terminal&&p.delayedAssistantRows>0)
    assert.ok(terminal,"the terminal event must arrive with its answer omitted by the fault")
    assert.ok(traffic.some(p=>p.mode==='snapshot'&&p.acceptedAt>terminal.returnedAt),"a final snapshot must recover the omitted answer")
  }
  if(scenario==="event-backlog"){
    const first=traffic.find(p=>p.hasMore)
    const next=traffic.find(p=>p.afterSeq===first?.nextSeq&&p.acceptedAt>=first?.returnedAt)
    assert.ok(first&&next,"a backlog must continue from the exact returned cursor")
    const gap=next.acceptedAt-first.returnedAt
    console.log(JSON.stringify({eventBacklogNextRequestMs:gap}))
    assert.ok(gap<1500,`an available event page waited ${gap} ms for the next poll`)
  }
  const readCount=traffic.filter(p=>p.word==='project-assistants.view').length
  await new Promise(r=>setTimeout(r,3300))
  assert.equal(traffic.filter(p=>p.word==='project-assistants.view').length,readCount,"hidden periodic reads continued after the owned turn completed")
  results.push({scenario,accepted:true,complete:true,hidden:complete.visibility==="hidden",sends:1,duplicateMessages:0,phases:complete.phases})
  }
  }
  }
  }
  await send("Target.closeTarget",{targetId})
  console.log(JSON.stringify({cases:1,modelRequests:0,results:results.map(({phases,...result})=>result),boundary:"controlled visibility; real Chat, captured source, closed decoder, HTTP Host, SQLite; outer encrypted carrier and provider are local doubles"}))
}finally{
  releaseHeld?.()
  await writeFile(path.join(artifacts,"traffic.json"),JSON.stringify(traffic,null,2));await writeFile(path.join(artifacts,"results.json"),JSON.stringify(results,null,2))
  ws?.close();chrome.kill("SIGTERM");await new Promise(resolve=>{if(chrome.exitCode!==null)return resolve();const timer=setTimeout(()=>{chrome.kill("SIGKILL");resolve()},3000);chrome.once("exit",()=>{clearTimeout(timer);resolve()})});server.closeAllConnections();await new Promise(resolve=>server.close(resolve));await rm(profile,{recursive:true,force:true})
}
