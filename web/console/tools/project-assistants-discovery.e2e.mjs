// Run from web/console with BOTS_ARTIFACTS, PLAYWRIGHT_MODULE, and optionally CHROME.
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir} from "node:fs/promises"
import {fileURLToPath,pathToFileURL} from "node:url"
import path from "node:path"
import {build} from "esbuild"

const {BOTS_ARTIFACTS:artifacts,PLAYWRIGHT_MODULE:modulePath,CHROME}=process.env
assert.ok(artifacts&&modulePath,"Set BOTS_ARTIFACTS and PLAYWRIGHT_MODULE")
await mkdir(artifacts,{recursive:true})
const bundle=await build({entryPoints:[fileURLToPath(new URL("../src/project-assistants/motion-surfaces.fixture.tsx",import.meta.url))],
  bundle:true,write:false,outfile:"motion.js",format:"esm",platform:"browser",jsx:"automatic",
  define:{"process.env.NODE_ENV":'"development"',"import.meta.env":"{}"},external:["/hero-orchestration-v4-task-clinic.webp"]})
const files=new Map(bundle.outputFiles.map(f=>["/"+path.basename(f.path),f.contents]))
let beforeImage
const server=createServer((req,res)=>{
  const pathname=new URL(req.url,"http://localhost").pathname
  if(pathname==="/checkout"){
    res.setHeader("Content-Type","text/html")
    res.end('<!doctype html><meta name="viewport" content="width=device-width"><style>body{margin:0;font:18px system-ui;background:#f4f0e5;color:#332a1c}main{padding:20px}input,button{font:inherit;padding:7px}#keyboard{position:fixed;inset:auto 0 0;height:190px;background:#c6c9d0;text-align:center;padding:12px}footer{position:absolute;bottom:25px}</style><main><h2>Checkout</h2><label>Discount code <input placeholder="Enter code" oninput="keyboard.hidden=false"></label><footer><button>Apply</button></footer></main><div id="keyboard" hidden>Mobile keyboard</div>')
    return
  }
  if(pathname==="/before.png"&&beforeImage){
    res.setHeader("Content-Type","image/png")
    res.end(beforeImage)
    return
  }
  if(files.has(pathname)){
    res.setHeader("Content-Type",pathname.endsWith(".css")?"text/css":"text/javascript")
    res.end(files.get(pathname))
    return
  }
  res.setHeader("Content-Type","text/html")
  res.end('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><style>body{margin:0;background:#090909;color:#f4f4f4;font:15px system-ui}footer[aria-label="Status bar"]{position:fixed;bottom:0;padding:12px}</style><link rel="stylesheet" href="/motion.css"><div id="app"></div><script type="module" src="/motion.js"></script>')
})
await new Promise(resolve=>server.listen(0,"localhost",resolve))
const origin="http://localhost:"+server.address().port
const {chromium}=await import(pathToFileURL(modulePath).href)
let browser
try{
  browser=await chromium.launch({headless:true,executablePath:CHROME,args:["--disable-features=OmniboxEverywhere"]})
  const checkout=await browser.newPage({viewport:{width:390,height:450}})
  try{
    await checkout.goto(origin+"/checkout")
    await checkout.getByRole("textbox",{name:"Discount code"}).fill("SAVE100")
    assert.equal(await checkout.getByText("Mobile keyboard").isVisible(),true)
    assert.equal(await checkout.getByRole("button",{name:"Apply"}).evaluate(button=>{
      const r=button.getBoundingClientRect()
      return document.elementFromPoint(r.x+r.width/2,r.y+r.height/2)!==button
    }),true)
    beforeImage=await checkout.screenshot({path:path.join(artifacts,"checkout-before-evidence.png")})
  }finally{await checkout.close()}
  for(const [width,height] of [[1280,800],[390,844]]){
    const page=await browser.newPage({viewport:{width,height},reducedMotion:"reduce",hasTouch:width===390})
    const errors=[]
    page.on("pageerror",error=>errors.push(String(error)))
    try{
      for(const setup of ["never","running"]){
        await page.goto(origin+"/?discovery="+setup)
        await page.evaluate(()=>window.fixtureMotion.phase("idle"))
        await page.locator(".pa-dock").click()
        await page.locator(".pa-bot-row").first().click()
        await page.locator(".pa-chat-identity").waitFor()
        if(setup==="never")await page.waitForFunction(()=>!document.querySelector(".pa-chat-tool-entry"))
      }
      const inbox=page.getByRole("button",{name:/Discovery.*5 to judge.*Round in progress/})
      await inbox.waitFor()
      assert.equal(await inbox.evaluate(node=>node.closest(".pa-chat-identity")===null),true)
      assert.equal(await page.locator(".pa-discovery-card").count(),1)
      await page.screenshot({path:path.join(artifacts,`discovery-chat-${width}.png`)})
      await inbox.click()
      const dialog=page.getByRole("dialog",{name:"Discovery",exact:true})
      await dialog.waitFor()
      const bounds=await dialog.boundingBox()
      assert.deepEqual(bounds,{x:0,y:0,width,height})
      assert.equal(await dialog.locator(".pa-discovery-row").count(),3)
      await dialog.getByRole("button",{name:"Load more"}).click()
      await dialog.getByRole("button",{name:/The receipt names the payment method/}).waitFor()
      if(width===390){
        assert.equal(await dialog.locator(".pa-discovery-detail").isVisible(),false)
        await page.screenshot({path:path.join(artifacts,"discovery-phone-list.png")})
      }
      await dialog.getByRole("button",{name:/Checkout keeps the Apply button visible/}).click()
      const before=dialog.getByRole("heading",{name:"Checkout keeps the Apply button visible"})
      await before.waitFor()
      await dialog.locator("img.pa-discovery-media").waitFor()
      await dialog.locator("img.pa-discovery-media").evaluate(image=>image.decode())
      if(width===390){
        assert.equal(await dialog.locator(".pa-discovery-evidence[data-side=after]").isVisible(),false)
        await page.screenshot({path:path.join(artifacts,"discovery-phone-before.png")})
        await dialog.getByRole("button",{name:"After mockup"}).click()
      }else{
        const [l,r]=await dialog.locator(".pa-discovery-evidence").evaluateAll(nodes=>nodes.map(n=>n.getBoundingClientRect().x))
        assert.ok(l<r,"Desktop comparison places After beside Before")
      }
      await dialog.frameLocator("iframe.pa-discovery-media").frameLocator("iframe")
        .getByRole("heading",{name:"Checkout"}).waitFor()
      await page.screenshot({path:path.join(artifacts,`discovery-compare-${width}.png`)})
      if(width===390){
        await dialog.locator(".pa-discovery-compare").evaluate(target=>{
          const touch=(clientX)=>new Touch({identifier:1,target,clientX})
          target.dispatchEvent(new TouchEvent("touchstart",{bubbles:true,touches:[touch(250)]}))
          target.dispatchEvent(new TouchEvent("touchend",{bubbles:true,changedTouches:[touch(100)]}))
        })
        await dialog.getByRole("heading",{name:"Checkout retains the pickup store"}).waitFor()
        await dialog.getByRole("button",{name:"Previous finding",exact:true}).click()
        await before.waitFor()
      }
      const bottom=await dialog.locator(".pa-discovery-judge").boundingBox()
      assert.equal(bottom.y+bottom.height,height)
      if(width===1280)await page.keyboard.press("y")
      else await dialog.getByRole("button",{name:/Worth doing/}).click()
      await dialog.getByRole("status").filter({hasText:"Created a work item"}).waitFor()
      await dialog.getByRole("button",{name:"Undo"}).click()
      await dialog.getByRole("heading",{name:"Checkout keeps the Apply button visible"}).waitFor()
      await dialog.getByRole("button",{name:/Not worth doing/}).click()
      await dialog.getByRole("button",{name:"Rarely happens"}).click()
      await dialog.getByRole("checkbox",{name:/Don't raise this topic again/}).check()
      await dialog.getByRole("button",{name:"Confirm"}).click()
      await dialog.getByRole("heading",{name:"Checkout retains the pickup store"}).waitFor()
      if(width===390)await dialog.getByRole("button",{name:"Back",exact:true}).click()
      await dialog.getByRole("button",{name:"Don't raise again",exact:true}).click()
      await dialog.getByText("Rarely happens",{exact:true}).waitFor()
      await page.keyboard.press("Escape")
      await dialog.waitFor({state:"detached"})
      assert.equal(await page.locator(".pa-chat-tool-entry").evaluate(node=>document.activeElement===node),true)
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth),width)
      assert.deepEqual(errors,[])
      console.log(`Discovery inbox and judgment passed at ${width}×${height}`)
    }finally{
      await page.close()
    }
  }
}finally{
  await browser?.close()
  server.closeAllConnections()
  await new Promise(resolve=>server.close(resolve))
}
