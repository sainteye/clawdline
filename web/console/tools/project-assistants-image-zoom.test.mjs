import {test} from "node:test"
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {spawn} from "node:child_process"
import {access,mkdtemp,readdir,rm} from "node:fs/promises"
import {constants} from "node:fs"
import {homedir,tmpdir} from "node:os"
import path from "node:path"
import {imageZoomBundle,runImageZoomAcceptance} from "./project-assistants-image-zoom.e2e.mjs"

// A valid, decodable 24x12 RGB PNG with verified CRCs for the support-gallery fixture route.
const PNG_24X12=Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAABgAAAAMCAIAAAD3UuoiAAAAF0lEQVR4nGNwmPCAKohh1KBRg0YNwocABB3mEG1ShCgAAAAASUVORK5CYII=",
  "base64",
)

async function findChromium(){
  const candidates=[]
  if(process.env.CHROME)candidates.push(process.env.CHROME)
  const cache=process.env.PLAYWRIGHT_BROWSERS_PATH??(process.platform==="darwin"?path.join(homedir(),"Library/Caches/ms-playwright"):process.platform==="win32"?path.join(process.env.LOCALAPPDATA??path.join(homedir(),"AppData/Local"),"ms-playwright"):path.join(process.env.XDG_CACHE_HOME??path.join(homedir(),".cache"),"ms-playwright"))
  try{
    const entries=await readdir(cache,{withFileTypes:true})
    const shells=entries.filter(e=>e.isDirectory()&&/^chromium_headless_shell-\d+$/.test(e.name)).sort((a,b)=>Number(b.name.split("-").at(-1))-Number(a.name.split("-").at(-1)))
    const suffix=process.platform==="darwin"?"chrome-mac/headless_shell":process.platform==="win32"?"chrome-win/headless_shell.exe":"chrome-linux/headless_shell"
    for(const shell of shells)candidates.push(path.join(cache,shell.name,suffix))
  }catch{}
  if(process.platform==="darwin")candidates.push("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
  for(const candidate of candidates){
    try{await access(candidate,constants.X_OK);return candidate}catch{}
  }
  return null
}

async function openCDPSession(chromePath,origin){
  const profile=await mkdtemp(path.join(tmpdir(),"image-zoom-cdp-"))
  const chrome=spawn(chromePath,[
    "--headless=new",
    "--remote-debugging-port=0",
    "--no-first-run",
    "--no-default-browser-check",
    "--use-mock-keychain",
    "--disable-features=OmniboxEverywhere",
    `--user-data-dir=${profile}`,
    "about:blank",
  ],{stdio:["ignore","pipe","pipe"]})
  let ws=null
  const cleanup=async()=>{
    try{ws?.close()}catch{}
    try{chrome.kill()}catch{}
    await new Promise(resolve=>chrome.exitCode!==null||chrome.signalCode!==null?resolve():chrome.once("exit",resolve))
    await rm(profile,{recursive:true,force:true,maxRetries:5})
  }
  try{
    let wsURL=""
    await new Promise((resolve,reject)=>{
      let stderr=""
      const timer=setTimeout(()=>reject(new Error("Timed out waiting for Chrome DevTools: "+stderr)),15000)
      chrome.stderr.on("data",chunk=>{
        stderr+=chunk.toString()
        const m=stderr.match(/DevTools listening on (ws:\/\/\S+)/)
        if(m){clearTimeout(timer);wsURL=m[1];resolve()}
      })
      chrome.once("exit",code=>{clearTimeout(timer);reject(new Error(`Chrome exited early (${code}): ${stderr}`))})
    })
    ws=new WebSocket(wsURL)
    await new Promise((resolve,reject)=>{ws.addEventListener("open",resolve,{once:true});ws.addEventListener("error",reject,{once:true})})
    let nextID=1
    const pending=new Map()
    ws.addEventListener("message",event=>{
      const msg=JSON.parse(String(event.data))
      const slot=pending.get(msg.id)
      if(!slot)return
      pending.delete(msg.id)
      if(msg.error)slot.reject(new Error(msg.error.message))
      else slot.resolve(msg.result)
    })
    const send=(method,params={},sessionId)=>new Promise((resolve,reject)=>{
      const id=nextID++
      pending.set(id,{resolve,reject})
      ws.send(JSON.stringify({id,method,params,...(sessionId?{sessionId}:{})}))
    })
    const {targetId}=await send("Target.createTarget",{url:origin})
    const {sessionId}=await send("Target.attachToTarget",{targetId,flatten:true})
    await send("Page.enable",{},sessionId)
    await send("Runtime.enable",{},sessionId)
    const evalJS=async(expression)=>{
      const r=await send("Runtime.evaluate",{expression,awaitPromise:true,returnByValue:true,userGesture:true},sessionId)
      if(r.exceptionDetails)throw new Error(r.exceptionDetails.exception?.description??r.exceptionDetails.text)
      return r.result.value
    }
    const until=async(expression,timeoutMs=10000)=>{
      const deadline=Date.now()+timeoutMs
      while(!await evalJS(expression)){
        if(Date.now()>deadline)throw new Error("Timed out waiting for: "+expression)
        await new Promise(r=>setTimeout(r,40))
      }
    }
    return {send,sessionId,evalJS,until,close:cleanup}
  }catch(error){
    await cleanup()
    throw error
  }
}

async function serveFixture(){
  const {html,files}=await imageZoomBundle()
  const server=createServer((req,res)=>{
    const pathname=new URL(req.url,"http://fixture").pathname
    if(files.has(pathname)){res.setHeader("Content-Type",pathname.endsWith(".css")?"text/css":"text/javascript");res.end(files.get(pathname));return}
    if(pathname.includes("/images/")){res.setHeader("Content-Type","image/png");res.end(PNG_24X12);return}
    res.setHeader("Content-Type","text/html");res.end(html)
  })
  await new Promise(resolve=>server.listen(0,"127.0.0.1",resolve))
  const origin=`http://127.0.0.1:${server.address().port}`
  const stop=()=>new Promise(resolve=>{server.closeAllConnections();server.close(resolve)})
  return {origin,stop}
}

const near=(a,b,slack,message)=>assert.ok(Math.abs(a-b)<=slack,`${message}: ${a} is not within ${slack} of ${b}`)

test("the picture viewer fixture builds the real ImageViewer and its styles",async()=>{
  const {html,files}=await imageZoomBundle()
  assert.ok(html.includes("user-scalable=no"),"The fixture keeps the console's non-zooming page")
  assert.ok(files.get("/zoom.js")?.length>0)
  assert.ok(files.get("/zoom.css")?.length>0)
})

const chromiumPath=await findChromium()

test("OutputViewer shared picture supports pinch, double-tap 2.5x, pan, ctrl+wheel, + - 0 keys, and broken-image alert",
  {skip:chromiumPath?false:"No Chromium binary available"},async()=>{
  const {origin,stop}=await serveFixture()
  let cdp=null
  try{
    cdp=await openCDPSession(chromiumPath,origin+"/?viewer=output&lang=en")
    await cdp.send("Emulation.setDeviceMetricsOverride",{width:390,height:844,deviceScaleFactor:2,mobile:true},cdp.sessionId)
    await cdp.send("Emulation.setTouchEmulationEnabled",{enabled:true,maxTouchPoints:5},cdp.sessionId)
    await cdp.send("Page.navigate",{url:origin+"/?viewer=output&lang=en"},cdp.sessionId)
    await cdp.until('document.querySelector(".pa-output-overlay img.pa-library-picture")?.complete && document.querySelector(".pa-output-overlay img.pa-library-picture")?.naturalWidth > 0')

    const stageExists=await cdp.evalJS('!!document.querySelector(".pa-output-overlay .pa-image-viewer-stage img.pa-library-picture")')
    assert.equal(stageExists,true,"OutputViewer picture must mount inside the shared zoom stage")

    const look=()=>cdp.evalJS(`(()=>{
      const stage=document.querySelector(".pa-output-overlay .pa-image-viewer-stage")
      const img=stage.querySelector("img")
      const r=img.getBoundingClientRect(),s=stage.getBoundingClientRect()
      return {scale:Number(img.dataset.scale??1),left:r.left,top:r.top,width:r.width,height:r.height,cx:r.left+r.width/2,cy:r.top+r.height/2,stage:{left:s.left,top:s.top,width:s.width,height:s.height,cx:s.left+s.width/2,cy:s.top+s.height/2},zoomed:stage.hasAttribute("data-zoomed"),open:!!document.querySelector(".pa-output-overlay"),overflow:getComputedStyle(document.querySelector(".pa-output-overlay")).overflowY}
    })()`)
    const waitSettled=async()=>{
      await cdp.until('!document.querySelector(".pa-output-overlay .pa-image-viewer-stage img[data-animate]") || document.querySelector(".pa-output-overlay .pa-image-viewer-stage img").getAnimations().length === 0')
      await new Promise(r=>setTimeout(r,40))
      return look()
    }
    const fit=await look()
    assert.equal(fit.scale,1,"OutputViewer opens fitted")
    assert.equal(fit.zoomed,false)
    assert.equal(fit.overflow,"hidden","OutputViewer picture overlay does not scroll vertically")

    // Two-finger pinch out to ~2.5x.
    const sendTouch=(type,points)=>cdp.send("Input.dispatchTouchEvent",{type,touchPoints:points.map((p,i)=>({x:p.x,y:p.y,id:i+1,radiusX:4,radiusY:4,force:1}))},cdp.sessionId)
    const gap=80
    await sendTouch("touchStart",[{x:fit.cx-gap/2,y:fit.cy},{x:fit.cx+gap/2,y:fit.cy}])
    for(let i=1;i<=10;i++){
      const g=gap*(1+1.5*i/10)
      await sendTouch("touchMove",[{x:fit.cx-g/2,y:fit.cy},{x:fit.cx+g/2,y:fit.cy}])
    }
    await sendTouch("touchEnd",[])
    const pinched=await waitSettled()
    assert.ok(pinched.scale>2&&pinched.scale<3,`Pinch zooms OutputViewer picture (~2.5x), got ${pinched.scale}`)
    assert.ok(pinched.width>fit.width*2,"Rendered image width grows on pinch")
    assert.equal(pinched.zoomed,true)

    // Single-finger drag pans when zoomed in.
    await sendTouch("touchStart",[{x:fit.stage.cx,y:fit.stage.cy}])
    for(let i=1;i<=8;i++)await sendTouch("touchMove",[{x:fit.stage.cx-90*i/8,y:fit.stage.cy}])
    await sendTouch("touchEnd",[])
    const panned=await waitSettled()
    near(panned.left,pinched.left-90,6,"Dragging a zoomed OutputViewer picture pans it")

    // Keyboard 0 resets, + and - step zoom.
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"0",code:"Digit0"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"0",code:"Digit0"},cdp.sessionId)
    assert.equal((await waitSettled()).scale,1,"0 resets OutputViewer picture to fit")

    // Double tap zooms to 2.5x and a second double tap resets to 1x.
    const tap=async(x,y)=>{await sendTouch("touchStart",[{x,y}]);await sendTouch("touchEnd",[])}
    await tap(fit.cx,fit.cy);await tap(fit.cx,fit.cy)
    near((await waitSettled()).scale,2.5,0.02,"Double tap zooms OutputViewer picture to 2.5x")
    await new Promise(r=>setTimeout(r,350))
    await tap(fit.cx,fit.cy);await tap(fit.cx,fit.cy)
    assert.equal((await waitSettled()).scale,1,"Second double tap fits OutputViewer picture again")

    // Desktop keys + / - and ctrl+wheel.
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"+",code:"Equal"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"+",code:"Equal"},cdp.sessionId)
    assert.ok((await waitSettled()).scale>1.2,"+ zooms in OutputViewer picture")
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"-",code:"Minus"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"-",code:"Minus"},cdp.sessionId)
    near((await waitSettled()).scale,1,0.02,"- zooms back out")

    await cdp.send("Input.dispatchMouseEvent",{type:"mouseWheel",x:fit.cx,y:fit.cy,deltaX:0,deltaY:-200,modifiers:2},cdp.sessionId)
    assert.ok((await waitSettled()).scale>1.4,"ctrl+wheel zooms OutputViewer picture")

    // Corrupt PNG bytes show an unavailable alert while keeping the download action available.
    await cdp.send("Page.navigate",{url:origin+"/?viewer=output-broken&lang=en"},cdp.sessionId)
    await cdp.until('!!document.querySelector(".pa-output-overlay [role=alert]")',5000)
    const broken=await cdp.evalJS('({alert:document.querySelector(".pa-output-overlay [role=alert]").textContent,hasDownload:!!document.querySelector(".pa-output-overlay .pa-library-actions button")})')
    assert.ok(broken.alert.length>0,"Corrupt image shows unavailable alert")
    assert.equal(broken.hasDownload,true,"Download button stays available when image fails to decode")
  }finally{
    await cdp?.close()
    await stop()
  }
})

test("BotPicture and SupportImageGallery open zoomable previews with proper focus, Escape order, filename and decode verification",
  {skip:chromiumPath?false:"No Chromium binary available"},async()=>{
  const {origin,stop}=await serveFixture()
  let cdp=null
  try{
    cdp=await openCDPSession(chromiumPath,origin+"/?viewer=picture&lang=en")
    await cdp.send("Emulation.setDeviceMetricsOverride",{width:390,height:844,deviceScaleFactor:2,mobile:true},cdp.sessionId)
    await cdp.send("Emulation.setTouchEmulationEnabled",{enabled:true,maxTouchPoints:5},cdp.sessionId)

    // BotPicture: focus opener, open preview, verify zoom, Tab trap, JPEG filename, Escape order and focus restoration.
    await cdp.send("Page.navigate",{url:origin+"/?viewer=picture&lang=en"},cdp.sessionId)
    await cdp.until('document.querySelector(".pa-message-pictures img")?.complete && document.querySelector(".pa-message-pictures img")?.naturalWidth > 0')
    await cdp.evalJS('(()=>{const b=document.querySelector(".pa-message-pictures button.pa-picture-open");b.focus();b.click()})()')
    await cdp.until('document.querySelector(".pa-image-viewer-stage img")?.complete && document.querySelector(".pa-image-viewer-stage img")?.naturalWidth > 0',3000)
    const picBefore=await cdp.evalJS('document.querySelector(".pa-image-viewer-stage img").getBoundingClientRect().width')
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"+",code:"Equal"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"+",code:"Equal"},cdp.sessionId)
    await cdp.until('Number(document.querySelector(".pa-image-viewer-stage img")?.dataset.scale ?? 1) > 1.2',3000)
    await cdp.until(`document.querySelector(".pa-image-viewer-stage img").getBoundingClientRect().width > ${picBefore * 1.1}`,3000)

    // Tab cycles inside the modal dialog and never reaches outside controls.
    for(let i=0;i<4;i++){
      await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"Tab",code:"Tab"},cdp.sessionId)
      await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"Tab",code:"Tab"},cdp.sessionId)
      const inside=await cdp.evalJS('!!document.activeElement?.closest(".pa-image-viewer")')
      assert.equal(inside,true,`Tab #${i+1} must stay inside ImagePreviewDialog`)
    }

    // Download uses .jpg extension for local JPEG attachment rather than falling back to .png.
    const downloadFilename=await cdp.evalJS(`(()=>{
      let name=""
      const orig=HTMLAnchorElement.prototype.click
      HTMLAnchorElement.prototype.click=function(){name=this.download}
      try{document.querySelector(".pa-image-viewer header button").click()}finally{HTMLAnchorElement.prototype.click=orig}
      return name
    })()`)
    assert.equal(downloadFilename,"att-1.jpg","Local JPEG attachment downloads with .jpg extension")

    // First Escape closes the picture dialog, keeps ancestor members panel open, and restores focus to thumbnail button.
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"Escape",code:"Escape"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"Escape",code:"Escape"},cdp.sessionId)
    await cdp.until('!document.querySelector(".pa-image-viewer")',3000)
    assert.equal(await cdp.evalJS('window.isMembersOpen()'),true,"First Escape closes picture preview without closing underlying panel")
    assert.equal(await cdp.evalJS('document.activeElement?.classList.contains("pa-picture-open")'),true,"Closing preview restores focus to opener button")

    // Deleting and restoring the attachment must not reopen the preview automatically.
    await cdp.evalJS('document.querySelector(".pa-message-pictures button.pa-picture-open").click()')
    await cdp.until('!!document.querySelector(".pa-image-viewer")',3000)
    await cdp.evalJS('window.setPictureDeleted(true)')
    await cdp.until('!document.querySelector(".pa-image-viewer") && !!document.querySelector(".pa-file-deleted")',3000)
    await cdp.evalJS('window.setPictureDeleted(false)')
    await cdp.until('!!document.querySelector(".pa-message-pictures button.pa-picture-open")',3000)
    assert.equal(await cdp.evalJS('!!document.querySelector(".pa-image-viewer")'),false,"Restoring a deleted attachment must not reopen the preview automatically")

    // SupportImageGallery: real decodable PNG, natural dimensions verified, rendered width grows on zoom.
    await cdp.send("Page.navigate",{url:origin+"/?viewer=support&lang=en"},cdp.sessionId)
    await cdp.until('document.querySelector(".help-message-images img")?.complete && document.querySelector(".help-message-images img")?.naturalWidth === 24')
    await cdp.evalJS('document.querySelector(".help-message-images a").click()')
    await cdp.until('document.querySelector("dialog.help-image-overlay .pa-image-viewer-stage img")?.complete && document.querySelector("dialog.help-image-overlay .pa-image-viewer-stage img")?.naturalWidth === 24',3000)
    const supBefore=await cdp.evalJS('document.querySelector("dialog.help-image-overlay .pa-image-viewer-stage img").getBoundingClientRect().width')
    await cdp.send("Input.dispatchKeyEvent",{type:"keyDown",key:"+",code:"Equal"},cdp.sessionId)
    await cdp.send("Input.dispatchKeyEvent",{type:"keyUp",key:"+",code:"Equal"},cdp.sessionId)
    await cdp.until('Number(document.querySelector("dialog.help-image-overlay .pa-image-viewer-stage img")?.dataset.scale ?? 1) > 1.2',3000)
    await cdp.until(`document.querySelector("dialog.help-image-overlay .pa-image-viewer-stage img").getBoundingClientRect().width > ${supBefore * 1.1}`,3000)
  }finally{
    await cdp?.close()
    await stop()
  }
})

// The browsers are not part of the repository; with an installed Playwright the suite drives them.
const playwrightModule=process.env.PLAYWRIGHT_MODULE
test("a Bot picture pinches, double-taps, pans, springs back and closes in chromium and webkit",
  {skip:playwrightModule?false:"PLAYWRIGHT_MODULE is not set; run npm run e2e:bots-image-zoom with it"},async()=>{
  const artifacts=await mkdtemp(path.join(tmpdir(),"image-zoom-"))
  try{
    const results=await runImageZoomAcceptance({artifacts,playwrightModule})
    assert.equal(results.length,4)
  }finally{await rm(artifacts,{recursive:true,force:true})}
})
