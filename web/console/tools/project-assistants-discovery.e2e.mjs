// Run from web/console with BOTS_ARTIFACTS, PLAYWRIGHT_MODULE, and optionally CHROME.
import assert from "node:assert/strict"
import {createServer} from "node:http"
import {mkdir} from "node:fs/promises"
import {fileURLToPath,pathToFileURL} from "node:url"
import path from "node:path"
import {build} from "esbuild"

const {BOTS_ARTIFACTS:artifacts,PLAYWRIGHT_MODULE:modulePath,CHROME,DISCOVERY_BASELINE_ENTRY:baseline}=process.env
assert.ok(artifacts&&modulePath,"Set BOTS_ARTIFACTS and PLAYWRIGHT_MODULE")
await mkdir(artifacts,{recursive:true})
const bundle=await build({entryPoints:[baseline??fileURLToPath(new URL("../src/project-assistants/motion-surfaces.fixture.tsx",import.meta.url))],
  bundle:true,write:false,outfile:"motion.js",format:"esm",platform:"browser",jsx:"automatic",
  define:{"process.env.NODE_ENV":'"development"',"import.meta.env":"{}"},external:["/hero-orchestration-v4-task-clinic.webp"]})
const files=new Map(bundle.outputFiles.map(f=>["/"+path.basename(f.path),f.contents]))
const checkoutImages=new Map()
const server=createServer((req,res)=>{
  const pathname=new URL(req.url,"http://localhost").pathname
  if(pathname==="/checkout"){
    res.setHeader("Content-Type","text/html")
    res.end('<!doctype html><meta name="viewport" content="width=device-width"><style>body{margin:0;font:18px system-ui;background:#f4f0e5;color:#332a1c}main{padding:20px}input,button{font:inherit;padding:7px}#keyboard{position:fixed;inset:auto 0 0;height:190px;background:#c6c9d0;text-align:center;padding:12px}footer{position:absolute;bottom:25px}</style><main><h2>Checkout</h2><label>Discount code <input placeholder="Enter code" oninput="keyboard.hidden=false"></label><footer><button>Apply</button></footer></main><div id="keyboard" hidden>Mobile keyboard</div>')
    return
  }
  if(checkoutImages.has(pathname)){
    res.setHeader("Content-Type","image/png")
    res.end(checkoutImages.get(pathname))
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
    checkoutImages.set("/before.png",await checkout.screenshot({path:path.join(artifacts,"checkout-before-evidence.png")}))
    await checkout.addStyleTag({content:"footer{bottom:220px}"})
    assert.equal(await checkout.getByRole("button",{name:"Apply"}).evaluate(button=>{
      const r=button.getBoundingClientRect()
      return document.elementFromPoint(r.x+r.width/2,r.y+r.height/2)===button
    }),true)
    checkoutImages.set("/after.png",await checkout.screenshot({path:path.join(artifacts,"checkout-after-evidence.png")}))
  }finally{await checkout.close()}
  for(const [width,height] of [[1280,800],[390,844]]){
    const page=await browser.newPage({viewport:{width,height},reducedMotion:"reduce",hasTouch:width===390})
    const errors=[]
    page.on("pageerror",error=>errors.push(String(error)))
    try{
      await page.goto(origin+"/?discovery=never")
      await page.evaluate(()=>window.fixtureMotion.phase("idle"))
      await page.locator(".pa-dock").click()
      await page.locator(".pa-bot-row").first().click()
      await page.locator(".pa-chat-identity").waitFor()
      assert.equal(await page.locator(".pa-chat-tool-entry").count(),0)

      // A Bot whose Discovery tool is off shows no entry, although its data remains.
      await page.goto(origin+"/?discovery=running&tools=none")
      await page.evaluate(()=>window.fixtureMotion.phase("idle"))
      await page.locator(".pa-dock").click()
      await page.locator(".pa-bot-row").first().click()
      await page.locator(".pa-chat-identity").waitFor()
      await page.waitForTimeout(300)
      assert.equal(await page.locator(".pa-chat-tool-entry").count(),0)
      await page.screenshot({path:path.join(artifacts,`tools-none-${width}.png`)})
      // The Bot's settings list its tools; Discovery is off here and turns on as a draft.
      await page.locator(".pa-chat-identity").click()
      const panel=page.locator(".pa-info-panel")
      await panel.getByRole("tab",{name:"Bot settings",exact:true}).click()
      const tools=panel.getByRole("region",{name:"Tools",exact:true})
      const discoverySwitch=tools.getByRole("switch",{name:"Discovery",exact:true})
      await discoverySwitch.scrollIntoViewIfNeeded()
      assert.equal(await discoverySwitch.getAttribute("aria-checked"),"false")
      await tools.getByText("Walks through a Project and brings back improvements for you to judge.").waitFor()
      await discoverySwitch.click()
      assert.equal(await discoverySwitch.getAttribute("aria-checked"),"true")
      await tools.screenshot({path:path.join(artifacts,`bot-settings-tools-${width}.png`)})
      await page.screenshot({path:path.join(artifacts,`bot-settings-tools-page-${width}.png`)})

      if(!baseline){
        // Two enabled tools share one toolbox whose badge is their sum.
        await page.goto(origin+"/?discovery=running&tools=two")
        await page.evaluate(()=>window.fixtureMotion.phase("idle"))
        await page.locator(".pa-dock").click()
        await page.locator(".pa-bot-row").first().click()
        const toolbox=page.getByRole("button",{name:"Tools · 7 waiting",exact:true})
        await toolbox.waitFor()
        assert.equal(await page.locator(".pa-chat-header .pa-chat-tool-entry").count(),1)
        assert.equal(await toolbox.getAttribute("data-running"),"true")
        await page.screenshot({path:path.join(artifacts,`tools-two-${width}.png`)})
        await toolbox.click()
        const menu=page.getByRole("menu",{name:"Tools"})
        await menu.waitFor()
        assert.deepEqual(await menu.getByRole("menuitem").evaluateAll(items=>items.map(item=>item.textContent)),["Discovery5","Notes2"])
        const box=await menu.boundingBox()
        assert.ok(box.x>=0&&box.x+box.width<=width,"The tool menu stays on screen")
        await page.screenshot({path:path.join(artifacts,`tools-two-menu-${width}.png`)})
        await menu.getByRole("menuitem",{name:/^Discovery/}).click()
        await page.getByRole("dialog",{name:"Discovery",exact:true}).waitFor()
        await page.keyboard.press("Escape")
        await page.getByRole("dialog",{name:"Discovery",exact:true}).waitFor({state:"detached"})
        await toolbox.click()
        await menu.getByRole("menuitem",{name:/^Notes/}).click()
        await page.getByRole("dialog",{name:"Notes",exact:true}).waitFor()
        await page.keyboard.press("Escape")
      }

      await page.goto(origin+"/?discovery="+(baseline?"running":"queued"))
      await page.evaluate(()=>window.fixtureMotion.phase("idle"))
      await page.locator(".pa-dock").click()
      await page.locator(".pa-bot-row").first().click()
      const inbox=page.getByRole("button",{name:/Discovery.*to judge.*Round in progress/})
      const card=page.locator(".pa-discovery-card")
      const capture=(name)=>page.screenshot({path:path.join(artifacts,`${name}-${width}.png`)})
      await inbox.waitFor()
      await card.waitFor()
      assert.equal(await inbox.evaluate(node=>node.closest(".pa-chat-identity")===null),true)
      if(!baseline){
        await card.getByText(/Starts after the Bot finishes its current reply.*Found 0.*Discarded 0/).waitFor()
        await capture("discovery-queued")
        await page.evaluate(()=>window.fixtureDiscovery.round("active"))
        await card.getByText(/Round in progress.*Found 4.*Discarded 1/).waitFor()
        await page.evaluate(()=>window.fixtureDiscovery.round("succeeded"))
        await card.getByText(/Round ended.*Found 4.*Discarded 1/).waitFor()
        await inbox.waitFor({state:"detached"})
        await capture("discovery-complete")
      }else await capture("discovery-chat")
      await page.locator(".pa-chat-tool-entry").click()

      const dialog=page.getByRole("dialog",{name:"Discovery",exact:true})
      await dialog.waitFor()
      assert.deepEqual(await dialog.boundingBox(),{x:0,y:0,width,height})
      // The round's short title shares the header row; nothing sits between it and the findings.
      const heading=dialog.locator(".pa-discovery-heading")
      await heading.getByText("Discovery · Phone checkout",{exact:true}).waitFor()
      const bar=await dialog.locator(".pa-artifact-bar").boundingBox()
      const body=await dialog.locator(".pa-discovery-body > *").first().boundingBox()
      assert.ok(bar.height<=52,`header height ${bar.height}`)
      assert.ok(body.y-(bar.y+bar.height)<1,"no strip between the header and the findings")
      await heading.click()
      const roundDialog=page.getByRole("dialog",{name:"Round details"})
      await roundDialog.getByText(/Walk the discount code, shipping and payment steps/).waitFor()
      await roundDialog.getByText("Example Shop",{exact:true}).waitFor()
      const centered=await roundDialog.boundingBox()
      assert.ok(Math.abs(centered.x+centered.width/2-width/2)<2&&Math.abs(centered.y+centered.height/2-height/2)<2,"the round brief opens centered")
      await capture("discovery-round-dialog")
      await page.keyboard.press("Escape")
      await roundDialog.waitFor({state:"detached"})
      assert.equal(await dialog.isVisible(),true,"Esc closes only the round brief")
      const first=dialog.getByRole("button",{name:/Checkout keeps the Apply button visible/})
      await first.waitFor()
      const list=dialog.locator(".pa-discovery-list")
      await capture("discovery-inbox")
      await dialog.getByRole("button",{name:"Load more"}).click()
      await dialog.getByRole("button",{name:/The receipt names the payment method/}).waitFor()
      if(!baseline){
        assert.equal(await list.getByRole("tab",{name:/^To judge/}).getAttribute("aria-selected"),"true")
        assert.equal(await list.getByRole("tab",{name:/^Judged/}).getAttribute("aria-selected"),"false")
      }
      await first.click()
      const before=dialog.getByRole("heading",{name:"Checkout keeps the Apply button visible"})
      await before.waitFor()
      const media=side=>dialog.locator(`.pa-discovery-evidence[data-side=${side}] .pa-discovery-media`)
      await media("before").evaluate(image=>image.decode())
      if(width===390){
        assert.equal(await media("after").isVisible(),false)
        await capture("discovery-before-evidence")
        await dialog.getByRole("button",{name:baseline?"After mockup":"After",exact:true}).click()
      }
      if(!baseline){
        for(const side of ["before","after"]){
          await media(side).evaluate(image=>image.decode())
          assert.deepEqual(await media(side).evaluate(image=>[image.naturalWidth,image.naturalHeight]),[390,450])
        }
        assert.notEqual(await media("before").getAttribute("src"),await media("after").getAttribute("src"))
        assert.equal(await media("after").evaluate(image=>image.clientWidth<=image.parentElement.clientWidth),true)
        if(width===1280){
          const [l,r]=await dialog.locator(".pa-discovery-evidence").evaluateAll(nodes=>nodes.map(n=>n.getBoundingClientRect().x))
          assert.ok(l<r,"Desktop comparison places After beside Before")
        }
      }
      if(!baseline&&width===390){
        await dialog.getByRole("button",{name:"Side by side",exact:true}).click()
        assert.equal(await media("before").isVisible(),true)
        assert.equal(await media("after").isVisible(),true)
        await capture("discovery-side-by-side")
        await dialog.getByRole("button",{name:"After",exact:true}).click()
      }
      await capture("discovery-compare")
      const bottom=await dialog.locator(".pa-discovery-judge").boundingBox()
      assert.equal(bottom.y+bottom.height,height)
      if(width===1280)await page.keyboard.press("y")
      else await dialog.getByRole("button",{name:/Worth doing/}).click()
      const undo=dialog.getByRole("button",{name:"Undo",exact:true})
      await undo.waitFor()
      await capture("discovery-accepted")
      if(baseline)continue

      await dialog.getByRole("button",{name:"Back",exact:true}).first().waitFor({state:width===390?"visible":"hidden"})
      if(width===390)await dialog.getByRole("button",{name:"Back",exact:true}).click()
      await first.waitFor({state:"hidden"})
      await dialog.getByRole("button",{name:"View progress"}).click()
      await dialog.getByRole("button",{name:"Open Board item"}).waitFor()
      await page.evaluate(()=>window.fixtureDiscovery.work("workCreated","off"))
      await dialog.getByText("The Bot’s take-over setting is off",{exact:true}).waitFor()
      await capture("discovery-takeover-off")
      await page.evaluate(()=>window.fixtureDiscovery.work("implementing"))
      await dialog.getByRole("button",{name:"Open Session"}).waitFor()
      await capture("discovery-in-progress")
      await page.evaluate(()=>window.fixtureDiscovery.work("deployed"))
      await dialog.locator(".pa-discovery-detail").getByText("Live ✓",{exact:true}).waitFor()
      await card.getByText(/Live ✓/).waitFor({state:"attached"})
      await capture("discovery-live")
      await undo.click()
      await before.waitFor()
      if(width===390)await dialog.getByRole("button",{name:"Back",exact:true}).click()
      await first.click()
      await dialog.locator(".pa-discovery-judge").getByRole("button",{name:/Not worth doing/}).click()
      await dialog.getByRole("button",{name:"Rarely happens"}).click()
      await dialog.getByRole("checkbox",{name:/Don't raise this topic again/}).check()
      await dialog.getByRole("button",{name:"Confirm"}).click()
      const second=dialog.getByRole("heading",{name:"Checkout retains the pickup store"})
      await second.waitFor()
      if(width===390)await dialog.getByRole("button",{name:"After",exact:true}).click()
      await dialog.locator("[data-side=after]").getByText("· Illustration",{exact:true}).waitFor()
      const demo=dialog.frameLocator("iframe.pa-discovery-media").frameLocator("iframe")
      await demo.getByRole("heading",{name:"Checkout"}).waitFor()
      await demo.locator("main").evaluate(element=>{
        const clipping=element.getBoundingClientRect().right-innerWidth
        if(clipping>1)throw Error("Illustration is clipped by "+clipping+" pixels")
      })
      await capture("discovery-illustration-fit")
      for(let i=0;i<2;i++){
        await dialog.locator(".pa-discovery-judge").getByRole("button",{name:/Not worth doing/}).click()
        await dialog.getByRole("button",{name:"Confirm"}).click()
        await dialog.getByRole("button",{name:"Confirm"}).waitFor({state:"detached"})
      }
      await dialog.locator(".pa-discovery-judge").getByRole("button",{name:/Worth doing/}).click()
      await list.getByRole("heading",{name:"This round is all judged"}).waitFor()
      await capture("discovery-all-judged")
      assert.equal(await list.locator(".pa-discovery-row",{hasText:"Checkout"}).count(),0)
      await list.getByRole("tab",{name:/^Judged/}).click()
      await first.waitFor()
      await list.getByRole("button",{name:"Load more"}).click()
      await list.getByRole("button",{name:/The receipt names the payment method/}).click()
      const judgedReads=await page.evaluate(()=>window.fixtureDiscovery.judgedReads())
      await page.waitForFunction(count=>window.fixtureDiscovery.judgedReads()>=count+2,judgedReads)
      await dialog.getByRole("heading",{name:"The receipt names the payment method"}).waitFor()
      if(width===390)await dialog.getByRole("button",{name:"Back",exact:true}).click()
      await dialog.getByRole("button",{name:"Don't raise again",exact:true}).click()
      await dialog.getByText("Rarely happens",{exact:true}).waitFor()

      await page.keyboard.press("Escape")
      await dialog.waitFor({state:"detached"})
      await card.getByText(/Round ended.*Found 4.*Discarded 1/).waitFor()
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
